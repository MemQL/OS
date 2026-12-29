package wholesale

// application_test.go -- the application form and its builtin: the store
// gate, the contact rules, the id a submission is written at and one open
// application per address. Everything runs on a fake engine that answers each
// statement with the rows a test sets for it and records every call with the
// context it ran under.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/decisions"
)

// fakeEngine is the engine as the app reaches it. A read is answered with the
// pages set for its statement, in the order they were set and the last one
// again once they run out, and with no row when none is set. A write is
// answered with writeErr.
type fakeEngine struct {
	mu       sync.Mutex
	pages    map[string][]*memql.ExecuteResult
	writeErr error
	calls    []recordedCall
}

// recordedCall is one statement the app ran and the context it ran it under.
type recordedCall struct {
	stmt string
	ctx  context.Context
}

// newEngine is an engine with nothing on it but the organization that every site here
// is of, which is active.
func newEngine() *fakeEngine {
	return &fakeEngine{pages: map[string][]*memql.ExecuteResult{theOrganizationsRead: {
		memql.NewResultWithOutput([]any{map[string]any{"id": theAccount, "status": "active"}})}}}
}

// theOrganizationsRead is the read of what state that organization is in.
const theOrganizationsRead = `query clientAccountById(accountId: "` + theAccount + `")`

// anotherAccount is an organization beside the site's. Where a test names it, it is there and active.
const anotherAccount = "v1:accounts:account:client-b"

// serverOnly are the queries the app declares @serverOnly, by name. The engine
// answers one only to a call of internal origin, and so does fakeEngine.
var serverOnly = sync.OnceValue(func() map[string]bool {
	declared, err := tree.ReadFile("queries.memql")
	if err != nil {
		panic(err)
	}
	names, only := map[string]bool{}, false
	for line := range strings.SplitSeq(string(declared), "\n") {
		switch words := strings.Fields(line); {
		case line == "@serverOnly":
			only = true
		case strings.HasPrefix(line, "query "):
			names[words[2]], only = only, false
		}
	}
	return names
})

func (f *fakeEngine) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedCall{stmt, ctx})
	if name, _, _ := strings.Cut(strings.TrimPrefix(stmt, "query "), "("); serverOnly()[name] && !auth.OriginFromContext(ctx).IsInternal() {
		return nil, fmt.Errorf("%s is server-only, and this call is not the server's own", name)
	}
	if strings.HasPrefix(stmt, "mutation ") {
		if f.writeErr != nil {
			return nil, f.writeErr
		}
		return memql.NewResultWithOutput([]any{}), nil
	}
	pages := f.pages[stmt]
	if len(pages) == 0 {
		return memql.NewResultWithOutput([]any{}), nil
	}
	if len(pages) > 1 {
		f.pages[stmt] = pages[1:]
	}
	return pages[0], nil
}

// answer adds a page of rows to what a query answers with these arguments.
func (f *fakeEngine) answer(t *testing.T, query string, args map[string]any, rows ...map[string]any) {
	t.Helper()
	f.answerPage(t, query, args, "", rows...)
}

// answerPage adds a page of rows, and the cursor of the page after it.
func (f *fakeEngine) answerPage(t *testing.T, query string, args map[string]any, cursor string, rows ...map[string]any) {
	t.Helper()
	page := make([]any, len(rows))
	for i, row := range rows {
		page[i] = row
	}
	result := memql.NewResultWithOutput(page)
	result.SetCursor(cursor)
	stmt := rendered(t, "query "+query, args)
	f.pages[stmt] = append(f.pages[stmt], result)
}

// rendered is a call as the app renders it.
func rendered(t *testing.T, call string, args map[string]any) string {
	t.Helper()
	stmt, err := parser.RenderCall(call, args)
	if err != nil {
		t.Fatal(err)
	}
	return stmt
}

// ranWrite is one write the app ran: its mutation, its arguments as the
// engine's own parser reads them, and its context.
type ranWrite struct {
	mutation string
	args     map[string]any
	ctx      context.Context
}

// writes are the writes the app ran, in order.
func (f *fakeEngine) writes(t *testing.T) []ranWrite {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ranWrite
	for _, c := range f.calls {
		if !strings.HasPrefix(c.stmt, "mutation ") {
			continue
		}
		node, err := parser.ParseExpression(c.stmt)
		if err != nil {
			t.Fatalf("the runtime parser refused %q: %v", c.stmt, err)
		}
		call, ok := node.(*parser.FunctionCallExpr)
		if !ok || call.Kind != "mutation" {
			t.Fatalf("%q parses as %#v, want one mutation call", c.stmt, node)
		}
		out = append(out, ranWrite{call.Name, call.Args, c.ctx})
	}
	return out
}

// only is the one write the app ran, failing unless it ran exactly one, of
// this mutation.
func (f *fakeEngine) only(t *testing.T, mutation string) ranWrite {
	t.Helper()
	writes := f.writes(t)
	if len(writes) != 1 || writes[0].mutation != mutation {
		t.Fatalf("the writes are %+v, want one %s", writes, mutation)
	}
	return writes[0]
}

// noWrite fails if the app ran any write.
func (f *fakeEngine) noWrite(t *testing.T, when string) {
	t.Helper()
	if writes := f.writes(t); len(writes) != 0 {
		t.Fatalf("%s: wrote %+v, want nothing written", when, writes)
	}
}

// reads are the calls that read with this query, in order.
func (f *fakeEngine) reads(query string) []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recordedCall
	for _, c := range f.calls {
		if strings.HasPrefix(c.stmt, "query "+query+"(") {
			out = append(out, c)
		}
	}
	return out
}

// queried are the queries the app read, in order.
func (f *fakeEngine) queried() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if name, ok := strings.CutPrefix(c.stmt, "query "); ok {
			name, _, _ = strings.Cut(name, "(")
			out = append(out, name)
		}
	}
	return out
}

// actorOf is the user id of the actor ctx carries.
func actorOf(ctx context.Context) string {
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		return ac.UserId
	}
	return ""
}

const (
	theOwner   = "v1:identity:user:owner-1"
	theStore   = "store-live"
	theSite    = "site-1"
	theAccount = "v1:accounts:account:self"
)

// aSite is the store's site, as siteById answers it.
func aSite() map[string]any {
	return map[string]any{"id": "v1:deployables:site:" + theSite, "ownerUserId": theOwner, "accountId": theAccount,
		"binding": map[string]any{"storeId": theStore}}
}

// openSettings is the store's settings row: open, and tied to the site's
// account.
func openSettings() map[string]any {
	return map[string]any{"id": "v1:wholesale:wholesaleSettings:" + theStore, "ownerUserId": theOwner, "storeId": theStore,
		"siteId": theSite, "accountId": theAccount, "applicationsOpen": true, "createdAt": "2026-12-01T10:00:00.123456Z"}
}

// posted is what the shopper surface hands the builtin for one post: the
// form's three fields, then its stamps.
func posted(submission string) map[string]any {
	return map[string]any{"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "ada@example.test",
		"storeId": theStore, "siteId": "v1:deployables:site:" + theSite, "submissionId": submission, "accountId": theAccount}
}

// asTheOwner is the context of a call of the builtin that the site's owner makes
// themself. A visitor's post is visitor_test.go's.
func asTheOwner() context.Context {
	return auth.ContextWithUserActor(context.Background(), theOwner)
}

// settingsOf is the settings read of a store.
func settingsOf(store string) map[string]any { return map[string]any{"settingsId": store} }

// siteArgs is the site read of a site.
func siteArgs(site string) map[string]any { return map[string]any{"siteId": site} }

// applicationArgs is the read of an application by its id.
func applicationArgs(id string) map[string]any { return map[string]any{"applicationId": id} }

// from names a store's applications of an address, given as addresses are
// compared, as the check on a post asks for them.
func from(store, address string) map[string]any {
	return map[string]any{"storeId": store, "spaced": " " + address + " "}
}

// open is an engine on which the store takes applications through its site.
func open(t *testing.T) *fakeEngine {
	t.Helper()
	f := newEngine()
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	return f
}

var testNow = time.Date(2026, 12, 15, 9, 30, 0, 123456789, time.UTC)

func providerOn(f *fakeEngine) *Provider {
	p := &Provider{engine: f, hold: (&gates{}).hold, now: func() time.Time { return testNow }}
	if auth.PlacesDecide() { // elsewhere the role of the call is enough
		p.capable = operatorsRights
	}
	return p
}

// operatorsRights gives the operators of these tests a Manager's rights in every account, and
// everybody else a member's with nothing ticked.
func operatorsRights(ctx context.Context, _, verb, resource string) bool {
	place := auth.PlaceMember
	if ac, _ := auth.AccessFromContext(ctx); ac != nil && slices.Contains([]auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin}, ac.Role) {
		place = auth.PlaceManager
	}
	return auth.Standing{Place: place}.Holds(verb, resource)
}

// gates is a gate pool: a key is held by one at a time, and the next to ask
// for it waits until it is given back.
type gates struct {
	mu    sync.Mutex
	turns map[string]chan struct{}
	taken []recordedCall // each key taken and the context it was taken on
	open  int            // the holds not given back
	busy  error          // refuses every hold
	lost  error          // what a hold answers when asked whether it still holds
}

func (g *gates) hold(ctx context.Context, keys ...string) (gateHold, error) {
	if g.busy != nil {
		return nil, g.busy
	}
	key := strings.Join(keys, " ")
	g.mu.Lock()
	if g.turns == nil {
		g.turns = map[string]chan struct{}{}
	}
	turn := g.turns[key]
	if turn == nil {
		turn = make(chan struct{}, 1)
		g.turns[key] = turn
	}
	g.mu.Unlock()
	turn <- struct{}{}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.taken, g.open = append(g.taken, recordedCall{key, ctx}), g.open+1
	return &heldGate{g, turn}, nil
}

type heldGate struct {
	gates *gates
	turn  chan struct{}
}

func (h *heldGate) Verify(context.Context) error { return h.gates.lost }

func (h *heldGate) Release() {
	h.gates.mu.Lock()
	h.gates.open--
	h.gates.mu.Unlock()
	<-h.turn
}

// receiptOf reads the one node a builtin answered with: its kind and its
// fields.
func receiptOf(t *testing.T) func([]memorynodes.MemoryNode, error) (string, map[string]any) {
	return func(nodes []memorynodes.MemoryNode, err error) (string, map[string]any) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if len(nodes) != 1 {
			t.Fatalf("%d nodes, want one receipt", len(nodes))
		}
		var fields map[string]any
		if err := json.Unmarshal(nodes[0].Payload, &fields); err != nil {
			t.Fatal(err)
		}
		return nodes[0].Concept, fields
	}
}

// closed fails unless err is the refusal the surface answers
// applications_closed.
func closed(t *testing.T, when string, err error) {
	t.Helper()
	if code, ok := shopper.RefusalCode(err, []string{RefusalApplicationsClosed}); !ok || code != RefusalApplicationsClosed {
		t.Fatalf("%s: refused with %v, want applications_closed", when, err)
	}
}

// failed fails unless err is a refusal the surface answers failed: one that
// names no declared code.
func failed(t *testing.T, when string, err error, says string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: accepted, want refused", when)
	}
	if code, ok := shopper.RefusalCode(err, []string{RefusalApplicationsClosed}); ok {
		t.Fatalf("%s: refused as %s (%v), want an error the surface answers failed", when, code, err)
	}
	if !strings.Contains(err.Error(), says) {
		t.Fatalf("%s: refused with %v, want it to say %q", when, err, says)
	}
}

// ---------------------------------------------------------------------------
// The store gate
// ---------------------------------------------------------------------------

// A store whose settings are absent takes no application: a store nobody set
// up has not asked for anybody's business details.
func TestAbsentSettingsRefuseASubmission(t *testing.T) {
	f := newEngine()
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	_, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0)
	closed(t, "a store with no settings", err)
	f.noWrite(t, "a store with no settings")
}

func TestClosedApplicationsRefuseASubmission(t *testing.T) {
	f := newEngine()
	settings := openSettings()
	settings["applicationsOpen"] = false
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), settings)
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	_, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0)
	closed(t, "a closed store", err)
	f.noWrite(t, "a closed store")
}

// The gate is per store: a site's live store takes applications while the
// store its sandbox previews is closed.
func TestTheGateIsPerStore(t *testing.T) {
	f := newEngine()
	site := aSite()
	site["previewBinding"] = map[string]any{"storeId": "store-dev"}
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	f.answer(t, "siteById", siteArgs(theSite), site)
	dev := openSettings()
	dev["storeId"], dev["applicationsOpen"] = "store-dev", false
	f.answer(t, "wholesaleSettingsById", settingsOf("store-dev"), dev)
	p := providerOn(f)
	if _, err := p.submitApplication(asTheOwner(), posted("sub-1"), 0); err != nil {
		t.Fatalf("the live store: %v", err)
	}
	if got := f.only(t, "createApplicationRow").args["storeId"]; got != theStore {
		t.Fatalf("written for store %v, want %s", got, theStore)
	}
	toDev := posted("sub-2")
	toDev["storeId"] = "store-dev"
	_, err := p.submitApplication(asTheOwner(), toDev, 0)
	closed(t, "the closed preview store", err)
	f.only(t, "createApplicationRow")
}

// A store that is not set up refuses the one site-gated act here, the
// submission: no settings row, or an open one tied to no account. Nothing
// but the site and the store's settings is read to refuse it.
func TestEverySiteGatedActRefusesAStoreThatIsNotSetUp(t *testing.T) {
	untied := openSettings()
	delete(untied, "accountId")
	for name, settings := range map[string]map[string]any{"no settings row": nil, "a row tied to no account": untied} {
		f := newEngine()
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		if settings != nil {
			f.answer(t, "wholesaleSettingsById", settingsOf(theStore), settings)
		}
		_, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0)
		closed(t, name, err)
		f.noWrite(t, name)
		for _, q := range f.queried() {
			if q != "siteById" && q != "wholesaleSettingsById" {
				t.Errorf("%s: refusing read %s", name, q)
			}
		}
	}
}

// An open settings row tied to no account is a store that is not set up, so
// it takes no application.
func TestAStoreWhoseSettingsAreUntiedTakesNoApplication(t *testing.T) {
	f := newEngine()
	untied := openSettings()
	untied["accountId"] = ""
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), untied)
	f.answer(t, "siteById", siteArgs(theSite), aSite())
	_, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0)
	closed(t, "untied settings", err)
	f.noWrite(t, "untied settings")
}

// A store takes an application only as the shopper surface brings it: through
// a site that serves the store, carrying that site's account, from that
// site's owner. Every other call is refused as a closed store refuses it.
func TestASubmittedAccountMustBeTheSites(t *testing.T) {
	sites := map[string]map[string]any{
		theSite: aSite(),
		"site-b": {"id": "v1:deployables:site:site-b", "ownerUserId": "v1:identity:user:owner-b", "accountId": theAccount,
			"binding": map[string]any{"storeId": theStore}},
		"site-x": {"id": "v1:deployables:site:site-x", "ownerUserId": theOwner, "accountId": theAccount,
			"binding": map[string]any{"storeId": "store-other"}},
	}
	engine := func() *fakeEngine {
		f := newEngine()
		f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
		f.answer(t, "clientAccountById", map[string]any{"accountId": anotherAccount}, map[string]any{"id": anotherAccount, "status": "active"})
		for id, site := range sites {
			f.answer(t, "siteById", siteArgs(id), site)
		}
		return f
	}
	for name, c := range map[string][2]string{
		"another account":                      {theSite, anotherAccount},
		"no site":                              {"", theAccount},
		"an unknown site":                      {"site-9", theAccount},
		"a site of another owner":              {"site-b", theAccount},
		"a site that does not serve the store": {"site-x", theAccount},
		"no account":                           {theSite, ""},
	} {
		f := engine()
		args := posted("sub-" + strings.ReplaceAll(name, " ", "-"))
		args["siteId"], args["accountId"] = c[0], c[1]
		_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
		closed(t, name, err)
		f.noWrite(t, name)
	}
	f := engine()
	if _, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0); err != nil {
		t.Fatalf("the surface's own site, store, account and owner: %v", err)
	}
	if got := f.only(t, "createApplicationRow").args; got["accountId"] != theAccount || got["source"] != SourceStorefront {
		t.Fatalf("written with account %v and source %v", got["accountId"], got["source"])
	}
}

// A post on a site of another account than the one the store's settings are
// tied to is refused, though the site serves the store, its owner is the
// caller and its own account is the one stamped.
func TestASiteOfAnotherAccountThanTheStoresSettingsTakesNoApplication(t *testing.T) {
	f := newEngine()
	f.answer(t, "wholesaleSettingsById", settingsOf(theStore), openSettings())
	f.answer(t, "clientAccountById", map[string]any{"accountId": anotherAccount}, map[string]any{"id": anotherAccount, "status": "active"})
	f.answer(t, "siteById", siteArgs("site-b"), map[string]any{"id": "v1:deployables:site:site-b", "ownerUserId": theOwner,
		"accountId": anotherAccount, "binding": map[string]any{"storeId": theStore}})
	args := posted("sub-1")
	args["siteId"], args["accountId"] = "v1:deployables:site:site-b", anotherAccount
	_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
	closed(t, "a site of client-b", err)
	f.noWrite(t, "a site of client-b")
}

// ---------------------------------------------------------------------------
// What a submission must carry, and what it writes
// ---------------------------------------------------------------------------

// The three fields are the minimum, each held to the form's own rules; a
// refusal of them is no closed store.
func TestTheMinimumAnApplicationNeedsToBeOne(t *testing.T) {
	for _, field := range []string{"companyName", "applicantName", "applicantEmail"} {
		for _, value := range []any{nil, "   "} {
			f := open(t)
			args := posted("sub-1")
			if value == nil {
				delete(args, field)
			} else {
				args[field] = value
			}
			_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
			failed(t, fmt.Sprintf("%s %v", field, value), err, "companyName, applicantName and applicantEmail are the minimum an application needs to be one")
			f.noWrite(t, field)
		}
	}
	for _, c := range []struct{ field, value, says string }{
		{"companyName", strings.Repeat("c", 201), "companyName is at most 200 bytes; this one is 201"},
		{"applicantName", strings.Repeat("n", 121), "applicantName is at most 120 bytes; this one is 121"},
		{"applicantEmail", "not-an-address", "applicantEmail is not an email address"},
	} {
		f := open(t)
		args := posted("sub-1")
		args[c.field] = c.value
		_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
		failed(t, c.field, err, c.says)
		f.noWrite(t, c.field)
	}
}

// The application is written at the id the surface minted for the post, on the
// record of the site's owner, with the values as the form's rules left them.
func TestTheApplicationIsWrittenAtTheSubmissionId(t *testing.T) {
	f := open(t)
	args := posted("sub-abc")
	args["companyName"] = "  Example Co "
	kind, receipt := receiptOf(t)(providerOn(f).submitApplication(asTheOwner(), args, 0))
	w := f.only(t, "createApplicationRow")
	want := map[string]any{"applicationId": "sub-abc", "ownerUserId": theOwner, "storeId": theStore, "siteId": theSite,
		"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "ada@example.test",
		"accountId": theAccount, "source": SourceStorefront, "submittedAt": "2026-12-15T09:30:00.123456789Z"}
	if !reflect.DeepEqual(w.args, want) {
		t.Fatalf("wrote %v, want %v", w.args, want)
	}
	if kind != "wholesale:application:accepted" || !reflect.DeepEqual(receipt, map[string]any{"applicationId": "sub-abc", "storeId": theStore, "companyName": "Example Co"}) {
		t.Fatalf("answered %s %v", kind, receipt)
	}
}

// A call that reaches the builtin with no submission id is not the shopper
// surface's, and is refused rather than written at an id nobody can name.
func TestASubmissionWithNoSubmissionIdIsRefused(t *testing.T) {
	for _, id := range []any{nil, "  "} {
		f := open(t)
		args := posted("")
		if id == nil {
			delete(args, "submissionId")
		} else {
			args["submissionId"] = id
		}
		_, err := providerOn(f).submitApplication(asTheOwner(), args, 0)
		failed(t, fmt.Sprintf("submissionId %v", id), err, "submissionId is required")
		f.noWrite(t, "no submission id")
	}
}

// A call with no actor has no owner to write the application as.
func TestASubmissionWithNoActorIsRefused(t *testing.T) {
	f := open(t)
	_, err := providerOn(f).submitApplication(context.Background(), posted("sub-1"), 0)
	failed(t, "no actor", err, "this call carries no actor")
	f.noWrite(t, "no actor")
}

// A submission at an id already written is the same post again: the caller
// who can read the application is answered its id and nothing is written. A
// caller who cannot read it is told only that the id is taken.
func TestARepeatedSubmissionAnswersItsIdAndWritesNothing(t *testing.T) {
	taken := map[string]any{"id": "v1:wholesale:application:sub-abc", "storeId": theStore, "ownerUserId": theOwner}
	f := open(t)
	f.answer(t, "applicationById", applicationArgs("sub-abc"), taken)
	kind, receipt := receiptOf(t)(providerOn(f).submitApplication(asTheOwner(), posted("sub-abc"), 0))
	if kind != "wholesale:application:accepted" || !reflect.DeepEqual(receipt, map[string]any{"applicationId": "sub-abc", "storeId": theStore, "existing": true}) {
		t.Fatalf("a repeated submission answered %s %v", kind, receipt)
	}
	f.noWrite(t, "a repeated submission")

	unreadable := open(t)
	unreadable.answer(t, "applicationById", applicationArgs("sub-abc"), taken)
	unreadable.answer(t, "applicationById", applicationArgs("sub-abc"))
	_, err := providerOn(unreadable).submitApplication(asTheOwner(), posted("sub-abc"), 0)
	failed(t, "an id the caller cannot read", err, `application id "sub-abc" is already taken`)
	unreadable.noWrite(t, "an id the caller cannot read")
}

// A new application is fenced on its row being absent, so two submissions at
// one id cannot both land. The one that loses, whether its write meets the
// fence or the guard, is answered as a taken id.
func TestANewApplicationIsFencedOnRowAbsent(t *testing.T) {
	f := open(t)
	if _, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-new"), 0); err != nil {
		t.Fatal(err)
	}
	if !memql.HasRowVersionFence(f.only(t, "createApplicationRow").ctx, applicationConcept, "sub-new") {
		t.Fatal("the new application was written with no row-absent fence")
	}

	won := map[string]any{"id": "v1:wholesale:application:sub-new", "storeId": theStore}
	for name, lost := range map[string]error{
		"the fence":            fmt.Errorf("write: %w", memql.ErrRowVersionChanged),
		"the fence, flattened": errors.New("step failed: " + memql.ErrRowVersionChanged.Error()),
		"the guard":            fmt.Errorf("%s: write refused by the concept's guard: %w", applicationConcept, errWrittenOnce),
		"the guard, flattened": errors.New("refused: " + errWrittenOnce.Error()),
	} {
		f := open(t)
		f.answer(t, "applicationById", applicationArgs("sub-new"))
		f.answer(t, "applicationById", applicationArgs("sub-new"), won)
		f.writeErr = lost
		kind, receipt := receiptOf(t)(providerOn(f).submitApplication(asTheOwner(), posted("sub-new"), 0))
		if kind != "wholesale:application:accepted" || receipt["existing"] != true || receipt["applicationId"] != "sub-new" {
			t.Fatalf("%s: the loser answered %s %v, want the taken id's answer", name, kind, receipt)
		}
	}

	broken := open(t)
	broken.writeErr = errors.New("the connection was reset")
	if _, err := providerOn(broken).submitApplication(asTheOwner(), posted("sub-new"), 0); err == nil || err.Error() != "the connection was reset" {
		t.Fatalf("a write that failed for another reason answered %v", err)
	}
}

// The written owner is the caller in canonical form, whatever form the actor
// carried it in, as every owner the app writes.
func TestASubmissionWritesItsOwnerInCanonicalForm(t *testing.T) {
	f := open(t)
	if _, err := providerOn(f).submitApplication(auth.ContextWithUserActor(context.Background(), "owner-1"), posted("sub-1"), 0); err != nil {
		t.Fatal(err)
	}
	if got := f.only(t, "createApplicationRow").args["ownerUserId"]; got != theOwner {
		t.Fatalf("ownerUserId = %v, want %s", got, theOwner)
	}
}

// A person's id is made canonical, and nothing else is turned into one.
func TestUserRefLeavesAnIdOfAnotherKindAlone(t *testing.T) {
	for in, want := range map[string]string{
		"owner-1":                        theOwner,
		" owner-1 ":                      theOwner,
		theOwner:                         theOwner,
		"system:wholesale:checks":        "system:wholesale:checks",
		"v1:wholesale:application:app-1": "v1:wholesale:application:app-1",
		"":                               "",
	} {
		if got := userRef(in); got != want {
			t.Errorf("userRef(%q) = %q, want %q", in, got, want)
		}
	}
}

// An application's account is its site's, written in canonical form whatever
// form the site and the stamp hold it in; a site serving the store through
// its preview binding takes applications for that store.
func TestTheAccountOfAnApplicationIsItsSites(t *testing.T) {
	for name, c := range map[string]struct {
		siteAccount, stamped, store, binding string
	}{
		"the site holds it bare":       {"self", theAccount, theStore, "binding"},
		"the stamp is bare":            {theAccount, "self", theStore, "binding"},
		"a preview binding serves too": {theAccount, theAccount, "store-dev", "previewBinding"},
	} {
		f := newEngine()
		settings := openSettings()
		settings["storeId"] = c.store
		f.answer(t, "wholesaleSettingsById", settingsOf(c.store), settings)
		f.answer(t, "siteById", siteArgs(theSite), map[string]any{"id": "v1:deployables:site:" + theSite, "ownerUserId": theOwner,
			"accountId": c.siteAccount, c.binding: map[string]any{"storeId": c.store}})
		args := posted("sub-1")
		args["accountId"], args["storeId"] = c.stamped, c.store
		if _, err := providerOn(f).submitApplication(asTheOwner(), args, 0); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := f.only(t, "createApplicationRow").args; got["accountId"] != theAccount || got["storeId"] != c.store {
			t.Fatalf("%s: written for account %v and store %v", name, got["accountId"], got["storeId"])
		}
	}
}

// ---------------------------------------------------------------------------
// One open application per address
// ---------------------------------------------------------------------------

func TestTheSameAddressIsTrimmedAndLowerCasedAndEmptyMatchesNothing(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{" A@B.test ", "a@b.TEST", true},
		{"a@b.test", "a@c.test", false},
		{"", "", false},
		{" ", "", false},
	} {
		if got := sameAddress(c.a, c.b); got != c.same {
			t.Errorf("sameAddress(%q, %q) = %v, want %v", c.a, c.b, got, c.same)
		}
	}
}

// A post from an address with an application on the store, in any case and
// with any spaces, writes nothing and is answered as an accepted post, so
// nobody posting the form learns who has applied.
func TestAPostFromAnAddressWithAnOpenApplicationWritesNothing(t *testing.T) {
	f := open(t)
	f.answer(t, "applicationsOfAddress", from(theStore, "buyer@example.test"),
		map[string]any{"id": "v1:wholesale:application:app-open", "storeId": theStore, "applicantEmail": "Buyer@Example.test"})
	args := posted("sub-2")
	args["applicantEmail"] = "  buyer@example.TEST "
	kind, receipt := receiptOf(t)(providerOn(f).submitApplication(asTheOwner(), args, 0))
	if kind != "wholesale:application:accepted" || !reflect.DeepEqual(receipt, map[string]any{"applicationId": "sub-2", "storeId": theStore, "companyName": "Example Co"}) {
		t.Fatalf("answered %s %v, want the accepted receipt", kind, receipt)
	}
	f.noWrite(t, "a post from an address with an open application")
}

// The post written and the post not written are answered with the same kind
// of receipt, carrying the same fields.
func TestTheBuiltinAnswersARepeatAsItAnswersAnAcceptedSubmission(t *testing.T) {
	f := open(t)
	p := providerOn(f)
	firstKind, first := receiptOf(t)(p.submitApplication(asTheOwner(), posted("sub-first"), 0))
	f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"),
		map[string]any{"id": "v1:wholesale:application:sub-first", "storeId": theStore, "applicantEmail": "ada@example.test"})
	repeatArgs := posted("sub-repeat")
	repeatArgs["applicantEmail"] = "ADA@example.test"
	repeatKind, repeat := receiptOf(t)(p.submitApplication(asTheOwner(), repeatArgs, 0))
	want := func(id string) map[string]any {
		return map[string]any{"applicationId": id, "storeId": theStore, "companyName": "Example Co"}
	}
	if firstKind != "wholesale:application:accepted" || repeatKind != firstKind {
		t.Fatalf("the receipts are %s and %s, want both wholesale:application:accepted", firstKind, repeatKind)
	}
	if !reflect.DeepEqual(first, want("sub-first")) || !reflect.DeepEqual(repeat, want("sub-repeat")) {
		t.Fatalf("answered %v and %v", first, repeat)
	}
	if got := f.only(t, "createApplicationRow").args["applicationId"]; got != "sub-first" {
		t.Fatalf("wrote %v, want only the first post", got)
	}
}

// Only this store's applications of the post's own address are read, however
// many others there are. Another store's block nothing here, and nor would
// another address's.
func TestAPostReadsTheApplicationsOfItsOwnAddressAlone(t *testing.T) {
	f := open(t)
	f.answer(t, "applicationsOfAddress", from("store-other", "ada@example.test"),
		map[string]any{"id": "v1:wholesale:application:app-other", "storeId": "store-other", "applicantEmail": "ada@example.test"})
	f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"),
		map[string]any{"id": "v1:wholesale:application:app-longer", "storeId": theStore, "applicantEmail": "granada@example.test"})
	if _, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0); err != nil {
		t.Fatal(err)
	}
	f.only(t, "createApplicationRow")
	if reads := f.reads("applicationsOfAddress"); len(reads) != 1 || reads[0].stmt != rendered(t, "query applicationsOfAddress", from(theStore, "ada@example.test")) {
		t.Fatalf("the check read %v", reads)
	}
	if all := f.reads("applicationsForStore"); len(all) != 0 {
		t.Fatalf("a post read the store's applications: %s", all[0].stmt)
	}
}

// The post that is not written leaves one line for the store's people, naming
// the store and the open application and never the address.
func TestANotWrittenPostLeavesALineForTheStaffAndNoAddress(t *testing.T) {
	f := open(t)
	f.answer(t, "applicationsOfAddress", from(theStore, "buyer@example.test"),
		map[string]any{"id": "v1:wholesale:application:app-open", "storeId": theStore, "applicantEmail": "buyer@example.test"})
	var out bytes.Buffer
	p := providerOn(f)
	p.logger = slog.New(slog.NewJSONHandler(&out, nil))
	args := posted("sub-2")
	args["applicantEmail"] = "Buyer@Example.test"
	if _, err := p.submitApplication(asTheOwner(), args, 0); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("the log holds %d lines, want one:\n%s", len(lines), out.String())
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line["msg"] != OpenApplicationNotWrittenLine || line["component"] != "wholesale" || line["storeId"] != theStore || line["openApplicationId"] != "app-open" {
		t.Fatalf("the line is %v", line)
	}
	if strings.Contains(strings.ToLower(lines[0]), "buyer@example.test") {
		t.Fatalf("the line names the address: %s", lines[0])
	}
}

// The check reads every page of the address's applications: an open one on the
// second page is found, after the rejected ones of the first.
func TestTheDuplicateCheckReadsEveryPage(t *testing.T) {
	f := open(t)
	first := make([]map[string]any, 3)
	for i := range first {
		id := fmt.Sprintf("app-%d", i)
		first[i] = map[string]any{"id": applicationConcept + ":" + id, "storeId": theStore, "siteId": theSite, "accountId": theAccount,
			"applicantEmail": "ada@example.test"}
		f.decided(t, id, "reject")
	}
	f.answerPage(t, "applicationsOfAddress", from(theStore, "ada@example.test"), "c1", first...)
	f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"),
		map[string]any{"id": "v1:wholesale:application:app-late", "storeId": theStore, "applicantEmail": "ada@example.test"})
	if _, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0); err != nil {
		t.Fatal(err)
	}
	f.noWrite(t, "an open application on the second page")
	reads := f.reads("applicationsOfAddress")
	if len(reads) != 2 {
		t.Fatalf("the check read %d pages, want 2", len(reads))
	}
	// The engine exports no reader of the cursor a context carries, so the
	// context's own description is where it shows.
	if !strings.Contains(fmt.Sprint(reads[1].ctx), "inboundCursorKey, c1)") {
		t.Fatalf("the second page was read without the first page's cursor: %v", reads[1].ctx)
	}
}

// growingEngine is a store whose written applications are found by the next
// read of them. Each such read waits a moment for a second one beside it, so
// two posts that do not take turns both read before either writes.
type growingEngine struct {
	*fakeEngine
	t      *testing.T
	mu     sync.Mutex
	rows   []any
	beside chan struct{}
}

func (e *growingEngine) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	switch {
	case strings.HasPrefix(stmt, "query applicationsOfAddress("):
		e.mu.Lock()
		found := memql.NewResultWithOutput(slices.Clone(e.rows))
		e.mu.Unlock()
		select {
		case e.beside <- struct{}{}:
		case <-e.beside:
		case <-time.After(100 * time.Millisecond):
		}
		return found, nil
	case strings.HasPrefix(stmt, "mutation createApplicationRow("):
		node, err := parser.ParseExpression(stmt)
		if err != nil {
			e.t.Error(err)
			return nil, err
		}
		args := node.(*parser.FunctionCallExpr).Args
		e.mu.Lock()
		e.rows = append(e.rows, map[string]any{"id": applicationConcept + ":" + args["applicationId"].(string),
			"storeId": theStore, "siteId": theSite, "accountId": theAccount, "applicantEmail": args["applicantEmail"]})
		e.mu.Unlock()
	}
	return e.fakeEngine.Execute(ctx, stmt)
}

// Two posts of one address at the same moment, on two nodes, write one
// application, and both are answered as an accepted post.
func TestTwoPostsOfOneAddressAtTheSameMomentWriteOneApplication(t *testing.T) {
	e := &growingEngine{fakeEngine: open(t), t: t, beside: make(chan struct{})}
	pool := &gates{}
	type answer struct {
		nodes []memorynodes.MemoryNode
		err   error
	}
	answers := make(chan answer, 2)
	for i, address := range []string{"ada@example.test", " Ada@Example.TEST"} {
		args := posted(fmt.Sprintf("sub-%d", i))
		args["applicantEmail"] = address
		p := &Provider{engine: e, hold: pool.hold, now: func() time.Time { return testNow }}
		go func() {
			nodes, err := p.submitApplication(asTheOwner(), args, 0)
			answers <- answer{nodes, err}
		}()
	}
	for range 2 {
		got := <-answers
		kind, receipt := receiptOf(t)(got.nodes, got.err)
		if kind != "wholesale:application:accepted" || receipt["companyName"] != "Example Co" || receipt["existing"] != nil {
			t.Errorf("answered %s %v, want the accepted receipt", kind, receipt)
		}
	}
	e.only(t, "createApplicationRow")
	if pool.open != 0 {
		t.Errorf("%d locks were not given back", pool.open)
	}
}

// The lock a post takes is of its store and its address as they are compared,
// and does not name the address: a refusal of a lock can name its key.
func TestAPostLocksItsStoreAndItsAddress(t *testing.T) {
	lockOf := func(store, address string) string {
		f := newEngine()
		settings, site := openSettings(), aSite()
		settings["storeId"], site["binding"] = store, map[string]any{"storeId": store}
		f.answer(t, "wholesaleSettingsById", settingsOf(store), settings)
		f.answer(t, "siteById", siteArgs(theSite), site)
		pool := &gates{}
		p := providerOn(f)
		p.hold = pool.hold
		args := posted("sub-1")
		args["storeId"], args["applicantEmail"] = store, address
		if _, err := p.submitApplication(asTheOwner(), args, 0); err != nil {
			t.Fatal(err)
		}
		if len(pool.taken) != 1 || pool.open != 0 {
			t.Fatalf("a post took %d locks and kept %d, want one, given back", len(pool.taken), pool.open)
		}
		return pool.taken[0].stmt
	}
	key := lockOf(theStore, "ada@example.test")
	if again := lockOf(theStore, "  ADA@Example.test "); again != key {
		t.Errorf("one address locks %q and %q", key, again)
	}
	if other := lockOf(theStore, "bob@example.test"); other == key {
		t.Errorf("two addresses share the lock %q", key)
	}
	if other := lockOf("store-other", "ada@example.test"); other == key {
		t.Errorf("two stores share the lock %q", key)
	}
	if strings.Contains(strings.ToLower(key), "ada") {
		t.Errorf("the lock %q names the address", key)
	}
}

// A post that cannot have its lock in time, or whose lock was lost before its
// write, writes nothing, and the surface can tell the two from a failure.
func TestAPostWithoutItsLockWritesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		pool *gates
		err  error
	}{
		"busy": {&gates{busy: fmt.Errorf("%w: the key is held", memql.ErrWriteGateBusy)}, memql.ErrWriteGateBusy},
		"lost": {&gates{lost: memql.ErrWriteGateLost}, memql.ErrWriteGateLost},
	} {
		f := open(t)
		p := providerOn(f)
		p.hold = c.pool.hold
		_, err := p.submitApplication(asTheOwner(), posted("sub-1"), 0)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: answered %v, want %v", name, err, c.err)
		}
		f.noWrite(t, name)
		if c.pool.open != 0 {
			t.Errorf("%s: %d locks were not given back", name, c.pool.open)
		}
	}
}

// leavingEngine ends the visitor's request while their address's applications
// are read.
type leavingEngine struct {
	*fakeEngine
	leave context.CancelFunc
}

func (e leavingEngine) Execute(ctx context.Context, stmt string) (*memql.ExecuteResult, error) {
	if strings.HasPrefix(stmt, "query applicationsOfAddress(") {
		e.leave()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.fakeEngine.Execute(ctx, stmt)
}

// A visitor who leaves while their post is under its lock does not cut it
// short: a write cut halfway may still be committed after the lock is given
// back. One who left before it takes no lock.
func TestAVisitorWhoLeavesDoesNotCutAPostShort(t *testing.T) {
	f, pool := open(t), &gates{}
	ctx, leave := context.WithCancel(asTheOwner())
	p := &Provider{engine: leavingEngine{f, leave}, hold: pool.hold, now: func() time.Time { return testNow }}
	if _, err := p.submitApplication(ctx, posted("sub-1"), 0); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("the visitor did not leave")
	}
	if _, bounded := f.only(t, "createApplicationRow").ctx.Deadline(); !bounded {
		t.Error("the write may run for ever under its lock")
	}
	if len(pool.taken) != 1 || pool.taken[0].ctx.Err() != nil || pool.open != 0 {
		t.Errorf("the post took %d locks and kept %d; the lock's context ended with %v", len(pool.taken), pool.open, pool.taken[0].ctx.Err())
	}

	gone, unused := open(t), &gates{}
	left, end := context.WithCancel(asTheOwner())
	end()
	late := providerOn(gone)
	late.hold = unused.hold
	if _, err := late.submitApplication(left, posted("sub-2"), 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("a post whose visitor had left answered %v", err)
	}
	gone.noWrite(t, "a post whose visitor had left")
	if len(unused.taken) != 0 {
		t.Error("a post whose visitor had left took a lock")
	}
}

// decided answers an application's decision log with these transitions.
func (f *fakeEngine) decided(t *testing.T, application string, transitions ...string) {
	t.Helper()
	for i, transition := range transitions {
		id := decisions.Key(application, i)
		f.answer(t, "applicationDecisionById", map[string]any{"decisionId": id}, map[string]any{
			"id": decisions.Concept + ":" + id, "applicationId": application, "siteId": theSite, "storeId": theStore,
			"accountId": theAccount, "transition": transition, "decidedAt": "2026-12-14T10:00:00Z"})
	}
}

// An address whose applications the store's people all ended, by rejecting
// them or by revoking an approval, may apply again. One that is undecided or
// approved keeps its address's posts from being written.
func TestAnAddressTheStoreTurnedDownMayApplyAgain(t *testing.T) {
	for name, c := range map[string]struct {
		logs    [][]string // each earlier application's decisions
		written bool
	}{
		"undecided":                         {[][]string{{}}, false},
		"approved":                          {[][]string{{"approve"}}, false},
		"approved, with access":             {[][]string{{"approve", "grantVerified"}}, false},
		"rejected":                          {[][]string{{"reject"}}, true},
		"revoked":                           {[][]string{{"approve", "grantVerified", "revoke"}}, true},
		"revoked, access gone":              {[][]string{{"approve", "revoke", "removalVerified"}}, true},
		"rejected, then a new one":          {[][]string{{}, {"reject"}}, false},
		"approved, after an older rejected": {[][]string{{"reject"}, {"approve"}}, false},
		"rejected twice":                    {[][]string{{"reject"}, {"reject"}}, true},
	} {
		f := open(t)
		var apps []map[string]any
		for i, log := range c.logs {
			id := fmt.Sprintf("app-%d", i)
			apps = append(apps, map[string]any{"id": applicationConcept + ":" + id, "storeId": theStore, "siteId": theSite,
				"accountId": theAccount, "applicantEmail": "Ada@example.test"})
			f.decided(t, id, log...)
		}
		f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"), apps...)
		kind, receipt := receiptOf(t)(providerOn(f).submitApplication(asTheOwner(), posted("sub-again"), 0))
		if kind != "wholesale:application:accepted" || !reflect.DeepEqual(receipt, map[string]any{"applicationId": "sub-again", "storeId": theStore, "companyName": "Example Co"}) {
			t.Errorf("%s: answered %s %v, want the accepted receipt", name, kind, receipt)
		}
		if got := len(f.writes(t)) == 1; got != c.written {
			t.Errorf("%s: written %v, want %v", name, got, c.written)
		}
		for _, read := range f.reads("applicationDecisionById") {
			if actorOf(read.ctx) != "system:"+checksActor || !memql.FreshReadFromContext(read.ctx) {
				t.Errorf("%s: a decision was read as %q, fresh %v", name, actorOf(read.ctx), memql.FreshReadFromContext(read.ctx))
			}
		}
	}
}

// A decision log that cannot be read, or that is not the application's own,
// does not say whether the address may apply again: the post is refused, and
// nothing is written.
func TestAPostIsRefusedWhenAnEarlierDecisionCannotBeTrusted(t *testing.T) {
	f := open(t)
	f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"), map[string]any{"id": applicationConcept + ":app-1", "storeId": theStore,
		"siteId": theSite, "accountId": theAccount, "applicantEmail": "ada@example.test"})
	id := decisions.Key("app-1", 0)
	f.answer(t, "applicationDecisionById", map[string]any{"decisionId": id}, map[string]any{"id": decisions.Concept + ":" + id,
		"applicationId": "app-1", "siteId": "another-site", "storeId": theStore, "accountId": theAccount,
		"transition": "reject", "decidedAt": "2026-12-14T10:00:00Z"})
	_, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0)
	failed(t, "a decision of another site", err, "invalid decision scope")
	f.noWrite(t, "a decision of another site")
}

// Details the store does not declare are refused alike whether or not the
// address has applied, so the refusal does not say which.
func TestBrokenDetailsAreRefusedAlikeForAnAddressThatApplied(t *testing.T) {
	refusalOf := func(applied bool) string {
		f := open(t)
		if applied {
			f.answer(t, "applicationsOfAddress", from(theStore, "ada@example.test"),
				map[string]any{"id": applicationConcept + ":app-1", "storeId": theStore, "applicantEmail": "ada@example.test"})
		}
		_, err := providerOn(f).submitApplication(asTheOwner(), withDetails("sub-1", map[string]any{"rogue": "x"}), 0)
		failed(t, fmt.Sprintf("applied %v", applied), err, `declares no field "rogue"`)
		f.noWrite(t, "broken details")
		return err.Error()
	}
	if applied, not := refusalOf(true), refusalOf(false); applied != not {
		t.Fatalf("refused with %q and %q", applied, not)
	}
}

// The app's changes take their locks on the gate pool, so a plug-in context
// without one is refused when the plug-in is built.
func TestThePluginRefusesAContextWithNoGatePool(t *testing.T) {
	for _, p := range memql.RegisteredPlugins() {
		if p.Name != Domain {
			continue
		}
		provider, err := p.Factory(memql.PluginContext{})
		if err == nil || provider != nil || !strings.Contains(err.Error(), "GateDB") {
			t.Fatalf("the plug-in without a gate pool answered %v, %v, want a refusal naming GateDB", provider, err)
		}
		return
	}
	t.Fatal("the plug-in is not registered")
}

// ---------------------------------------------------------------------------
// What a refusal says, and who reads and writes
// ---------------------------------------------------------------------------

// No refusal carries a posted value back.
func TestNoRefusalCarriesAPostedValue(t *testing.T) {
	values := []string{"posted-company-7f3a", "posted-name-7f3a", "posted-mail-7f3a@example.test"}
	post := func(submission string) map[string]any {
		args := posted(submission)
		args["companyName"], args["applicantName"], args["applicantEmail"] = values[0], values[1], values[2]
		return args
	}
	type refusal struct {
		engine func() *fakeEngine
		ctx    context.Context
		args   map[string]any
	}
	untouched := func() *fakeEngine { return open(t) }
	cases := map[string]refusal{
		"absent settings":  {newEngine, asTheOwner(), post("sub-1")},
		"no submission id": {untouched, asTheOwner(), func() map[string]any { a := post(""); delete(a, "submissionId"); return a }()},
		"no actor":         {untouched, context.Background(), post("sub-1")},
		"another account":  {untouched, asTheOwner(), func() map[string]any { a := post("sub-1"); a["accountId"] = "client-b"; return a }()},
		"a long company": {untouched, asTheOwner(), func() map[string]any {
			a := post("sub-1")
			a["companyName"] = values[0] + strings.Repeat("x", 200)
			return a
		}()},
		"a malformed address": {untouched, asTheOwner(), func() map[string]any { a := post("sub-1"); a["applicantEmail"] = "posted-mail-7f3a"; return a }()},
		"a missing name":      {untouched, asTheOwner(), func() map[string]any { a := post("sub-1"); delete(a, "applicantName"); return a }()},
		"a taken id the caller cannot read": {func() *fakeEngine {
			f := open(t)
			f.answer(t, "applicationById", applicationArgs("sub-1"), map[string]any{"id": "v1:wholesale:application:sub-1"})
			f.answer(t, "applicationById", applicationArgs("sub-1"))
			return f
		}, asTheOwner(), post("sub-1")},
	}
	for name, c := range cases {
		_, err := providerOn(c.engine()).submitApplication(c.ctx, c.args, 0)
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		for _, v := range append(values, "posted-mail-7f3a") {
			if strings.Contains(err.Error(), v) {
				t.Errorf("%s: the refusal %q carries the posted %q", name, err, v)
			}
		}
	}
}

// On a person's own call the checks read as the app's own system actor, which
// sees every row and answers only yes or no: the site, whether its organization
// is active, whether the id is taken, and whether the address has an
// application. The settings are read as the caller, and the row is written as
// the caller, at internal origin, under the app's permit. Every read is fresh.
func TestTheChecksRunAsTheSystemAndTheWriteAsTheCaller(t *testing.T) {
	f := open(t)
	if _, err := providerOn(f).submitApplication(asTheOwner(), posted("sub-1"), 0); err != nil {
		t.Fatal(err)
	}
	asked := map[string]bool{}
	for _, c := range f.calls {
		name, isRead := strings.CutPrefix(c.stmt, "query ")
		if !isRead {
			continue
		}
		name, _, _ = strings.Cut(name, "(")
		asked[name] = true
		want := "system:wholesale:checks"
		if name == "wholesaleSettingsById" {
			want = theOwner
		}
		if got := actorOf(c.ctx); got != want {
			t.Errorf("%s read as %q, want %q", name, got, want)
		}
		if !memql.FreshReadFromContext(c.ctx) {
			t.Errorf("%s was not read fresh", name)
		}
	}
	for _, q := range []string{"siteById", "clientAccountById", "applicationById", "applicationsOfAddress", "wholesaleSettingsById"} {
		if !asked[q] {
			t.Errorf("%s was never read", q)
		}
	}
	w := f.only(t, "createApplicationRow")
	got, _ := w.ctx.Value(permitKey{}).(permit)
	if actorOf(w.ctx) != theOwner || !auth.OriginFromContext(w.ctx).IsInternal() ||
		got != (permit{mutation: "createApplicationRow", concept: applicationConcept, id: "sub-1"}) {
		t.Fatalf("written as %q, internal %v, permit %+v", actorOf(w.ctx), auth.OriginFromContext(w.ctx).IsInternal(), got)
	}
}

// The form a visitor posts is declared with the three fields, their bounds,
// its two pages and its one refusal, hands the builtin the site's account,
// and takes the fields its store declares from the store's resolver.
func TestTheApplicationFormIsDeclared(t *testing.T) {
	form, ok := shopper.FormFor("wholesale", "application")
	if !ok {
		t.Fatal("the application form is not declared")
	}
	// A description is documentation, not the declaration under test.
	form.Description = ""
	form.Fields = slices.Clone(form.Fields)
	for i := range form.Fields {
		form.Fields[i].Description = ""
	}
	// The resolver is a func, which DeepEqual equals only when both are nil;
	// the store's fields it answers are TestTheResolverAnswersTheStoresDeclaration's.
	if form.ExtraFields == nil {
		t.Fatal("the form takes no fields its store declares")
	}
	form.ExtraFields = nil
	want := shopper.Form{
		App: "wholesale", Name: "application", Construct: "wholesaleSubmitApplication", Kind: shopper.KindBuiltin,
		Fields: []shopper.Field{
			{Name: "companyName", Required: true, MaxLength: 200},
			{Name: "applicantName", Required: true, MaxLength: 120},
			{Name: "applicantEmail", Required: true, MaxLength: 320, Format: shopper.FormatEmail},
		},
		RedirectOK: "/wholesale/thank-you", RedirectError: "/wholesale/problem",
		Refusals: []string{"applications_closed"}, AcceptsAccount: true,
	}
	if !reflect.DeepEqual(form, want) {
		t.Fatalf("the form is declared as\n%+v\nwant\n%+v", form, want)
	}
}
