package campaigns

// signup_fakes_test.go -- an in-memory engine and an in-process gate for the
// tests of a person's sign-up (campaignSubscribe), which need what the live
// lane cannot reach inside a node: a read held mid-flight, a lock ended under
// its holder, a write that fails once.
//
// C2's fakes do not cover a sign-up. fakeEngine and savingEngine answer and
// keep rows but note no lock; holdLog and lockingGates (template_test.go) take
// one key a call, never give up waiting and never end a hold. A sign-up's hold
// takes two keys at once, waits at most the Engine's six seconds, lives as
// long as the context it was taken on, and is asked before each write whether
// its locks are still held: fakeGate does all four, and signupEngine notes at
// each statement the keys fakeGate held then.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
	"github.com/MemQL/OS/deployables/shopper"
)

// signupNow is the sign-up's clock in these tests.
var signupNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// fakeGate stands in for the gate pool: each key is held by one hold at a
// time, and a hold takes its keys in the order given, waiting for each until
// its wait is over, when it answers memql.ErrWriteGateBusy as
// memql.AcquireGateHold does. As there, a hold's transaction lives as long as
// the context it was taken on: when that context ends, its keys are free.
// end ends a hold's session the way the server ends one. Every ask, take,
// busy answer, release and end is logged.
type fakeGate struct {
	// wait is how long a hold waits for its keys; zero is the Engine's six
	// seconds.
	wait time.Duration

	mu     sync.Mutex
	owners map[string]*fakeGateHold // the hold of each key held now
	freed  chan struct{}            // closed when a key is given back
	log    []string
}

// fakeGateHold is one hold of a fakeGate.
type fakeGateHold struct {
	gate     *fakeGate
	keys     []string
	lost     bool // its session was ended; under gate.mu
	once     sync.Once
	released chan struct{} // closed by Release
}

func (g *fakeGate) hold(ctx context.Context, keys ...string) (gateHold, error) {
	wait := g.wait
	if wait <= 0 {
		wait = 6 * time.Second
	}
	deadline := time.Now().Add(wait)
	h := &fakeGateHold{gate: g, keys: slices.Clone(keys), released: make(chan struct{})}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.owners == nil {
		g.owners = map[string]*fakeGateHold{}
	}
	g.log = append(g.log, "ask "+strings.Join(keys, " "))
	for i, key := range keys {
		for g.owners[key] != nil {
			left := time.Until(deadline)
			if left <= 0 || ctx.Err() != nil {
				g.giveBack(h, keys[:i])
				g.log = append(g.log, "busy "+strings.Join(keys, " "))
				return nil, fmt.Errorf("%w: %s is held", memql.ErrWriteGateBusy, key)
			}
			if g.freed == nil {
				g.freed = make(chan struct{})
			}
			freed := g.freed
			g.mu.Unlock()
			timer := time.NewTimer(left)
			select {
			case <-freed:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
			g.mu.Lock()
		}
		g.owners[key] = h
	}
	g.log = append(g.log, "take "+strings.Join(keys, " "))
	if done := ctx.Done(); done != nil {
		go func() {
			select {
			case <-done:
				g.endHold(h, "its context ended")
			case <-h.released:
			}
		}()
	}
	return h, nil
}

// giveBack frees those of keys h holds, and wakes whoever waits for a key. Its
// caller holds g.mu.
func (g *fakeGate) giveBack(h *fakeGateHold, keys []string) {
	for _, key := range keys {
		if g.owners[key] == h {
			delete(g.owners, key)
		}
	}
	if g.freed != nil {
		close(g.freed)
		g.freed = nil
	}
}

func (h *fakeGateHold) Release() {
	h.once.Do(func() {
		h.gate.mu.Lock()
		defer h.gate.mu.Unlock()
		h.gate.giveBack(h, h.keys)
		h.gate.log = append(h.gate.log, "release "+strings.Join(h.keys, " "))
		close(h.released)
	})
}

// Verify answers as memql.GateHold's does: the end of the caller's context,
// and memql.ErrWriteGateLost once the hold's session was ended.
func (h *fakeGateHold) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h.gate.mu.Lock()
	defer h.gate.mu.Unlock()
	if h.lost {
		return memql.ErrWriteGateLost
	}
	return nil
}

// end ends the session of the hold that has key, as the server ends one for a
// reason of its own, telling the holder nothing: the hold's keys are free,
// and its Verify answers memql.ErrWriteGateLost.
func (g *fakeGate) end(key string) {
	g.mu.Lock()
	h := g.owners[key]
	g.mu.Unlock()
	if h != nil {
		g.endHold(h, key)
	}
}

// endHold ends h's session, unless it was released: its keys are free, and
// its Verify answers memql.ErrWriteGateLost.
func (g *fakeGate) endHold(h *fakeGateHold, why string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-h.released:
		return
	default:
	}
	if h.lost {
		return
	}
	h.lost = true
	g.giveBack(h, h.keys)
	g.log = append(g.log, "end "+why)
}

// held is the keys held now, sorted.
func (g *fakeGate) held() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Sorted(maps.Keys(g.owners))
}

// events is every ask, take, busy answer, release and end, in order.
func (g *fakeGate) events() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.log)
}

// signupStatement is one statement a signupEngine was given, read back, and
// what it ran as.
type signupStatement struct {
	ctx        context.Context
	statement  string
	kind, name string
	args       map[string]any
	held       []string // the keys the gate held as it ran, sorted
	user       string   // the actor's user id
	synthetic  bool     // the actor is the instance
	account    string   // the account the call stated
	internal   bool     // its origin was internal
}

// signupEngine is the engine behind a sign-up's Store, in memory. It answers
// the reads a sign-up makes from the rows it holds -- each site and its
// binding, the organizations, the audiences and their members, the two
// do-not-mail lists, the runs of each person's journeys -- and keeps the rows
// the sign-up writes
// (consent grants, recipients, sign-ups, a membership started again), which it
// then answers too. A test can answer a statement by prefix instead,
// make the next one fail, hold the next one until released, or run a hook
// after one succeeds. Each statement is recorded with the keys its gate held
// then, the actor's user id, the account the call stated, and whether its
// origin was internal. A statement on a context that has ended runs nothing.
type signupEngine struct {
	gate *fakeGate // nil records no keys

	mu        sync.Mutex
	sites     map[string]map[string]any // siteById, by bare site id
	bindings  map[string]map[string]any // newsletterForSite, by bare site id
	accounts  map[string]map[string]any // clientAccountById, by bare account id
	audiences map[string]map[string]any // audienceById, by bare audience id
	members   []map[string]any          // every recipient, as recipientFull, oldest first
	shared    map[string]map[string]any // the list every organization shares, by digest
	optOuts   map[string]map[string]any // the organizations' opt-outs, by suppression id
	consents  map[string]map[string]any // by bare event id
	signups   map[string]map[string]any // by bare sign-up id
	enrolled  []map[string]any          // every journey run, as journeyEnrollmentFull, oldest first
	answers   map[string]fakeAnswer
	failures  map[string]error
	blocks    map[string]*signupBlock
	hooks     map[string][]func(context.Context, string)
	ran       []signupStatement
}

// signupBlock holds one statement until it is released or its context ends.
type signupBlock struct{ entered, release chan struct{} }

// newSignupEngine knows self, which is active; its site s1, owned by owner-1, its
// switch on and bound to store-1 (newsletterSiteRow); s1's binding to aud-1
// (newsletterBindingRow); the audience aud-1, which asks no confirmation
// (audienceRow); and no one in it. g is the gate whose keys it records.
func newSignupEngine(g *fakeGate) *signupEngine {
	return &signupEngine{
		gate:      g,
		sites:     map[string]map[string]any{"s1": newsletterSiteRow(map[string]any{"shopperForms": true})},
		bindings:  map[string]map[string]any{"s1": newsletterBindingRow(nil)},
		accounts:  map[string]map[string]any{"self": {"id": "v1:accounts:account:self", "name": "Shop", "status": "active"}},
		audiences: map[string]map[string]any{"aud-1": audienceRow("aud-1", "self", nil)},
		shared:    map[string]map[string]any{},
		optOuts:   map[string]map[string]any{},
		consents:  map[string]map[string]any{},
		signups:   map[string]map[string]any{},
		answers:   map[string]fakeAnswer{},
		failures:  map[string]error{},
		blocks:    map[string]*signupBlock{},
		hooks:     map[string][]func(context.Context, string){},
	}
}

func (e *signupEngine) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	kind, name, args := "", "", map[string]any{}
	if strings.Contains(statement, "(") {
		kind, name, args = parseRenderedCall(statement)
	} else {
		kind, name, _ = strings.Cut(statement, " ")
	}
	s := signupStatement{ctx: ctx, statement: statement, kind: kind, name: name, args: args, internal: auth.OriginFromContext(ctx).IsInternal()}
	if e.gate != nil {
		s.held = e.gate.held()
	}
	if ac, ok := auth.AccessFromContext(ctx); ok && ac != nil {
		s.user, s.synthetic = ac.UserId, ac.Synthetic
	}
	s.account, _ = auth.CallAccountFromContext(ctx)
	e.mu.Lock()
	e.ran = append(e.ran, s)
	e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	e.mu.Lock()
	var failure error
	if prefix, ok := signupPrefixOf(statement, e.failures); ok {
		failure = e.failures[prefix]
		delete(e.failures, prefix)
	}
	var block *signupBlock
	if prefix, ok := signupPrefixOf(statement, e.blocks); ok && failure == nil {
		block = e.blocks[prefix]
		delete(e.blocks, prefix)
	}
	e.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if block != nil {
		close(block.entered)
		select {
		case <-block.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	e.mu.Lock()
	answer := e.answerTo(s)
	var hooks []func(context.Context, string)
	for prefix, run := range e.hooks {
		if strings.HasPrefix(statement, prefix) {
			hooks = append(hooks, run...)
		}
	}
	e.mu.Unlock()
	if answer.err != nil {
		return nil, answer.err
	}
	for _, hook := range hooks {
		hook(ctx, statement)
	}
	rows := make([]any, len(answer.rows))
	for i, row := range answer.rows {
		rows[i] = row
	}
	result := memql.NewResultWithOutput(rows)
	if answer.hasMore || answer.cursor != "" {
		result.Meta = &memql.ResultMeta{HasMore: answer.hasMore, Cursor: answer.cursor}
	}
	return result, nil
}

// signupPrefixOf is the longest key of m that statement starts with.
func signupPrefixOf[V any](statement string, m map[string]V) (string, bool) {
	found, longest := false, ""
	for prefix := range m {
		if strings.HasPrefix(statement, prefix) && (!found || len(prefix) > len(longest)) {
			found, longest = true, prefix
		}
	}
	return longest, found
}

// answerTo answers one statement from the rows the engine holds, or from the
// answer a test gave its prefix; a write the engine keeps changes them. Its
// caller holds e.mu.
func (e *signupEngine) answerTo(s signupStatement) fakeAnswer {
	if prefix, ok := signupPrefixOf(s.statement, e.answers); ok {
		return e.answers[prefix]
	}
	one := func(row map[string]any) fakeAnswer {
		if row == nil {
			return fakeAnswer{}
		}
		return fakeAnswer{rows: []map[string]any{maps.Clone(row)}}
	}
	arg := func(key string) string { return bare(str(s.args, key)) }
	switch s.kind + " " + s.name {
	case "query siteById":
		return one(e.sites[arg("siteId")])
	case "query newsletterForSite":
		return one(e.bindings[arg("siteId")])
	case "query clientAccountById":
		return one(e.accounts[arg("accountId")])
	case "query audienceById":
		return one(e.audiences[arg("audienceId")])
	case "query newsletterSignupById":
		return one(e.signups[arg("signupId")])
	case "query newsletterConsentById":
		return one(e.consents[arg("eventId")])
	case "query suppressionByDigest":
		return one(e.shared[str(s.args, "emailDigest")])
	case "query suppressionForOrganization":
		return one(e.optOuts[str(s.args, "suppressionId")])
	case "query recipientInAudienceByDigest":
		var rows []map[string]any
		for _, m := range e.members {
			if bare(str(m, "audienceId")) == arg("audienceId") && str(m, "emailDigest") == str(s.args, "emailDigest") && len(rows) < digestWindow {
				rows = append(rows, maps.Clone(m))
			}
		}
		return fakeAnswer{rows: rows}
	case "query audienceRosterSize":
		n := 0
		for _, m := range e.members {
			if bare(str(m, "audienceId")) == arg("audienceId") {
				n++
			}
		}
		return fakeAnswer{rows: []map[string]any{{"count": n}}}
	case "query recipientById":
		for _, m := range e.members {
			if bare(str(m, "id")) == arg("recipientId") {
				return one(m)
			}
		}
	case "query recipientJourneyEnrollments":
		var rows []map[string]any
		for _, run := range e.enrolled {
			if bare(str(run, "recipientId")) == arg("recipientId") {
				rows = append(rows, maps.Clone(run))
			}
		}
		return fakeAnswer{rows: rows}
	case "mutation restartRecipientMembership":
		for _, m := range e.members {
			if bare(str(m, "id")) == arg("recipientId") {
				m["subscriptionStatus"], m["joinedAt"], m["confirmedAt"] = str(s.args, "subscriptionStatus"), str(s.args, "joinedAt"), str(s.args, "confirmedAt")
			}
		}
	case "mutation recordConsentGrant":
		e.consents[arg("eventId")] = map[string]any{
			"id": "v1:campaigns:consentEvent:" + arg("eventId"), "ownerUserId": keptBy(s.args, s.user, s.synthetic), "accountId": str(s.args, "accountId"),
			"emailDigest": str(s.args, "emailDigest"), "kind": "grant", "source": str(s.args, "source"),
			"occurredAt": str(s.args, "occurredAt"), "reason": "", "recipientId": str(s.args, "recipientId"),
		}
	case "mutation addRecipient":
		row := signupMemberRow(arg("recipientId"), arg("audienceId"), str(s.args, "email"), strOr(s.args, "subscriptionStatus", "subscribed"))
		row["ownerUserId"], row["accountId"] = keptBy(s.args, s.user, s.synthetic), str(s.args, "accountId")
		row["displayName"], row["source"] = str(s.args, "displayName"), strOr(s.args, "source", "manual")
		e.members = append(e.members, row)
	case "mutation recordNewsletterSignup":
		row := maps.Clone(s.args)
		delete(row, "signupId")
		row["id"] = "v1:campaigns:newsletterSignup:" + arg("signupId")
		row["ownerUserId"], row["status"], row["lastError"] = keptBy(s.args, s.user, s.synthetic), strOr(s.args, "status", "pending"), ""
		e.signups[arg("signupId")] = row
	}
	return fakeAnswer{}
}

// signupMemberRow is a person in an audience of self, as recipientFull
// answers them, placed there by owner-1 by hand.
func signupMemberRow(id, audience, email, status string) map[string]any {
	return map[string]any{
		"id": "v1:campaigns:recipient:" + bare(id), "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:self",
		"audienceId": "v1:campaigns:audience:" + bare(audience), "email": email, "emailDigest": EmailDigest(email),
		"displayName": "", "subscriptionStatus": status, "source": "manual",
	}
}

// answer makes the engine answer a statement that starts with prefix with
// rows, or with none, whatever the rows it holds say.
func (e *signupEngine) answer(prefix string, rows ...map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.answers[prefix] = fakeAnswer{rows: rows}
}

// failOnce makes the next statement that starts with prefix fail with err.
func (e *signupEngine) failOnce(prefix string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.failures[prefix] = err
}

// block holds the next statement that starts with prefix, before it runs,
// until release is called or the statement's context ends. entered is closed
// once the statement is held.
func (e *signupEngine) block(prefix string) (entered <-chan struct{}, release func()) {
	b := &signupBlock{entered: make(chan struct{}), release: make(chan struct{})}
	e.mu.Lock()
	e.blocks[prefix] = b
	e.mu.Unlock()
	var once sync.Once
	return b.entered, func() { once.Do(func() { close(b.release) }) }
}

// after runs hook after each statement that starts with prefix succeeds,
// before its answer is returned, with the statement's context.
func (e *signupEngine) after(prefix string, hook func(ctx context.Context, statement string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hooks[prefix] = append(e.hooks[prefix], hook)
}

// statements is every statement given that starts with prefix, in order.
func (e *signupEngine) statements(prefix string) []signupStatement {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []signupStatement
	for _, s := range e.ran {
		if strings.HasPrefix(s.statement, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// writes is every mutation given, in order.
func (e *signupEngine) writes() []signupStatement { return e.statements("mutation ") }

// member places a person in aud-1, as owner-1 placed them by hand.
func (e *signupEngine) member(id, email, status string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.members = append(e.members, signupMemberRow(id, "aud-1", email, status))
}

// roster is the people aud-1 holds, oldest first.
func (e *signupEngine) roster() []map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []map[string]any
	for _, m := range e.members {
		if bare(str(m, "audienceId")) == "aud-1" {
			out = append(out, maps.Clone(m))
		}
	}
	return out
}

// signupRow is the sign-up of address to aud-1, nil when none was written.
func (e *signupEngine) signupRow(address string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.signups[sha256Hex("newsletter-signup\x00aud-1\x00"+NormalizeEmail(address))])
}

// consentRow is the consent grant of address's sign-up to aud-1, nil when none
// was written.
func (e *signupEngine) consentRow(address string) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	signup := sha256Hex("newsletter-signup\x00aud-1\x00" + NormalizeEmail(address))
	return maps.Clone(e.consents[sha256Hex("newsletter-consent\x00"+signup)])
}

// signupWorker is a worker over the engine e, taking its locks on g: a caller
// who may do anything, an audience ceiling of 250000, the clock at signupNow
// and a log nobody reads.
func signupWorker(e Engine, g *fakeGate) *Worker {
	w := &Worker{
		store:       NewStore(e),
		capable:     func(context.Context, string, string, string) bool { return true },
		logger:      slog.New(slog.DiscardHandler),
		now:         func() time.Time { return signupNow },
		maxAudience: 250000,
	}
	if g != nil {
		w.hold = g.hold
	}
	return w
}

// heard is the engine as the shopper surface calls it: it keeps the context of
// the call.
type heard struct{ ctx context.Context }

func (h *heard) Execute(ctx context.Context, _ string) (*memql.ExecuteResult, error) {
	h.ctx = ctx
	return memql.NewResultWithOutput([]any{}), nil
}

// signupContext is the context the shopper surface runs a post of the form on,
// taken from the surface itself, for the site s1 whose owner is owner and whose
// organization is account. The visitor is nobody.
func signupContext(owner, account string) context.Context {
	fields := url.Values{"email": {"visitor@example.test"}, "consent": {"yes"}, "consentRevision": {"r1"}}
	r := httptest.NewRequest(http.MethodPost, "https://shop.example.test/_memql/forms/campaigns/subscribe", strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	engine := &heard{}
	h := shopper.Handler{Engine: engine, Limits: shopper.NewLimits(10, 10)}
	h.Serve(httptest.NewRecorder(), r, shopper.Site{ID: "v1:deployables:site:s1", OwnerUserID: owner, AccountID: account,
		StoreID: "store-1", Enabled: true, Host: "shop.example.test"})
	return context.WithoutCancel(engine.ctx)
}

// calledBy is the context of a direct call of the builtin by the person user,
// signed in, for account.
func calledBy(user, account string) context.Context {
	ctx := auth.ContextWithClientOrigin(context.Background())
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleDeveloper})
	return auth.ContextWithCallAccount(ctx, account)
}

// storefrontPost is a post of the storefront's form for email, as the sites
// node runs it on s1, owner-1's site in self: the context it runs on, and the
// arguments it stamps for s1's binding -- the site, as the site row's id; the
// store the site's binding names; a new submission; consent yes; and the
// binding's revision, its createdAt.
func storefrontPost(email string) (context.Context, map[string]any) {
	return signupContext("v1:identity:user:owner-1", "self"), map[string]any{
		"siteId": "v1:deployables:site:s1", "storeId": "store-1", "submissionId": id.NewShortId(),
		"email": email, "consent": "yes", "consentRevision": templateStored.Format(time.RFC3339Nano),
	}
}

// signupCall is one post of the form, handed to one worker.
type signupCall struct {
	w    *Worker
	ctx  context.Context
	args map[string]any
}

// signupsTogether runs every call at once and answers each one's error, in
// order.
func signupsTogether(calls ...signupCall) []error {
	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Go(func() { _, errs[i] = c.w.handleSubscribe(c.ctx, c.args, 0) })
	}
	wg.Wait()
	return errs
}

// signupMeeting is a hook that holds the first n statements it is run for
// until all n have arrived, so n sign-ups make one read before any of them
// goes on, and decide what they decide there on the same rows. One that waits
// ten seconds goes on, and the test's own checks then fail.
func signupMeeting(n int) func(context.Context, string) {
	var mu sync.Mutex
	arrived := 0
	all := make(chan struct{})
	return func(context.Context, string) {
		mu.Lock()
		arrived++
		if arrived > n {
			mu.Unlock()
			return
		}
		if arrived == n {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(10 * time.Second):
		}
	}
}

// signupAnswer is the receipt of a sign-up, as its fields.
func signupAnswer(t *testing.T, nodes []memorynodes.MemoryNode) map[string]any {
	t.Helper()
	if len(nodes) != 1 || nodes[0].ID != "campaignSubscription" {
		t.Fatalf("expected one campaignSubscription node, got %+v", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatalf("decoding the receipt: %v", err)
	}
	return out
}

// signupTookNothing fails the test if the gate was asked for a key or the
// engine was given a write.
func signupTookNothing(t *testing.T, e *signupEngine, g *fakeGate) {
	t.Helper()
	if events := g.events(); len(events) != 0 {
		t.Errorf("the gate was asked %v, want no lock", events)
	}
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the sign-up wrote %d times, want nothing: first %s", len(writes), writes[0].statement)
	}
}
