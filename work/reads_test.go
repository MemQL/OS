package work

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/offeredtest"
)

// people are the persons of these tests with their role on the instance.
var people = map[string]string{
	"founder": "owner", "engineer": "developer", "manager": "admin", "reader": "viewer",
	"u1": "user", "u2": "user", "boss": "user", "rival": "user", "admin": "user", "developer": "user", "guest": "user",
}

// owners are the accounts with the person who owns each. self is the primary
// one, and the others are clients.
var owners = map[string]string{"self": "founder", "a1": "boss", "a2": "rival", "a3": "boss"}

// members are the places people hold in an account, its owner's beside them.
var members = map[string]map[string]string{
	"self": {"u1": "member", "u2": "member", "reader": "viewer"},
	"a1": {"boss": "owner", "u1": "member", "u2": "member", "admin": "admin", "developer": "developer", "guest": "viewer",
		"rival": "member", "founder": "viewer", "manager": "admin"},
	"a2": {"rival": "owner", "u1": "member"},
	"a3": {"boss": "owner", "u1": "member"},
}

// allowed are the apps a client's people may use there. a3 has not got Work.
var allowed = map[string][]string{"a1": {"app:work"}, "a2": {"app:other", "app:work"}, "a3": {"app:other"}}

// places is a database of those people and accounts, as rows of an id and a
// payload under their kind, and of the grants this app seeds. What was done is
// not in it: memoryRows holds that.
type places struct {
	t     *testing.T
	rows  map[string][][2]string
	asked int // how many queries came
	fails int // which of them is not answered, from 1
}

func newPlaces(t *testing.T) *places {
	t.Helper()
	p := &places{t: t, rows: map[string][][2]string{}}
	add := func(kind, id string, fields map[string]any) {
		payload, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		p.rows[kind] = append(p.rows[kind], [2]string{kind + ":" + id, string(payload)})
	}
	for role, rank := range map[string]int{"owner": 400, "developer": 300, "admin": 200, "user": 100, "viewer": 50} {
		add("v1:rbac:role", role, map[string]any{"slug": role, "rank": rank, "name": role, "predefined": true})
		add("v1:rbac:capability", role+"-data", map[string]any{"roleSlug": role, "verb": "read", "resourceType": "data"})
	}
	seeds, err := tree.ReadFile("seeds.memql")
	if err != nil {
		t.Fatal(err)
	}
	for _, seed := range regexp.MustCompile(`seed capability (\S+) \{ roleSlug: "(\w+)" verb: "(\w+)" resourceType: "([^"]+)"`).FindAllStringSubmatch(string(seeds), -1) {
		add("v1:rbac:capability", seed[1], map[string]any{"roleSlug": seed[2], "verb": seed[3], "resourceType": seed[4]})
	}
	// Of two roles of the team, one is u1's.
	for role, permission := range map[string]string{"reads": "campaigns/see", "sends": "campaigns/send"} {
		add("v1:rbac:permissionSet", role, map[string]any{"name": role, "permissions": []string{permission}, "active": true})
	}
	add("v1:rbac:personSet", "u1-reads", map[string]any{"userId": "u1", "setId": "reads", "active": true})
	for person, role := range people {
		add("v1:identity:user", person, map[string]any{"role": role, "active": true, "primaryEmail": person + "@example.test"})
	}
	for account, owner := range owners {
		fields := map[string]any{"name": account, "status": "active", "ownerUserId": "v1:identity:user:" + owner}
		if apps, client := allowed[account]; client {
			fields["allowedApps"] = apps
		}
		add("v1:accounts:account", account, fields)
		add("v1:identity:group", "acct-"+account, map[string]any{"kind": "account", "status": "active", "accountId": "v1:accounts:account:" + account})
		for person, role := range members[account] {
			add("v1:identity:groupMembership", "acct-"+account+"-"+person, map[string]any{"groupId": "v1:identity:group:acct-" + account,
				"accountId": "v1:accounts:account:" + account, "userId": "v1:identity:user:" + person, "status": "active", "origin": "added",
				"organizationRole": role, "clientApprovedBy": "v1:identity:user:" + owner})
		}
	}
	return p
}

// change writes these fields into a row, as its newest version.
func (p *places) change(kind, id string, fields map[string]any) {
	p.t.Helper()
	at := slices.IndexFunc(p.rows[kind], func(row [2]string) bool { return row[0] == kind+":"+id })
	if at < 0 {
		p.t.Fatalf("there is no %s %s", kind, id)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(p.rows[kind][at][1]), &stored); err != nil {
		p.t.Fatal(err)
	}
	maps.Copy(stored, fields)
	payload, err := json.Marshal(stored)
	if err != nil {
		p.t.Fatal(err)
	}
	p.rows[kind][at][1] = string(payload)
}

func (p *places) Connect(context.Context) (driver.Conn, error) { return p, nil }
func (*places) Driver() driver.Driver                          { return nil }
func (p *places) Prepare(query string) (driver.Stmt, error)    { return placeQuery{p, query}, nil }
func (*places) Close() error                                   { return nil }
func (*places) Begin() (driver.Tx, error)                      { return nil, errors.New("no transactions") }

type placeQuery struct {
	*places
	query string
}

// question is every question this database can read: the newest rows of a kind,
// all of them or those whose id or whose person is in a list, and the roles
// that somebody in a list has (rolesOf). Any other fails
// the test, because a filter left out would let it judge by the wrong rows.
var question = regexp.MustCompile(`^SELECT (?:DISTINCT ON \(id\) )?"mn"\."\w+"(?:, "mn"\."\w+")* FROM "MemoryNodes" AS "mn" ` +
	`WHERE \(concept = '([^']+)'\)(?: AND \((id|payload->>'userId') IN \(('[^']*'(?:, '[^']*')*)\)\))? ` +
	`ORDER BY (?:id ASC, )?"createdAt" DESC(?: LIMIT 1)?$`)

// rolesOf is a question's part that names the roles of the people in a list.
var rolesOf = regexp.MustCompile(`\(id IN \(SELECT '([^']+)' \|\| \(payload->>'setId'\) FROM "MemoryNodes" ` +
	`WHERE concept = '([^']+)' AND payload->>'userId' IN \(('[^']*'(?:, '[^']*')*)\)\)\)`)

// named puts the ids in the place of that part, as if they had been asked for.
func (p *places) named(query string) string {
	parts := rolesOf.FindStringSubmatch(query)
	if parts == nil {
		return query
	}
	ids := []string{"''"}
	for _, row := range p.rows[parts[2]] {
		var fields map[string]any
		if err := json.Unmarshal([]byte(row[1]), &fields); err != nil {
			p.t.Fatal(err)
		}
		if strings.Contains(parts[3], "'"+text(fields, "userId")+"'") {
			ids = append(ids, "'"+parts[1]+text(fields, "setId")+"'")
		}
	}
	return strings.Replace(query, parts[0], "(id IN ("+strings.Join(ids, ", ")+"))", 1)
}

func (placeQuery) NumInput() int                              { return -1 }
func (placeQuery) Exec([]driver.Value) (driver.Result, error) { return nil, errors.New("no writes") }
func (q placeQuery) Query([]driver.Value) (driver.Rows, error) {
	q.asked++
	if q.asked == q.fails {
		return nil, errors.New("the database did not answer")
	}
	// Several questions can come as one, each in brackets.
	each := []string{q.query}
	if inner, several := strings.CutPrefix(q.query, "("); several {
		each = strings.Split(strings.TrimSuffix(inner, ")"), ") UNION ALL (")
	}
	found := &placeRows{}
	for _, one := range each {
		parts := question.FindStringSubmatch(q.named(one))
		if parts == nil {
			q.t.Errorf("the stand-in database cannot read %s", one)
			return nil, errors.New("the question cannot be read")
		}
		kind, by, list := parts[1], parts[2], parts[3]
		for _, row := range q.rows[kind] {
			var fields map[string]any
			if err := json.Unmarshal([]byte(row[1]), &fields); err != nil {
				return nil, err
			}
			value := text(fields, "userId")
			if by == "id" {
				value = row[0]
			}
			if by == "" || strings.Contains(list, "'"+value+"'") {
				found.left = append(found.left, placeRow{kind, row[0], row[1]})
			}
		}
	}
	return found, nil
}

type placeRow struct{ kind, id, payload string }

type placeRows struct{ left []placeRow }

func (*placeRows) Columns() []string {
	return []string{"id", "createdAt", "createdBy", "concept", "type", "schema", "payload", "metadata", "provenance"}
}
func (*placeRows) Close() error { return nil }
func (r *placeRows) Next(out []driver.Value) error {
	if len(r.left) == 0 {
		return io.EOF
	}
	copy(out, []driver.Value{r.left[0].id, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "test", r.left[0].kind, "object",
		[]byte("{}"), []byte(r.left[0].payload), []byte("{}"), []byte(`{"kind":"system","name":"test"}`)})
	r.left = r.left[1:]
	return nil
}

// readers is the app on the real engine and those places, with the record in
// memory and a clock the test moves.
func readers(t *testing.T) (*Recorder, *memoryRows, *places, *time.Time) {
	t.Helper()
	for _, name := range []string{"MEMQL_DATABASE_DSN", "MEMQL_DSL_PATH", "MEMQL_DSL_ALLOW_SKIPS"} {
		t.Setenv(name, "")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	at := newPlaces(t)
	db := bun.NewDB(sql.OpenDB(at), pgdialect.New())
	t.Cleanup(func() { db.Close() })
	engine, err := memql.New(db)
	if err != nil {
		t.Fatal(err)
	}
	engine.Logger = logger
	if err := engine.Init(memorynodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	// What a node does as it starts: it reads what each role may do.
	if err := engine.ReloadCapabilityCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { auth.SetCapabilityCatalog(nil) })
	r, store, now := fixture()
	r.engine = engine
	return r, store, at, now
}

// The stand-in answers which roles somebody has, and nobody has another's.
func TestTheStandInReadsTheRolesOfAPerson(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	r, _, _, _ := readers(t)
	for person, want := range map[string]string{"u1": "[reads]", "u2": "[]"} {
		standing, err := r.engine.StandingOf(t.Context(), person)
		if err != nil || fmt.Sprint(standing.Roles) != want {
			t.Errorf("%s has %v, %v", person, standing.Roles, err)
		}
	}
}

// session is a call from the person's own session in an account, whose token
// has these claims beside their name.
func session(person, account string, claims map[string]any) context.Context {
	id := "v1:identity:user:" + person
	all := map[string]any{"sub": id}
	maps.Copy(all, claims)
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: id, Role: auth.Role(people[person])})
	return auth.ContextWithSessionAccount(ctx, id, auth.SessionAccount{Account: account, SetBy: auth.SessionAccountChosen})
}

// through is a call that an assistant makes for the person in an account.
func through(person, account string) context.Context {
	return auth.ContextWithAssistantSession(session(person, account, map[string]any{"class": "assistant"}),
		auth.AssistantCaller{UserID: "v1:identity:user:" + person, SessionID: "s1", Label: "helper", Account: account})
}

// both are a person in an account and the assistant that is connected there for
// them, who read the same of that person's work.
func both(person, account string) map[string]context.Context {
	return map[string]context.Context{person: session(person, account, nil), person + "'s assistant": through(person, account)}
}

// ask runs one of the app's reads and decodes its answer.
func ask(ctx context.Context, r *Recorder, method string, args map[string]any) (map[string]any, error) {
	for _, c := range r.Capabilities() {
		if c.Name != method {
			continue
		}
		rows, err := c.Handler(ctx, args, 0)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		return out, json.Unmarshal(rows[0].Payload, &out)
	}
	return nil, fmt.Errorf("no method %s", method)
}

func answer(t *testing.T, ctx context.Context, r *Recorder, method string, args map[string]any) map[string]any {
	t.Helper()
	out, err := ask(ctx, r, method, args)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}

// listed is a list's goals by one of their fields, in the list's order.
func listed(t *testing.T, page map[string]any, field string) []string {
	t.Helper()
	records, ok := page["records"].([]any)
	if !ok {
		t.Fatalf("no list of records: %v", page)
	}
	out := []string{}
	for _, record := range records {
		out = append(out, fmt.Sprint(record.(map[string]any)[field]))
	}
	return out
}

// Two people and two accounts: a person reads their own work of the account
// their session is in, newest first, and nothing else. So does an assistant of
// theirs, in the account it is connected to.
func TestWorkMineIsThePersonsOwnInThisAccount(t *testing.T) {
	discoverytest.BothWays(t, testWorkMineIsThePersonsOwnInThisAccount)
}

func testWorkMineIsThePersonsOwnInThisAccount(t *testing.T) {
	r, store, _, now := readers(t)
	opened := *now
	want, began, in := map[[2]string][]string{{"u2", "self"}: {}}, [][2]string{{"u1", "a1"}, {"u1", "a1"}, {"u2", "a1"}, {"u1", "a2"}, {"u2", "a1"}, {"u1", "a1"}}, "a1"
	if !discovery.NeedsDataRight() {
		// Where places decide, everybody is in the organization, and what was done elsewhere is there for nobody.
		want, in = map[[2]string][]string{{"founder", "self"}: {}}, "self"
		for i := range began {
			if began[i][1] == "a1" {
				began[i][1] = in
			}
		}
	}
	for i, whose := range began {
		// The first falls on a whole second and the next on its half, which as
		// text are in order only with every digit there.
		*now = opened.Add(time.Duration(i) * 500 * time.Millisecond)
		ticket := begin(t, r, Origin{Person: whose[0], Account: whose[1], Client: "helper", Surface: "chat", Statement: fmt.Sprint("request ", i)}, pause)
		if discovery.NeedsDataRight() || whose[1] == in {
			want[whose] = slices.Insert(want[whose], 0, ticket.Goal)
		}
	}
	// The engine stores an id in full where the row was written with a short one.
	store.rows[want[[2]string{"u1", in}][0]]["ownerUserId"] = "v1:identity:user:u1"
	store.rows[want[[2]string{"u1", in}][1]]["accountId"] = "v1:accounts:account:" + in
	for _, careless := range []bool{false, true} {
		// What the query let through is looked at again.
		store.careless = careless
		for whose, goals := range want {
			for who, ctx := range both(whose[0], whose[1]) {
				page := answer(t, ctx, r, "mine", nil)
				if got := listed(t, page, "id"); !slices.Equal(got, goals) {
					t.Errorf("%s in %s reads %v, want %v (with a careless query: %v)", who, whose[1], got, goals, careless)
				}
				if next, more := page["next"]; more {
					t.Errorf("%s in %s is told of a next page: %v", who, whose[1], next)
				}
			}
		}
	}
	store.careless = false

	// One record, whole. Text that would mean something elsewhere comes back
	// as it was written.
	o := chat
	o.Account, o.Surface, o.Statement = in, "page", "<script>alert(\"1\")</script> && \u202e; DROP\x00 `it`\n"
	*now = opened.Add(time.Minute)
	pressed := begin(t, r, o, pause)
	*now = now.Add(2 * time.Second)
	end(t, r, pressed, "done", "", "")
	first := answer(t, session("u1", in, nil), r, "mine", nil)["records"].([]any)[0]
	if want := (map[string]any{"id": pressed.Goal, "statement": o.Statement, "client": "helper", "surface": "page", "state": "ended", "steps": 1.0,
		"startedAt": stored(opened.Add(time.Minute)), "lastActivityAt": stored(*now)}); !reflect.DeepEqual(first, want) {
		t.Errorf("a record is\n%#v, want\n%#v", first, want)
	}
}

func TestWorkMinePages(t *testing.T) { discoverytest.BothWays(t, testWorkMinePages) }

func testWorkMinePages(t *testing.T) {
	r, store, _, now := readers(t)
	pages := func(args map[string]any) (sizes []int, seen []string) {
		t.Helper()
		for {
			page := answer(t, session("u1", "self", nil), r, "mine", args)
			ids := listed(t, page, "id")
			sizes, seen = append(sizes, len(ids)), append(seen, ids...)
			next, more := page["next"]
			if !more {
				return sizes, seen
			}
			args = map[string]any{"after": next}
		}
	}
	var want []string
	open := func(n int) {
		t.Helper()
		for range n {
			// Every other goal shares its moment with the one before.
			if len(want)%2 == 0 {
				*now = now.Add(time.Second)
			}
			want = append(want, begin(t, r, chat, pause).Goal)
		}
	}
	newestFirst := func(a, b string) int {
		return cmp.Or(cmp.Compare(text(store.rows[b], "startedAt"), text(store.rows[a], "startedAt")), cmp.Compare(b, a))
	}
	open(40)
	if sizes, seen := pages(nil); !slices.Equal(sizes, []int{20, 20}) || !slices.Equal(seen, slices.SortedFunc(slices.Values(want), newestFirst)) {
		t.Errorf("40 goals come as pages of %v", sizes)
	}
	open(5)
	if sizes, seen := pages(nil); !slices.Equal(sizes, []int{20, 20, 5}) || !slices.Equal(seen, slices.SortedFunc(slices.Values(want), newestFirst)) {
		t.Errorf("45 goals come as pages of %v", sizes)
	}
	for _, after := range []any{"no marker", 20, true, map[string]any{}} {
		if page, err := ask(session("u1", "self", nil), r, "mine", map[string]any{"after": after}); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("after %v: %v %v", after, page, err)
		}
	}
}

// conversation is a goal of u1 in a1 with two runs. The second has twelve
// steps: one refused, one failed, the last still running and the rest done.
func conversation(t *testing.T, r *Recorder, store *memoryRows, now *time.Time) Ticket {
	t.Helper()
	opened := begin(t, r, chat, pause)
	o := chat
	o.Goal, o.Run = opened.Goal, opened.Run
	ticket := opened
	for seq := 1; seq < 12; seq++ {
		if seq > 1 {
			ticket = begin(t, r, o, Step{App: "fleet", Task: fmt.Sprint("task.", seq)})
		}
		*now = now.Add(time.Second)
		switch seq {
		case 2:
			end(t, r, ticket, "refused", "not_allowed", "")
		case 3:
			end(t, r, ticket, "failed", "", "ERR-0123")
		default:
			end(t, r, ticket, "done", "", "")
		}
	}
	begin(t, r, o, Step{App: "fleet", Task: "task.12"})
	// Another run at the goal, from an hour before, that has no step.
	early := stored(now.Add(-time.Hour))
	if err := store.write(t.Context(), "workRunStart", map[string]any{"runId": earlierRun, "goalId": opened.Goal, "ownerUserId": "u1", "accountId": "self", "startedAt": early}); err != nil {
		t.Fatal(err)
	}
	store.rows[earlierRun]["heartbeatAt"], store.rows[earlierRun]["status"] = early, "succeeded"
	return opened
}

// earlierRun is the id of a conversation's first run. The recorder's own ids
// are in capitals, so this one sorts after them all, and only its time puts the
// run first.
const earlierRun = "earlier-run"

func TestWorkOneShowsRunsAndStepsInOrder(t *testing.T) {
	discoverytest.BothWays(t, testWorkOneShowsRunsAndStepsInOrder)
}

func testWorkOneShowsRunsAndStepsInOrder(t *testing.T) {
	r, store, _, now := readers(t)
	opened := *now
	goal := conversation(t, r, store, now)
	at := func(seconds int) string { return stored(opened.Add(time.Duration(seconds) * time.Second)) }
	steps := []any{}
	for seq := 1; seq <= 12; seq++ {
		step := map[string]any{"seq": float64(seq), "app": "fleet", "task": fmt.Sprint("task.", seq), "recordId": "", "status": "done",
			"refusal": "", "errorRef": "", "startedAt": at(seq - 1), "finishedAt": at(seq)}
		switch seq {
		case 1:
			step["task"], step["recordId"] = "fleetPause.pause", "m1"
		case 2:
			step["status"], step["refusal"] = "refused", "not_allowed"
		case 3:
			step["status"], step["errorRef"] = "failed", "ERR-0123"
		case 12:
			step["status"], step["finishedAt"] = "running", ""
		}
		steps = append(steps, step)
	}
	early := stored(now.Add(-time.Hour))
	want := map[string]any{"id": goal.Goal, "statement": chat.Statement, "client": "helper", "surface": "chat", "state": "active", "startedAt": at(0), "runs": []any{
		map[string]any{"id": earlierRun, "state": "ended", "startedAt": early, "lastActivityAt": early, "steps": []any{}},
		map[string]any{"id": goal.Run, "state": "active", "startedAt": at(0), "lastActivityAt": at(11), "steps": steps},
	}}
	for _, id := range []string{goal.Goal, goalConcept + ":" + goal.Goal} {
		if got := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": id}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s reads\n%v, want\n%v", id, got, want)
		}
	}
	// The list counts the steps of both runs, and says when the last one ended.
	page := answer(t, session("u1", "self", nil), r, "mine", nil)
	record := page["records"].([]any)[0].(map[string]any)
	if record["steps"] != 12.0 || record["state"] != "active" || record["lastActivityAt"] != at(11) {
		t.Errorf("in the list it is %v", record)
	}
	// An assistant is told the same of them.
	offeredtest.Says(t, "workMine.list", "steps", "How many actions it has, refused and failed ones included")
	offeredtest.Says(t, "workMine.list", "lastActivityAt", "When its last step ended")
	offeredtest.Says(t, "workOne.read", "runs", "Its runs with their steps (app, task, recordId)", "failed (errorRef", "refused (refusal)")

	// A run and a step that are about somebody else, or done elsewhere, are not
	// shown whatever they name.
	store.careless = true
	other := begin(t, r, Origin{Person: "u2", Account: "self", Client: "helper", Surface: "chat", Statement: "not theirs"}, pause)
	store.rows[other.Run]["goalId"], store.rows[other.Step]["runId"] = goal.Goal, goal.Run
	elsewhere := begin(t, r, Origin{Person: "u1", Account: "a2", Client: "helper", Surface: "chat", Statement: "not here"}, pause)
	store.rows[elsewhere.Run]["goalId"], store.rows[elsewhere.Step]["runId"] = goal.Goal, goal.Run
	if got := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": goal.Goal}); !reflect.DeepEqual(got, want) {
		t.Errorf("with rows of others it reads\n%v, want\n%v", got, want)
	}
	if got := answer(t, session("u1", "self", nil), r, "mine", nil)["records"].([]any)[0].(map[string]any)["steps"]; got != 12.0 {
		t.Errorf("with rows of others it counts %v steps", got)
	}
}

func TestWorkOneOfAnotherPersonIsNotThere(t *testing.T) {
	discoverytest.BothWays(t, testWorkOneOfAnotherPersonIsNotThere)
}

func testWorkOneOfAnotherPersonIsNotThere(t *testing.T) {
	r, _, _, _ := readers(t)
	mine := begin(t, r, chat, pause)
	theirs, elsewhere := chat, chat
	theirs.Person, elsewhere.Account = "u2", "a2"
	others := begin(t, r, theirs, pause)
	u1 := session("u1", "self", nil)
	missing, unknown := ask(u1, r, "one", map[string]any{"id": "NOSUCHGOAL"})
	if missing != nil || !errors.Is(unknown, memql.ErrInvalidArgument) {
		t.Fatalf("a goal that does not exist: %v %v", missing, unknown)
	}
	for what, id := range map[string]any{
		"another person's goal":        others.Goal,
		"their goal, by its full id":   goalConcept + ":" + others.Goal,
		"a goal of another account":    begin(t, r, elsewhere, pause).Goal,
		"a run of the person's own":    mine.Run,
		"an id that could not be one":  "no id; at all",
		"no id":                        nil,
		"an id that is not even text":  7,
		"an id of another concept":     runConcept + ":" + mine.Goal,
		"nothing, spelled as an empty": "",
	} {
		for who, ctx := range both("u1", "self") {
			if got, err := ask(ctx, r, "one", map[string]any{"id": id}); got != nil || err == nil || err.Error() != unknown.Error() || !errors.Is(err, memql.ErrInvalidArgument) {
				t.Errorf("%s reads %s: %v %v, want %v", who, what, got, err, unknown)
			}
		}
	}
	// The account's owner has the list of everybody's work, and no more of it.
	for who, ctx := range both("founder", "self") {
		if got, err := ask(ctx, r, "one", map[string]any{"id": mine.Goal}); got != nil || err == nil || err.Error() != unknown.Error() {
			t.Errorf("%s, who owns the account, reads a member's goal: %v %v", who, got, err)
		}
	}
	for who, ctx := range both("u1", "self") {
		if got, err := ask(ctx, r, "one", map[string]any{"id": mine.Goal}); err != nil || got["id"] != mine.Goal {
			t.Errorf("%s reads the person's own: %v %v", who, got, err)
		}
	}
}

// A conversation's run is never closed. It reads as ended from the moment a
// step could no longer join it, and as active until then, though its only step
// is done. An assistant is told so.
func TestAnIdleRunReadsAsEnded(t *testing.T) { discoverytest.BothWays(t, testAnIdleRunReadsAsEnded) }

func testAnIdleRunReadsAsEnded(t *testing.T) {
	until := fmt.Sprintf("in a conversation until %.0f minutes after", IdleAfter.Minutes())
	offeredtest.Says(t, "workMine.list", "state", until+" lastActivityAt", "active does not mean that a step is unfinished")
	offeredtest.Says(t, "workOne.read", "state", until+" its last step", "what became of each step is its status in runs")
	r, store, _, now := readers(t)
	ticket := begin(t, r, chat, pause)
	end(t, r, ticket, "done", "", "")
	last := *now
	for idle, want := range map[time.Duration]string{0: "active", 29 * time.Minute: "active", IdleAfter: "ended", 31 * time.Minute: "ended"} {
		*now = last.Add(idle)
		holds(t, "run", store.row(t, ticket.Run), map[string]any{"status": "running"})
		whole := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": ticket.Goal})
		run := whole["runs"].([]any)[0].(map[string]any)
		if in := listed(t, answer(t, session("u1", "self", nil), r, "mine", nil), "state")[0]; whole["state"] != want || run["state"] != want || in != want {
			t.Errorf("idle for %s, the goal reads %v, its run %v and in the list %v, want %s", idle, whole["state"], run["state"], in, want)
		}
		o := chat
		o.Goal, o.Run = ticket.Goal, ticket.Run
		_, joined, err := r.join(t.Context(), o, pause, ticket.Goal, ticket.Run)
		if err != nil || joined != (want == "active") {
			t.Errorf("idle for %s, it reads as %s and can be joined: %v %v", idle, want, joined, err)
		}
	}
}

// A press on a page is one step, and is over with it. Nothing can join it, so an
// assistant is told that what is active can go on, and not that more can come.
func TestAPressReadsAsEndedWithItsStep(t *testing.T) {
	discoverytest.BothWays(t, testAPressReadsAsEndedWithItsStep)
}

func testAPressReadsAsEndedWithItsStep(t *testing.T) {
	r, _, _, _ := readers(t)
	press := chat
	press.Surface = surfacePage
	ticket := begin(t, r, press, pause)
	reads := func(want string) {
		t.Helper()
		whole := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": ticket.Goal})
		run := whole["runs"].([]any)[0].(map[string]any)
		if in := listed(t, answer(t, session("u1", "self", nil), r, "mine", nil), "state")[0]; whole["state"] != want || run["state"] != want || in != want {
			t.Errorf("the goal reads %v, its run %v and in the list %v, want %s", whole["state"], run["state"], in, want)
		}
	}
	reads("active")
	end(t, r, ticket, "done", "", "")
	reads("ended")
	for _, task := range []string{"workMine.list", "workOne.read"} {
		offeredtest.Says(t, task, "state", "active while it can go on", "then ended")
	}
}

// What runs a step can stop before it closes it. The step says running from then
// on, also when its run is over.
func TestAStepThatWasNeverClosedStillSaysRunning(t *testing.T) {
	discoverytest.BothWays(t, testAStepThatWasNeverClosedStillSaysRunning)
}

func testAStepThatWasNeverClosedStillSaysRunning(t *testing.T) {
	r, _, _, now := readers(t)
	ticket := begin(t, r, chat, pause)
	*now = now.Add(IdleAfter)
	run := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": ticket.Goal})["runs"].([]any)[0].(map[string]any)
	if step := run["steps"].([]any)[0].(map[string]any); run["state"] != "ended" || step["status"] != "running" || step["finishedAt"] != "" {
		t.Errorf("the run reads %v", run)
	}
	offeredtest.Says(t, "workOne.read", "runs", "running (or its end is unknown)")
}

// Where a value is one of a few words, an assistant is told each of them.
func TestAnAssistantIsToldEachWordOfAValue(t *testing.T) {
	loaded(t)
	for _, task := range []string{"workMine.list", "workOne.read"} {
		offeredtest.Says(t, task, "state", state(true), state(false))
		offeredtest.Says(t, task, "surface", offeredtest.Words(t, goalConcept, "surface")...)
	}
	offeredtest.Says(t, "workOne.read", "runs", offeredtest.Words(t, stepConcept, "status")...)
}

// An assistant reads its person's work exactly as they do, and nobody's but
// theirs. A caller that is neither gets nothing, and no row is asked for.
func TestWorkAdmitsAnAssistantForBothReads(t *testing.T) {
	discoverytest.BothWays(t, testWorkAdmitsAnAssistantForBothReads)
}

func testWorkAdmitsAnAssistantForBothReads(t *testing.T) {
	r, store, at, now := readers(t)
	goal := conversation(t, r, store, now)
	o := chat
	o.Person = "u2"
	begin(t, r, o, pause)
	calls := map[string]map[string]any{"mine": nil, "one": {"id": goal.Goal}}
	for method, args := range calls {
		own := answer(t, session("u1", "self", nil), r, method, args)
		if got, err := ask(through("u1", "self"), r, method, args); err != nil || !reflect.DeepEqual(got, own) {
			t.Errorf("%s through the assistant: %v %v, want %v", method, got, err, own)
		}
	}
	calls["account"] = nil
	for what, ctx := range map[string]context.Context{
		"a personal access token": session("u1", "self", map[string]any{"pat_id": "p1"}),
		"a badge":                 session("u1", "self", map[string]any{"class": "badge"}),
		"an assistant's token that came in another way": session("u1", "self", map[string]any{"class": "assistant"}),
		"the person's borrowed authority":               auth.ContextWithUserActor(session("u1", "self", nil), "v1:identity:user:u1"),
		"one person's assistant in another's session":   auth.ContextWithAssistantSession(session("u1", "self", nil), auth.AssistantCaller{UserID: "v1:identity:user:u2", SessionID: "s1", Label: "helper", Account: "self"}),
		"the cluster": auth.ContextWithSystemActor(session("u1", "self", nil), "test"),
		"nobody":      context.Background(),
	} {
		at.asked, store.reads = 0, nil
		for method, args := range calls {
			if got, err := ask(ctx, r, method, args); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s of %s: %v %v", method, what, got, err)
			}
		}
		if at.asked != 0 || len(store.reads) != 0 {
			t.Errorf("%s had %d places and %v read", what, at.asked, store.reads)
		}
	}
}

// Work is read where the person is: in the account of their session, while
// they are in it and the account has the app.
func TestWorkIsReadWhereThePersonIs(t *testing.T) {
	discoverytest.RolesDecide(t)
	r, store, at, _ := readers(t)
	mine := begin(t, r, Origin{Person: "u2", Account: "a2", Client: "helper", Surface: "chat", Statement: "from when they were there"}, pause)
	unbound := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": "v1:identity:user:u1"}),
		&auth.AccessContext{UserId: "v1:identity:user:u1", Role: auth.Role(people["u1"])})
	for what, ctx := range map[string]context.Context{
		"an account they are not in": session("u2", "a2", nil),
		"an account without Work":    session("u1", "a3", nil),
		"their own without Work":     session("boss", "a3", nil),
		"no account chosen":          session("u1", "", nil),
		"no account bound":           unbound,
	} {
		store.reads = nil
		for method, args := range map[string]map[string]any{"mine": nil, "one": {"id": mine.Goal}, "account": nil} {
			if got, err := ask(ctx, r, method, args); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || len(store.reads) != 0 {
				t.Errorf("%s in %s: %v %v, after reading %v", method, what, got, err, store.reads)
			}
		}
	}
	// Everybody else may read their own, whatever their role on the instance and
	// in the account.
	for _, in := range [][2]string{{"founder", "self"}, {"engineer", "self"}, {"manager", "self"}, {"u1", "self"}, {"reader", "self"},
		{"boss", "a1"}, {"admin", "a1"}, {"developer", "a1"}, {"u2", "a1"}, {"guest", "a1"}, {"founder", "a1"}, {"manager", "a1"}} {
		if got := answer(t, session(in[0], in[1], nil), r, "mine", nil); len(listed(t, got, "id")) != 0 {
			t.Errorf("%s in %s reads %v", in[0], in[1], got)
		}
	}
	// Nobody does whose role has lost the right, as the right's own row says. What
	// the app ships counts until then, and for the other roles it still does.
	at.change("v1:rbac:capability", "cap-user-read-app-work", map[string]any{"active": false})
	if err := r.engine.ReloadCapabilityCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := ask(session("u1", "self", nil), r, "mine", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("without the right: %v %v", got, err)
	}
	answer(t, session("reader", "self", nil), r, "mine", nil)
}

// A right counts as it is when the call is made, and not as it was at the call
// before: a session can outlive its person's place in the account.
func TestARightThatChangesBetweenTwoCalls(t *testing.T) {
	discoverytest.BothWays(t, testARightThatChangesBetweenTwoCalls)
}

func testARightThatChangesBetweenTwoCalls(t *testing.T) {
	r, store, at, _ := readers(t)
	places := !discovery.NeedsDataRight()
	o, in := chat, "a1"
	if places {
		in = "self"
	}
	o.Account = in
	calls := map[string]map[string]any{"mine": nil, "one": {"id": begin(t, r, o, pause).Goal}, "account": nil}
	may := func(who string, ctx context.Context, want bool, methods ...string) {
		t.Helper()
		for _, method := range methods {
			store.reads = nil
			got, err := ask(ctx, r, method, calls[method])
			if want && err != nil || !want && (got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || len(store.reads) != 0) {
				t.Errorf("%s of %s: %v %v, after reading %v", method, who, got, err, store.reads)
			}
		}
	}

	member, helper := session("u1", in, nil), through("u1", in)
	may("a member", member, true, "mine", "one")
	may("their assistant", helper, true, "mine", "one")
	at.change("v1:identity:groupMembership", "acct-"+in+"-u1", map[string]any{"status": "removed"})
	may("a person who left", member, false, "mine", "one")
	may("the assistant of a person who left", helper, false, "mine", "one")

	if places {
		// What everybody did is for a Manager, whose call loses it with their membership.
		member := session("u2", in, nil)
		manager := auth.ContextWithAccess(member, &auth.AccessContext{UserId: "v1:identity:user:u2", Role: auth.RoleManager})
		may("a member", member, false, "account")
		may("a Manager", manager, true, "account", "mine")
		at.change("v1:identity:groupMembership", "acct-self-u2", map[string]any{"status": "removed"})
		may("a Manager who left", manager, false, "account", "mine")
		return
	}

	// The account's row says who owns it. As the engine does when that changes,
	// both people are also given a developer's place there.
	before, next := session("boss", "a1", nil), session("admin", "a1", nil)
	may("the owner", before, true, "account")
	may("an admin", next, false, "account")
	at.change("v1:accounts:account", "a1", map[string]any{"ownerUserId": "v1:identity:user:admin"})
	at.change("v1:identity:groupMembership", "acct-a1-boss", map[string]any{"organizationRole": "developer", "origin": "transfer"})
	at.change("v1:identity:groupMembership", "acct-a1-admin", map[string]any{"organizationRole": "developer"})
	may("the owner before", before, false, "account")
	may("the owner before", before, true, "mine")
	may("the new owner", next, true, "account")
}

func TestWorkAccountIsForTheAccountsOwner(t *testing.T) {
	discoverytest.RolesDecide(t)
	r, store, at, now := readers(t)
	open := func(person, account string) string {
		t.Helper()
		*now = now.Add(time.Second)
		ticket := begin(t, r, Origin{Person: person, Account: account, Client: "helper", Surface: "chat", Statement: person + " in " + account}, pause)
		end(t, r, ticket, "done", "", "")
		return ticket.Goal
	}
	first, second, third := open("u1", "a1"), open("u2", "a1"), open("u1", "a1")
	elsewhere, home := open("u1", "a2"), open("u2", "self")
	store.names = map[string]string{"u1": "First <Person>"}
	for _, careless := range []bool{false, true} {
		store.careless = careless
		page := answer(t, session("boss", "a1", nil), r, "account", nil)
		if ids, names := listed(t, page, "id"), listed(t, page, "person"); !slices.Equal(ids, []string{third, second, first}) || !slices.Equal(names, []string{"First <Person>", "u2", "First <Person>"}) {
			t.Errorf("the account's owner reads %v of %v (with a careless query: %v)", ids, names, careless)
		}
	}
	record := answer(t, session("boss", "a1", nil), r, "account", nil)["records"].([]any)[0]
	if want := (map[string]any{"id": third, "person": "First <Person>", "statement": "u1 in a1", "client": "helper", "surface": "chat", "state": "active",
		"startedAt": stored(now.Add(-2 * time.Second)), "lastActivityAt": stored(now.Add(-2 * time.Second)), "steps": 1.0}); !reflect.DeepEqual(record, want) {
		t.Errorf("a record is %v, want %v", record, want)
	}
	if got := listed(t, answer(t, session("rival", "a2", nil), r, "account", nil), "id"); !slices.Equal(got, []string{elsewhere}) {
		t.Errorf("the other account's owner reads %v", got)
	}
	if got := listed(t, answer(t, session("founder", "self", nil), r, "account", nil), "id"); !slices.Equal(got, []string{home}) {
		t.Errorf("the primary account's owner reads %v", got)
	}

	for what, ctx := range map[string]context.Context{
		"an admin of the account":               session("admin", "a1", nil),
		"a developer of the account":            session("developer", "a1", nil),
		"a member":                              session("u1", "a1", nil),
		"a viewer":                              session("guest", "a1", nil),
		"another account's owner, a member":     session("rival", "a1", nil),
		"the owner, in an account not theirs":   session("boss", "a2", nil),
		"the instance's owner, a viewer there":  session("founder", "a1", nil),
		"an admin of the instance, admin there": session("manager", "a1", nil),
		"a developer of the instance":           session("engineer", "self", nil),
		"an admin of the instance":              session("manager", "self", nil),
	} {
		store.reads = nil
		if got, err := ask(ctx, r, "account", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || len(store.reads) != 0 {
			t.Errorf("%s: %v %v, after reading %v", what, got, err, store.reads)
		}
	}
	// Somebody else owns the primary account. Then they read it, and so does whoever owns the
	// instance. A developer and an admin of the instance do not.
	at.change("v1:accounts:account", "self", map[string]any{"ownerUserId": "v1:identity:user:u1", "separateOwnership": true})
	for _, owner := range []string{"founder", "u1"} {
		if got := listed(t, answer(t, session(owner, "self", nil), r, "account", nil), "id"); !slices.Equal(got, []string{home}) {
			t.Errorf("with two owners, %s reads %v", owner, got)
		}
	}
	for _, other := range []string{"engineer", "manager", "u2", "reader"} {
		if got, err := ask(session(other, "self", nil), r, "account", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("with two owners, %s: %v %v", other, got, err)
		}
	}

	// An assistant is refused for the owner too, before anybody asks who they are.
	at.asked = 0
	if got, err := ask(through("boss", "a1"), r, "account", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || at.asked != 0 {
		t.Errorf("an assistant for the account's owner: %v %v, after %d queries", got, err, at.asked)
	}

	// Its pages are workMine's.
	for range 20 {
		open("u2", "a1")
	}
	page := answer(t, session("boss", "a1", nil), r, "account", nil)
	rest := answer(t, session("boss", "a1", nil), r, "account", map[string]any{"after": page["next"]})
	if _, more := rest["next"]; more || len(listed(t, page, "id")) != 20 || !slices.Equal(listed(t, rest, "id"), []string{third, second, first}) {
		t.Errorf("23 goals come as %v and then %v", page, rest)
	}
	if got, err := ask(session("boss", "a1", nil), r, "account", map[string]any{"after": "no marker"}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("after no marker: %v %v", got, err)
	}
}

// A read of the record that failed is said to have failed. It is never an empty
// list, a goal that is not there or a caller who may not ask.
func TestAReadThatFailedIsNoAnswer(t *testing.T) {
	discoverytest.BothWays(t, testAReadThatFailedIsNoAnswer)
}

func testAReadThatFailedIsNoAnswer(t *testing.T) {
	r, store, at, now := readers(t)
	var goal Ticket
	for range 21 {
		*now = now.Add(time.Second)
		goal = begin(t, r, chat, pause)
	}
	calls := map[string]struct {
		ctx     context.Context
		args    map[string]any
		queries []string
	}{
		"mine":    {session("u1", "self", nil), nil, []string{"workGoalsOfPerson", "workRunsOfGoals", "workStepsOfRuns"}},
		"one":     {session("u1", "self", nil), map[string]any{"id": goal.Goal}, []string{"workRecorderGoal", "workRunsOfGoals", "workStepsOfRuns"}},
		"account": {session("founder", "self", nil), nil, []string{"workGoalsInAccount", "workRunsOfGoals", "workStepsOfRuns", "name"}},
	}
	failed := func(what string, got map[string]any, err error) {
		t.Helper()
		if got != nil || err == nil || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v %v", what, got, err)
		}
	}
	for method, c := range calls {
		store.reads = nil
		answer(t, c.ctx, r, method, c.args)
		if asked := slices.Compact(slices.Sorted(slices.Values(store.reads))); !slices.Equal(asked, slices.Sorted(slices.Values(c.queries))) {
			t.Fatalf("%s reads %v, and this test has %v fail", method, asked, c.queries)
		}
		for _, query := range c.queries {
			store.failRead = query
			got, err := ask(c.ctx, r, method, c.args)
			failed(method+" without "+query, got, err)
			// A list has more pages of goals, runs and steps, and each is read.
			if method != "one" && query != "name" {
				store.failRead = query + " after"
				got, err = ask(c.ctx, r, method, c.args)
				failed(method+" without a later page of "+query, got, err)
			}
		}
		store.failRead = ""
		// Nor may any one read about the person fail. The engine answers no to
		// what it could not read, and does not always tell: then they are refused.
		said := 0
		for at.fails = 1; ; at.fails++ {
			at.asked = 0
			got, err := ask(c.ctx, r, method, c.args)
			if at.asked < at.fails {
				break
			}
			if told(c.ctx, r, at) {
				said++
				failed(fmt.Sprintf("%s without answer %d about the person", method, at.fails), got, err)
			} else if got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s without answer %d about the person: %v %v", method, at.fails, got, err)
			}
		}
		if said == 0 {
			t.Errorf("%s made no read about the person that the engine tells of", method)
		}
		at.fails = 0
	}
}

// told says whether the engine tells that it could not read something about
// the person of this session.
func told(ctx context.Context, r *Recorder, at *places) bool {
	at.asked = 0
	who, _ := auth.AccessFromContext(ctx)
	session, _ := auth.SessionAccountFromContext(ctx)
	ctx, failures := r.engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	_, err := r.engine.PersonAccounts(ctx, who.UserId)
	r.engine.MayAccessAccountContent(ctx, session.Account)
	r.engine.OrganizationCapable(ctx, session.Account, "read", resource)
	return err != nil || failures.Err() != nil
}

// runner answers a query in the engine's place.
type runner func(ctx context.Context, query string) (*memql.ExecuteResult, error)

func (f runner) Execute(ctx context.Context, query string) (*memql.ExecuteResult, error) {
	return f(ctx, query)
}

// What the engine could not read, or answered only in part, is a failure too.
// Every read is made as the instance, and none is answered from a node's cache.
func TestAnAnswerThatIsNotWholeIsAFailure(t *testing.T) {
	rows := func(ids ...string) *memql.ExecuteResult {
		found := &memqlv1.GraphBundle{}
		for _, id := range ids {
			found.Nodes = append(found.Nodes, &memqlv1.MemoryNode{Id: stepConcept + ":" + id})
		}
		return &memql.ExecuteResult{Bundle: found, Meta: &memql.ResultMeta{}}
	}
	read := func(answer runner) ([]map[string]any, string, error) {
		return engineRows{engine: answer}.read(t.Context(), "workStepsOfRuns", map[string]any{"runIds": []string{"R1"}}, "")
	}
	for what, answer := range map[string]runner{
		"a read that failed": func(context.Context, string) (*memql.ExecuteResult, error) {
			return nil, errors.New("the database did not answer")
		},
		"a read inside it that failed": func(ctx context.Context, _ string) (*memql.ExecuteResult, error) {
			auth.NoteReadFailure(ctx, errors.New("the database did not answer"))
			return rows(), nil
		},
		"no result": func(context.Context, string) (*memql.ExecuteResult, error) { return nil, nil },
		"no rows of its own": func(context.Context, string) (*memql.ExecuteResult, error) {
			return &memql.ExecuteResult{Meta: &memql.ResultMeta{}}, nil
		},
		"rows left out, and no marker to ask for them by": func(context.Context, string) (*memql.ExecuteResult, error) {
			cut := rows("S1", "S2")
			cut.SetHasMore(true)
			return cut, nil
		},
	} {
		if found, next, err := read(answer); found != nil || next != "" || err == nil {
			t.Errorf("%s: %v %q %v", what, found, next, err)
		}
	}

	found, next, err := read(func(ctx context.Context, query string) (*memql.ExecuteResult, error) {
		who, _ := auth.AccessFromContext(ctx)
		if who == nil || who.UserId != instanceActor || !memql.FreshReadFromContext(ctx) || !memql.RootsOnlyReadFromContext(ctx) || query != `query workStepsOfRuns(runIds: ["R1"])` {
			t.Errorf("%s was asked by %+v", query, who)
		}
		page := rows("S1", "S2")
		page.SetHasMore(true)
		page.SetCursor("after S2")
		return page, nil
	})
	if err != nil || next != "after S2" || len(found) != 2 || found[0]["id"] != "S1" || found[1]["id"] != "S2" {
		t.Errorf("a page reads %v %q %v", found, next, err)
	}
	// One row is all that a run's last step is.
	if found, _, err := read(func(context.Context, string) (*memql.ExecuteResult, error) {
		last := rows("S2")
		last.SetHasMore(true)
		return last, nil
	}); err != nil || len(found) != 1 {
		t.Errorf("the last step reads %v %v", found, err)
	}
}

// A person's name is asked for with the query that answers people who have been
// switched off too. It answers all that is known of a person, and their name
// alone is taken.
func TestTheNameOfAPerson(t *testing.T) {
	gone := map[string]any{"id": "v1:identity:user:u2", "displayName": "Second Person", "primaryEmail": "u2@example.test", "active": false, "suspendedAt": "2026-01-02T00:00:00Z"}
	for what, c := range map[string]struct {
		rows   []map[string]any
		failed error
		want   string
	}{
		"somebody switched off":      {rows: []map[string]any{gone}, want: "Second Person"},
		"somebody with no name":      {rows: []map[string]any{{"id": "v1:identity:user:u2"}}},
		"nobody":                     {},
		"others, and never theirs":   {rows: []map[string]any{{"id": "v1:identity:user:u1", "displayName": "First Person"}, gone}, want: "Second Person"},
		"a read that did not answer": {failed: errors.New("the database did not answer")},
	} {
		got, err := engineRows{engine: runner(func(ctx context.Context, query string) (*memql.ExecuteResult, error) {
			who, _ := auth.AccessFromContext(ctx)
			if who == nil || who.UserId != instanceActor || !memql.FreshReadFromContext(ctx) || query != `query searchUsers(memberIds: ["u2"])` {
				t.Errorf("%s was asked by %+v", query, who)
			}
			return memql.NewResultWithOutput(c.rows), c.failed
		})}.name(t.Context(), "u2")
		if got != c.want || (err != nil) != (c.failed != nil) {
			t.Errorf("%s: %q %v", what, got, err)
		}
	}
}

// More runs and steps than one read answers are read to the end.
func TestALongConversationIsReadToTheEnd(t *testing.T) {
	discoverytest.BothWays(t, testALongConversationIsReadToTheEnd)
}

func testALongConversationIsReadToTheEnd(t *testing.T) {
	r, store, _, now := readers(t)
	opened := begin(t, r, chat, pause)
	for seq := 2; seq <= 3*memoryPage+1; seq++ {
		if err := store.write(t.Context(), "workStepBegin", map[string]any{"stepId": fmt.Sprintf("STEP%d", 9999-seq), "runId": opened.Run, "ownerUserId": "u1", "accountId": "self",
			"seq": seq, "app": "fleet", "task": "t", "startedAt": stored(*now)}); err != nil {
			t.Fatal(err)
		}
	}
	steps := answer(t, session("u1", "self", nil), r, "one", map[string]any{"id": opened.Goal})["runs"].([]any)[0].(map[string]any)["steps"].([]any)
	for i, step := range steps {
		if step.(map[string]any)["seq"] != float64(i+1) {
			t.Fatalf("step %d is %v", i+1, step)
		}
	}
	if count := answer(t, session("u1", "self", nil), r, "mine", nil)["records"].([]any)[0].(map[string]any)["steps"]; len(steps) != 3*memoryPage+1 || count != float64(len(steps)) {
		t.Errorf("%d steps are shown and %v counted, want %d", len(steps), count, 3*memoryPage+1)
	}
	// A read that never comes to its end is a failure, and not a loop.
	store.stuck = true
	if got, err := ask(session("u1", "self", nil), r, "mine", nil); got != nil || err == nil {
		t.Errorf("with pages that do not move on: %v %v", got, err)
	}
}

// What Work's marks name is in its answers: the rows, their ids, each field and
// both ends of a page. The list of everybody's work is not offered.
func TestWorkOffersWhatItAnswers(t *testing.T) {
	discoverytest.BothWays(t, testWorkOffersWhatItAnswers)
}

func testWorkOffersWhatItAnswers(t *testing.T) {
	marks := map[string]discovery.Mark{}
	for _, m := range discovery.Marks() {
		if m.App == "work" {
			marks[m.Operation] = m
		}
	}
	if offered := slices.Sorted(maps.Keys(marks)); !slices.Equal(offered, []string{"workMine", "workOne"}) {
		t.Fatal("offered:", offered)
	}
	if name, purpose, ok := discovery.Registered("work"); !ok || name != "Work" || purpose != "See what was done for you, and through which agent provider." {
		t.Errorf("registered as %q, %q, %v", name, purpose, ok)
	}
	r, store, _, now := readers(t)
	goal := conversation(t, r, store, now)
	for range 20 {
		*now = now.Add(-time.Hour)
		begin(t, r, chat, pause)
	}
	*now = now.Add(20 * time.Hour)

	list := marks["workMine"]
	page := answer(t, through("u1", "self"), r, "mine", nil)
	read := list.Offered.Read
	rows, _ := page[read.Rows].([]any)
	if len(rows) != 20 || rows[0].(map[string]any)[read.Key] != goal.Goal {
		t.Fatalf("no rows with their id at %q under %q: %v", read.Key, read.Rows, page)
	}
	if list.Inputs[read.After] != discovery.Cursor || len(list.Inputs) != 1 {
		t.Errorf("the next page is asked for by %v", list.Inputs)
	}
	if rest := answer(t, through("u1", "self"), r, "mine", map[string]any{read.After: page[read.Next]}); len(rest[read.Rows].([]any)) != 1 {
		t.Errorf("the page after %q by %q is %v", read.Next, read.After, rest)
	}
	one := marks["workOne"]
	if one.RecordType != "work" || !one.RequiresRecord || !maps.Equal(one.Inputs, map[string]string{"id": discovery.Record}) {
		t.Errorf("one is asked for by %v of a %q", one.Inputs, one.RecordType)
	}
	for operation, record := range map[string]any{"workMine": rows[0], "workOne": answer(t, through("u1", "self"), r, "one", map[string]any{"id": goal.Goal})} {
		fields := record.(map[string]any)
		delete(fields, "id")
		var want []string
		for _, field := range marks[operation].Offered.Read.Fields {
			want = append(want, field.Name)
		}
		if got := slices.Sorted(maps.Keys(fields)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("%s answers %v and offers %v", operation, got, want)
		}
		if again := marks[operation].Offered.Read.ReadAgainSeconds; again != 60 {
			t.Errorf("%s is worth asking for again after %d seconds", operation, again)
		}
	}
}

// The door for assistants cuts these answers down to the fields of each mark.
// Its tests read them from files, so each file has to hold what Work answers.
// Work draws new ids every time, and the files have fixed ones in their place.
func TestTheFilesTheDoorsTestsReadAreWorksAnswers(t *testing.T) {
	discoverytest.BothWays(t, testTheFilesTheDoorsTestsReadAreWorksAnswers)
}

func testTheFilesTheDoorsTestsReadAreWorksAnswers(t *testing.T) {
	r, store, _, now := readers(t)
	goal := conversation(t, r, store, now)
	fixed := strings.NewReplacer(goal.Goal, "goal-1", goal.Run, "later-run")
	for operation, call := range map[string]struct {
		method string
		args   map[string]any
	}{"workMine": {"mine", nil}, "workOne": {"one", map[string]any{"id": goal.Goal}}} {
		data, err := json.Marshal(answer(t, through("u1", "self"), r, call.method, call.args))
		if err != nil {
			t.Fatal(operation, err)
		}
		said := fixed.Replace(string(data))
		file, err := os.ReadFile("testdata/assistant/" + operation + ".json")
		var kept, answered any
		if err == nil {
			err = json.Unmarshal(file, &kept)
		}
		if err != nil || json.Unmarshal([]byte(said), &answered) != nil || !reflect.DeepEqual(kept, answered) {
			t.Errorf("the file of %s does not hold what is answered (%v):\n%s", operation, err, said)
		}
	}
}

// The catalogue offers a goal's own task to the person it is about, and keeps a
// goal it could not read apart from one that is not there.
func TestTheCatalogueLooksAtTheGoalItself(t *testing.T) {
	r, store, _ := fixture()
	mine := begin(t, r, chat, pause)
	o := chat
	o.Person = "u2"
	theirs := begin(t, r, o, pause)
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.RegisterIntegration(r); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, id, fail string
		want           bool
	}{
		{"the person's goal", mine.Goal, "", true},
		{"another person's", theirs.Goal, "", false},
		{"one that is not there", "NOSUCHGOAL", "", false},
		{"one that could not be read", mine.Goal, "workRecorderGoal", false},
	} {
		store.failRead = c.fail
		ctx, failures := auth.ContextWithReadFailures(context.Background())
		request := discovery.Request{Engine: engine, Target: discovery.Target{ID: c.id, Kind: "work"},
			Session: memql.DiscoverySession{Person: "u1", Account: memql.PersonAccount{AccountID: "self"}}}
		request.Facts = inspectGoal(discovery.Asking(ctx), request)
		if got := itsPersons(ctx, request); got != c.want || (failures.Err() != nil) != (c.fail != "") {
			t.Errorf("%s: %v, with %v noted", c.what, got, failures.Err())
		}
	}
}

// Whoever may read their work reads it, or is told that something could not be
// read. They are not told that it is not theirs.
func TestNoWorkIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoWorkIsRefusedForWhatWasNotRead)
}

func testNoWorkIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin} {
		r := &Recorder{engine: discoverytest.Instance(t, role, false, "")}
		for _, account := range discoverytest.Accounts() {
			discoverytest.NeverRefused(t, fmt.Sprintf("the work in %s of its %s", account, role), discoverytest.AssistantIn(role, account), func(ctx context.Context) error {
				_, _, _, err := r.reader(ctx, discoverytest.Person)
				return err
			})
		}
	}
}
