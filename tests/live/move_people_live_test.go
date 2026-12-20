//go:build live

package live

// move_people_live_test.go -- os-deploy email-move on a fresh instance with
// two sites nodes. The people of another instance's newsletter move from a
// file only its owner can read, as the owner who bound the newsletter, and the
// command prints counts alone. Each moved person carries on in the
// automations where the other instance left them: a step that fell due during
// the move goes once, late; one not due yet goes when it falls due, once;
// nobody is asked to confirm or welcomed again; a person already here keeps
// their rows. Moving the same file again writes only what is missing, an
// opt-out made there since among it. A person who confirmed there after the
// automations here were turned on, and whom the scan can no longer reach once
// someone confirmed here, enters at the move the one a confirmation starts. A
// record the move refuses is named by its number and the instance's reference
// alone. No node's log and nothing os-deploy prints holds an
// address. The instance's ACS resource is journeysACS.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

// movedInDoubtLive is the error a run moved while its step's send was in
// doubt waits with, as the move writes it.
const movedInDoubtLive = "Moved from another instance while a send of this step was in doubt there. Check it there before retrying."

func TestMovePeopleLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "move people"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	random := func() []byte {
		b := make([]byte, 32)
		rand.Read(b)
		return b
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(random()))
	// The sites nodes take every post the test makes.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1000")
	acsKey := random()
	acs := newJourneysACS(http.DefaultTransport, map[string][]byte{journeysACSOne: acsKey})
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	// The sign-in and API nodes, sites nodes A and B, and the owner, started as
	// TestNewsletterSignupLive starts its own. No workbench runs: only the test
	// sweeps.
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	nodeA, publicA, _ := startSourceTestNode(t, ctx, "sites")
	nodeB, _ := startNewsletterSitesNode(t, ctx, "source-test-sites-b")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %d rows", len(me))
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner}}

	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	// instant is a time a row holds: its own times come as time.Time, the
	// times the app wrote as RFC 3339 text.
	instant := func(v any) time.Time {
		if at, ok := v.(time.Time); ok {
			return at
		}
		at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(v))
		return at
	}
	// printed is everything os-deploy printed in this test, which step 10
	// reads. Every command runs as the owner, who binds the newsletter and
	// moves the people, as the cutover does.
	var printed []string
	osDeploy := func(args ...string) (map[string]any, string, error) {
		t.Helper()
		out, why, err := nl.osDeploy(t, ctx, owner, args...)
		shown, _ := json.Marshal(out)
		printed = append(printed, string(shown), why)
		return out, why, err
	}
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, why, err := osDeploy(args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", args[0], err, why)
		}
		return out
	}
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	// The instance's own reads, fresh and with internal origin, on the API node.
	instance, err := memql.ContextAsInstance(ctx, "system:move-people-test")
	if err != nil {
		t.Fatal(err)
	}
	serverRead := func(name string, args map[string]any) []map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)), call(t, "query "+name, args))
		if err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		return memql.MaterializeRows(res)
	}
	// round runs the sweep on A and B at once, as two nodes' schedules would.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-journeys-schedule"))
	round := func(when string) {
		t.Helper()
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, node := range []*app.Node{nodeA, nodeB} {
			wg.Go(func() {
				res, err := node.Engine().Execute(schedule, "builtin campaignJourneySweep()")
				if err == nil && len(memql.MaterializeRows(res)) != 1 {
					err = errors.New("the sweep did not answer one row")
				}
				errs[i] = err
			})
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("%s, the sweeps on A and B at once: %v", when, err)
		}
	}
	// Every write stores a new version of a row: written counts the versions
	// of the campaigns app's rows where they are stored.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	written := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE concept LIKE 'v1:campaigns:%'`).Scan(&n); err != nil {
			t.Fatalf("count the campaigns rows' versions: %v", err)
		}
		return n
	}

	// 1. The connection to the fake ACS resource, the link key, and the
	// storefront shop, whose host the organization's email links open on. A
	// sender; the audience news, which asks people to confirm; the templates
	// confirm, welcome, later-1 and later-2, each with a subject of its own;
	// the journey welcome (joined news: confirm, then welcome) and the journey
	// later (confirmed news: wait a minute, later-1, wait a minute, later-2).
	// The storefront's form signs people up to news, the forms are on, and
	// both journeys are on. A is the later of the two journeys' activation.
	connect := exec.CommandContext(ctx, binary, "email-connection", "--endpoint", "https://"+journeysACSOne)
	connect.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(acsKey)}
	var connected, refused bytes.Buffer
	connect.Stdout, connect.Stderr = &connected, &refused
	if err := connect.Run(); err != nil || !strings.Contains(connected.String(), `"connected"`) {
		t.Fatalf("email-connection: %v: %s %s", err, connected.String(), refused.String())
	}
	printed = append(printed, connected.String(), refused.String())
	if made := deploy("email-link-key"); made["status"] != "made" {
		t.Fatalf("email-link-key printed %v, want made", made)
	}
	const shop, shopHost = "shop", "shop.example.test"
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	live, err := sites.UploadBundle(ctx, files, shop, map[string][]byte{"index.html": []byte("live version")})
	if err != nil {
		t.Fatal(err)
	}
	mutate("createSite", map[string]any{"siteId": shop, "hostname": shopHost, "accountId": "self", "kind": "shopify_storefront", "bundleRef": live, "status": "live"})
	mutate("createStore", map[string]any{"storeId": shop + "-store", "domain": shop + "-store.example.test"})
	mutate("updateSiteStoreBinding", map[string]any{"siteId": shop, "storeId": shop + "-store"})
	if out := deploy("email-links", "--account", "self", "--site", shop, "--hostname", shopHost); out["hostname"] != shopHost {
		t.Fatalf("email-links printed %v", out)
	}
	const confirmSubject, welcomeSubject, laterOne, laterTwo = "Please confirm", "Welcome", "Later one", "Later two"
	subjects := []string{confirmSubject, welcomeSubject, laterOne, laterTwo}
	emailFiles := map[string]string{
		"senders.json":           `[{"slug": "news", "address": "news@shop.example.test", "fromName": "Shop News"}]`,
		"audiences.json":         `[{"slug": "news", "name": "News", "confirmation": "required"}]`,
		"templates/confirm.json": `{"name": "Confirm", "subject": "` + confirmSubject + `", "status": "ready"}`,
		"templates/confirm.txt":  "Confirm: {{confirmUrl}}\n\nLeave the list: {{unsubscribeUrl}}\n",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [
			{"id": "confirm", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"}]}`,
		"journeys/later.json": `{"name": "Later", "trigger": {"kind": "confirmed", "audience": "news"}, "steps": [
			{"id": "wait-1", "kind": "wait", "minutes": 1},
			{"id": "send-later-1", "kind": "send", "template": "later-1", "sender": "news"},
			{"id": "wait-2", "kind": "wait", "minutes": 1},
			{"id": "send-later-2", "kind": "send", "template": "later-2", "sender": "news"}]}`,
	}
	for slug, subject := range map[string]string{"welcome": welcomeSubject, "later-1": laterOne, "later-2": laterTwo} {
		emailFiles["templates/"+slug+".json"] = `{"name": "` + subject + `", "subject": "` + subject + `", "status": "ready"}`
		emailFiles["templates/"+slug+".txt"] = subject + ".\n\nLeave the list: {{unsubscribeUrl}}\n"
	}
	dir := t.TempDir()
	for name, content := range emailFiles {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	applied, _ := deploy("email-apply", "--account", "self", "--dir", dir)["items"].([]any)
	for _, item := range applied {
		f, _ := item.(map[string]any)
		if issues, _ := f["issues"].([]any); len(issues) != 0 {
			t.Fatalf("email-apply said of %v %v the issues %v", f["kind"], f["slug"], issues)
		}
		ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
	}
	news, welcome, later := ids["audience news"], ids["journey welcome"], ids["journey later"]
	if news == "" || welcome == "" || later == "" {
		t.Fatalf("email-apply made %v, want the audience news and the journeys welcome and later", ids)
	}
	consentFile := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(consentFile, []byte("Yes, email me news and offers. I can unsubscribe anytime.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bound := deploy("newsletter", "--site", shop, "--audience", news, "--consent-file", consentFile, "--state", "on")
	revision := fmt.Sprint(bound["revision"])
	if out := deploy("shopper-forms", "--site", shop, "--state", "on"); out["shopperForms"] != true {
		t.Fatalf("shopper-forms on printed %v", out)
	}
	var a time.Time
	for _, journey := range []string{welcome, later} {
		if on := deploy("email-journey", "--id", journey, "--state", "on", "--short-waits"); on["status"] != "active" {
			t.Fatalf("email-journey on printed %v", on)
		}
		rows := nl.readFresh(t, ctx, "journeyById", map[string]any{"journeyId": journey})
		if len(rows) != 1 || instant(rows[0]["activatedAt"]).IsZero() {
			t.Fatalf("journeyById read %d rows, or none activated", len(rows))
		}
		if at := instant(rows[0]["activatedAt"]); at.After(a) {
			a = at
		}
	}

	// The people, by name: their addresses, and the ids the form and the scan
	// derive for them in news.
	names := []string{"partway", "late", "finished", "left", "here", "doubted", "refused", "confirmer"}
	address := func(name string) string { return name + "@example.test" }
	signupOf := func(name string) string { return hash("newsletter-signup\x00" + bare(news) + "\x00" + address(name)) }
	recipientOf := func(name string) string { return hash("newsletter-recipient\x00" + signupOf(name)) }
	runOf := func(journey, name, joined string) string {
		at, _ := time.Parse(time.RFC3339Nano, joined)
		return hash("campaign-journey-enrollment\x00" + bare(journey) + "\x00" + recipientOf(name) + "\x00" + at.UTC().Format(time.RFC3339Nano))
	}
	consentOf := func(name, kind, at string) string {
		when, _ := time.Parse(time.RFC3339Nano, at)
		return hash("moved-consent\x00" + recipientOf(name) + "\x00" + kind + "\x00" + when.UTC().Format(time.RFC3339Nano))
	}
	optOutOf := func(name string) string {
		return hash("campaigns/organization-suppression\x00self\x00" + campaigns.EmailDigest(address(name)))
	}
	// one reads one row as the owner, fresh, and stops the test on any other
	// number of rows.
	one := func(query, key, id, who string) map[string]any {
		t.Helper()
		rows := nl.readFresh(t, ctx, query, map[string]any{key: id})
		if len(rows) != 1 {
			t.Fatalf("%s of %s reads %d rows, want one", query, who, len(rows))
		}
		return rows[0]
	}
	runsOf := func(name string) []map[string]any {
		t.Helper()
		return serverRead("recipientJourneyEnrollments", map[string]any{"recipientId": recipientOf(name)})
	}
	front := campaigns.NewStore(bff.Engine())
	optedOut := func(name string) string {
		t.Helper()
		sup, found, err := front.SuppressionForSend(memql.ContextWithFreshRead(ctx), "self", campaigns.EmailDigest(address(name)))
		if err != nil {
			t.Fatalf("SuppressionForSend of %s: %v", name, err)
		}
		if !found {
			return ""
		}
		return sup.Reason
	}
	signUp := func(name string) {
		t.Helper()
		form := url.Values{"email": {address(name)}, "consent": {"yes"}, "consentRevision": {revision}}.Encode()
		got := askSite(t, ctx, publicA, shopHost, http.MethodPost, "/_memql/forms/campaigns/subscribe", form,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + shopHost})
		if got.code != http.StatusSeeOther || got.header.Get("Location") != "/newsletter/thank-you" {
			t.Fatalf("the form post of %s answered %d to %q (%s), want 303 to /newsletter/thank-you", name, got.code, got.header.Get("Location"), got.header.Get("X-Memql-Shopper-Refusal"))
		}
	}
	// standing is what email-status says of news and of the two journeys;
	// stands reads it until it says want, for a few seconds, as the API node
	// reads what a sites node wrote once a broadcast reaches it.
	standing := func() string {
		out := deploy("email-status", "--account", "self")
		parts := map[string]string{}
		audiences, _ := out["audiences"].([]any)
		for _, entry := range audiences {
			if f, _ := entry.(map[string]any); f["id"] == news {
				parts["news"] = fmt.Sprintf("news %v recipients, %v subscribers", f["recipients"], f["subscribers"])
			}
		}
		journeys, _ := out["journeys"].([]any)
		for _, entry := range journeys {
			f, _ := entry.(map[string]any)
			for name, id := range map[string]string{"welcome": welcome, "later": later} {
				if f["id"] == id {
					parts[name] = fmt.Sprintf("%s %v", name, f["enrollments"])
				}
			}
		}
		return parts["news"] + "; " + parts["welcome"] + "; " + parts["later"]
	}
	stands := func(when, want string) {
		t.Helper()
		got := standing()
		for deadline := time.Now().Add(15 * time.Second); got != want && time.Now().Before(deadline); got = standing() {
			time.Sleep(time.Second)
		}
		if got != want {
			t.Errorf("%s, email-status says %s; want %s", when, got, want)
		}
	}
	// noTemplateTwice checks that no address was sent any template twice.
	noTemplateTwice := func(when string) {
		t.Helper()
		for _, name := range names {
			for _, subject := range subjects {
				if n := acs.postsWithSubject(address(name), subject); n > 1 {
					t.Errorf("%s, %s was sent %q %d times", when, name, subject, n)
				}
			}
		}
	}

	// 2. here signs up through the form on A. After a sweep on A and B at
	// once, here has one POST, the confirmation, and its run waits for it.
	signUp("here")
	round("after here's sign-up")
	if n, confirms := acs.postsTo(address("here")), acs.postsWithSubject(address("here"), confirmSubject); n != 1 || confirms != 1 {
		t.Fatalf("here was sent %d POSTs, %d of them the confirmation; want the confirmation alone", n, confirms)
	}
	hereRows := func() []any {
		t.Helper()
		return []any{one("recipientById", "recipientId", recipientOf("here"), "here"), one("newsletterSignupById", "signupId", signupOf("here"), "here"), runsOf("here")}
	}
	hereBefore := hereRows()
	if runs := hereBefore[2].([]map[string]any); len(runs) != 1 || runs[0]["status"] != "waiting" || runs[0]["stepId"] != "confirm" {
		t.Fatalf("here holds %d runs, want one waiting at confirm", len(runs))
	}

	// 3. The file of the other instance's five people, as its export writes
	// them, one line each. Their times carry microsecond digits a store keeping
	// milliseconds would lose; a consent event's time and an opt-out's are to
	// the second, as the other instance keeps them. partway joined and
	// confirmed after A, so the scan reaches it; its later run is due in 90
	// seconds. late's later run fell due an hour ago, during the move. finished
	// was added by hand there and finished both journeys. left unsubscribed
	// before confirming. here is subscribed there and already signed up here.
	micro := func(at time.Time) string {
		return at.UTC().Truncate(time.Second).Add(123456 * time.Microsecond).Format("2006-01-02T15:04:05.000000Z07:00")
	}
	second := func(at time.Time) string { return at.UTC().Truncate(time.Second).Format(time.RFC3339) }
	parsed := func(at string) time.Time {
		when, _ := time.Parse(time.RFC3339Nano, at)
		return when
	}
	time.Sleep(time.Until(a.Add(3 * time.Second))) // every time in the file is past
	now, day := time.Now(), 24*time.Hour
	const sentence, consentRevision = "Yes, email me news.", "2026-11-01T09:30:00.123456Z"
	joinedP, confirmedP := micro(a.Add(time.Second)), micro(a.Add(2*time.Second))
	grantP := second(parsed(confirmedP))
	partwayDue := micro(now.Add(90 * time.Second))
	oldJoin, oldConfirm := micro(now.Add(-40*day)), micro(now.Add(-40*day+10*time.Minute))
	oldGrant, leftOptOut := second(parsed(oldConfirm)), second(now.Add(-38*day))
	record := func(name, status, joined, confirmed, unsubscribed string, signup map[string]any, consent []any, runs ...any) map[string]any {
		return map[string]any{"email": address(name), "status": status, "joinedAt": joined, "confirmedAt": confirmed, "unsubscribedAt": unsubscribed,
			"signup": signup, "consent": consent, "suppression": nil, "runs": runs}
	}
	signedUp := func(at string) map[string]any {
		return map[string]any{"consentText": sentence, "consentRevision": consentRevision, "requestedAt": at, "status": "none"}
	}
	granted := func(at string) []any { return []any{map[string]any{"kind": "grant", "occurredAt": at}} }
	// run is a run of the journey slug in status at the step id (index), begun
	// at begun: due at at while it is open, ended at at once it is not.
	run := func(journey, status, stepID string, index int, begun, at string) map[string]any {
		r := map[string]any{"journey": journey, "stepId": stepID, "stepIndex": index, "status": status, "nextAt": "", "exitReason": "",
			"enrolledAt": begun, "triggeredAt": begun, "completedAt": "", "attempts": 0, "inDoubt": false}
		if status == "active" {
			r["nextAt"] = at
		} else {
			r["completedAt"] = at
		}
		return r
	}
	leftRun := run("welcome", "exited", "confirm", 0, oldJoin, micro(now.Add(-38*day)))
	leftRun["exitReason"] = "unsubscribed"
	finished := func(status, unsubscribed string) map[string]any {
		return record("finished", status, oldJoin, oldConfirm, unsubscribed, nil, granted(oldGrant),
			run("welcome", "completed", "", 2, oldJoin, oldConfirm), run("later", "completed", "", 4, oldConfirm, micro(now.Add(-30*day))))
	}
	here := func(status, unsubscribed string) map[string]any {
		return record("here", status, oldJoin, oldConfirm, unsubscribed, nil, []any{}, run("welcome", "completed", "", 2, oldJoin, oldConfirm))
	}
	people := []map[string]any{
		record("partway", "subscribed", joinedP, confirmedP, "", signedUp(joinedP), granted(grantP),
			run("welcome", "completed", "", 2, joinedP, confirmedP), run("later", "active", "send-later-2", 3, confirmedP, partwayDue)),
		record("late", "subscribed", oldJoin, oldConfirm, "", nil, granted(oldGrant),
			run("welcome", "completed", "", 2, oldJoin, oldConfirm), run("later", "active", "send-later-1", 1, oldConfirm, micro(now.Add(-time.Hour)))),
		finished("subscribed", ""),
		record("left", "unsubscribed", oldJoin, "", leftOptOut, signedUp(oldJoin), []any{}, leftRun),
		here("subscribed", ""),
	}
	writeFile := func(path string, records []map[string]any) {
		t.Helper()
		var lines []byte
		for _, r := range records {
			line, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(append(lines, line...), '\n')
		}
		if err := os.WriteFile(path, lines, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "people.jsonl")
	writeFile(file, people)
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	before := written()
	if _, why, err := osDeploy("email-move", "--account", "self", "--site", shop, "--file", file); err == nil ||
		why != "the people file must be a regular file readable by its owner alone (chmod 600)" {
		t.Fatalf("email-move of a file others can read: %v %q, want it refused", err, why)
	}
	if n := written(); n != before {
		t.Fatalf("email-move of a file others can read wrote %d versions", n-before)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	// moved runs email-move of path and checks what it printed.
	moved := func(when, path, want string, more ...string) {
		t.Helper()
		out := deploy(append([]string{"email-move", "--account", "self", "--site", shop, "--file", path}, more...)...)
		if got, _ := json.Marshal(out); string(got) != want {
			t.Errorf("%s, email-move printed %s; want %s", when, got, want)
		}
	}

	// 4. A dry run counts the move and writes nothing: email-status still
	// shows here alone in news, and no campaigns row has a new version.
	moved("the dry run", file, `{"completed":0,"differs":0,"dryRun":true,"inDoubt":0,"moved":4,"open":2,"optOuts":0,"people":5,"present":1,`+
		`"rows":{"consents":4,"recipients":4,"runs":7,"signups":2,"suppressions":1},"unchanged":0}`, "--dry-run")
	stands("after the dry run", "news 1 recipients, 0 subscribers; welcome map[active:0 completed:0 exited:0 failed:0 waiting:1]; "+
		"later map[active:0 completed:0 exited:0 failed:0 waiting:0]")
	if n := written(); n != before {
		t.Errorf("the dry run wrote %d versions", n-before)
	}

	// 5. The move, the same counts. news holds five people, three subscribed;
	// the runs are counted where the other instance left them, besides here's
	// own. partway reads back as moved: its membership's source and join
	// time, its sign-up's sentence, revision and time, its grant. A moved open
	// run reads as one the scan wrote: no exit reason, error or end, each
	// empty text. left is opted out of the organization, by the move, with a
	// withdrawal at its opt-out. here's rows are as step 2 left them. left
	// posts the form: thanked, nothing written, nothing sent.
	moved("the move", file, `{"completed":0,"differs":0,"dryRun":false,"inDoubt":0,"moved":4,"open":2,"optOuts":0,"people":5,"present":1,`+
		`"rows":{"consents":4,"recipients":4,"runs":7,"signups":2,"suppressions":1},"unchanged":0}`)
	stands("after the move", "news 5 recipients, 3 subscribers; welcome map[active:0 completed:3 exited:1 failed:0 waiting:1]; "+
		"later map[active:2 completed:1 exited:0 failed:0 waiting:0]")
	partway := one("recipientById", "recipientId", recipientOf("partway"), "partway")
	if partway["source"] != "import" || partway["subscriptionStatus"] != "subscribed" || !instant(partway["joinedAt"]).Equal(parsed(joinedP)) ||
		!instant(partway["confirmedAt"]).Equal(parsed(confirmedP)) {
		t.Errorf("partway reads back source %v, %v, joined %v and confirmed %v; want import, subscribed, joined %s and confirmed %s",
			partway["source"], partway["subscriptionStatus"], partway["joinedAt"], partway["confirmedAt"], joinedP, confirmedP)
	}
	signup := one("newsletterSignupById", "signupId", signupOf("partway"), "partway")
	if signup["consentText"] != sentence || !instant(signup["consentRevision"]).Equal(parsed(consentRevision)) ||
		!instant(signup["requestedAt"]).Equal(parsed(joinedP)) || signup["submissionId"] != "moved" {
		t.Errorf("partway's sign-up reads back the sentence %q, revision %v, requested %v, submission %v; want %q, %s, %s and moved",
			signup["consentText"], signup["consentRevision"], signup["requestedAt"], signup["submissionId"], sentence, consentRevision, joinedP)
	}
	grant := one("newsletterConsentById", "eventId", consentOf("partway", "grant", grantP), "partway")
	if grant["kind"] != "grant" || grant["source"] != "import" || !instant(grant["occurredAt"]).Equal(parsed(grantP)) {
		t.Errorf("partway's grant reads back %v from %v at %v; want a grant from import at %s", grant["kind"], grant["source"], grant["occurredAt"], grantP)
	}
	reference := hereBefore[2].([]map[string]any)[0] // a run the scan wrote
	open := nl.readFresh(t, ctx, "journeyEnrollmentsByStatus", map[string]any{"journeyId": later, "status": "active"})
	openIDs := map[string]bool{}
	for _, row := range open {
		openIDs[bare(row["id"])] = true
		for _, field := range []string{"exitReason", "lastError", "completedAt"} {
			if value, held := row[field]; !held || value != "" {
				t.Errorf("a moved open run reads %s %#v (held %v), want empty text; a run the scan wrote reads %#v", field, value, held, reference[field])
			}
		}
	}
	if len(open) != 2 || !openIDs[runOf(later, "partway", joinedP)] || !openIDs[runOf(later, "late", oldJoin)] {
		t.Errorf("later's open runs are %d, want partway's and late's under the ids the scan computes", len(open))
	}
	if reason := optedOut("left"); reason != "unsubscribed" {
		t.Errorf("SuppressionForSend finds left %q, want unsubscribed", reason)
	}
	if rows := serverRead("suppressionForOrganization", map[string]any{"suppressionId": optOutOf("left"), "accountId": "self"}); len(rows) != 1 || rows[0]["note"] != "moved" {
		t.Errorf("left's opt-out reads %d rows, or not noted moved", len(rows))
	}
	withdraw := one("newsletterConsentById", "eventId", consentOf("left", "withdraw", leftOptOut), "left")
	if withdraw["kind"] != "withdraw" || withdraw["source"] != "import" || !instant(withdraw["occurredAt"]).Equal(parsed(leftOptOut)) {
		t.Errorf("left's withdrawal reads back %v from %v at %v; want a withdraw from import at %s", withdraw["kind"], withdraw["source"], withdraw["occurredAt"], leftOptOut)
	}
	if !reflect.DeepEqual(hereRows(), hereBefore) {
		t.Errorf("here's person, sign-up or run changed in the move")
	}
	before = written()
	signUp("left")
	if n, posts := written(), acs.postsTo(address("left")); n != before || posts != 0 {
		t.Errorf("left's post wrote %d versions and left has %d POSTs, want none of either", n-before, posts)
	}

	// 6. The same move again: unchanged, and here present. Nothing is written.
	before = written()
	moved("the same move again", file, `{"completed":0,"differs":0,"dryRun":false,"inDoubt":0,"moved":0,"open":0,"optOuts":0,"people":5,"present":1,`+
		`"rows":{"consents":0,"recipients":0,"runs":0,"signups":0,"suppressions":0},"unchanged":4}`)
	if n := written(); n != before {
		t.Errorf("the same move again wrote %d versions", n-before)
	}

	// 7. (Review Focus 1 and 2) A sweep on A and B at once: late, whose step
	// fell due during the move, is sent later-1, once. partway, not due yet,
	// finished and left are sent nothing; no moved person is asked to confirm,
	// and here still has its one confirmation. partway holds its two moved runs
	// alone: the scan reached it, since it joined after A, and left it.
	round("after the moves")
	if !time.Now().Before(parsed(partwayDue)) {
		t.Fatalf("step 7 ended after partway's later run fell due: the machine is too slow for the test's 90 seconds")
	}
	if n, ones := acs.postsTo(address("late")), acs.postsWithSubject(address("late"), laterOne); n != 1 || ones != 1 {
		t.Errorf("late was sent %d POSTs, %d of them later-1; want later-1 alone", n, ones)
	}
	for _, name := range []string{"partway", "finished", "left"} {
		if n := acs.postsTo(address(name)); n != 0 {
			t.Errorf("%s was sent %d POSTs, want none", name, n)
		}
	}
	for _, name := range []string{"partway", "late", "finished", "left"} {
		if n := acs.postsWithSubject(address(name), confirmSubject); n != 0 {
			t.Errorf("%s was asked to confirm %d times, want never", name, n)
		}
	}
	if n, confirms := acs.postsTo(address("here")), acs.postsWithSubject(address("here"), confirmSubject); n != 1 || confirms != 1 {
		t.Errorf("here has %d POSTs, %d of them the confirmation; want its one confirmation alone", n, confirms)
	}
	// held names each of partway's runs by its journey and step, as moved, and
	// by its status: a run the scan wrote again would be at the first step.
	var held []string
	for _, row := range runsOf("partway") {
		journey := map[string]string{runOf(welcome, "partway", joinedP): "welcome", runOf(later, "partway", joinedP): "later"}[bare(row["id"])]
		if journey == "" {
			journey = "another run"
		}
		step, _ := row["stepId"].(string)
		held = append(held, fmt.Sprintf("%s at %q %v", journey, step, row["status"]))
	}
	slices.Sort(held)
	if got := strings.Join(held, ", "); got != `later at "send-later-2" active, welcome at "" completed` {
		t.Errorf("partway holds the runs %s; want its two moved ones alone: later at send-later-2 active, welcome completed", got)
	}

	// 8. Once partway's step falls due, a sweep on A and B at once sends it
	// later-2, once, and its run is completed. Another sends it nothing more.
	// No address has been sent any template twice.
	time.Sleep(time.Until(parsed(partwayDue)) + time.Second)
	round("once partway's step fell due")
	if n, twos := acs.postsTo(address("partway")), acs.postsWithSubject(address("partway"), laterTwo); n != 1 || twos != 1 {
		t.Errorf("partway was sent %d POSTs, %d of them later-2; want later-2 alone", n, twos)
	}
	if rows := serverRead("journeyEnrollmentById", map[string]any{"enrollmentId": runOf(later, "partway", joinedP)}); len(rows) != 1 || rows[0]["status"] != "completed" {
		t.Errorf("partway's later run reads %d rows, or is not completed", len(rows))
	}
	round("after partway's later-2")
	if n := acs.postsTo(address("partway")); n != 1 {
		t.Errorf("after another sweep partway has %d POSTs, want its later-2 alone", n)
	}
	noTemplateTwice("after partway's later-2")

	// 9. (Review Focus 4 and 5) The file again, with finished unsubscribed
	// there a second ago, and here unsubscribed there 39 days ago: unchanged,
	// here present, and one opt-out moved onto rows here. finished is
	// unsubscribed, withdrawn and opted out of the organization; here keeps its
	// own state, and is not opted out of the organization, since it joined here
	// after that opt-out. A sweep sends finished nothing.
	finishedOptOut := second(time.Now().Add(-time.Second))
	people[2], people[4] = finished("unsubscribed", finishedOptOut), here("unsubscribed", second(time.Now().Add(-39*day)))
	writeFile(file, people)
	moved("the move after finished left there", file, `{"completed":0,"differs":0,"dryRun":false,"inDoubt":0,"moved":0,"open":0,"optOuts":1,"people":5,"present":1,`+
		`"rows":{"consents":0,"recipients":0,"runs":0,"signups":0,"suppressions":0},"unchanged":4}`)
	if status := one("recipientById", "recipientId", recipientOf("finished"), "finished")["subscriptionStatus"]; status != "unsubscribed" {
		t.Errorf("finished reads back %v, want unsubscribed", status)
	}
	if withdrawn := one("newsletterConsentById", "eventId", consentOf("finished", "withdraw", finishedOptOut), "finished"); withdrawn["kind"] != "withdraw" {
		t.Errorf("finished's withdrawal reads back a %v", withdrawn["kind"])
	}
	if reason := optedOut("finished"); reason != "unsubscribed" {
		t.Errorf("SuppressionForSend finds finished %q, want unsubscribed", reason)
	}
	if reason := optedOut("here"); reason != "" {
		t.Errorf("SuppressionForSend finds here %q, want nothing: here joined here after its opt-out there", reason)
	}
	if !reflect.DeepEqual(hereRows(), hereBefore) {
		t.Errorf("here's person, sign-up or run changed in the move after finished left there")
	}
	round("after finished's opt-out moved")
	if n := acs.postsTo(address("finished")); n != 0 {
		t.Errorf("finished was sent %d POSTs, want none", n)
	}

	// (Ruling C9-T1-2) doubted, whose later run was in doubt there, moves on
	// its own: the run is counted in doubt, not open, and reads back failed
	// with the reason the owner sees. A sweep sends doubted nothing.
	doubtedJoin, doubtedConfirm := micro(time.Now().Add(-40*day)), micro(time.Now().Add(-40*day+10*time.Minute))
	doubtedGrant := second(parsed(doubtedConfirm))
	doubtedRun := run("later", "active", "send-later-1", 1, doubtedConfirm, micro(time.Now().Add(-time.Hour)))
	doubtedRun["inDoubt"] = true
	doubt := filepath.Join(t.TempDir(), "doubt.jsonl")
	writeFile(doubt, []map[string]any{record("doubted", "subscribed", doubtedJoin, doubtedConfirm, "", nil, granted(doubtedGrant),
		run("welcome", "completed", "", 2, doubtedJoin, doubtedConfirm), doubtedRun)})
	moved("the move of a run in doubt", doubt, `{"completed":0,"differs":0,"dryRun":false,"inDoubt":1,"moved":1,"open":0,"optOuts":0,"people":1,"present":0,`+
		`"rows":{"consents":1,"recipients":1,"runs":2,"signups":0,"suppressions":0},"unchanged":0}`)
	inDoubt := false
	for _, row := range nl.readFresh(t, ctx, "journeyEnrollmentsByStatus", map[string]any{"journeyId": later, "status": "failed"}) {
		if bare(row["id"]) == runOf(later, "doubted", doubtedJoin) {
			inDoubt = row["lastError"] == movedInDoubtLive
		}
	}
	if !inDoubt {
		t.Errorf("doubted's later run does not read back failed with the reason a run moved in doubt gives")
	}
	round("after doubted moved")
	if n := acs.postsTo(address("doubted")); n != 0 {
		t.Errorf("doubted was sent %d POSTs, want none", n)
	}

	// (Rulings C9-F-6 and C9-F-6a) confirmer was pending there when its
	// automations were paused for the move, and confirmed there after later was
	// turned on here. More than two minutes after that, here, who signed up
	// through the form in step 2, confirms through the link its confirmation
	// carried, and a sweep enrolls it in later, triggered at its confirmation:
	// later's scan now looks back from there less two minutes (C4's lag), past
	// confirmer's confirmation, and can never reach confirmer.
	const lookBackLag = 2 * time.Minute
	confirmerJoin, confirmerConfirm := micro(time.Now().Add(-10*day)), micro(a.Add(3*time.Second))
	confirmerGrant := second(parsed(confirmerConfirm))
	time.Sleep(time.Until(parsed(confirmerConfirm).Add(lookBackLag + 10*time.Second)))
	hereLink, err := campaigns.ConfirmURL(shopHost, liveLinkKey(t, ctx, bff, "EMAIL_LINK_KEY"), campaigns.LinkPayload{OwnerUserID: nl.ownerID,
		RecipientID: recipientOf("here"), AccountID: "self", EmailDigest: campaigns.EmailDigest(address("here")), ExpiresAt: time.Now().Add(7 * day).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	hereConfirm, _ := url.Parse(hereLink)
	pressed := askSite(t, ctx, publicA, shopHost, http.MethodPost, hereConfirm.RequestURI(),
		url.Values{"token": {hereConfirm.Query().Get("token")}, "action": {"confirm"}}.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if pressed.code != http.StatusOK {
		t.Fatalf("here's confirm answered %d, want 200", pressed.code)
	}
	round("after here confirmed")
	hereConfirmed := instant(one("recipientById", "recipientId", recipientOf("here"), "here")["confirmedAt"])
	var hereLater map[string]any
	for _, row := range runsOf("here") {
		if bare(row["journeyId"]) == bare(later) {
			hereLater = row
		}
	}
	if hereLater == nil || !instant(hereLater["triggeredAt"]).Equal(hereConfirmed) || !hereConfirmed.After(parsed(confirmerConfirm).Add(lookBackLag)) {
		t.Fatalf("here holds a run of later: %v, triggered at its confirmation: %v, past confirmer's by more than the lag: %v; want all three",
			hereLater != nil, hereLater != nil && instant(hereLater["triggeredAt"]).Equal(hereConfirmed), hereConfirmed.After(parsed(confirmerConfirm).Add(lookBackLag)))
	}

	// confirmer first moves pending. A later export carries a grant and a welcome
	// run waiting at its confirmation, made due by it, and no run of later. The
	// move enrolls it in later, counted among the runs, open: read back as the
	// owner before any sweep, the run is at later's first step, triggered at
	// confirmer's confirmation as stored. Sweeps send confirmer its welcome once,
	// later-1 once its first step's wait is over, and never ask it to confirm;
	// here goes on in later too.
	confirmerSignup := signedUp(confirmerJoin)
	confirmerSignup["status"] = "pending"
	confirmerWelcome := run("welcome", "waiting", "confirm", 0, confirmerJoin, "")
	confirmerFile := filepath.Join(t.TempDir(), "confirmer.jsonl")
	confirmerWelcome["nextAt"] = micro(time.Now().Add(day))
	writeFile(confirmerFile, []map[string]any{record("confirmer", "pending", confirmerJoin, "", "", confirmerSignup, []any{}, confirmerWelcome)})
	moved("before confirmation", confirmerFile, `{"completed":0,"differs":0,"dryRun":false,"inDoubt":0,"moved":1,"open":1,"optOuts":0,"people":1,"present":0,`+
		`"rows":{"consents":0,"recipients":1,"runs":1,"signups":1,"suppressions":0},"unchanged":0}`)
	unchanged := `{"completed":0,"differs":0,"dryRun":false,"inDoubt":0,"moved":0,"open":0,"optOuts":0,"people":1,"present":0,` +
		`"rows":{"consents":0,"recipients":0,"runs":0,"signups":0,"suppressions":0},"unchanged":1}`
	moved("repeat before confirmation", confirmerFile, unchanged)
	if one("recipientById", "recipientId", recipientOf("confirmer"), "confirmer")["subscriptionStatus"] != "pending" ||
		acs.postsWithSubject(address("confirmer"), confirmSubject) != 0 || acs.postsWithSubject(address("confirmer"), welcomeSubject) != 0 {
		t.Fatal("the pending import must neither confirm nor send")
	}
	confirmerWelcome["nextAt"] = confirmerConfirm
	writeFile(confirmerFile, []map[string]any{record("confirmer", "subscribed", confirmerJoin, confirmerConfirm, "", confirmerSignup,
		granted(confirmerGrant), confirmerWelcome)})
	moved("the move of a late confirmer", confirmerFile, `{"completed":1,"differs":0,"dryRun":false,"inDoubt":0,"moved":0,"open":1,"optOuts":0,"people":1,"present":0,`+
		`"rows":{"consents":1,"recipients":0,"runs":1,"signups":0,"suppressions":0},"unchanged":0}`)
	moved("repeat after confirmation", confirmerFile, unchanged)
	confirmed := instant(one("recipientById", "recipientId", recipientOf("confirmer"), "confirmer")["confirmedAt"])
	confirmerRun := runOf(later, "confirmer", confirmerJoin)
	var enrolled map[string]any
	for _, row := range nl.readFresh(t, ctx, "journeyEnrollmentsByStatus", map[string]any{"journeyId": later, "status": "active"}) {
		if bare(row["id"]) == confirmerRun {
			enrolled = row
		}
	}
	if enrolled == nil {
		t.Fatalf("confirmer holds no active run of later under the id the scan computes after its move")
	}
	if fmt.Sprint(enrolled["stepIndex"]) != "0" || enrolled["stepId"] != "wait-1" || !instant(enrolled["triggeredAt"]).Equal(confirmed) ||
		!confirmed.Equal(parsed(confirmerConfirm)) {
		t.Errorf("confirmer's later run reads step %v (%v) triggered at %v, its confirmation %v; want step 0 (wait-1), triggered at its confirmation %s",
			enrolled["stepIndex"], enrolled["stepId"], enrolled["triggeredAt"], confirmed, confirmerConfirm)
	}
	round("after confirmer moved")
	if n := acs.postsWithSubject(address("confirmer"), laterOne); n != 0 {
		t.Errorf("confirmer was sent later-1 %d times before its first step's wait was over", n)
	}
	rows := serverRead("journeyEnrollmentById", map[string]any{"enrollmentId": confirmerRun})
	if len(rows) != 1 || rows[0]["stepId"] != "send-later-1" {
		t.Fatalf("confirmer's later run reads %d rows, or is not at later-1 after a sweep", len(rows))
	}
	time.Sleep(time.Until(instant(rows[0]["nextAt"])) + time.Second)
	round("once confirmer's later-1 fell due")
	round("after confirmer's later-1")
	if ones, welcomes, asks := acs.postsWithSubject(address("confirmer"), laterOne), acs.postsWithSubject(address("confirmer"), welcomeSubject),
		acs.postsWithSubject(address("confirmer"), confirmSubject); ones != 1 || welcomes != 1 || asks != 0 {
		t.Errorf("confirmer was sent later-1 %d times, its welcome %d and the confirmation %d; want later-1 and the welcome once each, and no confirmation",
			ones, welcomes, asks)
	}
	if n := acs.postsWithSubject(address("here"), laterOne); n != 1 {
		t.Errorf("here was sent later-1 %d times, want once", n)
	}
	noTemplateTwice("by the end")

	// (Ruling C9-F-3) refused, whose run names an automation news does not
	// have, passes os-deploy's own checks and is refused by the move, in a file
	// of its own: os-deploy names the record and the instance's reference
	// alone. Step 10 reads the line that call left in the nodes' logs.
	refusedFile := filepath.Join(t.TempDir(), "refused.jsonl")
	writeFile(refusedFile, []map[string]any{record("refused", "subscribed", oldJoin, oldConfirm, "", nil, []any{},
		run("gone", "completed", "", 2, oldJoin, oldConfirm))})
	_, refusedWhy, err := osDeploy("email-move", "--account", "self", "--site", shop, "--file", refusedFile)
	stated, refusedRef, _ := strings.Cut(refusedWhy, "; reference ")
	if err == nil || stated != "record 1: the instance refused or could not complete the operation" || !engineReference.MatchString(refusedRef) {
		t.Errorf("email-move of a record the move refuses: %v %q, want record 1 and the instance's reference alone", err, refusedWhy)
	}

	// 10. (Review Focus 3) No node's log, and nothing os-deploy printed in this
	// test, holds an address of the people, as typed or as a form escapes it,
	// its digest, or an id the test makes from it: the person's, their
	// sign-up's, their opt-out's (which their mailbox's key holds) and each
	// moved consent event's. The logs read hold the refused call's line.
	needles := map[string]string{}
	for _, name := range names {
		needles[address(name)] = name + "'s address"
		needles[url.QueryEscape(address(name))] = name + "'s address, escaped"
		needles[campaigns.EmailDigest(address(name))] = name + "'s digest"
		needles[recipientOf(name)] = name + "'s id"
		needles[signupOf(name)] = name + "'s sign-up id"
		needles[optOutOf(name)] = name + "'s opt-out id"
	}
	for what, id := range map[string]string{
		"partway's grant": consentOf("partway", "grant", grantP), "late's grant": consentOf("late", "grant", oldGrant),
		"finished's grant": consentOf("finished", "grant", oldGrant), "left's withdrawal": consentOf("left", "withdraw", leftOptOut),
		"finished's withdrawal": consentOf("finished", "withdraw", finishedOptOut), "doubted's grant": consentOf("doubted", "grant", doubtedGrant),
		"confirmer's grant": consentOf("confirmer", "grant", confirmerGrant),
	} {
		needles[id] = what + "'s id"
	}
	logs := nodeLogPaths(t)
	if len(logs) != 4 {
		t.Fatalf("the test knows %d nodes' logs, want the sign-in, API and two sites nodes'", len(logs))
	}
	referenced := false
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		referenced = referenced || bytes.Contains(data, []byte(refusedRef))
		for needle, what := range needles {
			if bytes.Contains(data, []byte(needle)) {
				t.Errorf("%s holds %s", filepath.Base(path), what)
			}
		}
	}
	if !referenced {
		t.Errorf("no node's log holds the refused call's line, under its reference %q", refusedRef)
	}
	for _, output := range printed {
		for needle, what := range needles {
			if strings.Contains(output, needle) {
				t.Errorf("os-deploy printed %s", what)
			}
		}
	}
	t.Logf("five people, one in doubt and a late confirmer moved as the owner who bound the newsletter, counted alone; late's due step went once, late; partway's went when due, once; nobody was asked to confirm again; the same move again wrote nothing, and an opt-out there moved onto the rows here; the late confirmer, whom the scan could no longer reach once here confirmed, entered later at the move and was sent later-1 once; a record the move refused was named by its number and the instance's reference alone")
}
