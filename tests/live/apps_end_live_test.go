//go:build live

package live

// apps_end_live_test.go -- an instance whose license ends, and is there again. The license is of a
// licensor of the test's own, and its days are the test's, so that a month passes at once. First
// there is everything, then the core alone, and then everything again. What runs without a person
// stops or goes on with it, and nothing is lost.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/license"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/email"
	"github.com/uptrace/bun/driver/pgdriver"
)

// licensedDays installs a license that has every app until February, none in February, and every
// app from March on. The answer sets which day it is.
func licensedDays(t *testing.T) (day func(string)) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const instance = "an-instance-of-the-tests"
	every := []string{"campaigns", "commerce", "deployables", "fleet"}
	text := license.Sign(license.Key{Name: "test", Private: private}, license.License{Licensor: "The tests", Instance: instance, Number: 1, Zone: "Europe/Berlin",
		Stages: []license.Stage{{From: "2030-01-01", Apps: every}, {From: "2030-02-01"}, {From: "2030-03-01", Apps: every}}})
	held := license.Hold(license.Settings{URL: "https://licensor.example.test", Instance: instance, Keys: license.Keys{"test": public}})
	day = func(date string) {
		t.Helper()
		now, err := time.Parse(time.DateOnly, date)
		if err == nil {
			now = now.Add(12 * time.Hour)
			err = held.Take(license.Reading{Now: now, Text: text, CheckedAt: now, Answered: true})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	day("2030-01-10")
	t.Cleanup(auth.SetInstanceLicense(held, false))
	return day
}

func TestAppsEndAndComeBackLive(t *testing.T) {
	if _, err := os.Stat("bin/os-deploy"); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "apps that end")
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test", "MEMQL_FLEET": "on",
		"MEMQL_GENERATED_CHANGES": "on", "MEMQL_PRODUCT_REVIEWS": "on", "MEMQL_REVIEW_LINKS": "on", "MEMQL_SHOPPER_FORM_RATE_PER_MINUTE": "1000"} {
		t.Setenv(name, value)
	}
	aMasterKey(t)
	near := http.DefaultTransport
	http.DefaultTransport = onlyTheStores{near}
	t.Cleanup(func() { http.DefaultTransport = near })
	w := &comes{ctx: ctx, people: map[string]*livePerson{}, source: sourceFixture(t), nodes: map[string]*app.Node{}}
	letters, connect := sendsMail(t)
	w.letters = letters
	w.db = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { w.db.Close() })
	w.changes(t, "a")
	for _, kind := range []string{"identity", "workbench", "bff", "sites"} {
		node, served, stream := startSourceTestNode(t, ctx, kind)
		w.nodes[kind] = node
		w.runs(t, kind, served, stream)
	}
	day := licensedDays(t)
	owner := claimOwner(t, ctx, w.signIn)
	owner.connect(t, ctx, w.api)
	w.people["dev-one"], w.people["second-one"] = owner, owner
	connect(ctx, w.api, owner)

	// With everything: a shop with a list, reviews and wholesale, a website that is built by
	// itself, its sandbox, and a machine.
	stored, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	var bundles []string
	for _, of := range [][2]string{{"shop", "shop"}, {"plain", "plain"}, {"plain", "draft"}} {
		site, page := of[0], of[1]
		bundle, err := sites.UploadBundle(ctx, stored, site, map[string][]byte{"index.html": []byte(page)})
		if err != nil {
			t.Fatal(err)
		}
		bundles = append(bundles, bundle)
	}
	w.one(t, owner, "mutation createSite", fm{"siteId": "shop", "hostname": shopHost, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundles[0], "status": "live"})
	w.one(t, owner, "mutation createSite", fm{"siteId": "plain", "hostname": "plain.example.test", "accountId": "self", "kind": "static", "bundleRef": bundles[1], "status": "live"})
	w.one(t, owner, "mutation setSiteCandidate", fm{"siteId": "plain", "candidateRef": bundles[2]})
	w.one(t, owner, "mutation createStore", fm{"storeId": "alpha", "domain": "sample.myshopify.com"})
	w.one(t, owner, "mutation updateSiteStoreBinding", fm{"siteId": "shop", "storeId": "alpha"})
	w.one(t, owner, "mutation updateSiteShopperForms", fm{"siteId": "shop", "shopperForms": true})
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{string(schema),
		`INSERT INTO deployables_review_policy(account_id,site_id,store_id,display,approver) VALUES('v1:accounts:account:self','shop','alpha',true,'merchant')`,
		`INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,author,title,body,rating,state) VALUES('v1:accounts:account:self','shop','alpha','one','boot','A.','Good','They fit',5,'published')`} {
		if _, err := w.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	nl := newsletterLive{binary: "bin/os-deploy", api: w.api, node: w.nodes["bff"], owner: owner, people: []*livePerson{owner}}
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, says, err := nl.osDeploy(t, ctx, owner, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, says)
		}
		return out
	}
	deploy("email-link-key")
	deploy("email-links", "--account", "self", "--site", "shop", "--hostname", shopHost)
	ids := map[string]string{}
	items, _ := deploy("email-apply", "--account", "self", "--dir", files(t, map[string]string{
		"senders.json":           `[{"slug": "news", "address": "news@example.test", "fromName": "News"}]`,
		"audiences.json":         `[{"slug": "news", "name": "News", "confirmation": "none"}]`,
		"templates/welcome.json": `{"name": "Welcome", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome. Leave the list: {{unsubscribeUrl}} or choose: {{preferencesUrl}}",
		"templates/more.json":    `{"name": "More", "subject": "One more thing", "status": "ready"}`,
		"templates/more.txt":     "One more thing. Leave the list: {{unsubscribeUrl}}",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"},
			{"id": "wait", "kind": "wait", "hours": 1},
			{"id": "more", "kind": "send", "template": "more", "sender": "news"}]}`,
	}))["items"].([]any)
	for _, item := range items {
		one := item.(map[string]any)
		ids[fmt.Sprint(one["kind"], " ", one["slug"])] = fmt.Sprint(one["id"])
	}
	consent := filepath.Join(files(t, map[string]string{"consent.txt": "Yes, email me news and offers. I can unsubscribe anytime.\n"}), "consent.txt")
	bound, says, err := nl.bind(t, ctx, owner, "shop", ids["audience news"], consent)
	if err != nil {
		t.Fatalf("newsletter: %v: %s", err, says)
	}
	series := ids["journey welcome"]
	deploy("email-journey", "--id", series, "--state", "on")
	domain := w.one(t, owner, "builtin customDomainAdd", fm{"siteId": "shop", "hostname": "www.shop.example"})
	const team = "team@example.test"
	deploy("wholesale-settings", "--site", "shop", "--store", "alpha", "--applications", "open", "--team-email", team, "--team-sender", ids["sender news"])
	w.addsARepository(t)
	const bearer, subscription, topic = "live-feedback-bearer-0123456789abcdefghij", "live-feedback",
		"/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
	receiver := exec.CommandContext(ctx, "bin/os-deploy", "email-feedback", "--account", "self", "--subscription", subscription, "--topic", topic)
	receiver.Env = []string{"MEMQL_ENDPOINT=" + w.api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_FEEDBACK_SECRET=" + bearer}
	if out, err := receiver.CombinedOutput(); err != nil {
		t.Fatalf("email-feedback: %v: %s", err, out)
	}
	// bounces is the provider's report that the first letter to an address came back.
	bounces := func(address string) {
		t.Helper()
		letters.mu.Lock()
		message := letters.operations[slices.IndexFunc(letters.mail, func(m sentMail) bool { return m.To == address })]
		letters.mu.Unlock()
		home, err := url.Parse(identity.ShellHomeURL("", os.Getenv("MEMQL_IDENTITY_BASE_URL")))
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Truncate(time.Millisecond)
		body, err := json.Marshal([]fm{{"id": "live-bounce", "topic": topic, "eventType": "Microsoft.Communication.EmailDeliveryReportReceived", "eventTime": at,
			"data": fm{"sender": "news@example.test", "recipient": address, "messageId": message, "status": "Bounced", "deliveryAttemptTimeStamp": at}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := askSite(t, ctx, w.public, home.Hostname(), http.MethodPost, email.FeedbackPath, string(body), map[string]string{"Content-Type": "application/json",
			"Authorization": "Bearer " + bearer, "X-Memql-Email-Account": "self", "Aeg-Subscription-Name": subscription, "Aeg-Event-Type": "Notification"}); got.code != http.StatusNoContent {
			t.Errorf("the report of a bounce is answered %d %s", got.code, got.body)
		}
		if blocked, found, err := campaigns.NewStore(w.nodes["bff"].Engine()).BlockingSuppression(ctx, "self", campaigns.EmailDigest(address)); err != nil || !found || blocked.Reason != "hard_bounce" {
			t.Errorf("after the bounce the address is kept as %+v, %t, %v", blocked, found, err)
		}
	}

	// posts sends a form of the shop, and says where the visitor is sent.
	posts := func(form string, values url.Values) string {
		t.Helper()
		got := askSite(t, ctx, w.public, shopHost, http.MethodPost, "/_memql/forms/"+form, values.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + shopHost})
		if got.code != http.StatusSeeOther {
			t.Errorf("%s answers %d %s", form, got.code, got.body)
		}
		return got.header.Get("Location")
	}
	signsUp := func(address string) string {
		t.Helper()
		return posts("campaigns/subscribe", url.Values{"email": {address}, "consent": {"yes"}, "consentRevision": {fmt.Sprint(bound["revision"])}})
	}
	applies := func(address string) string {
		t.Helper()
		return posts("wholesale/application", url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {address}})
	}
	// passes runs what the schedule runs, three times.
	passes := func(actor, pass string) {
		t.Helper()
		schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, actor))
		for range 3 {
			if _, err := w.nodes["sites"].Engine().Execute(schedule, "builtin "+pass+"()"); err != nil {
				t.Fatal(pass, err)
			}
		}
	}
	sweeps := func() { t.Helper(); passes("email-journeys-schedule", "campaignJourneySweep") }
	tells := func() { t.Helper(); passes("wholesale-notices-schedule", "wholesaleNotifyTeam") }
	has := func(address, want string) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); subjectsOf(letters.sent(address)) != want; time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Errorf("%s has the letters %q, want %q", address, subjectsOf(letters.sent(address)), want)
				return
			}
		}
	}
	// due has whatever waits in a series wait until then.
	due := func(at time.Time) {
		t.Helper()
		if _, err := w.db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = payload || jsonb_build_object('nextAt', $1::text) WHERE concept = 'v1:campaigns:journeyEnrollment'`,
			at.UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	// waits says until when each one in a series waits.
	waits := func() map[string]time.Time {
		t.Helper()
		rows, err := w.db.QueryContext(ctx, `SELECT id, payload->>'nextAt' FROM (SELECT DISTINCT ON (id) id, payload FROM "MemoryNodes"
			WHERE concept = 'v1:campaigns:journeyEnrollment' ORDER BY id, "createdAt" DESC) one WHERE payload->>'status' IN ('active','waiting')`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		until := map[string]time.Time{}
		for rows.Next() {
			var id, at string
			if err := rows.Scan(&id, &at); err != nil {
				t.Fatal(err)
			}
			if until[id], err = time.Parse(time.RFC3339Nano, at); err != nil {
				t.Fatal(err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return until
	}
	// stateOf is the series as it is stored.
	stateOf := func() (state fm) {
		t.Helper()
		var text string
		if err := w.db.QueryRowContext(ctx, `SELECT payload FROM "MemoryNodes" WHERE concept = 'v1:campaigns:journey' AND id LIKE '%:' || $1 ORDER BY "createdAt" DESC LIMIT 1`,
			memql.BareShortId(series)).Scan(&text); err != nil {
			t.Fatal(err)
		}
		mustJSON(t, []byte(text), &state)
		return state
	}
	reviews := func() {
		t.Helper()
		if got := askSite(t, ctx, w.public, shopHost, http.MethodGet, "/_memql/reads/reviews/published?productHandle=boot", "", nil); got.code != http.StatusOK || !strings.Contains(string(got.body), "They fit") {
			t.Errorf("the published reviews answer %d %s", got.code, got.body)
		}
	}
	offered := func() (apps []string) {
		t.Helper()
		for _, one := range w.one(t, owner, "builtin myApps", nil)["apps"].([]any) {
			apps = append(apps, fmt.Sprint(one.(map[string]any)["id"]))
		}
		slices.Sort(apps)
		return apps
	}
	var key string
	fleet := func(path string, body fm) shellAnswer {
		t.Helper()
		return pageRequest{method: http.MethodPost, address: w.public, host: "os.test", path: "/fleet/v1/" + path, authorization: "Bearer " + key, body: body}.send(t, ctx)
	}
	works := func() int {
		t.Helper()
		return fleet("work", fm{"version": "1", "state": "ready", "wait": 0, "models": []any{}}).status
	}

	const leaver, bouncer, late, buyer, secondBuyer, lateBuyer = "leaver@example.test", "bouncer@example.test", "late@example.test", "buyer@example.test", "second@example.test", "third@example.test"
	const thanks, applied = "/newsletter/thank-you", "/wholesale/thank-you"
	for _, address := range []string{joiner, leaver, bouncer} {
		if at := signsUp(address); at != thanks {
			t.Fatalf("joining the list leads to %q", at)
		}
	}
	sweeps()
	has(joiner, "Welcome")
	has(leaver, "Welcome")
	has(bouncer, "Welcome")
	if at := applies(buyer); at != applied {
		t.Fatalf("applying leads to %q", at)
	}
	tells()
	if n := len(letters.sent(team)); n != 1 {
		t.Fatalf("the team has %d letters", n)
	}
	reviews()
	code := w.one(t, owner, "builtin fleetPairCode", nil)["code"]
	connectionSecret("pairing code", fmt.Sprint(code))
	var paired struct{ ID, Key string }
	if answer := fleet("pair", fm{"code": code, "name": "studio", "chip": "local", "memory": 16, "system": "test", "version": "1"}); answer.status != http.StatusOK || json.Unmarshal(answer.body, &paired) != nil {
		t.Fatalf("pairing a machine: %s", said(answer))
	}
	key = paired.Key
	connectionSecret("machine's key", key)
	if status := works(); status != http.StatusOK {
		t.Fatalf("the machine at work is answered %d", status)
	}
	const sandbox = sites.SandboxPrefix + "plain.example.test"
	pass := sandboxPass(t, ctx, w.public, sandbox, owner)
	draft := func() shopperAnswer {
		t.Helper()
		return askSite(t, ctx, w.public, sandbox, http.MethodGet, "/", "", nil, pass...)
	}
	if got := draft(); got.code != http.StatusOK || string(got.body) != "draft" {
		t.Fatalf("the sandbox answers %d %s", got.code, got.body)
	}
	had := offered()
	licensed := []string{"campaigns", "commerce", "deployables", "fleet", "pipelines", "reviews", "wholesale"}
	refused := map[string]fm{"builtin fleetPairCode": nil, "builtin deployableInventory": {"accountId": "self"}, "builtin campaignLinkKey": nil}

	// The apps end. What becomes due meanwhile is not sent.
	if at := applies(secondBuyer); at != applied {
		t.Fatalf("applying leads to %q", at)
	}
	before := w.guide(t, owner)["candidateRef"]
	page := func(host string) string {
		t.Helper()
		got := askSite(t, ctx, w.public, host, http.MethodGet, "/", "", nil)
		return fmt.Sprint(got.code, " ", string(got.body))
	}
	shop, plain := page(shopHost), page("plain.example.test") // the shop has no store to sell from, and says so
	if plain != "200 plain" {
		t.Fatalf("the website answers %s", plain)
	}
	day("2030-02-01")
	due(time.Now().Add(-time.Second))
	w.changes(t, "b")
	sweeps()
	tells()
	w.looks(t)
	has(joiner, "Welcome")
	if n := len(letters.sent(team)); n > 2 { // the node's own schedule may have told of the second before the day
		t.Errorf("the team has %d letters", n)
	}
	told := len(letters.sent(team))
	if state := stateOf(); state["status"] != "paused" || state["closedAt"] == nil || state["closedAt"] == "" {
		t.Errorf("the series is %v, closed at %v", state["status"], state["closedAt"])
	}
	for form, at := range map[string]string{"the newsletter": signsUp(late), "wholesale": applies(lateBuyer),
		"a review": posts("reviews/review", url.Values{"requestToken": {strings.Repeat("a", 64)}, "productHandle": {"boot"}, "rating": {"5"}, "title": {"T"}, "body": {"B"}, "authorName": {"A"}})} {
		if !strings.HasSuffix(at, "/problem?reason=closed") {
			t.Errorf("%s leads to %q", form, at)
		}
	}
	reviews()
	w.serves(t, "a")
	if now := page(shopHost); now != shop {
		t.Errorf("the shop answers %s, and before %s", now, shop)
	}
	if now := page("plain.example.test"); now != plain {
		t.Errorf("the website answers %s", now)
	}
	link := regexp.MustCompile(`https://` + regexp.QuoteMeta(shopHost) + `(/\S+)`).FindStringSubmatch(letters.sent(leaver)[0].Text)
	if link == nil {
		t.Fatal("the letter has no link to leave the list")
	}
	if got := askSite(t, ctx, w.public, shopHost, http.MethodPost, link[1], "List-Unsubscribe=One-Click", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); got.code != http.StatusOK {
		t.Errorf("leaving the list answers %d %s", got.code, got.body)
	}
	choose := regexp.MustCompile(`choose: https://` + regexp.QuoteMeta(shopHost) + `(/\S+)`).FindStringSubmatch(letters.sent(leaver)[0].Text)
	if choose == nil {
		t.Fatal("the letter has no link to the preferences")
	}
	if got := askSite(t, ctx, w.public, shopHost, http.MethodGet, choose[1], "", nil); got.code != http.StatusOK || !strings.Contains(string(got.body), "Subscribe again") {
		t.Errorf("the preferences answer %d %s", got.code, got.body)
	}
	bounces(bouncer)
	// An address of the website's own is still seen to, up to its certificate. That takes a cluster.
	if _, err := w.nodes["bff"].Engine().Execute(auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "custom-domain-schedule")), "builtin customDomainReconcile()"); err != nil {
		t.Errorf("the sweep of addresses: %v", err)
	}
	var address string
	if err := w.db.QueryRowContext(ctx, `SELECT payload->>'status' FROM "MemoryNodes" WHERE concept = 'v1:deployables:customDomain' AND id LIKE '%:' || $1 ORDER BY "createdAt" DESC LIMIT 1`,
		memql.BareShortId(fmt.Sprint(domain["domainId"]))).Scan(&address); err != nil || address != "verifying" {
		t.Errorf("the address is %q, %v", address, err)
	}
	time.Sleep(2500 * time.Millisecond) // who may see the sandbox is known for two seconds
	if got := draft(); got.code == http.StatusOK || strings.Contains(string(got.body), "draft") {
		t.Errorf("the sandbox answers %d %s", got.code, got.body)
	}
	if status := works(); status != http.StatusUnauthorized {
		t.Errorf("the machine at work is answered %d", status)
	}
	if answer := fleet("pair", fm{"code": "ABCD-EFGH", "name": "other", "chip": "local", "memory": 16, "system": "test", "version": "1"}); answer.status != http.StatusNotImplemented {
		t.Errorf("pairing a machine is answered %d", answer.status)
	}
	for _, one := range offered() {
		if slices.Contains(licensed, one) {
			t.Errorf("%s is offered", one)
		}
	}
	for name, args := range refused {
		if _, err := owner.queries.ExecuteNamed(ctx, strings.Fields(name)[1], call(t, name, args)); err == nil || !strings.Contains(err.Error(), "not_licensed") {
			t.Errorf("%s is answered %v", name, err)
		}
	}
	if _, says, err := nl.osDeploy(t, ctx, owner, "email-status", "--account", "self"); err == nil || !strings.Contains(says, "does not have the app") {
		t.Errorf("os-deploy says %q, %v", says, err)
	}

	// They are there again. What a person has switched on goes on, but for the series: somebody
	// switches it on again, and whoever is in it goes on waiting for as long as was left.
	due(time.Now().Add(time.Hour))
	left := waits()
	day("2030-03-01")
	if now := offered(); !slices.Equal(now, had) {
		t.Errorf("offered are %v, and were %v", now, had)
	}
	if status := works(); status != http.StatusOK {
		t.Errorf("the machine at work is answered %d", status)
	}
	time.Sleep(2500 * time.Millisecond)
	if got := draft(); got.code != http.StatusOK || string(got.body) != "draft" {
		t.Errorf("the sandbox answers %d %s", got.code, got.body)
	}
	for deadline := time.Now().Add(30 * time.Second); w.guide(t, owner)["candidateRef"] == before; time.Sleep(300 * time.Millisecond) {
		if w.looks(t); time.Now().After(deadline) {
			t.Error("what changed meanwhile is not built")
			break
		}
	}
	w.serves(t, "a") // a person publishes it
	tells()
	if n := len(letters.sent(team)); n != 2 || n < told {
		t.Errorf("the team has %d letters, want one for each application", n)
	}
	if at := signsUp(late); at != thanks {
		t.Errorf("joining the list leads to %q", at)
	}
	sweeps()
	has(late, "")
	if state := stateOf(); state["status"] != "paused" {
		t.Errorf("nobody switched the series on, and it is %v", state["status"])
	}
	deploy("email-journey", "--id", series, "--state", "on")
	const last = "last@example.test"
	if at := signsUp(last); at != thanks {
		t.Errorf("joining the list leads to %q", at)
	}
	sweeps()
	has(last, "Welcome")
	has(joiner, "Welcome")
	if state := stateOf(); state["status"] != "active" || state["closedAt"] != nil && state["closedAt"] != "" {
		t.Errorf("the series is %v, closed at %v", state["status"], state["closedAt"])
	}
	now, moved := waits(), 0
	for id, until := range left {
		if at, waits := now[id]; waits && at.After(until) {
			moved++
		} else if waits {
			t.Errorf("one waits until %v, and before until %v", at, until)
		}
	}
	if moved == 0 {
		t.Errorf("nobody waits longer: %v, and before %v", now, left)
	}
	due(time.Now().Add(-time.Second))
	sweeps()
	has(joiner, "Welcome, One more thing")
	has(leaver, "Welcome")
	has(bouncer, "Welcome")
	has(late, "") // joined before it was switched on
}
