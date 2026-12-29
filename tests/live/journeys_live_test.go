//go:build live

package live

// journeys_live_test.go -- an organization's email automations drained on a
// fresh instance, through two sites nodes that sweep at once as the schedule
// would. People sign up through a storefront's form and are enrolled; each
// step's email goes once; a person who leaves between steps is never mailed;
// the ACS connection moves between steps; a send in doubt is never posted
// again; a paused automation sends nothing until it is on; an archived one ends
// its runs; a person whose confirmation could not be sent signs up again and
// is enrolled again; and, last, a workbench node drains on its own schedule.
// The instance's ACS resources are a fake, journeysACS, on http.DefaultTransport.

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
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

// The two ACS resources the journeys' instance is connected to, one after the
// other.
const (
	journeysACSOne = "one.communication.azure.com"
	journeysACSTwo = "two.communication.azure.com"
)

// journeysACS answers for the ACS resources whose keys it holds and hands
// every other host to next. Each resource checks a request's signature against
// its own key, as fakeACS does, and answers 401 Denied to one it cannot verify.
// The key check of a connection -- a signed POST of an empty object with no
// Operation-Id -- it refuses with 400 BadRequest and never counts. It counts
// every other POST by resource and by recipient: one to an address it is told
// to refuse it answers 400; one to an address it is told to hold it takes and
// keeps until released, and then drops its connection, the message taken; any
// other it takes and answers 202. A GET for an operation a resource took
// answers Succeeded, and one for any other id 504, as ACS did, never 404.
// Each POST it counts is counted by recipient and subject too.
type journeysACS struct {
	keys map[string][]byte // each resource's key, by host
	next http.RoundTripper

	mu       sync.Mutex
	byHost   map[string]int               // POSTs counted, by host
	byTo     map[string]int               // POSTs counted, by recipient
	subjects map[string]int               // POSTs counted, by recipient and subject
	taken    map[string]map[string]string // the recipient of each operation taken, by host and Operation-Id
	refusing map[string]bool              // the recipients refused
	holding  map[string]*journeysACSHold  // the recipients whose next POST is held
}

// journeysACSHold is one POST held: taking is closed once it is taken, and
// the connection drops once dropped is closed.
type journeysACSHold struct{ taking, dropped chan struct{} }

func newJourneysACS(next http.RoundTripper, keys map[string][]byte) *journeysACS {
	return &journeysACS{keys: keys, next: next, byHost: map[string]int{}, byTo: map[string]int{}, taken: map[string]map[string]string{},
		refusing: map[string]bool{}, holding: map[string]*journeysACSHold{}, subjects: map[string]int{}}
}

func (f *journeysACS) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Host
	key, served := f.keys[host]
	if !served {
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
	if !(&fakeACS{key: key}).signed(r, body) {
		return fakeAnswer(r, http.StatusUnauthorized, `{"error":{"code":"Denied"}}`), nil
	}
	operation, asked := strings.CutPrefix(r.URL.Path, "/emails/operations/")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send" && string(body) == "{}" && len(r.Header.Values("Operation-Id")) == 0:
		return fakeAnswer(r, http.StatusBadRequest, `{"error":{"code":"BadRequest","message":"Request body validation error. See property 'content'"}}`), nil
	case r.Method == http.MethodPost && r.URL.Path == "/emails:send":
		var sent struct {
			Recipients struct {
				To []struct{ Address string } `json:"to"`
			} `json:"recipients"`
			Content struct{ Subject string } `json:"content"`
		}
		_ = json.Unmarshal(body, &sent)
		to := ""
		if len(sent.Recipients.To) > 0 {
			to = strings.ToLower(sent.Recipients.To[0].Address)
		}
		f.mu.Lock()
		f.byHost[host]++
		f.byTo[to]++
		f.subjects[to+"\x00"+sent.Content.Subject]++
		if f.refusing[to] {
			f.mu.Unlock()
			return fakeAnswer(r, http.StatusBadRequest, `{"error":{"code":"InvalidRecipient"}}`), nil
		}
		if f.taken[host] == nil {
			f.taken[host] = map[string]string{}
		}
		f.taken[host][r.Header.Get("Operation-Id")] = to
		hold := f.holding[to]
		delete(f.holding, to)
		f.mu.Unlock()
		if hold != nil {
			close(hold.taking)
			select {
			case <-hold.dropped:
			case <-r.Context().Done():
			}
			return nil, errors.New("the connection dropped after the message was taken")
		}
		return fakeAnswer(r, http.StatusAccepted, ``), nil
	case r.Method == http.MethodGet && asked:
		f.mu.Lock()
		_, took := f.taken[host][operation]
		f.mu.Unlock()
		if took {
			return fakeAnswer(r, http.StatusOK, fmt.Sprintf(`{"id":%q,"status":"Succeeded"}`, operation)), nil
		}
	}
	return fakeAnswer(r, http.StatusGatewayTimeout, ``), nil
}

// refuse has the fake refuse every POST to address, or stop refusing it.
func (f *journeysACS) refuse(address string, refusing bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusing[address] = refusing
}

// hold has the fake hold the next POST to address: taking is closed once it
// is taken, and drop drops its connection.
func (f *journeysACS) hold(address string) (taking <-chan struct{}, drop func()) {
	h := &journeysACSHold{taking: make(chan struct{}), dropped: make(chan struct{})}
	f.mu.Lock()
	f.holding[address] = h
	f.mu.Unlock()
	var once sync.Once
	return h.taking, func() { once.Do(func() { close(h.dropped) }) }
}

// posts is how many POSTs the resource at host was sent, its key check left
// out.
func (f *journeysACS) posts(host string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byHost[host]
}

// postsTo is how many POSTs were sent to address, at any resource.
func (f *journeysACS) postsTo(address string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byTo[address]
}

// operationsTo are the Operation-Ids of the POSTs to address the resources
// took, in no order.
func (f *journeysACS) operationsTo(address string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for _, operations := range f.taken {
		for id, to := range operations {
			if to == address {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// uncertainLive is the sentence a step whose send may have been taken waits
// with: the provider has not said whether it accepted it.
const uncertainLive = "The previous send may have reached the provider. It is not sent again until the provider says whether it accepted it."

func TestJourneysLive(t *testing.T) { eachWay(t, testJourneysLive) }

func testJourneysLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "email journeys"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	random := func() []byte {
		b := make([]byte, 32)
		rand.Read(b)
		return b
	}
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(random()))
	// A run's step makes one attempt, so an email the provider refuses fails
	// its run at once. Each node reads it as it starts.
	t.Setenv("MEMQL_CAMPAIGNS_MAX_ATTEMPTS", "1")
	// The sites nodes take every post the test makes.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "1000")
	keys := map[string][]byte{journeysACSOne: random(), journeysACSTwo: random()}
	acs := newJourneysACS(http.DefaultTransport, keys)
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })

	// The sign-in and API nodes, sites nodes A and B, the owner, and a
	// developer, who is a member of self by the cluster role. No workbench runs
	// before step 10: until then only the test sweeps.
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	nodeA, publicA, _ := startSourceTestNode(t, ctx, "sites")
	nodeB, publicB := startNewsletterSitesNode(t, ctx, "source-test-sites-b")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	developer.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner, developer}}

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
	// empty is a time a row holds none of: nothing, "" or the zero time.
	empty := func(v any) bool { return v == nil || instant(v).IsZero() }
	fields := func(row map[string]any) map[string]any {
		if payload, ok := row["payload"].(map[string]any); ok {
			return payload
		}
		return row
	}
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, said, err := nl.osDeploy(t, ctx, owner, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, said)
		}
		return out
	}
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	// The instance's own reads, fresh and with internal origin, on node.
	instance, err := memql.ContextAsInstance(ctx, "system:journeys-test")
	if err != nil {
		t.Fatal(err)
	}
	serverRead := func(node *app.Node, name string, args map[string]any) []map[string]any {
		t.Helper()
		res, err := node.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)), call(t, "query "+name, args))
		if err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		return memql.MaterializeRows(res)
	}
	run := func(id string) map[string]any {
		t.Helper()
		rows := serverRead(bff, "journeyEnrollmentById", map[string]any{"enrollmentId": id})
		if len(rows) != 1 {
			t.Fatalf("journeyEnrollmentById %s read %v", id, rows)
		}
		return rows[0]
	}
	runsOf := func(journeyID, status string) []client.Row {
		t.Helper()
		return nl.readFresh(t, ctx, "journeyEnrollmentsByStatus", map[string]any{"journeyId": journeyID, "status": status})
	}
	// The sweep, as the schedule runs it.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-journeys-schedule"))
	sweep := func(node *app.Node) (map[string]any, error) {
		res, err := node.Engine().Execute(schedule, "builtin campaignJourneySweep()")
		if err != nil {
			return nil, err
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			return nil, fmt.Errorf("the sweep answered %v", rows)
		}
		return fields(rows[0]), nil
	}
	swept := func(name string, node *app.Node) map[string]any {
		t.Helper()
		got, err := sweep(node)
		if err != nil {
			t.Fatalf("the sweep on %s: %v", name, err)
		}
		return got
	}
	// The person a sign-up of address to audience makes, as C5's form derives
	// them.
	recipientOf := func(audience, address string) string {
		return hash("newsletter-recipient\x00" + hash("newsletter-signup\x00"+bare(audience)+"\x00"+address))
	}
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	// storefront makes a live storefront of self, bound to a live store of
	// its own, with its forms switched on.
	storefront := func(siteID, host string) {
		t.Helper()
		live, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("live version")})
		if err != nil {
			t.Fatal(err)
		}
		mutate("createSite", map[string]any{"siteId": siteID, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": live, "status": "live"})
		mutate("createStore", map[string]any{"storeId": siteID + "-store", "domain": siteID + "-store.example.test"})
		mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": siteID + "-store"})
		if out := deploy("shopper-forms", "--site", siteID, "--state", "on"); out["shopperForms"] != true {
			t.Fatalf("shopper-forms on printed %v", out)
		}
	}
	consent := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(consent, []byte("Yes, email me news and offers. I can unsubscribe anytime.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// signUp posts the storefront's form at host through the sites node at
	// public, as the client's page posts it, and answers what it was told.
	signUp := func(public, host, revision, address string) shopperAnswer {
		form := url.Values{"email": {address}, "consent": {"yes"}, "consentRevision": {revision}}.Encode()
		return askSite(t, ctx, public, host, http.MethodPost, "/_memql/forms/campaigns/subscribe", form,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + host})
	}
	thanked := func(what string, got shopperAnswer) {
		t.Helper()
		if got.code != http.StatusSeeOther || got.header.Get("Location") != "/newsletter/thank-you" {
			t.Fatalf("%s answered %d to %q (%s), want 303 to /newsletter/thank-you", what, got.code, got.header.Get("Location"), got.header.Get("X-Memql-Shopper-Refusal"))
		}
	}
	// apply runs email-apply over the files given and answers each item's id
	// by its kind and slug.
	apply := func(given map[string]string) map[string]string {
		t.Helper()
		dir := t.TempDir()
		for name, content := range given {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := deploy("email-apply", "--account", "self", "--dir", dir)
		ids := map[string]string{}
		items, _ := out["items"].([]any)
		for _, item := range items {
			f, _ := item.(map[string]any)
			if issues, _ := f["issues"].([]any); len(issues) != 0 {
				t.Fatalf("email-apply said of %v %v the issues %v", f["kind"], f["slug"], issues)
			}
			ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
		}
		return ids
	}
	// connect connects the instance to the resource at host, with its key.
	connect := func(host string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, "email-connection", "--endpoint", "https://"+host)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(keys[host])}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil || !strings.Contains(stdout.String(), `"connected"`) {
			t.Fatalf("email-connection to %s: %v: %s %s", host, err, stdout.String(), stderr.String())
		}
	}
	// status reads email-status until the journey's runs are counted as want,
	// for a few seconds: the API node's answers reach it from the sites nodes'
	// writes by a broadcast.
	status := func(when, journeyID, want string) {
		t.Helper()
		var got any
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
			out := deploy("email-status", "--account", "self")
			journeys, _ := out["journeys"].([]any)
			for _, entry := range journeys {
				if f, _ := entry.(map[string]any); f["id"] == journeyID {
					got = f["enrollments"]
				}
			}
			if fmt.Sprint(got) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s, email-status counts the journey's runs %v, want %s", when, got, want)
			}
		}
	}
	const welcomeTemplate = `{"name": "Welcome", "subject": "Welcome", "status": "ready"}`
	const welcomeText, welcomeHTML = "Welcome.\n\nLeave the list: {{unsubscribeUrl}}\n", `<p>Welcome.</p><p><a href="{{unsubscribeUrl}}">Leave the list</a></p>`
	const senders = `[{"slug": "news", "address": "news@news-shop.example.test", "fromName": "News Shop"}]`

	// 1. The connection to one, the link key, and the storefront news-shop,
	// whose host the organization's email links open on; a sender, the
	// audience news, which asks no confirmation, the templates welcome and
	// followup, and the journey welcome: when somebody joins news, send
	// welcome, wait one minute, send followup. The storefront's form signs
	// people up to news, and the journey is on. self can send.
	connect(journeysACSOne)
	if made := deploy("email-link-key"); made["status"] != "made" {
		t.Fatalf("email-link-key printed %v, want made", made)
	}
	const newsShop, newsHost = "news-shop", "news-shop.example.test"
	storefront(newsShop, newsHost)
	if out := deploy("email-links", "--account", "self", "--site", newsShop, "--hostname", newsHost); out["hostname"] != newsHost {
		t.Fatalf("email-links printed %v", out)
	}
	ids := apply(map[string]string{
		"senders.json":            senders,
		"audiences.json":          `[{"slug": "news", "name": "News", "confirmation": "none"}]`,
		"templates/welcome.json":  welcomeTemplate,
		"templates/welcome.txt":   welcomeText,
		"templates/welcome.html":  welcomeHTML,
		"templates/followup.json": `{"name": "Follow-up", "subject": "One more thing", "status": "ready"}`,
		"templates/followup.txt":  "One more thing.\n\nLeave the list: {{unsubscribeUrl}}\n",
		"templates/followup.html": `<p>One more thing.</p><p><a href="{{unsubscribeUrl}}">Leave the list</a></p>`,
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"},
			{"id": "wait", "kind": "wait", "minutes": 1},
			{"id": "followup", "kind": "send", "template": "followup", "sender": "news"}]}`,
	})
	news, welcome := ids["audience news"], ids["journey welcome"]
	checkWorkflows(t, ctx, owner, fm{"app": "campaigns", "recordId": bare(welcome), "recordType": "journey"}, "campaigns.enrollments", "campaigns.retry", "campaigns.journeyEditor", "!campaigns.templateHistory")
	bound, said, err := nl.bind(t, ctx, owner, newsShop, news, consent)
	if err != nil {
		t.Fatalf("newsletter for %s: %v: %s", newsShop, err, said)
	}
	newsRevision := fmt.Sprint(bound["revision"])
	if on := deploy("email-journey", "--id", welcome, "--state", "on", "--short-waits"); on["status"] != "active" {
		t.Fatalf("email-journey on printed %v", on)
	}
	if readiness, _ := deploy("email-status", "--account", "self")["readiness"].(map[string]any); readiness["ready"] != true {
		t.Fatalf("email-status printed the readiness %v, want self ready to send", readiness)
	}

	// 2. leaves and stays sign up through the form on A.
	for _, address := range []string{"leaves@example.test", "stays@example.test"} {
		thanked("the sign-up of "+address, signUp(publicA, newsHost, newsRevision, address))
	}
	leaves, stays := recipientOf(news, "leaves@example.test"), recipientOf(news, "stays@example.test")

	// 3. (Two nodes draining at once.) Three rounds of sweeps on A and B at
	// once: each of them is enrolled and sent welcome, once, through one; each
	// run is at followup, its completedAt still empty; the instance reads one
	// sent row for each welcome, and the welcome's receipt, on the record of the
	// run's owner, is complete. email-status counts the two runs active.
	for round := 1; round <= 3; round++ {
		answers, errs := make([]map[string]any, 2), make([]error, 2)
		var wg sync.WaitGroup
		for i, node := range []*app.Node{nodeA, nodeB} {
			wg.Go(func() { answers[i], errs[i] = sweep(node) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("round %d of sweeps on A and B: %v", round, err)
		}
		t.Logf("round %d: A's sweep answered %v, B's %v", round, answers[0], answers[1])
	}
	if a, b, one := acs.postsTo("leaves@example.test"), acs.postsTo("stays@example.test"), acs.posts(journeysACSOne); a != 1 || b != 1 || one != 2 {
		t.Fatalf("leaves was sent %d POSTs, stays %d, and one %d in all; want one each, through one", a, b, one)
	}
	enrolled := map[string]string{} // the run of each person, by their recipient id
	for _, row := range runsOf(welcome, "active") {
		if row["stepId"] != "followup" || fmt.Sprint(row["stepIndex"]) != "2" {
			t.Errorf("after three rounds the run %v is not at followup", row)
		}
		enrolled[bare(row["recipientId"])] = bare(row["id"])
	}
	if len(enrolled) != 2 || enrolled[leaves] == "" || enrolled[stays] == "" {
		t.Fatalf("after three rounds the active runs are of %v, want leaves's and stays's", enrolled)
	}
	staysRun := run(enrolled[stays])
	if !empty(staysRun["completedAt"]) {
		t.Errorf("stays's run reads completedAt %v, want it empty", staysRun["completedAt"])
	}
	welcomes := []string{"journey-" + enrolled[leaves] + "-welcome", "journey-" + enrolled[stays] + "-welcome"}
	ledger := serverRead(bff, "deliveriesByRequestIds", map[string]any{"requestIds": welcomes, "accountId": "self"})
	if len(ledger) != 2 || ledger[0]["status"] != "sent" || ledger[1]["status"] != "sent" || ledger[0]["requestId"] == ledger[1]["requestId"] {
		t.Fatalf("deliveriesByRequestIds read %v, want one sent row for each welcome", ledger)
	}
	runOwner := fmt.Sprint(staysRun["ownerUserId"])
	res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)), call(t, "query campaignSingleSendById",
		map[string]any{"receiptId": hash("campaign-single-send\x00" + bare(runOwner) + "\x00" + welcomes[1])}))
	if err != nil {
		t.Fatalf("campaignSingleSendById: %v", err)
	}
	if rows := memql.MaterializeRows(res); len(rows) != 1 || rows[0]["status"] != "complete" || rows[0]["ownerUserId"] != staysRun["ownerUserId"] {
		t.Fatalf("stays's welcome receipt reads %v, want it complete and %s's", rows, runOwner)
	}
	status("after three rounds", welcome, "map[active:2 completed:0 exited:0 failed:0 waiting:0]")

	// 4. (A leaver between steps; the connection moving.) leaves unsubscribes,
	// recorded through B's Store as the unsubscribe page will record it, and
	// the connection moves to two. Once followup is due, B reads the due page
	// and both runs as the instance, so its cache holds them as they are; then
	// a sweep on A: stays is sent followup once, through two, and its run is
	// completed; leaves is sent nothing, and its run exits suppressed. one
	// still has its two POSTs.
	if err := campaigns.NewStore(nodeB.Engine()).RecordOrganizationSuppression(ctx, "self", campaigns.EmailDigest("leaves@example.test"), "unsubscribed", "example.test", ""); err != nil {
		t.Fatalf("recording leaves's opt-out: %v", err)
	}
	connect(journeysACSTwo)
	due := instant(staysRun["nextAt"])
	if other := instant(run(enrolled[leaves])["nextAt"]); other.After(due) {
		due = other
	}
	time.Sleep(time.Until(due) + time.Second)
	cached := auth.ContextWithInternalOrigin(instance)
	res, err = nodeB.Engine().Execute(cached, call(t, "query dueEnrollmentsForJourney", map[string]any{"journeyId": welcome, "dueAt": time.Now().UTC().Format(time.RFC3339Nano)}))
	if err != nil || len(memql.MaterializeRows(res)) != 2 {
		t.Fatalf("B's read of the due page: %v %v, want both runs", err, res)
	}
	for _, id := range enrolled {
		if _, err := nodeB.Engine().Execute(cached, call(t, "query journeyEnrollmentById", map[string]any{"enrollmentId": id})); err != nil {
			t.Fatalf("B's read of the run %s: %v", id, err)
		}
	}
	swept("A", nodeA)
	if b, two, one := acs.postsTo("stays@example.test"), acs.posts(journeysACSTwo), acs.posts(journeysACSOne); b != 2 || two != 1 || one != 2 {
		t.Fatalf("stays has %d POSTs, two %d and one %d; want welcome and followup, followup through two, one's two kept", b, two, one)
	}
	if n := acs.postsTo("leaves@example.test"); n != 1 {
		t.Fatalf("leaves has %d POSTs, want its welcome alone", n)
	}
	if got := run(enrolled[stays]); got["status"] != "completed" {
		t.Fatalf("stays's run is %v, want it completed", got)
	}
	if got := run(enrolled[leaves]); got["status"] != "exited" || got["exitReason"] != "suppressed" {
		t.Fatalf("leaves's run is %v, want it exited suppressed", got)
	}

	// 5. (Fresh reads.) At once, a sweep on B sends nothing and writes
	// nothing: its reads are fresh, whatever its cache holds, and the runs
	// read on B are the versions A wrote.
	onB := func(id string) map[string]any {
		t.Helper()
		rows := serverRead(nodeB, "journeyEnrollmentById", map[string]any{"enrollmentId": id})
		if len(rows) != 1 {
			t.Fatalf("B reads the run %s as %v", id, rows)
		}
		return rows[0]
	}
	before := map[string]map[string]any{leaves: onB(enrolled[leaves]), stays: onB(enrolled[stays])}
	swept("B", nodeB)
	if two, one := acs.posts(journeysACSTwo), acs.posts(journeysACSOne); two != 1 || one != 2 {
		t.Fatalf("after B's sweep, two has %d POSTs and one %d, want 1 and 2", two, one)
	}
	for person, was := range before {
		if now := onB(enrolled[person]); !reflect.DeepEqual(now, was) {
			t.Errorf("B's sweep changed the run %v into %v", was, now)
		}
	}
	if before[stays]["status"] != "completed" || before[leaves]["status"] != "exited" {
		t.Errorf("B reads stays's run %v and leaves's %v, want the versions A wrote", before[stays], before[leaves])
	}

	// 6. (A send in doubt.) doubt signs up, and the fake holds the POST of
	// its welcome. A sweep on A sends it; while A holds the step's keys
	// mid-POST, a sweep on B sends nothing and leaves doubt's run as it was:
	// this sweep, made while the keys are held, is the step's proof. The
	// connection drops with the message taken, and doubt's run waits at
	// welcome, in doubt. A sweep on B at once sends nothing; it would send
	// nothing whatever the code did, for the run is due again only in five
	// minutes, which TestASendInDoubtWhenTheLeaseMovesIsNeverPostedAgain takes
	// on fakes. ACS's record saying Succeeded, the email app's sweep on B
	// settles its receipt, and doubt has had one POST.
	thanked("the sign-up of doubt@example.test", signUp(publicA, newsHost, newsRevision, "doubt@example.test"))
	doubt := recipientOf(news, "doubt@example.test")
	taking, drop := acs.hold("doubt@example.test")
	aDone := make(chan error, 1)
	go func() {
		_, err := sweep(nodeA)
		aDone <- err
	}()
	<-taking
	var doubtRun string
	for _, row := range runsOf(welcome, "active") {
		if bare(row["recipientId"]) == doubt {
			doubtRun = bare(row["id"])
		}
	}
	if doubtRun == "" {
		t.Fatal("doubt was sent welcome with no run")
	}
	held := run(doubtRun)
	if got, err := sweep(nodeB); err != nil || fmt.Sprint(got["failed"]) != "1" {
		t.Fatalf("B's sweep while A holds the step's keys answered %v (%v), want the automation's keys busy", got, err)
	}
	if n := acs.postsTo("doubt@example.test"); n != 1 {
		t.Fatalf("while A held its step's keys, doubt was sent %d POSTs, want A's one", n)
	}
	if now := run(doubtRun); !reflect.DeepEqual(now, held) {
		t.Fatalf("B's sweep changed doubt's run %v into %v", held, now)
	}
	drop()
	if err := <-aDone; err != nil {
		t.Fatalf("A's sweep: %v", err)
	}
	if got := run(doubtRun); got["status"] != "active" || got["stepId"] != "welcome" || got["lastError"] != uncertainLive || fmt.Sprint(got["attempts"]) != "0" {
		t.Fatalf("after the dropped connection doubt's run is %v, want it at welcome, in doubt, no attempt spent", got)
	}
	swept("B", nodeB)
	operations := acs.operationsTo("doubt@example.test")
	if len(operations) != 1 || acs.postsTo("doubt@example.test") != 1 {
		t.Fatalf("doubt has the operations %v, want one", operations)
	}
	settle := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "email-operations-schedule"))
	receiptOf := func() string {
		t.Helper()
		res, err := bff.Engine().Execute(memql.ContextWithFreshRead(instance), "concept==v1:email:sendOperation")
		if err != nil {
			t.Fatalf("read the email app's receipts: %v", err)
		}
		for _, row := range memql.MaterializeRows(res) {
			if f := fields(row); f["providerMessageId"] == operations[0] && row["deleted"] != true {
				return fmt.Sprint(f["status"])
			}
		}
		return ""
	}
	for deadline := time.Now().Add(time.Minute); receiptOf() != "succeeded"; time.Sleep(2 * time.Second) {
		if _, err := nodeB.Engine().Execute(settle, "builtin emailOperationSweep()"); err != nil {
			t.Fatalf("the email app's sweep on B: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("a minute on, doubt's receipt at the email app reads %q, want succeeded", receiptOf())
		}
	}
	if n := acs.postsTo("doubt@example.test"); n != 1 {
		t.Fatalf("doubt has %d POSTs, want one", n)
	}

	// 7. (A pause.) Paused, the journey enrolls and mails nobody: paused signs
	// up, and sweeps on A and B send nothing. On again, it keeps when it was
	// first turned on, and a sweep sends paused welcome, once.
	journeyNow := func() client.Row {
		t.Helper()
		rows := nl.readFresh(t, ctx, "journeyById", map[string]any{"journeyId": welcome})
		if len(rows) != 1 {
			t.Fatalf("journeyById read %v", rows)
		}
		return rows[0]
	}
	activated := instant(journeyNow()["activatedAt"])
	if off := deploy("email-journey", "--id", welcome, "--state", "paused"); off["status"] != "paused" {
		t.Fatalf("email-journey paused printed %v", off)
	}
	thanked("the sign-up of paused@example.test", signUp(publicA, newsHost, newsRevision, "paused@example.test"))
	swept("A", nodeA)
	swept("B", nodeB)
	if n := acs.postsTo("paused@example.test"); n != 0 {
		t.Fatalf("while the journey was paused, paused was sent %d POSTs", n)
	}
	if on := deploy("email-journey", "--id", welcome, "--state", "on", "--short-waits"); on["status"] != "active" {
		t.Fatalf("email-journey on again printed %v", on)
	}
	if again := instant(journeyNow()["activatedAt"]); !again.Equal(activated) {
		t.Fatalf("turned on again, the journey was activated at %s, want %s as before", again, activated)
	}
	swept("A", nodeA)
	if n := acs.postsTo("paused@example.test"); n != 1 {
		t.Fatalf("once the journey was on again, paused was sent %d POSTs, want one", n)
	}

	// 8. (An archived journey's runs.) At once, before paused's followup is
	// due, the journey is archived; a sweep ends paused's run, automation
	// retired, and sends no followup, and the journey is retired. doubt's run
	// ends too, keeping the error it had: a run written without a field keeps
	// it, which a run written back at its own step relies on. email-status
	// counts stays's run completed and the three others exited. The completed
	// runs are self's to read: a developer of self reads stays's. A person the
	// cluster's owner places as a Developer of client-b alone, an account the
	// owner owns and gives the campaigns app, reads client-b's audiences, so the
	// campaigns read part is theirs there, and reads none of self's runs.
	if archived := deploy("email-journey", "--id", welcome, "--state", "archived"); archived["status"] != "archived" {
		t.Fatalf("email-journey archived printed %v", archived)
	}
	if got := swept("A", nodeA); fmt.Sprint(got["retiring"]) != "1" {
		t.Fatalf("the sweep after the archive answered %v, want one journey read to retire", got)
	}
	paused := recipientOf(news, "paused@example.test")
	runOfPerson := func(journeyID, recipient, status string) client.Row {
		t.Helper()
		for _, row := range runsOf(journeyID, status) {
			if bare(row["recipientId"]) == recipient {
				return row
			}
		}
		return nil
	}
	if got := runOfPerson(welcome, paused, "exited"); got == nil || got["exitReason"] != "automation retired" {
		t.Fatalf("paused's run is %v, want it exited automation retired", got)
	}
	if n := acs.postsTo("paused@example.test"); n != 1 {
		t.Fatalf("paused has %d POSTs, want its welcome alone", n)
	}
	if got := run(doubtRun); got["status"] != "exited" || got["exitReason"] != "automation retired" || got["lastError"] != uncertainLive {
		t.Fatalf("doubt's run is %v, want it exited automation retired, its error kept", got)
	}
	if retired := journeyNow()["retiredAt"]; empty(retired) {
		t.Fatalf("the archived journey reads retiredAt %v, want it retired", retired)
	}
	status("after the archive", welcome, "map[active:0 completed:1 exited:3 failed:0 waiting:0]")
	completed := developer.mustRows(t, ctx, "journeyEnrollmentsByStatus", call(t, "query journeyEnrollmentsByStatus", map[string]any{"journeyId": welcome, "status": "completed"}))
	if len(completed) != 1 || bare(completed[0]["recipientId"]) != stays {
		t.Fatalf("a developer of self reads the completed runs %v, want stays's", completed)
	}
	partner := enrolAs(t, ctx, identity, owner, "partner-one", "user")
	if auth.PlacesDecide() {
		// A member sees the newsletters and not who gets them, until that is ticked too.
		mayToo(t, ctx, owner, "partner-one", "campaigns/see")
		partner.connect(t, ctx, api)
		asked := call(t, "query journeyEnrollmentsByStatus", map[string]any{"journeyId": welcome, "status": "completed"})
		if got, err := partner.queries.ExecuteNamed(ctx, "journeyEnrollmentsByStatus", asked); err == nil && len(got.Rows()) != 0 {
			t.Fatalf("a member who may not see who gets them reads the completed runs %v", got.Rows())
		}
		if rows := partner.mustRows(t, ctx, "audiences", call(t, "query audiences", map[string]any{"accountId": "self"})); len(rows) == 0 {
			t.Fatal("a member who may see newsletters reads no audience")
		}
		mayToo(t, ctx, owner, "partner-one", "campaigns/people")
		if rows := partner.mustRows(t, ctx, "journeyEnrollmentsByStatus", asked); len(rows) != 1 {
			t.Fatalf("a member who may see who gets them reads the completed runs %v, want one", rows)
		}
	} else {
		owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": "client-b", "name": "Second organization"}))
		// partner-one, in no account until now, is placed by the cluster's owner as
		// a Developer of client-b, which the owner owns. client-b's own group is
		// made by an automation once the account is, and a place before it counts
		// for nothing, so the placement is asked until it holds.
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			_, err := owner.queries.ExecuteNamed(ctx, "accountlessPlace", call(t, "builtin accountlessPlace", map[string]any{"userId": "partner-one", "accountId": "client-b", "role": "developer"}))
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("placing partner-one as a Developer of client-b: %v", err)
			}
		}
		// The owner gives client-b the campaigns app, at the account's revision:
		// a client account holds no app until its list names it.
		access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", map[string]any{"accountId": "client-b"}))
		if len(access) != 1 {
			t.Fatalf("accountAccess for client-b answered %v", access)
		}
		owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", map[string]any{
			"accountId": "client-b", "operation": "apps", "apps": []string{"app:campaigns"}, "revision": access[0]["revision"],
		}))
		partners := nl.audienceOf(t, ctx, "client-b", "partners", "none")
		// Signed in again, so the session reads what the placement made.
		partner.signIn(t, ctx, identity, "partner")
		partner.connect(t, ctx, api)
		if rows := partner.mustRows(t, ctx, "journeyEnrollmentsByStatus", call(t, "query journeyEnrollmentsByStatus", map[string]any{"journeyId": welcome, "status": "completed"})); len(rows) != 0 {
			t.Fatalf("a Developer of client-b alone reads self's completed runs %v, want none", rows)
		}
		if rows := partner.mustRows(t, ctx, "audiences", call(t, "query audiences", map[string]any{"accountId": "client-b"})); len(rows) != 1 || bare(rows[0]["id"]) != bare(partners) {
			t.Fatalf("a Developer of client-b reads client-b's audiences %v, want %s: the campaigns read part is theirs there", rows, partners)
		}
	}

	// 9. (A sign-up again after a failed confirmation.) A second storefront,
	// confirm-shop, signs people up to the audience confirm, which asks them to
	// confirm, and the journey confirm asks them, then sends welcome. The fake
	// refuses renews: renews signs up, pending, and a sweep makes one refused
	// POST, after which the run has failed its one attempt. The fake takes
	// renews again; renews posts the form on A and on B at once: both are
	// thanked, the membership starts again exactly once, later. A sweep enrolls
	// the new membership under a run of its own and sends one confirmation:
	// the new run waits, the old one is still failed. The owner retries the old
	// run, which reads back active, with no completedAt and no attempt; a
	// sweep ends it, membership renewed, and sends nothing.
	const confirmShop, confirmHost = "confirm-shop", "confirm-shop.example.test"
	storefront(confirmShop, confirmHost)
	ids = apply(map[string]string{
		"senders.json":           senders,
		"audiences.json":         `[{"slug": "confirm", "name": "Confirm", "confirmation": "required"}]`,
		"templates/confirm.json": `{"name": "Confirm", "subject": "Please confirm", "status": "ready"}`,
		"templates/confirm.txt":  "Confirm: {{confirmUrl}}\n\nLeave the list: {{unsubscribeUrl}}\n",
		"templates/confirm.html": `<p><a href="{{confirmUrl}}">Confirm</a></p><p><a href="{{unsubscribeUrl}}">Leave the list</a></p>`,
		"templates/welcome.json": welcomeTemplate,
		"templates/welcome.txt":  welcomeText,
		"templates/welcome.html": welcomeHTML,
		"journeys/confirm.json": `{"name": "Confirm", "trigger": {"kind": "joined", "audience": "confirm"}, "steps": [
			{"id": "confirm", "kind": "confirm", "template": "confirm", "sender": "news"},
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"}]}`,
	})
	confirmAudience, confirmJourney := ids["audience confirm"], ids["journey confirm"]
	bound, said, err = nl.bind(t, ctx, owner, confirmShop, confirmAudience, consent)
	if err != nil {
		t.Fatalf("newsletter for %s: %v: %s", confirmShop, err, said)
	}
	confirmRevision := fmt.Sprint(bound["revision"])
	if on := deploy("email-journey", "--id", confirmJourney, "--state", "on"); on["status"] != "active" {
		t.Fatalf("email-journey on for confirm printed %v", on)
	}
	acs.refuse("renews@example.test", true)
	thanked("the sign-up of renews@example.test", signUp(publicA, confirmHost, confirmRevision, "renews@example.test"))
	renews := recipientOf(confirmAudience, "renews@example.test")
	person := func() client.Row {
		t.Helper()
		rows := nl.readFresh(t, ctx, "recipientById", map[string]any{"recipientId": renews})
		if len(rows) != 1 {
			t.Fatalf("recipientById read %v", rows)
		}
		return rows[0]
	}
	first := person()
	if first["subscriptionStatus"] != "pending" {
		t.Fatalf("renews reads %v, want pending", first)
	}
	swept("A", nodeA)
	failedRun := runOfPerson(confirmJourney, renews, "failed")
	if n := acs.postsTo("renews@example.test"); n != 1 || failedRun == nil || fmt.Sprint(failedRun["attempts"]) != "1" {
		t.Fatalf("renews has %d POSTs and the failed run %v, want one refused POST failing the run's one attempt", n, failedRun)
	}
	acs.refuse("renews@example.test", false)
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	versions := func(id string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatalf("count the versions of %s: %v", id, err)
		}
		return n
	}
	written := versions("v1:campaigns:recipient:" + renews)
	var raced [2]shopperAnswer
	var wg sync.WaitGroup
	for i, public := range []string{publicA, publicB} {
		wg.Go(func() { raced[i] = signUp(public, confirmHost, confirmRevision, "renews@example.test") })
	}
	wg.Wait()
	thanked("renews's post through A", raced[0])
	thanked("renews's post through B", raced[1])
	if n := versions("v1:campaigns:recipient:" + renews); n != written+1 {
		t.Fatalf("the two posts wrote renews %d times, want the membership started again once", n-written)
	}
	if again := person(); !instant(again["joinedAt"]).After(instant(first["joinedAt"])) || again["subscriptionStatus"] != "pending" {
		t.Fatalf("renews reads %v after the posts, want a membership begun after %v, pending", again, first["joinedAt"])
	}
	swept("A", nodeA)
	waiting := runOfPerson(confirmJourney, renews, "waiting")
	if n := acs.postsTo("renews@example.test"); n != 2 || waiting == nil || bare(waiting["id"]) == bare(failedRun["id"]) {
		t.Fatalf("renews has %d POSTs and the waiting run %v, want a new run sent one confirmation", n, waiting)
	}
	if still := runOfPerson(confirmJourney, renews, "failed"); still == nil || bare(still["id"]) != bare(failedRun["id"]) {
		t.Fatalf("renews's old run reads %v, want it still failed", still)
	}
	if retried := deploy("email-retry", "--journey", confirmJourney, "--enrollment", bare(failedRun["id"])); fmt.Sprint(retried) != "map[retried:1 unconfirmed:0]" {
		t.Fatalf("email-retry printed %v, want one run retried", retried)
	}
	if reset := run(bare(failedRun["id"])); reset["status"] != "active" || !empty(reset["completedAt"]) || fmt.Sprint(reset["attempts"]) != "0" {
		t.Fatalf("the retried run reads %v, want it active, no completedAt and no attempt", reset)
	}
	swept("A", nodeA)
	if got := run(bare(failedRun["id"])); got["status"] != "exited" || got["exitReason"] != "membership renewed" || acs.postsTo("renews@example.test") != 2 {
		t.Fatalf("the retried run of an old membership is %v after %d POSTs, want it exited membership renewed, nothing sent", got, acs.postsTo("renews@example.test"))
	}

	// 10. (The schedule.) A workbench node starts, and scheduled signs up on
	// confirm-shop: within 90 seconds -- the lease's first poll, then at most
	// two firings -- and with no sweep from the test, scheduled is sent one
	// confirmation. The mode gate is per process, so the test's own sweeps
	// above, which call the builtin, never met it: this is the only step that
	// runs the automation, @mode(single) and all. Only the schedule sweeps:
	// the owner's call of the sweep through the client is refused.
	startSourceTestNode(t, ctx, "workbench")
	thanked("the sign-up of scheduled@example.test", signUp(publicA, confirmHost, confirmRevision, "scheduled@example.test"))
	for deadline := time.Now().Add(90 * time.Second); acs.postsTo("scheduled@example.test") == 0; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("90 seconds on, the schedule has sent scheduled nothing")
		}
	}
	if n := acs.postsTo("scheduled@example.test"); n != 1 {
		t.Fatalf("the schedule sent scheduled %d POSTs, want one confirmation", n)
	}
	_, err = owner.queries.ExecuteNamed(ctx, "campaignJourneySweep", call(t, "builtin campaignJourneySweep", nil))
	var refusal *client.QueryError
	if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || refusal.ProtocolCode != "capability_not_held" {
		t.Errorf("the owner's call of the sweep answered %v, want PermissionDenied capability_not_held", err)
	}
	t.Logf("two nodes drained at once and sent each step once; a leaver, a moved connection, a send in doubt, a pause, an archive and a renewal sent nothing twice; the schedule sent scheduled one confirmation")
}

// postsWithSubject is how many POSTs were sent to address with subject, at any
// resource.
func (f *journeysACS) postsWithSubject(address, subject string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subjects[address+"\x00"+subject]
}
