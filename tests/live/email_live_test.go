//go:build live

package live

// email_live_test.go -- one newsletter sign-up mailed end to end on a fresh
// instance. The owner's commands run in the order the cutover runs them, and a
// sign-up taken before the organization's link host is chosen waits with
// nothing posted. Then a person signs up through the storefront's form, is
// sent the confirmation at a fake ACS, confirms on the page it links to, is
// sent the welcome, leaves by a provider's one-click, posts the form again to
// no effect, and subscribes again from the welcome's preferences link, which
// sends a new confirmation; no node logs a link's token. A post on the site's
// testing address joins the testing list and is mailed nothing. A developer
// is refused the binding's save until the owner grants them the campaigns
// set-up part, and then saves the binding and the link host after the owner.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

// endToEndACS answers for the ACS resource at liveACSHost, whose key it holds,
// and hands every other host to next. It answers 401 Denied to a request whose
// signature it cannot verify, as fakeACS does. The key check of a connection
// -- a signed POST of an empty object with no Operation-Id -- it refuses with
// 400 BadRequest and does not keep. It keeps every other POST and answers it
// 202 Running; a GET for an operation it kept answers Succeeded, and anything
// else 504, as ACS did, never 404.
type endToEndACS struct {
	key  []byte
	next http.RoundTripper

	mu         sync.Mutex
	operations []string   // the Operation-Id of each POST kept, in order
	mail       []sentMail // each POST kept, in order
}

// sentMail is one message endToEndACS kept, as its POST carried it.
type sentMail struct {
	From, To, Subject, Text, HTML string
	Headers                       map[string]string
	Untracked                     bool
}

func (f *endToEndACS) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != liveACSHost {
		return f.next.RoundTrip(r)
	}
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	if !(&fakeACS{key: f.key}).signed(r, body) {
		return fakeAnswer(r, http.StatusUnauthorized, `{"error":{"code":"Denied"}}`), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch operation, asked := strings.CutPrefix(r.URL.Path, "/emails/operations/"); {
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send" && string(body) == "{}" && len(r.Header.Values("Operation-Id")) == 0:
		return fakeAnswer(r, http.StatusBadRequest, `{"error":{"code":"BadRequest","message":"Request body validation error. See property 'content'"}}`), nil
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send":
		var sent struct {
			SenderAddress string `json:"senderAddress"`
			Recipients    struct {
				To []struct{ Address string } `json:"to"`
			} `json:"recipients"`
			Content struct {
				Subject   string `json:"subject"`
				PlainText string `json:"plainText"`
				HTML      string `json:"html"`
			} `json:"content"`
			Headers   map[string]string `json:"headers"`
			Untracked bool              `json:"userEngagementTrackingDisabled"`
		}
		_ = json.Unmarshal(body, &sent)
		m := sentMail{From: sent.SenderAddress, Subject: sent.Content.Subject, Text: sent.Content.PlainText, HTML: sent.Content.HTML, Headers: sent.Headers, Untracked: sent.Untracked}
		if len(sent.Recipients.To) > 0 {
			m.To = sent.Recipients.To[0].Address
		}
		id := r.Header.Get("Operation-Id")
		f.operations, f.mail = append(f.operations, id), append(f.mail, m)
		return fakeAnswer(r, http.StatusAccepted, fmt.Sprintf(`{"id":%q,"status":"Running"}`, id)), nil
	case r.Method == http.MethodGet && asked && slices.Contains(f.operations, operation):
		return fakeAnswer(r, http.StatusOK, fmt.Sprintf(`{"id":%q,"status":"Succeeded"}`, operation)), nil
	}
	return fakeAnswer(r, http.StatusGatewayTimeout, ``), nil
}

// sent are the messages the fake kept for address, in the order it kept them.
func (f *endToEndACS) sent(address string) []sentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sentMail
	for _, m := range f.mail {
		if strings.EqualFold(m.To, address) {
			out = append(out, m)
		}
	}
	return out
}

// posts is how many POSTs the fake kept, to anyone.
func (f *endToEndACS) posts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.mail)
}

func TestEmailLive(t *testing.T) { eachWay(t, testEmailLive) }

func testEmailLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "email end to end"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	// The instance's ACS resource is the fake, in place before any node starts.
	key := make([]byte, 32)
	rand.Read(key)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	// The sign-in and API nodes, one sites node, A, the owner, and a
	// developer, who becomes a second manager in step 3 once the owner grants
	// them the campaigns set-up part: only the owner's role holds it, and an
	// instance has one owner. No workbench runs, so no schedule fires: the
	// test sweeps on A as the schedule would.
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	// The sites node takes every post the test makes.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1000")
	nodeA, publicA, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	manager := helps(t, ctx, identity, owner, "deployables/see")
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner, manager}}
	front := campaigns.NewStore(bff.Engine())

	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	// instant is a time a row holds: its own times come as time.Time, the
	// times the app wrote as RFC 3339 text; empty is a time it holds none of.
	instant := func(v any) time.Time {
		if at, ok := v.(time.Time); ok {
			return at
		}
		at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(v))
		return at
	}
	empty := func(v any) bool { return v == nil || instant(v).IsZero() }
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, why, err := nl.osDeploy(t, ctx, owner, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, why)
		}
		return out
	}
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	read := func(name string, args map[string]any) []client.Row {
		t.Helper()
		return nl.readFresh(t, ctx, name, args)
	}
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The sign-up, and the person it adds, of an address to an audience, by
	// the formulas the app derives them with.
	signupOf := func(audience, address string) string {
		return hash("newsletter-signup\x00" + bare(audience) + "\x00" + address)
	}
	recipientOf := func(audience, address string) string {
		return hash("newsletter-recipient\x00" + signupOf(audience, address))
	}
	person := func(audience, address string) client.Row {
		t.Helper()
		rows := read("recipientById", map[string]any{"recipientId": recipientOf(audience, address)})
		if len(rows) != 1 {
			t.Fatalf("%s reads back as %v, want one person", address, rows)
		}
		return rows[0]
	}
	// runOf is the person's run of the journey in status, read fresh as the
	// owner; nil when there is none.
	runOf := func(journeyID, recipientID, status string) client.Row {
		t.Helper()
		for _, row := range read("journeyEnrollmentsByStatus", map[string]any{"journeyId": journeyID, "status": status}) {
			if bare(row["recipientId"]) == recipientID {
				return row
			}
		}
		return nil
	}
	// sweepTwice runs the sweep on A as the schedule runs it, two passes one
	// after the other: a pass may enroll a person the next one mails.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-journeys-schedule"))
	sweepTwice := func(when string) {
		t.Helper()
		for range 2 {
			if _, err := nodeA.Engine().Execute(schedule, "builtin campaignJourneySweep()"); err != nil {
				t.Fatalf("%s, the sweep on A: %v", when, err)
			}
		}
	}
	// statusSays reads email-status until the item with the id in its list
	// says want of the fields named, for a few seconds: what the sites node
	// writes reaches the API node's answers by a broadcast.
	statusSays := func(when, list, id, want string, fields ...string) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			items, _ := deploy("email-status", "--account", "self")[list].([]any)
			got := map[string]any{}
			if item := listed(items, "id", id); item != nil {
				for _, field := range fields {
					got[field] = item[field]
				}
			}
			if fmt.Sprint(got) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s, email-status printed %v of %s %s, want %s", when, got, list, id, want)
			}
		}
	}

	// The storefront mail-shop, live in self at its own host and bound to a
	// live store. Its testing address serves a candidate and previews the same
	// store: testing and production are one site on one store.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const siteID, host, store = "mail-shop", "mail-shop.example.test", "mail-shop-store"
	live, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("live version")})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("candidate")})
	if err != nil {
		t.Fatal(err)
	}
	mutate("createSite", map[string]any{"siteId": siteID, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": live, "status": "live"})
	mutate("setSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": candidate})
	mutate("createStore", map[string]any{"storeId": store, "domain": store + ".example.test"})
	mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": store})
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID, "storeId": store})

	// The organization's email program, as the owner keeps it: the sender
	// news; the audience newsletter, which asks people to confirm, and its
	// testing list; the templates confirm, welcome and later, all ready; the
	// journey welcome, which asks whoever joins the newsletter to confirm and
	// then welcomes them, and the journey later, which mails whoever confirms
	// 3 days on. None of the templates carries {{unsubscribeUrl}}, so each
	// message is given the unsubscribe footer.
	const confirmSubject, welcomeSubject = "Confirm your subscription", "Welcome"
	program := t.TempDir()
	for name, content := range map[string]string{
		"senders.json": `[{"slug": "news", "address": "news@example.test", "fromName": "News"}]`,
		"audiences.json": `[{"slug": "newsletter", "name": "Newsletter", "confirmation": "required"},
			{"slug": "newsletter-testing", "name": "Newsletter (testing)", "confirmation": "required"}]`,
		"templates/confirm.json": `{"name": "Confirm", "subject": "` + confirmSubject + `", "status": "ready"}`,
		"templates/confirm.txt":  "Confirm: {{confirmUrl}}",
		"templates/confirm.html": `<p><a href="{{confirmUrl}}">Confirm</a></p>`,
		"templates/welcome.json": `{"name": "Welcome", "subject": "` + welcomeSubject + `", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome to {{accountName}}. {{preferencesUrl}}",
		"templates/welcome.html": `<p>Welcome to {{accountName}}.</p><p><a href="{{preferencesUrl}}">Your email preferences</a></p>`,
		"templates/later.json":   `{"name": "Later", "subject": "A later note", "status": "ready"}`,
		"templates/later.txt":    "A later note.",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "newsletter"}, "steps": [
			{"id": "confirm", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"}]}`,
		"journeys/later.json": `{"name": "Later", "trigger": {"kind": "confirmed", "audience": "newsletter"}, "steps": [
			{"id": "wait", "kind": "wait", "days": 3},
			{"id": "later", "kind": "send", "template": "later", "sender": "news"}]}`,
	} {
		writeFile(filepath.Join(program, filepath.FromSlash(name)), content)
	}
	consent := filepath.Join(t.TempDir(), "consent.txt")
	writeFile(consent, "Yes, email me news and offers. I can unsubscribe anytime.\n")

	// 1. The owner's commands, in the order the cutover runs them. Each
	// email-status names the first thing that keeps self from sending: the
	// connection, then the link key, then the link host. email-apply makes the
	// program, and run again changes nothing. The journeys go on before the
	// form is bound, and later's wait of 3 days needs no --short-waits. The
	// binding names the testing list, and the forms go on last.
	const (
		connectFirst   = "Connect this instance to ACS with os-deploy email-connection."
		makeTheLinkKey = "Make this instance's link key with os-deploy email-link-key."
		chooseHost     = "Choose where this organization's email links open with os-deploy email-links."
	)
	readiness := func() map[string]any {
		t.Helper()
		r, _ := deploy("email-status", "--account", "self")["readiness"].(map[string]any)
		return r
	}
	fresh := deploy("email-status", "--account", "self")
	audiences, _ := fresh["audiences"].([]any)
	journeys, _ := fresh["journeys"].([]any)
	if r, _ := fresh["readiness"].(map[string]any); r["ready"] != false || r["reason"] != connectFirst || len(audiences) != 0 || len(journeys) != 0 {
		t.Fatalf("on a fresh instance email-status printed %v, want self not ready, to connect first, and no audience or journey", fresh)
	}
	connection := exec.CommandContext(ctx, binary, "email-connection", "--endpoint", "https://"+liveACSHost)
	connection.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}
	var stdout, stderr bytes.Buffer
	connection.Stdout, connection.Stderr = &stdout, &stderr
	var connected map[string]any
	if err := connection.Run(); err != nil || json.Unmarshal(stdout.Bytes(), &connected) != nil || connected["status"] != "connected" {
		t.Fatalf("email-connection: %v: %s %s", err, stdout.String(), stderr.String())
	}
	if r := readiness(); r["ready"] != false || r["reason"] != makeTheLinkKey {
		t.Fatalf("once connected, email-status printed the readiness %v, want the link key next", r)
	}
	if made := deploy("email-link-key"); made["status"] != "made" {
		t.Fatalf("email-link-key printed %v, want made", made)
	}
	if r := readiness(); r["ready"] != false || r["reason"] != chooseHost {
		t.Fatalf("with the link key made, email-status printed the readiness %v, want the link host next", r)
	}
	// apply runs email-apply over the program and answers each item's id by
	// its kind and slug, each item's result being want.
	apply := func(want string) map[string]string {
		t.Helper()
		out := deploy("email-apply", "--account", "self", "--dir", program)
		items, _ := out["items"].([]any)
		ids := map[string]string{}
		for _, item := range items {
			f, _ := item.(map[string]any)
			if issues, _ := f["issues"].([]any); f["result"] != want || len(issues) != 0 {
				t.Fatalf("email-apply printed %v, want every item %s with no issues", out, want)
			}
			ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
		}
		if len(items) != 8 || len(ids) != 8 {
			t.Fatalf("email-apply printed %v, want the eight items of the program", out)
		}
		return ids
	}
	ids := apply("created")
	if again := apply("unchanged"); !reflect.DeepEqual(again, ids) {
		t.Fatalf("email-apply again named the items %v, want %v", again, ids)
	}
	newsletter, trial := ids["audience newsletter"], ids["audience newsletter-testing"]
	welcome, later := ids["journey welcome"], ids["journey later"]
	for _, journey := range []struct{ id, waits string }{{welcome, "[]"}, {later, "[map[minutes:4320 step:wait]]"}} {
		if on := deploy("email-journey", "--id", journey.id, "--state", "on"); on["status"] != "active" || fmt.Sprint(on["waits"]) != journey.waits {
			t.Fatalf("email-journey --id %s --state on printed %v, want it active with the waits %s", journey.id, on, journey.waits)
		}
	}
	bound := deploy("newsletter", "--site", siteID, "--audience", newsletter, "--testing-audience", trial, "--consent-file", consent, "--state", "on")
	if bound["enabled"] != true || bound["testingAudienceId"] != bare(trial) || empty(bound["revision"]) {
		t.Fatalf("newsletter printed %v, want a revision, sign-ups on and the testing list %s", bound, bare(trial))
	}
	// revision is the one the form sends as consentRevision, until a later
	// save of the binding prints another.
	revision := fmt.Sprint(bound["revision"])
	if out := deploy("shopper-forms", "--site", siteID, "--state", "on"); out["shopperForms"] != true {
		t.Fatalf("shopper-forms on printed %v", out)
	}

	// The client's wire: the storefront's form, posted at host through A as
	// its page posts it, and the 303 the page follows.
	signUp := func(at, address string, pass ...*http.Cookie) shopperAnswer {
		t.Helper()
		form := url.Values{"email": {address}, "consent": {"yes"}, "consentRevision": {revision}}.Encode()
		return askSite(t, ctx, publicA, at, http.MethodPost, "/_memql/forms/campaigns/subscribe", form,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + at}, pass...)
	}
	thanked := func(what string, got shopperAnswer) {
		t.Helper()
		if got.code != http.StatusSeeOther || got.header.Get("Location") != "/newsletter/thank-you" {
			t.Fatalf("%s answered %d to %q (%s), want 303 to /newsletter/thank-you", what, got.code, got.header.Get("Location"), got.header.Get("X-Memql-Shopper-Refusal"))
		}
	}

	// 2. (A sign-up before the link host.) early signs up through the form on
	// A. Two passes post nothing: early's confirmation waits at its step,
	// held for 15 minutes with no attempt spent, saying to choose the link
	// host, and the automation says so too.
	const early = "early@example.test"
	thanked("early's sign-up", signUp(host, early))
	began := time.Now()
	sweepTwice("after early's sign-up")
	ended := time.Now()
	if n := acs.posts(); n != 0 {
		t.Fatalf("before the link host was chosen, ACS was sent %d POSTs, want none", n)
	}
	earlyID := recipientOf(newsletter, early)
	held := runOf(welcome, earlyID, "active")
	if held == nil || held["stepId"] != "confirm" || fmt.Sprint(held["attempts"]) != "0" || held["lastError"] != chooseHost ||
		instant(held["nextAt"]).Before(began.Add(15*time.Minute)) || instant(held["nextAt"]).After(ended.Add(15*time.Minute)) {
		t.Fatalf("early's run is %v, want it active at confirm with no attempt spent, held for the link host until 15 minutes after the passes, which ran from %s to %s",
			held, began.Format(time.RFC3339Nano), ended.Format(time.RFC3339Nano))
	}
	statusSays("with early held", "journeys", welcome, "map[enrollments:map[active:1 completed:0 exited:0 failed:0 waiting:0] lastError:"+chooseHost+"]",
		"enrollments", "lastError")

	// 3. The owner chooses the link host, and self is ready to send. Two
	// passes still post nothing: early's step waits for its time, as it was
	// held.
	if out := deploy("email-links", "--account", "self", "--site", siteID, "--hostname", host); out["saved"] != true || out["hostname"] != host {
		t.Fatalf("email-links printed %v, want %s saved", out, host)
	}
	if r := readiness(); r["ready"] != true {
		t.Fatalf("with the link host chosen, email-status printed the readiness %v, want self ready", r)
	}
	sweepTwice("once the link host was chosen")
	if n := acs.posts(); n != 0 {
		t.Fatalf("once the link host was chosen, ACS was sent %d POSTs, want none yet", n)
	}
	if still := runOf(welcome, earlyID, "active"); !reflect.DeepEqual(still, held) {
		t.Fatalf("early's run is %v, want it as it was held: %v", still, held)
	}

	// (A second manager.) Before the owner grants the developer the
	// campaigns set-up part, the developer's save of the binding, with
	// another sentence, is refused, and the binding keeps its revision.
	// Granted it, the developer saves both rows the owner saved: the binding,
	// at a new revision, which the form sends from here on, and the link
	// host. Internal origin, with which the app makes both writes, skips the
	// Engine's row authorization (@rowAuthz); what admits them is the
	// campaigns guard's check of the set-up part in the row's account. This
	// set-up serves the site at one host alone, so the link host is the same
	// again and nothing is written: saved is false, and it is said only once
	// setLinkHost has asked for the organization, the right to send there and
	// the set-up part.
	changed := filepath.Join(t.TempDir(), "consent.txt")
	writeFile(changed, "Yes, email me the newsletter. I can unsubscribe anytime.\n")
	rebind := func() (map[string]any, string, error) {
		t.Helper()
		return nl.osDeploy(t, ctx, manager, "newsletter", "--site", siteID, "--audience", newsletter, "--testing-audience", trial,
			"--consent-file", changed, "--state", "on")
	}
	const refusedByTheInstance = "the instance refused or could not complete the operation; reference ERR-"
	if _, why, err := rebind(); err == nil || !strings.HasPrefix(why, refusedByTheInstance) {
		t.Fatalf("the developer's newsletter before the grant: %v %q, want the instance's refusal", err, why)
	}
	if rows := nl.binding(t, ctx, siteID); len(rows) != 1 || !instant(rows[0]["createdAt"]).Equal(instant(bound["revision"])) {
		t.Fatalf("after the developer's refused save, newsletterForSite answers %v, want the revision %v", rows, bound["revision"])
	}
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, "developer-one", "deployables/see", "campaigns/set-up")
	} else if granted := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", map[string]any{
		"subjectKind": "user", "subjectId": "developer-one", "verb": "execute", "resourceType": "app:campaigns/set-up", "effect": "allow",
	})); len(granted) != 1 || granted[0]["ok"] != true {
		t.Fatalf("grantSet answered %v, want the developer granted the campaigns set-up part", granted)
	}
	rebound, why, err := rebind()
	if err != nil || empty(rebound["revision"]) || rebound["revision"] == bound["revision"] || rebound["enabled"] != true || rebound["testingAudienceId"] != bare(trial) {
		t.Fatalf("the second manager's newsletter printed %v (%v %q), want a new revision, sign-ups on and the testing list", rebound, err, why)
	}
	revision = fmt.Sprint(rebound["revision"])
	if out, why, err := nl.osDeploy(t, ctx, manager, "email-links", "--account", "self", "--site", siteID, "--hostname", host); err != nil ||
		out["saved"] != false || out["hostname"] != host {
		t.Fatalf("the second manager's email-links printed %v (%v %q), want %s, saved false", out, err, why, host)
	}

	// What a message sent to reader must carry: pages is where the email
	// pages open on the link host; link is the first address of a page in a
	// message's text, up to the space that ends it, "" when there is none.
	pages := "https://" + host + "/_memql/email/"
	link := func(m sentMail, page string) string {
		at := strings.Index(m.Text, pages+page+"?token=")
		if at < 0 {
			return ""
		}
		return strings.Fields(m.Text[at:])[0]
	}
	// mailed checks a message's subject; its List-Unsubscribe pair, the
	// one-click on the link host; and that every address of an email page in
	// its text and its HTML is on the link host.
	mailed := func(what string, m sentMail, subject string) {
		t.Helper()
		unsubscribe := m.Headers["List-Unsubscribe"]
		if m.Subject != subject || !strings.HasPrefix(unsubscribe, "<"+pages+"unsubscribe?token=") || !strings.HasSuffix(unsubscribe, ">") ||
			m.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
			t.Fatalf("%s has the subject %q and the headers %v, want %q and the one-click on %s", what, m.Subject, m.Headers, subject, host)
		}
		for _, part := range []string{m.Text, m.HTML} {
			pieces := strings.Split(part, "/_memql/email/")
			for _, before := range pieces[:len(pieces)-1] {
				if !strings.HasSuffix(before, "https://"+host) {
					t.Fatalf("%s links to an email page off %s: %q", what, host, part)
				}
			}
		}
	}

	// 4. reader signs up through the form on A. trial signs up on the site's
	// testing address, with a pass, and joins the testing list, waiting to
	// confirm, and not the newsletter. Two passes post one confirmation, to
	// reader, and nothing to trial: no journey names the testing list. Its
	// confirm link is in its text and in its HTML. reader's run waits for the
	// confirmation.
	const reader, tester = "reader@example.test", "trial@example.test"
	thanked("reader's sign-up", signUp(host, reader))
	sandbox := sites.SandboxPrefix + host
	thanked("the sign-up at "+sandbox, signUp(sandbox, tester, sandboxPass(t, ctx, publicA, sandbox, owner)...))
	if tried := person(trial, tester); bare(tried["audienceId"]) != bare(trial) || tried["subscriptionStatus"] != "pending" {
		t.Fatalf("the person signed up at %s reads back %v, want them pending in the testing list", sandbox, tried)
	}
	if rows := read("newsletterSignupById", map[string]any{"signupId": signupOf(newsletter, tester)}); len(rows) != 0 {
		t.Fatalf("the post at %s joined the newsletter: %v", sandbox, rows)
	}
	sweepTwice("after reader's and trial's sign-ups")
	mails := acs.sent(reader)
	if n, tried := acs.posts(), acs.sent(tester); n != 1 || len(mails) != 1 || len(tried) != 0 {
		t.Fatalf("ACS was sent %d POSTs, %d to reader and %d to trial; want one, reader's confirmation", n, len(mails), len(tried))
	}
	mailed("reader's confirmation", mails[0], confirmSubject)
	confirm := link(mails[0], "confirm")
	if confirm == "" || !strings.Contains(html.UnescapeString(mails[0].HTML), confirm) {
		t.Fatalf("reader's confirmation links to the confirm page %q in its text, want one in its text and its HTML too", confirm)
	}
	readerID := recipientOf(newsletter, reader)
	if runOf(welcome, readerID, "waiting") == nil {
		t.Fatal("reader's run of welcome does not wait for the confirmation")
	}

	// The email pages, asked on A for the link host. A POST is a form, sent
	// with no Origin and no Sec-Fetch-Site, as a provider's one-click is.
	ask := func(method, link, body string) shopperAnswer {
		t.Helper()
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		var header map[string]string
		if method == http.MethodPost {
			header = map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
		}
		return askSite(t, ctx, publicA, host, method, u.RequestURI(), body, header)
	}
	tokenOf := func(link string) string {
		u, _ := url.Parse(link)
		return u.Query().Get("token")
	}
	digest := campaigns.EmailDigest(reader)

	// 5. (A mail scanner.) GET and HEAD of reader's confirm link answer the
	// page and confirm nobody: reader still waits, with no consent recorded.
	// The page's button, posted, confirms reader, and the same read of the
	// consent events now finds the confirmation's grant.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		if got := ask(method, confirm, ""); got.code != http.StatusOK {
			t.Fatalf("%s of reader's confirm link answered %d, want 200", method, got.code)
		}
	}
	if r := person(newsletter, reader); r["subscriptionStatus"] != "pending" {
		t.Fatalf("after the scanner, reader reads back %v, want pending", r)
	}
	if events := read("consentEventsBySubscriber", map[string]any{"emailDigest": digest}); len(events) != 0 {
		t.Fatalf("after the scanner, reader's consent events are %v, want none", events)
	}
	pressed := url.Values{"token": {tokenOf(confirm)}, "action": {"confirm"}}.Encode()
	if got := ask(http.MethodPost, confirm, pressed); got.code != http.StatusOK || !bytes.Contains(got.body, []byte("You're subscribed.")) {
		t.Fatalf("the confirm page's button answered %d %s, want 200 and \"You're subscribed.\"", got.code, got.body)
	}
	if r := person(newsletter, reader); r["subscriptionStatus"] != "subscribed" || empty(r["confirmedAt"]) {
		t.Fatalf("once confirmed, reader reads back %v, want subscribed and confirmed", r)
	}
	if events := read("consentEventsBySubscriber", map[string]any{"emailDigest": digest}); len(events) != 1 || events[0]["kind"] != campaigns.ConsentGrant ||
		events[0]["source"] != campaigns.ConsentSourceDoubleOptIn || bare(events[0]["recipientId"]) != readerID {
		t.Fatalf("once confirmed, reader's consent events are %v, want one grant from the confirmation, naming reader", events)
	}

	// 6. Two passes post one more email to reader, the welcome, which names
	// self as AccountName reads it and links to reader's preferences. reader's
	// welcome run is completed, and later holds reader's run alone, at the
	// email it waits 3 days to send. email-status counts two people in the
	// newsletter, one of them subscribed.
	sweepTwice("after reader confirmed")
	mails = acs.sent(reader)
	if n := acs.posts(); n != 2 || len(mails) != 2 {
		t.Fatalf("ACS was sent %d POSTs, %d to reader; want reader's confirmation and welcome", n, len(mails))
	}
	mailed("reader's welcome", mails[1], welcomeSubject)
	name, err := front.AccountName(ctx, "self")
	if err != nil || name == "" {
		t.Fatalf("self's name reads %q (%v), want one", name, err)
	}
	preferences := link(mails[1], "preferences")
	if preferences == "" || !strings.HasPrefix(mails[1].Text, "Welcome to "+name+". "+preferences) {
		t.Fatalf("reader's welcome says %q, want it to begin \"Welcome to %s. \" and the preferences link", mails[1].Text, name)
	}
	if runOf(welcome, readerID, "completed") == nil {
		t.Fatal("reader's run of welcome is not completed")
	}
	if runs := read("journeyEnrollmentsByStatus", map[string]any{"journeyId": later, "status": "active"}); len(runs) != 1 ||
		bare(runs[0]["recipientId"]) != readerID || runs[0]["stepId"] != "later" {
		t.Fatalf("later's active runs are %v, want reader's alone, at the email after the wait", runs)
	}
	statusSays("once reader was welcomed", "audiences", newsletter, "map[recipients:2 subscribers:1]", "recipients", "subscribers")

	// 7. (The one-click.) A provider's one-click of the welcome's
	// List-Unsubscribe: self opts the mailbox out, reader is unsubscribed,
	// and nobody in the newsletter is subscribed.
	oneClick := strings.TrimSuffix(strings.TrimPrefix(mails[1].Headers["List-Unsubscribe"], "<"), ">")
	if got := ask(http.MethodPost, oneClick, "List-Unsubscribe=One-Click"); got.code != http.StatusOK || !bytes.Contains(got.body, []byte("<h1>Unsubscribed</h1>")) {
		t.Fatalf("the one-click answered %d %s, want 200 and the unsubscribed page", got.code, got.body)
	}
	if sup, found, err := front.SuppressionForSend(memql.ContextWithFreshRead(ctx), "self", digest); err != nil || !found || sup.Reason != "unsubscribed" {
		t.Fatalf("after the one-click, self's opt-out of reader reads %+v %v %v, want unsubscribed", sup, found, err)
	}
	if r := person(newsletter, reader); r["subscriptionStatus"] != "unsubscribed" {
		t.Fatalf("after the one-click, reader reads back %v, want unsubscribed", r)
	}
	statusSays("after the one-click", "audiences", newsletter, "map[subscribers:0]", "subscribers")

	// 8. (A sign-up after leaving.) reader posts the form again: thanked, and
	// nothing is written -- reader's person, sign-up, consent events, opt-out
	// and runs keep the versions the one-click left -- and two passes post
	// nothing.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	optOut := hash("campaigns/organization-suppression\x00self\x00" + digest)
	stored := func() [5]int {
		t.Helper()
		const versions = `SELECT count(*) FROM "MemoryNodes" WHERE id = $1`
		return [5]int{
			count(versions, "v1:campaigns:recipient:"+readerID),
			count(versions, "v1:campaigns:newsletterSignup:"+signupOf(newsletter, reader)),
			count(`SELECT count(*) FROM "MemoryNodes" WHERE concept = 'v1:campaigns:consentEvent' AND payload->>'emailDigest' = $1`, digest),
			count(versions, "v1:campaigns:suppression:"+optOut),
			count(`SELECT count(*) FROM "MemoryNodes" WHERE concept = 'v1:campaigns:journeyEnrollment' AND payload->>'recipientId' IN ($1, $2)`,
				readerID, "v1:campaigns:recipient:"+readerID),
		}
	}
	left := stored()
	if slices.Contains(left[:], 0) {
		t.Fatalf("after the one-click, reader's person, sign-up, consent events, opt-out and runs have %v versions, want some of each", left)
	}
	thanked("reader's sign-up again", signUp(host, reader))
	if now := stored(); now != left {
		t.Fatalf("reader's sign-up again wrote: reader's person, sign-up, consent events, opt-out and runs have %v versions, want %v", now, left)
	}
	sweepTwice("after reader's sign-up again")
	if n := acs.posts(); n != 2 {
		t.Fatalf("after reader's sign-up again, ACS was sent %d POSTs, want the two before it", n)
	}

	// 9. (Subscribing again.) The welcome's preferences page, its button
	// pressed to subscribe again: reader is told to check the inbox, waits to
	// confirm in a membership begun later, and self's opt-out is lifted.
	// Pressed twice more: the same page, and reader still waits to confirm in
	// the membership as it began.
	// Two passes post one new confirmation to reader, its link on the link
	// host.
	joined := instant(person(newsletter, reader)["joinedAt"])
	again := url.Values{"token": {tokenOf(preferences)}, "action": {"subscribe"}}.Encode()
	told := ask(http.MethodPost, preferences, again)
	if told.code != http.StatusOK || !bytes.Contains(told.body, []byte("Check your inbox to confirm.")) {
		t.Fatalf("subscribing again answered %d %s, want 200 and \"Check your inbox to confirm.\"", told.code, told.body)
	}
	rejoined := person(newsletter, reader)
	if rejoined["subscriptionStatus"] != "pending" || !instant(rejoined["joinedAt"]).After(joined) {
		t.Fatalf("after subscribing again, reader reads back %v, want pending in a membership begun after %s", rejoined, joined.Format(time.RFC3339Nano))
	}
	instance, err := memql.ContextAsInstance(ctx, "system:email-live-test")
	if err != nil {
		t.Fatal(err)
	}
	res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)),
		call(t, "query suppressionForOrganization", map[string]any{"suppressionId": optOut, "accountId": "self"}))
	if err != nil {
		t.Fatalf("query suppressionForOrganization: %v", err)
	}
	if rows := memql.MaterializeRows(res); len(rows) != 1 || empty(rows[0]["liftedAt"]) {
		t.Fatalf("after subscribing again, self's opt-out of reader reads %v, want it lifted", rows)
	}
	for range 2 {
		if got := ask(http.MethodPost, preferences, again); got.code != told.code || !bytes.Equal(got.body, told.body) {
			t.Fatalf("subscribing again once more answered %d %s, want the same page", got.code, got.body)
		}
	}
	if r := person(newsletter, reader); r["subscriptionStatus"] != "pending" || !instant(r["joinedAt"]).Equal(instant(rejoined["joinedAt"])) {
		t.Fatalf("after pressing twice more, reader reads back %v, want them still pending in the membership begun at %v", r, rejoined["joinedAt"])
	}
	sweepTwice("after reader subscribed again")
	mails = acs.sent(reader)
	if n := acs.posts(); n != 3 || len(mails) != 3 {
		t.Fatalf("ACS was sent %d POSTs, %d to reader; want one new confirmation to reader", n, len(mails))
	}
	mailed("reader's new confirmation", mails[2], confirmSubject)
	if link(mails[2], "confirm") == "" {
		t.Fatalf("reader's new confirmation says %q, want a link to the confirm page on %s", mails[2].Text, host)
	}

	// 10. (No token in a log.) No node's log holds a token of a link the
	// messages carried, as sent or as escaped in a query.
	logs := nodeLogPaths(t)
	if len(logs) != 3 {
		t.Fatalf("the test knows %d nodes' logs, want the sign-in, API and sites nodes'", len(logs))
	}
	tokenParam := regexp.MustCompile(`[?&]token=([^\s"'<>&]+)`)
	var tokens []string
	for _, m := range mails {
		for _, found := range tokenParam.FindAllStringSubmatch(m.Text+"\n"+m.HTML+"\n"+m.Headers["List-Unsubscribe"], -1) {
			token, err := url.QueryUnescape(found[1])
			if err != nil {
				t.Fatal(err)
			}
			tokens = append(tokens, token)
		}
	}
	if len(tokens) == 0 {
		t.Fatal("reader's messages carried no token")
	}
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, token := range tokens {
			if bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte(url.QueryEscape(token))) {
				t.Errorf("%s holds the token of a link reader was sent", filepath.Base(path))
			}
		}
	}
	t.Logf("a sign-up held for the link host posted nothing; reader was confirmed, welcomed, unsubscribed by one click and confirmed again, with every link on %s and no token in a log", host)
}
