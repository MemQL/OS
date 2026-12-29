package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/catalogue"
)

// The people of the tests. Every session claims the owner's role, so that
// only the accounts the engine gives decide who may do what.
const (
	owner     = "v1:identity:user:owner-one"
	developer = "v1:identity:user:developer-one"
	admin     = "v1:identity:user:admin-one"
	plainUser = "v1:identity:user:user-one"
	viewer    = "v1:identity:user:viewer-one"
	stranger  = "v1:identity:user:outsider-one"

	otherAccount = "v1:accounts:account:client-b"
)

// as is a person's own signed-in session.
func as(user string) context.Context {
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	return auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
}

// memoryPeople stands in for the engine's answers about a person: the
// accounts each person is in, with their role there.
type memoryPeople struct {
	accounts map[string][]memql.PersonAccount
	broken   error
	blink    error // noted as a failed read, as the engine's tolerant readers do, with nothing returned
}

func newPeople() *memoryPeople {
	in := func(role string) []memql.PersonAccount {
		return []memql.PersonAccount{{AccountID: "self", Name: "Example", Primary: true, Role: role}}
	}
	p := &memoryPeople{accounts: map[string][]memql.PersonAccount{
		owner:     append(in("owner"), memql.PersonAccount{AccountID: "client-b", Name: "Client B", Role: "owner"}),
		developer: in("developer"),
		admin:     in("admin"),
		plainUser: in("user"),
		viewer:    in("viewer"),
	}}
	return p
}

func actorOf(ctx context.Context) string {
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil {
		return ""
	}
	return ac.UserId
}

func (p *memoryPeople) PersonAccounts(ctx context.Context, user string) ([]memql.PersonAccount, error) {
	if p.broken != nil {
		return nil, p.broken
	}
	if p.blink != nil {
		auth.NoteReadFailure(ctx, p.blink)
		return nil, nil
	}
	return slices.Clone(p.accounts[user]), nil
}

func (p *memoryPeople) in(ctx context.Context, account string) bool {
	bare, err := memql.BareAccountID(account)
	if err != nil {
		return false
	}
	for _, a := range p.accounts[actorOf(ctx)] {
		if a.AccountID == bare {
			return true
		}
	}
	return false
}

func (p *memoryPeople) OrganizationReadContext(ctx context.Context) (context.Context, *auth.ReadFailures) {
	return auth.ContextWithReadFailures(ctx)
}

func (p *memoryPeople) MayAccessAccountContent(ctx context.Context, account string) bool {
	return p.in(ctx, account)
}

func (p *memoryPeople) OrganizationCapable(ctx context.Context, account, verb, resource string) bool {
	if strings.HasPrefix(resource, "app:branding") { // asked where places decide
		return p.changesTheLook(ctx, account)
	}
	return p.in(ctx, account) && resource == "app:interface" && (verb == "read" || verb == "execute")
}

// changesTheLook is whether the person is an owner or a developer in the account.
func (p *memoryPeople) changesTheLook(ctx context.Context, account string) bool {
	bare, err := memql.BareAccountID(account)
	return err == nil && slices.ContainsFunc(p.accounts[actorOf(ctx)], func(a memql.PersonAccount) bool {
		return a.AccountID == bare && (a.Role == "owner" || a.Role == "instance-owner" || a.Role == "developer" || a.ClusterRole == auth.RoleDeveloper)
	})
}

// writeSeen is one write the store made, as the fake saw it.
type writeSeen struct {
	mutation string
	id       string
	actor    string
	internal bool
	args     map[string]any
}

// memoryRows stands in for the engine behind the store: its rows by concept
// and id, in the order they were first written, read a few at a time with a
// cursor, and written only by a named mutation that passes the store's own
// write check. A write stores exactly the fields it sends.
type memoryRows struct {
	mu     sync.Mutex
	rows   map[string]map[string]map[string]any
	order  []string // concept + " " + id, in the order of first write
	writes []writeSeen
	page   int
	blink  error // noted as a failed read, with an empty page answered
	// beforeWrite, when set, runs at the start of each write, before the
	// stored row is read: a test interleaves another operation there.
	beforeWrite func(mutation string)
	// betweenGuardAndStore, when set, runs after the guard passed a write
	// and before it is stored, where the engine's plain write leaves a gap.
	betweenGuardAndStore func(mutation string)
	// versions is each row's version time, concept + " " + id: later on each
	// write, as the engine's newest version is. A write fenced by its permit
	// is refused, as the engine's row version fence refuses it, when the row's
	// version is no longer the one read.
	versions map[string]time.Time
	tick     int
}

func newRows() *memoryRows {
	return &memoryRows{rows: map[string]map[string]map[string]any{
		versionConcept: {}, voteConcept: {}, choiceConcept: {}, appearanceConcept: {}, preferenceConcept: {}, ownChoiceConcept: {},
	}, page: 3}
}

var mutationConcept = map[string]string{
	saveVersion:    versionConcept,
	saveVote:       voteConcept,
	saveChoice:     choiceConcept,
	saveAppearance: appearanceConcept,
	savePreference: preferenceConcept,
	saveOwnChoice:  ownChoiceConcept,
}

func (m *memoryRows) put(concept, id string, row map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.putLocked(concept, id, row)
}

func (m *memoryRows) putLocked(concept, id string, row map[string]any) {
	stored := maps.Clone(row)
	stored["id"] = id
	if m.versions == nil {
		m.versions = map[string]time.Time{}
	}
	m.tick++
	m.versions[concept+" "+id] = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(m.tick) * time.Microsecond)
	if _, ok := m.rows[concept][id]; !ok {
		m.order = append(m.order, concept+" "+id)
	}
	m.rows[concept][id] = stored
}

func (m *memoryRows) get(concept, id string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.rows[concept][id])
}

func (m *memoryRows) count(concept string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows[concept])
}

func (m *memoryRows) seen() []writeSeen {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.writes)
}

func (m *memoryRows) write(ctx context.Context, mutation string, args map[string]any) error {
	concept, ok := mutationConcept[mutation]
	if !ok {
		return fmt.Errorf("unexpected mutation %s", mutation)
	}
	m.mu.Lock()
	hook := m.beforeWrite
	m.mu.Unlock()
	if hook != nil {
		hook(mutation)
	}
	id := text(args, "recordId")
	row := maps.Clone(args)
	delete(row, "recordId")
	prior := m.get(concept, id)
	if len(prior) == 0 {
		prior = nil
	}
	if err := checkWrite(ctx, attempt{concept: concept, id: id, mutation: mutation, row: row, prior: prior}, func(string, string, string) bool { return true }); err != nil {
		return err
	}
	m.mu.Lock()
	between := m.betweenGuardAndStore
	m.mu.Unlock()
	if between != nil {
		between(mutation)
	}
	m.mu.Lock()
	if p, _ := ctx.Value(permitKey{}).(permit); p.fenced && !m.versions[concept+" "+id].Equal(p.version) {
		m.mu.Unlock()
		return fmt.Errorf("interface store: %w", memql.ErrRowVersionChanged)
	}
	m.putLocked(concept, id, row)
	m.writes = append(m.writes, writeSeen{mutation: mutation, id: id, actor: actorOf(ctx), internal: auth.OriginFromContext(ctx).IsInternal(), args: maps.Clone(args)})
	m.mu.Unlock()
	return nil
}

func (m *memoryRows) read(ctx context.Context, query string, args map[string]any, cursor string) ([]map[string]any, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blink != nil {
		auth.NoteReadFailure(ctx, m.blink)
		return nil, "", nil
	}
	var concept string
	match := func(row map[string]any) bool {
		return text(row, "accountId") == text(args, "accountId") && text(row, "screen") == text(args, "screen")
	}
	switch query {
	case versionsQuery:
		concept = versionConcept
		inner := match
		match = func(row map[string]any) bool { return inner(row) && text(row, "shape") == text(args, "shape") }
	case votesQuery:
		concept = voteConcept
	default:
		return nil, "", fmt.Errorf("unexpected query %s", query)
	}
	var all []map[string]any
	for _, key := range m.order {
		c, id, _ := strings.Cut(key, " ")
		if c != concept {
			continue
		}
		if row := m.rows[c][id]; match(row) {
			all = append(all, maps.Clone(row))
		}
	}
	from := 0
	if cursor != "" {
		var err error
		if from, err = strconv.Atoi(cursor); err != nil {
			return nil, "", err
		}
	}
	to := min(from+m.page, len(all))
	next := ""
	if to < len(all) {
		next = strconv.Itoa(to)
	}
	return all[from:to], next, nil
}

// row reads one row with its version, as the engine's rows do.
func (m *memoryRows) row(_ context.Context, concept, id string) (map[string]any, time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.rows[concept][id]
	if !ok {
		return nil, time.Time{}, false, nil
	}
	fields := maps.Clone(stored)
	delete(fields, "id")
	return fields, m.versions[concept+" "+id], true, nil
}

// Get is the instance's reader, over the same rows.
func (m *memoryRows) Get(_ context.Context, concept, id string) (app.Row, bool, error) {
	if !slices.Contains([]string{versionConcept, voteConcept, choiceConcept, appearanceConcept, preferenceConcept, ownChoiceConcept}, concept) {
		return app.Row{}, false, fmt.Errorf("this reader does not read %s", concept)
	}
	row := m.get(concept, id)
	if len(row) == 0 {
		return app.Row{}, false, nil
	}
	delete(row, "id")
	return app.Row{ID: id, Fields: row}, true, nil
}

// memoryBrands stands in for Branding: the document of the kits each
// account may wear. An account it has no document of gets one with no kit.
type memoryBrands struct {
	mu    sync.Mutex
	docs  map[string]string // by full account id
	err   error
	asked []string
}

func (b *memoryBrands) PublicBrand(_ context.Context, account string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, account)
	if b.err != nil {
		return nil, b.err
	}
	if doc, ok := b.docs[account]; ok {
		return []byte(doc), nil
	}
	return []byte(`{"kits":[]}`), nil
}

// testBrandName is the fallback name of the tests' node.
const testBrandName = "Example Organization"

type fixture struct {
	t      *testing.T
	people *memoryPeople
	rows   *memoryRows
	brands *memoryBrands
	clock  time.Time // the service's clock
	s      *service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, people: newPeople(), rows: newRows(), brands: &memoryBrands{docs: map[string]string{}}}
	f.clock = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	f.s = &service{
		people: f.people, rows: f.rows, reader: f.rows, now: func() time.Time { return f.clock },
		screens: catalogue.Screen, brands: f.brands, brandName: testBrandName,
	}
	return f
}

// call runs one operation and answers with its list.
func (f *fixture) call(user, op string, args map[string]any) (listing, error) {
	f.t.Helper()
	return f.s.do(as(user), op, args)
}

// must runs one operation that must succeed.
func (f *fixture) must(user, op string, args map[string]any) listing {
	f.t.Helper()
	l, err := f.call(user, op, args)
	if err != nil {
		f.t.Fatalf("%s as %s: %v", op, user, err)
	}
	return l
}

func signIn(extra map[string]any) map[string]any {
	args := map[string]any{"accountId": "self", "screen": "identity/sign-in"}
	maps.Copy(args, extra)
	return args
}

// countingReader counts the rows read by id, by concept.
type countingReader struct {
	inner reader
	mu    sync.Mutex
	n     map[string]int
}

func (c *countingReader) Get(ctx context.Context, concept, id string) (app.Row, bool, error) {
	c.mu.Lock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	c.n[concept]++
	c.mu.Unlock()
	return c.inner.Get(ctx, concept, id)
}

func (c *countingReader) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum := 0
	for _, n := range c.n {
		sum += n
	}
	return sum
}
