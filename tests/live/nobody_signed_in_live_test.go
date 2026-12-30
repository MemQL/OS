//go:build live

package live

// nobody_signed_in_live_test.go -- work goes on without the person who set it up. Somebody makes a
// website with its forms, an automation and a closed part, and adds the repository of another one.
// Then they lose every role that they have, and their account is closed. Visitors still sign up, get
// the letters that follow, leave the list and apply for wholesale, and nobody gets a letter twice.
// What a visitor starts does its one thing and nothing else. The website that was built stays as it
// is, those who can connect its repository again are told once, and when one of them has, the next
// change is built.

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
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/siteaccess"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

// losesEveryRole takes a person's place in the organization, and their role on the instance, where
// everybody is a Viewer at least.
func losesEveryRole(t *testing.T, ctx context.Context, owner *livePerson, id string) {
	t.Helper()
	if auth.PlacesDecide() { // nobody has a role there: they lose all that was ticked for them
		mayToo(t, ctx, owner, id)
		return
	}
	access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "self"}))[0]
	owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", fm{"accountId": "self", "operation": "members", "remove": true, "userIds": []any{id}, "revision": access["revision"]}))
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
		RequestId: "nothing-left-" + id,
		Request:   &memqlv1.IdentityAdminMsg_SetUserRole{SetUserRole: &memqlv1.SetUserRoleRequest{UserId: id, Role: "viewer"}},
	}}})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("the last role of %s: %v %v", id, reply.GetIdentityAdminResult(), err)
	}
}

// rolesOnly asks for these roles in place of those that somebody has.
func rolesOnly(t *testing.T, ctx context.Context, owner *livePerson, id string, roles ...string) fm {
	t.Helper()
	ask := fm{"userId": id, "roleIds": roles}
	ask["revision"] = owner.mustRows(t, ctx, "personRolesCheck", call(t, "builtin personRolesCheck", ask))[0]["rolesRevision"]
	return ask
}

// sendsMail connects the instance to the fake that keeps every letter, with a key of its own.
func sendsMail(t *testing.T) (letters *endToEndACS, connect func(ctx context.Context, api string, owner *livePerson)) {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	letters = &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = letters
	t.Cleanup(func() { http.DefaultTransport = letters.next })
	return letters, func(ctx context.Context, api string, owner *livePerson) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "bin/os-deploy", "email-connection", "--endpoint", "https://"+liveACSHost)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}
		if said, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(said), `"connected"`) {
			t.Fatalf("email-connection: %v: %s", err, said)
		}
	}
}

// aMasterKey is one for the nodes that the test starts.
func aMasterKey(t *testing.T) {
	t.Helper()
	key := make([]byte, 32)
	rand.Read(key)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(key))
}

// files puts what os-deploy email-apply reads into a folder.
func files(t *testing.T, contents map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range contents {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func subjectsOf(letters []sentMail) string {
	var subjects []string
	for _, one := range letters {
		subjects = append(subjects, one.Subject)
	}
	return strings.Join(subjects, ", ")
}

func TestAWebsiteWorksWithoutItsPersonLive(t *testing.T) {
	eachWay(t, testAWebsiteWorksWithoutItsPersonLive)
}

func testAWebsiteWorksWithoutItsPersonLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	gatedPackage(t, "self")
	dsn := dbtest.EmptyDatabase(t, "a website without its person")
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test", "MEMQL_GENERATED_CHANGES": "on",
		"MEMQL_SHOPPER_FORM_RATE_PER_MINUTE": "1000"} {
		t.Setenv(setting, value)
	}
	aMasterKey(t)
	letters, connect := sendsMail(t)
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	nodeA, public, _ := startSourceTestNode(t, ctx, "sites")
	nodeB, _ := startNewsletterSitesNode(t, ctx, "source-test-sites-b")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	const makerID = "developer-one"
	maker := helps(t, ctx, identity, owner, "campaigns/write", "campaigns/send", "campaigns/set-up", "campaigns/people",
		"deployables/publish", "deployables/store", "deployables/access", "wholesale/set-up")
	maker.connect(t, ctx, api)
	// The website is theirs. Where places decide a member's comes from a repository, so
	// here the Owner writes it down and it is given to them.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	by, gives := maker, func(site string) {}
	if auth.PlacesDecide() {
		by, gives = owner, func(site string) {
			t.Helper()
			if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET "createdBy" = $2, payload = payload || jsonb_build_object('ownerUserId', $2::text) WHERE id = $1`,
				"v1:deployables:site:"+site, "v1:identity:user:"+makerID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !auth.PlacesDecide() {
		for right, verb := range map[string]string{"app:campaigns": "read", "app:campaigns/write": "execute", "app:campaigns/send": "execute", "app:campaigns/set-up": "execute"} {
			owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "user", "subjectId": makerID, "verb": verb, "resourceType": right, "effect": "allow"}))
		}
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]), people: []*livePerson{owner, maker}}
	deploy := func(who *livePerson, args ...string) map[string]any {
		t.Helper()
		out, said, err := nl.osDeploy(t, ctx, who, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, said)
		}
		return out
	}
	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }

	// Somebody makes a storefront with both forms, and an automation that asks whoever joins the
	// newsletter to confirm, welcomes them, and writes once more after a while. They make a website
	// with a closed part too. What only the Instance Owner can do is done by the Instance Owner.
	const shop, host, store = "shop", "shop.example.test", "shop-store"
	stored, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	version, err := sites.UploadBundle(ctx, stored, shop, map[string][]byte{"index.html": []byte("the shop")})
	if err != nil {
		t.Fatal(err)
	}
	by.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": shop, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": version, "status": "live"}))
	gives(shop)
	owner.mustRows(t, ctx, "createStore", call(t, "mutation createStore", fm{"storeId": store, "domain": store + ".example.test"}))
	maker.mustRows(t, ctx, "updateSiteStoreBinding", call(t, "mutation updateSiteStoreBinding", fm{"siteId": shop, "storeId": store}))
	connect(ctx, api, owner)
	deploy(owner, "email-link-key")
	deploy(owner, "email-links", "--account", "self", "--site", shop, "--hostname", host)
	ids := map[string]string{}
	made, _ := deploy(maker, "email-apply", "--account", "self", "--dir", files(t, map[string]string{
		"senders.json":           `[{"slug": "news", "address": "news@example.test", "fromName": "News"}]`,
		"audiences.json":         `[{"slug": "news", "name": "News", "confirmation": "required"}]`,
		"templates/confirm.json": `{"name": "Confirm", "subject": "Confirm", "status": "ready"}`,
		"templates/confirm.txt":  "Confirm: {{confirmUrl}}",
		"templates/welcome.json": `{"name": "Welcome", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome.",
		"templates/more.json":    `{"name": "More", "subject": "One more thing", "status": "ready"}`,
		"templates/more.txt":     "One more thing.",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [
			{"id": "confirm", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"},
			{"id": "wait", "kind": "wait", "minutes": 5},
			{"id": "more", "kind": "send", "template": "more", "sender": "news"}]}`,
	}))["items"].([]any)
	for _, item := range made {
		one := item.(map[string]any)
		ids[fmt.Sprint(one["kind"], " ", one["slug"])] = fmt.Sprint(one["id"])
	}
	news, welcome := ids["audience news"], ids["journey welcome"]
	consent := filepath.Join(files(t, map[string]string{"consent.txt": "Yes, email me news and offers. I can unsubscribe anytime.\n"}), "consent.txt")
	bound, said, err := nl.bind(t, ctx, maker, shop, news, consent)
	if err != nil {
		t.Fatalf("newsletter: %v: %s", err, said)
	}
	deploy(maker, "email-journey", "--id", welcome, "--state", "on", "--short-waits")
	deploy(maker, "shopper-forms", "--site", shop, "--state", "on")
	deploy(maker, "wholesale-settings", "--site", shop, "--store", store, "--applications", "open")
	gatedDesk(t, ctx, db, by, "self", deskHost)
	gives("desk")
	pass := strings.Repeat("c", 64)
	if _, err := owner.changes(t, ctx, "deployableSection", "deployableChange", with(aClosedPart, fm{"selection": "gate-reports"}), "issueAccess",
		fm{"passDigestKey": siteaccess.Digest(pass), "passSubjectKey": "", "passLabelKey": "Reports", "passMinutesKey": "600"}); err != nil {
		t.Fatalf("a pass for the closed part: %v", err)
	}
	instance, err := memql.ContextAsInstance(ctx, "system:live-test")
	if err != nil {
		t.Fatal(err)
	}
	instance = auth.ContextWithInternalOrigin(instance)
	for _, record := range owner.mustRows(t, ctx, "deployableSection", call(t, "builtin deployableSection", aClosedPart))[0]["records"].([]any) {
		if given, is := strings.CutPrefix(fmt.Sprint(record.(map[string]any)["id"]), "pass-"); is {
			if _, err := bff.Engine().Execute(instance, fmt.Sprintf(`insert("v1:gatefixture:brief", id="v1:gatefixture:brief:one", payload={"siteId": "v1:deployables:site:desk", "accessCodeId": %q, "topic": "the closed part"})`, given)); err != nil {
				t.Fatal(err)
			}
		}
	}

	// What visitors do, each at the website itself.
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + host}
	posts := func(what, path, lands string, values url.Values) {
		t.Helper()
		if got := askSite(t, ctx, public, host, http.MethodPost, path, values.Encode(), form); got.code != http.StatusSeeOther || got.header.Get("Location") != lands {
			t.Errorf("%s answered %d to %q (%s), want %s", what, got.code, got.header.Get("Location"), got.header.Get("X-Memql-Shopper-Refusal"), lands)
		}
	}
	signsUp := func(address string) {
		t.Helper()
		posts("the sign-up of "+address, "/_memql/forms/campaigns/subscribe", "/newsletter/thank-you", url.Values{"email": {address}, "consent": {"yes"}, "consentRevision": {fmt.Sprint(bound["revision"])}})
	}
	applies := func(address string) {
		t.Helper()
		posts("the application of "+address, "/_memql/forms/wholesale/application", "/wholesale/thank-you", url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {address}})
	}
	// opens follows a link of a letter as a browser does, and presses the button of its page.
	opens := func(link, body, says string) {
		t.Helper()
		at, err := url.Parse(link)
		if err != nil || at.Host != host {
			t.Fatalf("the link %q: %v", link, err)
		}
		got := askSite(t, ctx, public, host, http.MethodPost, at.RequestURI(), strings.ReplaceAll(body, "{token}", url.QueryEscape(at.Query().Get("token"))), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if got.code != http.StatusOK || !bytes.Contains(got.body, []byte(says)) {
			t.Errorf("the page behind the link answered %d without %q: %s", got.code, says, got.body)
		}
	}
	confirms := func(address string) {
		t.Helper()
		sent := letters.sent(address)
		if len(sent) == 0 {
			t.Fatalf("%s got no letter to confirm with", address)
		}
		opens(strings.TrimPrefix(strings.Fields(sent[0].Text + " ")[1], "Confirm:"), "token={token}&action=confirm", "subscribed")
	}
	readsTheClosedPart := func(when string) {
		t.Helper()
		asks := func(path string, body fm, cookies ...*http.Cookie) shellAnswer {
			return pageRequest{method: http.MethodPost, address: public, host: deskHost, path: "/_memql/access" + path, origin: "https://" + deskHost, body: body, cookies: cookies}.send(t, ctx)
		}
		let := asks("", fm{"code": pass})
		if got := asks("/call", fm{"call": "reports", "args": fm{}}, (&http.Response{Header: let.header}).Cookies()...); got.status != http.StatusOK || !bytes.Contains(got.body, []byte("the closed part")) {
			t.Errorf("%s the closed part answers %d %s", when, got.status, got.body)
		}
	}
	// The automation goes on as its schedule has it, on two nodes at once. Whoever joined, and
	// whoever's turn it is, has their letter after three rounds, and once.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-journeys-schedule"))
	goesOn := func() {
		t.Helper()
		for range 3 {
			var both sync.WaitGroup
			for _, node := range []*app.Node{nodeA, nodeB} {
				both.Go(func() {
					if _, err := node.Engine().Execute(schedule, "builtin campaignJourneySweep()"); err != nil {
						t.Error(err)
					}
				})
			}
			both.Wait()
		}
	}
	got := func(when, address, want string) {
		t.Helper()
		if subjects := subjectsOf(letters.sent(address)); subjects != want {
			t.Errorf("%s %s has the letters %q, want %q", when, address, subjects, want)
		}
	}
	// notes changes what the instance holds of somebody's way through the automation.
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	notes := func(address string, held fm) {
		t.Helper()
		change, _ := json.Marshal(held)
		who := hash("newsletter-recipient\x00" + hash("newsletter-signup\x00"+bare(news)+"\x00"+address))
		done, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = payload || $1::jsonb WHERE concept = 'v1:campaigns:journeyEnrollment' AND payload->>'recipientId' IN ($2, 'v1:campaigns:recipient:' || $2)`, string(change), who)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := done.RowsAffected(); n == 0 {
			t.Fatalf("%s is not in the automation", address)
		}
	}
	due := func(address string) {
		t.Helper()
		notes(address, fm{"nextAt": time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)})
	}

	// While its person is there: one has confirmed and is welcomed, and another has not answered.
	const early, slow, later, last = "early@example.test", "slow@example.test", "later@example.test", "last@example.test"
	signsUp(early)
	signsUp(slow)
	goesOn()
	confirms(early)
	goesOn()
	got("while the person is there", early, "Confirm, Welcome")
	got("while the person is there", slow, "Confirm")
	readsTheClosedPart("while the person is there")

	// An earlier version wrote its receipts in the person's name. One of its nodes was stopped after
	// a letter had gone, before it had noted that.
	if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET "createdBy" = 'v1:identity:user:`+makerID+`' WHERE concept IN ('v1:campaigns:singleSendReceipt', 'v1:campaigns:delivery')`); err != nil {
		t.Fatal(err)
	}
	notes(early, fm{"stepId": "welcome", "stepIndex": 1, "nextAt": time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)})

	if auth.PlacesDecide() {
		foretold(t, ctx, owner, makerID, "campaigns automation Welcome", "deployables website "+host)
	}
	losesEveryRole(t, ctx, owner, makerID)
	goesOn()
	got("without a role", early, "Confirm, Welcome")
	due(early)
	confirms(slow)
	signsUp(later)
	applies("later@company.example")
	goesOn()
	got("without a role", early, "Confirm, Welcome, One more thing")
	got("without a role", slow, "Confirm, Welcome")
	got("without a role", later, "Confirm")
	readsTheClosedPart("without a role")

	suspend(t, ctx, owner, makerID, true)
	confirms(later)
	signsUp(last)
	if auth.PlacesDecide() { // and from here on they are off the team
		takenOff(t, ctx, owner, makerID, "campaigns automation Welcome", "deployables website "+host)
	}
	applies("last@company.example")
	goesOn()
	got("once the account is closed", later, "Confirm, Welcome")
	got("once the account is closed", last, "Confirm")
	readsTheClosedPart("once the account is closed")

	// Whoever leaves the list gets nothing more, also when they sign up again.
	welcomed := letters.sent(slow)
	opens(strings.Trim(welcomed[len(welcomed)-1].Headers["List-Unsubscribe"], "<>"), "List-Unsubscribe=One-Click", "Unsubscribed")
	due(slow)
	signsUp(slow)
	due(later)
	goesOn()
	goesOn()
	got("in the end", early, "Confirm, Welcome, One more thing")
	got("in the end", slow, "Confirm, Welcome")
	got("in the end", later, "Confirm, Welcome, One more thing")
	got("in the end", last, "Confirm")
	if all := letters.posts(); all != 9 {
		t.Errorf("%d letters went out, want the nine above and none to anybody else", all)
	}

	// Who made the website stays on the record of what its visitors left.
	theirs := func(concept string) (rows, others int) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT count(DISTINCT id), count(DISTINCT id) FILTER (WHERE payload->>'ownerUserId' NOT IN ($2, 'v1:identity:user:' || $2)) FROM "MemoryNodes" WHERE concept = $1`, concept, makerID).Scan(&rows, &others); err != nil {
			t.Fatal(err)
		}
		return rows, others
	}
	for concept, want := range map[string]int{"v1:campaigns:newsletterSignup": 4, "v1:campaigns:recipient": 4, "v1:campaigns:journeyEnrollment": 4, "v1:campaigns:singleSendReceipt": 9, "v1:campaigns:delivery": 9, "v1:wholesale:application": 2} {
		if rows, others := theirs(concept); rows != want || others != 0 {
			t.Errorf("%d of %s, %d of them on another record, want %d on the record of whoever made the website", rows, concept, others, want)
		}
	}

	aVisitorDoesNothingElse(t, ctx, db, nodeA, shop, store, news, welcome)
}

// aVisitorDoesNothingElse asks a node as the forms of a website do, for the records behind them and for
// changes to them. Nothing is shown and nothing is changed.
func aVisitorDoesNothingElse(t *testing.T, ctx context.Context, db *sql.DB, node *app.Node, shop, store, news, welcome string) {
	t.Helper()
	visitor := auth.ContextWithToken(auth.ContextWithClientOrigin(ctx), &auth.TokenInfo{})
	visitor = auth.ContextWithCallAccount(auth.ContextWithAnonymousActor(visitor), "self")
	held := func() string {
		t.Helper()
		var records string
		if err := db.QueryRowContext(ctx, `SELECT count(*) || ' until ' || max("createdAt") FROM "MemoryNodes" WHERE concept NOT LIKE 'v1:cluster:%'`).Scan(&records); err != nil {
			t.Fatal(err)
		}
		return records
	}
	before := held()
	for _, statement := range []string{
		call(t, "query siteById", fm{"siteId": shop}),
		call(t, "query storeById", fm{"storeId": store}),
		call(t, "query applicationsForStore", fm{"storeId": store}),
		call(t, "query recipientsForAudience", fm{"audienceId": news}),
		call(t, "query journeyEnrollmentsByStatus", fm{"journeyId": welcome, "status": "active"}),
		call(t, "query newsletterForSite", fm{"siteId": shop}),
		"concept==v1:campaigns:recipient",
		"concept==v1:wholesale:application",
		"concept==v1:identity:user",
		call(t, "mutation updateSiteStatus", fm{"siteId": shop, "status": "disabled"}),
		call(t, "mutation updateSiteShopperForms", fm{"siteId": shop, "shopperForms": false}),
		call(t, "mutation createStore", fm{"storeId": "another", "domain": "another.example.test"}),
		`insert("v1:deployables:site", id="v1:deployables:site:` + shop + `", payload={"status": "disabled"})`,
		`insert("v1:campaigns:recipient", id="v1:campaigns:recipient:another", payload={"accountId": "v1:accounts:account:self", "audienceId": "` + news + `", "email": "another@example.test"})`,
		`insert("v1:wholesale:application", id="v1:wholesale:application:another", payload={"accountId": "v1:accounts:account:self", "storeId": "` + store + `", "companyName": "Another"})`,
		call(t, "builtin wholesaleSetSettings", fm{"storeId": store, "siteId": shop, "applicationsOpen": false}),
		call(t, "builtin campaignSetJourneyState", fm{"journeyId": welcome, "action": "pause"}),
		call(t, "builtin deployableDetails", fm{"accountId": "self", "siteId": shop}),
		call(t, "builtin peopleList", nil),
		// The forms' own calls take a visitor's post from the website alone.
		call(t, "builtin campaignSubscribe", fm{"siteId": shop, "storeId": store, "submissionId": "another-submission", "email": "another@example.test", "consent": "yes", "consentRevision": "2020-01-01T00:00:00Z"}),
		call(t, "builtin wholesaleSubmitApplication", fm{"siteId": shop, "storeId": store, "submissionId": "another-submission", "companyName": "Another", "applicantName": "Another", "applicantEmail": "another@example.test"}),
	} {
		answer, err := node.Engine().Execute(visitor, statement)
		if err != nil {
			continue
		}
		if rows := memql.MaterializeRows(answer); len(rows) != 0 {
			t.Errorf("a visitor is answered %s with %v", statement, rows)
		}
	}
	if after := held(); after != before {
		t.Errorf("a visitor changed what the instance holds from %s to %s", before, after)
	}
}

func TestARepositoryOutlivesItsPersonLive(t *testing.T) {
	eachWay(t, testARepositoryOutlivesItsPersonLive)
}

func testARepositoryOutlivesItsPersonLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	for setting, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "a repository without its person"), "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test",
		"MEMQL_GENERATED_CHANGES": "on"} {
		t.Setenv(setting, value)
	}
	aMasterKey(t)
	fixture := sourceFixture(t)
	letters, connect := sendsMail(t)
	const pkg, host = "guide", "guide.example.test"
	version := func(c string) string { return strings.Repeat(c, 40) }
	changes := func(c string) {
		t.Helper()
		fixture.advance(t, version(c), map[string]string{
			"memql-package.yaml": "formatVersion: 1\nname: guide\ndeployables: [{name: guide, kind: static, path: ., deployment: {slug: guide}}]", "dist/index.html": "guide " + c,
		})
	}
	changes("a")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	worker, workAddr, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+workAddr)
	other, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	builds := "developer" // where places decide they are members who may
	if auth.PlacesDecide() {
		builds = "user"
	}
	maker := enrolAs(t, ctx, identity, owner, "maker-one", builds)
	maker.connect(t, ctx, api)
	helper := enrolAs(t, ctx, identity, owner, "helper-one", builds)
	helper.connect(t, ctx, api)
	enrolAs(t, ctx, identity, owner, "member-one", "user")
	if auth.PlacesDecide() {
		for _, id := range []string{"maker-one", "helper-one"} {
			mayToo(t, ctx, owner, id, "pipelines/connect", "deployables/build", "deployables/publish")
		}
		mayToo(t, ctx, owner, "member-one", "pipelines/see", "deployables/build") // and connects nothing
	}
	people := map[string]*livePerson{"owner": owner, "maker-one": maker, "helper-one": helper}
	connect(ctx, api, owner)
	nl := newsletterLive{binary: binary, api: api, owner: owner, people: []*livePerson{owner, maker, helper}}
	if _, said, err := nl.osDeploy(t, ctx, owner, "email-apply", "--account", "self", "--dir", files(t, map[string]string{"senders.json": `[{"slug": "instance", "address": "instance@example.test", "fromName": "Example"}]`})); err != nil {
		t.Fatalf("email-apply: %v: %s", err, said)
	}

	one := func(p *livePerson, name string, args fm) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, strings.Fields(name)[1], call(t, name, args))
		if len(rows) != 1 {
			t.Fatalf("%s: %d rows", name, len(rows))
		}
		return rows[0]
	}
	bare := func(v any) string { return memql.BareShortId(fmt.Sprint(v)) }
	source := func() client.Row { t.Helper(); return one(owner, "query packageById", fm{"packageId": pkg}) }
	site := func() client.Row { t.Helper(); return one(owner, "query sitesForPackage", fm{"packageId": pkg}) }
	runs := func() []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, "packageDeployments", call(t, "query packageDeployments", fm{"packageId": pkg}))
	}
	serves := func(when, c string) {
		t.Helper()
		if got := askSite(t, ctx, public, host, http.MethodGet, "/", "", nil); got.code != http.StatusOK || string(got.body) != "guide "+c {
			t.Errorf("%s the website answers %d %q, want version %s", when, got.code, got.body, c)
		}
	}
	publishes := func(p *livePerson) {
		t.Helper()
		one(p, "mutation promoteSiteCandidate", fm{"siteId": site()["id"], "candidateRef": site()["candidateRef"]})
	}
	saves := func(p *livePerson) any {
		t.Helper()
		return one(p, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": fixture.token, "label": "My own"})["credentialId"]
	}
	// The look at the repositories that the schedule makes, on two nodes at once: until what was
	// looked for is there, since the schedule of the node itself can be at it too.
	schedule, err := memql.ContextAsInstance(ctx, "system:pipelines:poll")
	if err != nil {
		t.Fatal(err)
	}
	looks := func(until func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			var both sync.WaitGroup
			for _, node := range []*app.Node{worker, other} {
				both.Go(func() {
					if _, err := node.Engine().Execute(auth.ContextWithInternalOrigin(schedule), "builtin packagePollUpstream()"); err != nil {
						t.Error(err)
					}
				})
			}
			both.Wait()
			if until == nil || until() || time.Now().After(deadline) {
				return
			}
		}
	}
	page := func(p *livePerson, section string) string {
		t.Helper()
		return fmt.Sprint(one(p, "builtin deployableSection", fm{"accountId": "self", "siteId": bare(site()["id"]), "section": section}))
	}
	// ended has the schedule look, and checks what comes of a connection that has ended: the website
	// stays as it is, those who can connect the repository have one more letter, and nobody else has.
	const subject = "example/sample needs another GitHub connection"
	told, posts := map[string]int{}, 0
	ended := func(t *testing.T, why, says, live string, reach ...string) {
		t.Helper()
		before, built := site(), len(runs())
		looks(func() bool { return source()["connectionToldAt"] != nil && source()["connectionToldAt"] != "" })
		looks(nil)
		posts += len(reach)
		for _, who := range reach {
			told[who]++
		}
		if row := source(); row["connectionEnded"] != why || row["connectionEndedAt"] == nil || row["connectionToldAt"] == nil || bare(row["ownerUserId"]) != "maker-one" {
			t.Errorf("the repository reads %v, want it ended because of %s", row, why)
		}
		if after := site(); after["candidateRef"] != before["candidateRef"] || after["bundleRef"] != before["bundleRef"] || after["status"] != "live" || len(runs()) != built {
			t.Errorf("the website went from %v to %v after %d runs", before, after, len(runs()))
		}
		serves("without a connection", live)
		for _, who := range []string{"owner", "helper-one", "maker-one", "member-one"} {
			if sent := letters.sent(who + "@example.test"); len(sent) != told[who] {
				t.Errorf("%s has the letters %v, want %d", who, sent, told[who])
			} else if slices.Contains(reach, who) {
				if last := sent[len(sent)-1]; last.Subject != subject || last.From != "instance@example.test" || !strings.Contains(last.Text, says) || strings.Contains(last.Text, "maker") {
					t.Errorf("%s has the letter %v, want one because %s", who, last, says)
				}
			}
		}
		if letters.posts() != posts {
			t.Errorf("%d letters went out, want %d", letters.posts(), posts)
		}
		for _, who := range reach {
			p := people[who]
			if facts := page(p, "source"); !strings.Contains(facts, "Ended: "+says) || strings.Contains(facts, "maker") {
				t.Errorf("the page says to %s: %s", who, facts)
			}
			if result, err := p.queries.ExecuteNamed(ctx, "packageDeploy", call(t, "builtin packageDeploy", fm{"packageId": pkg})); err == nil {
				t.Errorf("%s builds without a connection: %v", who, result.Rows())
			}
		}
	}
	// connected has somebody choose their own connection on the page, which says until then that the
	// repository has another, and the schedule build the change that waited.
	connected := func(t *testing.T, p *livePerson, another, id, c string) {
		t.Helper()
		before := site()
		if asks := page(p, "sourceConnection"); !strings.Contains(asks, another) || strings.Contains(asks, "checkConnection") {
			t.Errorf("before they connect it the page says %s", asks)
		}
		if _, err := p.changes(t, ctx, "deployableSection", "deployableChange", fm{"accountId": "self", "siteId": bare(before["id"]), "section": "sourceConnection"}, "setConnection.1", nil); err != nil {
			t.Fatalf("connecting it again: %v", err)
		}
		looks(func() bool { return site()["candidateRef"] != before["candidateRef"] })
		row, made, run := source(), site(), runs()[0]
		reads := row["connectedBy"]
		if reads == nil || reads == "" {
			reads = row["ownerUserId"]
		}
		if set := func(field string) bool { return row[field] != nil && row[field] != "" }; set("connectionEnded") || set("connectionEndedAt") || set("connectionToldAt") ||
			bare(reads) != id || bare(row["ownerUserId"]) != "maker-one" || row["autoDeploy"] != true {
			t.Errorf("once connected the repository reads %v", row)
		}
		if made["id"] != before["id"] || made["bundleRef"] != before["bundleRef"] || made["candidateRef"] == before["candidateRef"] ||
			run["automatic"] != true || run["status"] != "succeeded" || run["sourceVersion"] != version(c) || bare(run["ownerUserId"]) != "maker-one" || run["requestedBy"] != nil && run["requestedBy"] != "" {
			t.Errorf("once connected the website went from %v to %v by the run %v", before, made, run)
		}
		if strings.Contains(page(p, "source"), "Ended") {
			t.Error("the page still says that the connection ended")
		}
		if again := page(p, "sourceConnection"); !strings.Contains(again, "checkConnection") {
			t.Errorf("whoever has just connected it reads %s", again)
		}
		publishes(p)
		serves("once connected", c)
	}

	// Somebody adds a repository with their connection, publishes its website and turns automatic
	// builds on.
	added := fm{"packageId": pkg, "accountId": "self", "name": "guide", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": saves(maker)}
	if auth.PlacesDecide() {
		one(maker, "builtin packageRegisterSource", added)
	} else {
		added["sourceKind"] = "repo"
		one(maker, "mutation createPackage", added)
	}
	analyzed := one(maker, "builtin packageDeploy", fm{"packageId": pkg})
	if built := one(maker, "builtin packageDeploy", fm{"packageId": pkg, "deploymentId": analyzed["deploymentId"], "confirm": true}); built["status"] != "succeeded" {
		t.Fatalf("the first build is %v", built["status"])
	}
	publishes(maker)
	one(maker, "mutation updateSiteStatus", fm{"siteId": site()["id"], "status": "live"})
	one(maker, "builtin packageSetAutoDeploy", fm{"packageId": pkg, "autoDeploy": true})
	serves("at first", "a")

	const refused, somebodyElses = "GitHub no longer accepts its connection", "Somebody else's"
	tokenEnds := func(next string) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.token = next
	}
	var helpers any // the connection of the other Developer
	t.Run("only the token ends, at GitHub, and its person is there", func(t *testing.T) {
		tokenEnds("test-only-source-token-two")
		changes("b")
		// The other Developer is not shown what this one added. Where places decide, whoever may
		// connect repositories is shown them all.
		reach := []string{"owner", "maker-one"}
		if auth.PlacesDecide() {
			reach = append(reach, "helper-one")
		}
		ended(t, "refused", refused, "a", reach...)
		old := source()["credentialId"]
		saves(maker)
		one(maker, "builtin sourceCredentialRevoke", fm{"credentialId": old})
		connected(t, maker, "Unavailable", "maker-one", "b")
	})
	served := "b"
	// waits are the repositories that the Owner reads of as standing still, each with whose it was.
	waits := func() string {
		t.Helper()
		var all []string
		things, _ := one(owner, "builtin teamMine", nil)["waits"].([]any)
		for _, thing := range things {
			thing := thing.(map[string]any)
			all = append(all, fmt.Sprint(thing["app"], " ", thing["name"], " ", thing["person"].(map[string]any)["id"]))
		}
		return strings.Join(all, ", ")
	}
	t.Run("its person leaves and comes back", func(t *testing.T) {
		if !auth.PlacesDecide() {
			t.Skip("nobody comes back where roles decide")
		}
		const its = "pipelines guide maker-one"
		back := func(role string) {
			t.Helper()
			people, _ := one(owner, "builtin teamRemoved", nil)["people"].([]any)
			for _, gone := range people {
				if gone := gone.(map[string]any); gone["id"] == "maker-one" {
					if done := one(owner, "builtin teamBringBack", fm{"id": "maker-one", "roles": []string{role}, "revision": gone["revision"]}); done["ok"] != true {
						t.Fatalf("coming back: %v", done)
					}
					return
				}
			}
			t.Fatalf("whoever left is not among %v", people)
		}
		if got := waits(); got != "" {
			t.Errorf("while its person is there %q waits", got)
		}
		takenOff(t, ctx, owner, "maker-one", "pipelines connection guide")
		if got := waits(); got != its {
			t.Errorf("without its person %q waits", got)
		}
		changes("f")
		ended(t, "person", "whoever connected it may no longer connect repositories in its organization", "b", "owner", "helper-one")
		back("shipped-marketing")
		looks(nil)
		if got := waits(); got != its {
			t.Errorf("with its person back who may not connect it %q waits", got)
		}
		serves("while it waits", "b")
		takenOff(t, ctx, owner, "maker-one", "pipelines connection guide")
		back("shipped-developer")
		before := site()["candidateRef"]
		looks(func() bool { return site()["candidateRef"] != before })
		if got, row := waits(), source(); got != "" || row["connectionEnded"] != "" && row["connectionEnded"] != nil || site()["candidateRef"] == before {
			t.Errorf("with its person back who may connect it %q waits, and it reads %v", got, row)
		}
		publishes(owner)
		served = "f"
		serves("with its person back", served)
	})
	t.Run("its person loses every role", func(t *testing.T) {
		if auth.PlacesDecide() {
			foretold(t, ctx, owner, "maker-one", "pipelines connection guide")
		}
		if auth.PlacesDecide() { // also what a role of theirs gave
			one(owner, "builtin personRolesSet", rolesOnly(t, ctx, owner, "maker-one", "shipped-marketing"))
		}
		losesEveryRole(t, ctx, owner, "maker-one")
		suspend(t, ctx, owner, "maker-one", true)
		changes("c")
		gone := "whoever connected it no longer has a technical role in its organization"
		if auth.PlacesDecide() {
			gone = "whoever connected it may no longer connect repositories in its organization"
		}
		ended(t, "person", gone, served, "owner", "helper-one")
		if auth.PlacesDecide() {
			if got := waits(); got != "pipelines guide maker-one" {
				t.Errorf("whose person only lost the permission: %q waits", got)
			}
		}
		helpers = saves(helper)
		connected(t, helper, somebodyElses, "helper-one", "c")
		if auth.PlacesDecide() { // somebody else builds it now, so nothing of it is about them
			takenOff(t, ctx, owner, "maker-one")
			serves("without its first person", "c")
		}
	})
	t.Run("the next one's token ends too", func(t *testing.T) {
		tokenEnds("test-only-source-token-three")
		changes("d")
		ended(t, "refused", refused, "c", "owner", "helper-one")
		saves(owner)
		connected(t, owner, somebodyElses, bare(nl.ownersID(t, ctx)), "d")
	})
	t.Run("its person takes the connection back", func(t *testing.T) {
		one(owner, "builtin sourceCredentialRevoke", fm{"credentialId": source()["credentialId"]})
		changes("e")
		ended(t, "revoked", "its GitHub connection was taken back", "d", "owner", "helper-one")
	})
	t.Run("it has no website from which to connect it", func(t *testing.T) {
		if _, err := owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf(`insert("v1:deployables:site", id=%q, payload={"status":"archived"})`, site()["id"])); err != nil {
			t.Fatal(err)
		}
		one(helper, "builtin sourceCredentialRevoke", fm{"credentialId": helpers})
		saves(helper)
		places := func(p *livePerson, asked fm) string { return fmt.Sprint(one(p, "builtin deployablePlacement", asked)) }
		listed, itself := fm{"accountId": "self"}, fm{"accountId": "self", "selection": pkg}
		for who, p := range map[string]*livePerson{"owner": owner, "helper-one": helper} {
			if all := places(p, listed); !strings.Contains(all, "Connect this repository again") {
				t.Errorf("%s finds it nowhere: %s", who, all)
			}
		}
		if _, err := helper.changes(t, ctx, "deployablePlacement", "deployablePlacement", itself, "setConnection.1", nil); err != nil {
			t.Fatal(err)
		}
		if row, again := source(), places(helper, itself); bare(row["connectedBy"]) != "helper-one" || row["connectionEnded"] != "" || !strings.Contains(again, "checkConnection") || strings.Contains(again, "analyze") {
			t.Errorf("once connected it reads %v, and its page says %s", row, again)
		}
		if all := places(helper, listed); strings.Contains(all, pkg) {
			t.Errorf("it is still listed: %s", all)
		}
	})
	t.Run("it is a client's, where the Instance Owner has no role", func(t *testing.T) {
		if auth.PlacesDecide() {
			t.Skip("there is one organization")
		}
		const client, theirs = "client-one", "theirs"
		places := func(by *livePerson, change fm) {
			t.Helper()
			change["accountId"], change["revision"] = client, one(by, "builtin accountAccess", fm{"accountId": client})["revision"]
			one(by, "builtin accountAccessUpdate", change)
		}
		one(owner, "mutation createClientAccount", fm{"accountId": client, "name": "Example Client"})
		other, head := enrolAs(t, ctx, identity, owner, "client-dev", "developer"), enrolAs(t, ctx, identity, owner, "client-head", "viewer")
		one(owner, "builtin accountlessPlace", fm{"userId": "client-head", "accountId": client, "role": "member"})
		places(owner, fm{"operation": "members", "role": "developer", "userIds": []any{"client-dev"}})
		places(owner, fm{"operation": "transfer", "userId": "client-head"})
		other.connect(t, ctx, api)
		head.connect(t, ctx, api)
		places(head, fm{"operation": "members", "remove": true, "userIds": []any{bare(nl.ownersID(t, ctx))}})
		one(other, "mutation createPackage", fm{"packageId": theirs, "accountId": client, "name": "theirs", "sourceKind": "repo", "repoUrl": fixture.repoURL, "repoRef": "main", "credentialId": saves(other)})
		suspend(t, ctx, owner, "client-dev", true)

		// Nobody who is signed in is shown it any more, so only the instance can say what it holds.
		held := func() map[string]any {
			t.Helper()
			got, err := worker.Engine().Execute(auth.ContextWithInternalOrigin(schedule), call(t, "query packageById", fm{"packageId": theirs}))
			if err != nil {
				t.Fatal(err)
			}
			rows := memql.MaterializeRows(got.OutputPayload())
			if len(rows) != 1 {
				t.Fatalf("the instance finds %d of the client's repositories", len(rows))
			}
			return rows[0]
		}
		if shown := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", fm{"packageId": theirs})); len(shown) != 0 {
			t.Errorf("the Instance Owner is shown %v", shown)
		}
		looks(func() bool { return held()["connectionToldAt"] != nil && held()["connectionToldAt"] != "" })
		looks(nil)
		if row := held(); row["connectionEnded"] != "person" || row["connectionToldAt"] == nil || row["connectionToldAt"] == "" {
			t.Errorf("the repository reads %v", row)
		}
		for who, more := range map[string]int{"owner": 1, "helper-one": 0, "maker-one": 0, "member-one": 0, "client-dev": 0, "client-head": 0} {
			sent := letters.sent(who + "@example.test")
			if len(sent) != told[who]+more {
				t.Errorf("%s has %d letters, want %d", who, len(sent), told[who]+more)
			} else if last := len(sent) - 1; more == 1 && (sent[last].Subject != "A repository of Example Client needs another GitHub connection" || !strings.Contains(sent[last].Text, "1 repository of Example Client. You have no technical role there") || strings.Contains(sent[last].Text, "example/sample")) {
				t.Errorf("%s has the letter %v", who, sent[last])
			}
		}
	})
	if states := []any{source()["status"], source()["autoDeploy"]}; !slices.Equal(states, []any{"active", true}) {
		t.Errorf("in the end the repository is %v", states)
	}
}

// ownersID is the Instance Owner's id.
func (n newsletterLive) ownersID(t *testing.T, ctx context.Context) string {
	t.Helper()
	return fmt.Sprint(n.owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"])
}
