package work

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// memoryRows stands in for the engine behind the recorder: the rows by id,
// each mutation by name, the version a row was last written as, and the gate
// that serializes a run's writes across nodes, as one lock a key.
type memoryRows struct {
	mu       sync.Mutex
	rows     map[string]map[string]any
	versions map[string]time.Time
	gates    map[string]*sync.Mutex
	writes   []string // the mutations made, in order

	reads []string          // the queries asked, in order
	names map[string]string // what people are called

	before      func(mutation string) // what another node does just before a write
	careless    bool                  // the lists' queries answer everybody's rows
	stuck       bool                  // a page is followed by itself
	failRead    string                // a query that cannot be read, or "<query> after" for its later pages
	failWrite   string                // a mutation that cannot be written
	failLock    bool
	failVerify  bool // a gate lost while held
	failVersion bool // a row refused as the version it is
}

// kinds says which row each mutation inserts; the rest change a row.
var kinds = map[string]struct {
	concept, id string
	stamp       map[string]any
}{
	"workGoalOpen":  {goalConcept, "goalId", map[string]any{"origin": "user", "requestedVia": "assistant", "status": "active"}},
	"workRunStart":  {runConcept, "runId", map[string]any{"driver": "assistant", "place": "cluster", "status": "running"}},
	"workStepBegin": {stepConcept, "stepId", map[string]any{"status": "running"}},
}

var changes = map[string]string{
	"workStepEnd": "stepId", "workRunTouch": "runId", "workRunClose": "runId", "workGoalClose": "goalId",
}

func newMemoryRows() *memoryRows {
	return &memoryRows{rows: map[string]map[string]any{}, versions: map[string]time.Time{}, gates: map[string]*sync.Mutex{}}
}

// memoryPage is how many runs or steps memoryRows answers at once.
const memoryPage = 7

// read answers a query as the instance, which reads every person's rows. As the
// engine does, it answers a list a page at a time in the order of its text, and
// marks the next page after every full one.
func (m *memoryRows) read(_ context.Context, query string, args map[string]any, after string) ([]map[string]any, string, error) {
	m.mu.Lock()
	m.reads = append(m.reads, query)
	var out []map[string]any
	var place func(row map[string]any) string // where a row is in its list
	size := memoryPage
	of := func(concept, key string, parents any) {
		place = func(row map[string]any) string { return text(row, "id") }
		for _, row := range m.rows {
			if row["concept"] == concept && slices.Contains(parents.([]string), text(row, key)) {
				out = append(out, maps.Clone(row))
			}
		}
		slices.SortFunc(out, func(a, b map[string]any) int { return cmp.Compare(place(a), place(b)) })
	}
	if m.failRead == query || after != "" && m.failRead == query+" after" {
		m.mu.Unlock()
		return nil, "", errors.New("the database did not answer")
	}
	switch query {
	case "workGoalsOfPerson", "workGoalsInAccount":
		size = 20
		place = func(row map[string]any) string { return text(row, "startedAt") + " " + text(row, "id") }
		for _, row := range m.rows {
			person, all := args["ownerUserId"].(string)
			if row["concept"] == goalConcept && (m.careless || same(text(row, "accountId"), args["accountId"].(string)) && (!all || same(text(row, "ownerUserId"), person))) {
				out = append(out, maps.Clone(row))
			}
		}
		slices.SortFunc(out, func(a, b map[string]any) int { return cmp.Compare(place(b), place(a)) })
	case "workRunsOfGoals":
		of(runConcept, "goalId", args["goalIds"])
	case "workStepsOfRuns":
		of(stepConcept, "runId", args["runIds"])
	case "workRecorderGoal", "workRecorderRun", "workRecorderStep":
		for key, concept := range map[string]string{"goalId": goalConcept, "runId": runConcept, "stepId": stepConcept} {
			if id, ok := args[key].(string); ok {
				if row, found := m.rows[id]; found && row["concept"] == concept {
					out = append(out, maps.Clone(row))
				}
			}
		}
	case "workRecorderLastStep":
		var last map[string]any
		for _, row := range m.rows {
			if row["concept"] == stepConcept && row["runId"] == args["runId"] && (last == nil || row["seq"].(int) > last["seq"].(int)) {
				last = row
			}
		}
		if last != nil {
			out = append(out, maps.Clone(last))
		}
	default:
		m.mu.Unlock()
		return nil, "", fmt.Errorf("no query %s", query)
	}
	for _, row := range out {
		row["createdAt"] = m.versions[row["id"].(string)]
	}
	stuck := m.stuck
	m.mu.Unlock()
	// Time between a read and the write that follows it, as a database takes.
	time.Sleep(time.Millisecond)
	if place == nil {
		return out, "", nil
	}
	if after != "" && !stuck {
		at := slices.IndexFunc(out, func(row map[string]any) bool { return "after "+place(row) == after })
		if at < 0 {
			return nil, "", fmt.Errorf("%w: %s", memql.ErrCursorMalformed, after)
		}
		out = out[at+1:]
	}
	if len(out) < size {
		return out, "", nil
	}
	return out[:size], "after " + place(out[size-1]), nil
}

func (m *memoryRows) name(_ context.Context, person string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads = append(m.reads, "name")
	if m.failRead == "name" {
		return "", errors.New("the database did not answer")
	}
	return m.names[person], nil
}

func (m *memoryRows) write(_ context.Context, mutation string, args map[string]any) error {
	if m.before != nil {
		m.before(mutation)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.put(mutation, args)
}

// writeOver compares and writes in one step, as the engine's fence does.
func (m *memoryRows) writeOver(_ context.Context, mutation string, args map[string]any, _, id string, version time.Time) error {
	if m.before != nil {
		m.before(mutation)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failVersion || !m.versions[id].Equal(version) {
		return fmt.Errorf("%s: %w", mutation, memql.ErrRowVersionChanged)
	}
	return m.put(mutation, args)
}

func (m *memoryRows) put(mutation string, args map[string]any) error {
	if mutation == m.failWrite {
		return errors.New("the database did not take the write")
	}
	m.writes = append(m.writes, mutation)
	version := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(len(m.writes)) * time.Microsecond)
	if kind, ok := kinds[mutation]; ok {
		id := args[kind.id].(string)
		m.versions[id] = version
		row := map[string]any{"id": id, "concept": kind.concept}
		for k, v := range args {
			if k != kind.id {
				row[k] = v
			}
		}
		maps.Copy(row, kind.stamp)
		if mutation == "workRunStart" {
			row["heartbeatAt"] = args["startedAt"]
		}
		m.rows[id] = row
		return nil
	}
	key, ok := changes[mutation]
	if !ok {
		return fmt.Errorf("no mutation %s", mutation)
	}
	row, found := m.rows[args[key].(string)]
	if !found {
		return fmt.Errorf("%s: no such row", mutation)
	}
	m.versions[args[key].(string)] = version
	for k, v := range args {
		if k != key {
			row[k] = v
		}
	}
	if mutation == "workGoalClose" {
		row["status"] = "closed"
	}
	return nil
}

func (m *memoryRows) lock(_ context.Context, key string) (gate, error) {
	m.mu.Lock()
	if m.failLock {
		m.mu.Unlock()
		return nil, memql.ErrWriteGateBusy
	}
	held := m.gates[key]
	if held == nil {
		held = &sync.Mutex{}
		m.gates[key] = held
	}
	lost := m.failVerify
	m.mu.Unlock()
	held.Lock()
	return memoryGate{held, lost}, nil
}

type memoryGate struct {
	mu   *sync.Mutex
	lost bool
}

func (g memoryGate) Verify(context.Context) error {
	if g.lost {
		return memql.ErrWriteGateBusy
	}
	return nil
}

func (g memoryGate) Release() { g.mu.Unlock() }

func (m *memoryRows) row(t *testing.T, id string) map[string]any {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.rows[id]
	if !ok {
		t.Fatalf("there is no row %s", id)
	}
	return maps.Clone(row)
}

func (m *memoryRows) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.writes)
}

// made counts the writes by one mutation.
func (m *memoryRows) made(mutation string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, w := range m.writes {
		if w == mutation {
			n++
		}
	}
	return n
}

// fixture is a recorder over memory, with a clock the test moves.
func fixture() (*Recorder, *memoryRows, *time.Time) {
	store := newMemoryRows()
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	return &Recorder{rows: store, now: func() time.Time { return at }}, store, &at
}

var (
	chat  = Origin{Person: "u1", Account: "self", Client: "helper", Surface: "chat", Statement: "pause the studio machine"}
	pause = Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}
)

// stored is a time as the record keeps it.
func stored(at time.Time) string { return (&Recorder{now: func() time.Time { return at }}).stamp() }

func begin(t *testing.T, r *Recorder, o Origin, s Step) Ticket {
	t.Helper()
	ticket, err := r.Begin(t.Context(), o, s)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	return ticket
}

func end(t *testing.T, r *Recorder, ticket Ticket, status, refusal, errorRef string) {
	t.Helper()
	if err := r.End(t.Context(), ticket, status, refusal, errorRef); err != nil {
		t.Fatalf("end: %v", err)
	}
}

func holds(t *testing.T, what string, row map[string]any, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if row[k] != v {
			t.Errorf("the %s's %s is %v, want %v", what, k, row[k], v)
		}
	}
}

func TestBeginOpensGoalRunAndStep(t *testing.T) {
	r, store, _ := fixture()
	ticket := begin(t, r, chat, pause)
	// Every digit is there, so that a list sorted by its text is in order.
	const now = "2026-03-01T09:00:00.000000000Z"
	if ticket.Goal == "" || ticket.Run == "" || ticket.Step == "" || ticket.Page {
		t.Fatalf("the ticket is %+v", ticket)
	}
	holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"statement": chat.Statement, "origin": "user", "requestedVia": "assistant",
		"client": "helper", "surface": "chat", "status": "active", "ownerUserId": "u1", "accountId": "self", "startedAt": now})
	holds(t, "run", store.row(t, ticket.Run), map[string]any{"goalId": ticket.Goal, "driver": "assistant", "place": "cluster",
		"status": "running", "ownerUserId": "u1", "accountId": "self", "startedAt": now, "heartbeatAt": now})
	holds(t, "step", store.row(t, ticket.Step), map[string]any{"runId": ticket.Run, "seq": 1, "app": "fleet", "task": "fleetPause.pause",
		"recordId": "m1", "status": "running", "ownerUserId": "u1", "accountId": "self", "startedAt": now})
}

// A canonical id of the person or the account is stored as the bare one, so
// either spelling of it is the same person in the same account.
func TestAPersonAndAccountAreTakenInEitherSpelling(t *testing.T) {
	r, store, _ := fixture()
	o := chat
	o.Person, o.Account = "v1:identity:user:u1", "v1:accounts:account:self"
	first := begin(t, r, o, pause)
	holds(t, "goal", store.row(t, first.Goal), map[string]any{"ownerUserId": "u1", "accountId": "self"})
	again := chat
	again.Goal, again.Run = goalConcept+":"+first.Goal, runConcept+":"+first.Run
	if second := begin(t, r, again, pause); second.Goal != first.Goal || second.Run != first.Run {
		t.Errorf("the other spelling opened %+v, want to carry on with %+v", second, first)
	}
}

func TestEndClosesTheStep(t *testing.T) {
	for _, c := range []struct{ status, refusal, errorRef string }{
		{status: "done"},
		{status: "refused", refusal: "not_allowed"},
		{status: "failed", errorRef: "ERR-0123"},
	} {
		t.Run(c.status, func(t *testing.T) {
			r, store, at := fixture()
			ticket := begin(t, r, chat, pause)
			*at = at.Add(3 * time.Second)
			end(t, r, ticket, c.status, c.refusal, c.errorRef)
			now := stored(*at)
			step := store.row(t, ticket.Step)
			holds(t, "step", step, map[string]any{"status": c.status, "finishedAt": now})
			for field, want := range map[string]string{"refusal": c.refusal, "errorRef": c.errorRef} {
				if got, _ := step[field].(string); got != want {
					t.Errorf("the step's %s is %q, want %q", field, got, want)
				}
			}
			holds(t, "run", store.row(t, ticket.Run), map[string]any{"heartbeatAt": now, "status": "running"})
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "active"})
		})
	}
}

func TestEndRefusesWhatItCannotRecord(t *testing.T) {
	r, store, _ := fixture()
	ticket := begin(t, r, chat, pause)
	other := begin(t, r, chat, pause)
	anothers := begin(t, r, chat, pause)
	store.rows[anothers.Step]["ownerUserId"] = "u2"
	before := store.count()
	missing, mixed, crossed, nowhere := ticket, ticket, ticket, ticket
	missing.Step, mixed.Step, crossed.Goal, nowhere.Goal = "NOSUCHSTEP", other.Step, other.Goal, ""
	for name, c := range map[string]struct {
		ticket Ticket
		status string
	}{
		"a status that ends nothing": {ticket, "running"},
		"no status":                  {ticket, ""},
		"a step that does not exist": {missing, "done"},
		"another run's step":         {mixed, "done"},
		"another run's goal":         {crossed, "done"},
		"no goal":                    {nowhere, "done"},
		"another person's step":      {anothers, "done"},
		"no ticket":                  {Ticket{}, "done"},
		"ids that Begin never gave":  {Ticket{Goal: ticket.Goal, Run: ticket.Run, Step: ticket.Step}, "done"},
	} {
		if err := r.End(t.Context(), c.ticket, c.status, "", ""); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if store.count() != before {
		t.Errorf("a refused end wrote: %v", store.writes[before:])
	}
}

func TestAChatCarriesOnWithItsGoalAndRun(t *testing.T) {
	r, store, at := fixture()
	first := begin(t, r, chat, pause)
	end(t, r, first, "done", "", "")
	*at = at.Add(IdleAfter - time.Second)
	o := chat
	// The request is the same one, whatever its spacing.
	o.Goal, o.Run, o.Statement = first.Goal, first.Run, " pause\tthe studio \n\u00a0machine\n"
	second := begin(t, r, o, Step{App: "fleet", Task: "fleetPause.resume"})
	if second.Goal != first.Goal || second.Run != first.Run || second.Step == first.Step {
		t.Fatalf("the second ticket is %+v after %+v", second, first)
	}
	holds(t, "step", store.row(t, second.Step), map[string]any{"runId": first.Run, "seq": 2})
	if _, ok := store.row(t, second.Step)["recordId"]; ok {
		t.Error("a step that named no record holds one")
	}
	holds(t, "goal", store.row(t, first.Goal), map[string]any{"statement": chat.Statement})
}

func TestAChatDoesNotJoinWhatIsNotItsOwn(t *testing.T) {
	for _, c := range []struct {
		name  string
		first func(*Origin)                 // what the run was opened as
		then  func(*Origin, *time.Time)     // what the second call is
		same  func(*Origin, Ticket, Ticket) // which ids it sends
	}{
		{name: "another person's ids", then: func(o *Origin, _ *time.Time) { o.Person = "u2" }},
		{name: "another account's", then: func(o *Origin, _ *time.Time) { o.Account = "a2" }},
		{name: "another client's", then: func(o *Origin, _ *time.Time) { o.Client = "other" }},
		{name: "a page's", first: func(o *Origin) { o.Surface = "page" }},
		{name: "another request's", then: func(o *Origin, _ *time.Time) { o.Statement = "start it again" }},
		{name: "those of a request with its spaces elsewhere",
			first: func(o *Origin) { o.Statement = "leave it now here" },
			then:  func(o *Origin, _ *time.Time) { o.Statement = "leave it nowhere" }},
		{name: "those of a request that said less", then: func(o *Origin, _ *time.Time) { o.Statement += " for an hour" }},
		{name: "those of a request in other letters", then: func(o *Origin, _ *time.Time) { o.Statement = strings.ToUpper(o.Statement) }},
		{name: "a run idle for 31 minutes", then: func(_ *Origin, at *time.Time) { *at = at.Add(31 * time.Minute) }},
		{name: "a run idle for 30 minutes", then: func(_ *Origin, at *time.Time) { *at = at.Add(IdleAfter) }},
		{name: "ids that do not exist", same: func(o *Origin, _, _ Ticket) { o.Goal, o.Run = "NOSUCHGOAL", "NOSUCHRUN" }},
		{name: "a goal without its run", same: func(o *Origin, mine, _ Ticket) { o.Goal, o.Run = mine.Goal, "" }},
		{name: "a run without its goal", same: func(o *Origin, mine, _ Ticket) { o.Goal, o.Run = "", mine.Run }},
		{name: "a run of another goal", same: func(o *Origin, mine, other Ticket) { o.Goal, o.Run = mine.Goal, other.Run }},
		{name: "ids that are not ids", same: func(o *Origin, mine, _ Ticket) { o.Goal, o.Run = mine.Goal+`" || true || "`, mine.Run+"\n" }},
		{name: "another row's ids", same: func(o *Origin, mine, _ Ticket) { o.Goal, o.Run = mine.Run, mine.Goal }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, store, at := fixture()
			opened := chat
			if c.first != nil {
				c.first(&opened)
			}
			mine, other := begin(t, r, opened, pause), begin(t, r, opened, pause)
			o := chat
			o.Goal, o.Run = mine.Goal, mine.Run
			if c.then != nil {
				c.then(&o, at)
			}
			if c.same != nil {
				c.same(&o, mine, other)
			}
			got := begin(t, r, o, pause)
			if slices.Contains([]string{mine.Goal, other.Goal}, got.Goal) || slices.Contains([]string{mine.Run, other.Run}, got.Run) {
				t.Fatalf("joined %+v with %+v", got, mine)
			}
			holds(t, "goal", store.row(t, got.Goal), map[string]any{"statement": o.Statement, "ownerUserId": o.Person, "accountId": o.Account, "client": o.Client})
			holds(t, "step", store.row(t, got.Step), map[string]any{"runId": got.Run, "seq": 1})
			holds(t, "step before", store.row(t, mine.Step), map[string]any{"runId": mine.Run, "seq": 1})
		})
	}
}

// A run that is closed, or a goal or run that is not wholly the person's in
// this account, is not carried on with, however its ids were come by.
func TestAChatDoesNotJoinARowThatDoesNotFit(t *testing.T) {
	for name, change := range map[string]func(goal, run map[string]any){
		"a closed run":                   func(_, run map[string]any) { run["status"] = "succeeded" },
		"another person's goal":          func(goal, _ map[string]any) { goal["ownerUserId"] = "u2" },
		"another person's run":           func(_, run map[string]any) { run["ownerUserId"] = "u2" },
		"another account's goal":         func(goal, _ map[string]any) { goal["accountId"] = "a2" },
		"another account's run":          func(_, run map[string]any) { run["accountId"] = "a2" },
		"a run with no readable time":    func(_, run map[string]any) { run["heartbeatAt"] = "" },
		"a goal that names no one":       func(goal, _ map[string]any) { delete(goal, "ownerUserId") },
		"a goal from a page":             func(goal, _ map[string]any) { goal["surface"] = "page" },
		"a run of a goal not named here": func(_, run map[string]any) { run["goalId"] = "OTHERGOAL" },
	} {
		t.Run(name, func(t *testing.T) {
			r, store, _ := fixture()
			first := begin(t, r, chat, pause)
			change(store.rows[first.Goal], store.rows[first.Run])
			o := chat
			o.Goal, o.Run = first.Goal, first.Run
			if got := begin(t, r, o, pause); got.Goal == first.Goal || got.Run == first.Run {
				t.Fatalf("joined %+v with %+v", got, first)
			}
		})
	}
}

// A database that is slow for a moment must not split a person's work into new
// goals: a read or a gate that fails is the answer, and nothing is written.
func TestAFailedReadIsAFailure(t *testing.T) {
	for name, fail := range map[string]func(*memoryRows){
		"the goal":       func(m *memoryRows) { m.failRead = "workRecorderGoal" },
		"the run":        func(m *memoryRows) { m.failRead = "workRecorderRun" },
		"the last step":  func(m *memoryRows) { m.failRead = "workRecorderLastStep" },
		"the run's gate": func(m *memoryRows) { m.failLock = true },
		"the gate, lost": func(m *memoryRows) { m.failVerify = true },
	} {
		t.Run(name, func(t *testing.T) {
			r, store, _ := fixture()
			first := begin(t, r, chat, pause)
			o := chat
			o.Goal, o.Run = first.Goal, first.Run
			before := store.count()
			fail(store)
			if got, err := r.Begin(t.Context(), o, pause); err == nil || got != (Ticket{}) {
				t.Fatalf("answered %+v, %v", got, err)
			}
			if store.count() != before {
				t.Errorf("wrote %v", store.writes[before:])
			}
		})
	}
}

// The action must not run when its step was not written.
func TestAFailedWriteIsAFailure(t *testing.T) {
	for _, mutation := range []string{"workGoalOpen", "workRunStart", "workStepBegin"} {
		r, store, _ := fixture()
		store.failWrite = mutation
		if got, err := r.Begin(t.Context(), chat, pause); err == nil || got != (Ticket{}) {
			t.Errorf("%s failed and Begin answered %+v, %v", mutation, got, err)
		}
	}
}

// A list reads goals and runs, so a write that fails part way leaves no goal,
// and no run without its step.
func TestBeginWritesTheGoalLast(t *testing.T) {
	r, store, _ := fixture()
	begin(t, r, chat, pause)
	if want := []string{"workStepBegin", "workRunStart", "workGoalOpen"}; !slices.Equal(store.writes, want) {
		t.Errorf("Begin wrote %v, want %v", store.writes, want)
	}
}

// Nothing in End numbers a step, so a busy gate holds nothing open: the action
// has already happened.
func TestEndTakesNoGate(t *testing.T) {
	for _, surface := range []string{"page", "chat"} {
		r, store, _ := fixture()
		o := chat
		o.Surface = surface
		ticket := begin(t, r, o, pause)
		store.failLock = true
		end(t, r, ticket, "done", "", "")
		holds(t, surface+" step", store.row(t, ticket.Step), map[string]any{"status": "done"})
		if surface == "page" {
			holds(t, "run", store.row(t, ticket.Run), map[string]any{"status": "succeeded"})
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "closed"})
		}
	}
}

// A press on a page closes its goal, so a ticket that names the goal of another
// press closes neither.
func TestATicketClosesNoOtherGoal(t *testing.T) {
	r, store, _ := fixture()
	o := chat
	o.Surface = "page"
	mine, other := begin(t, r, o, pause), begin(t, r, o, pause)
	before := store.count()
	crossed := mine
	crossed.Goal = other.Goal
	if err := r.End(t.Context(), crossed, "done", "", ""); err == nil {
		t.Error("the ticket was taken")
	}
	if store.count() != before {
		t.Errorf("it wrote %v", store.writes[before:])
	}
	end(t, r, mine, "done", "", "")
	holds(t, "goal", store.row(t, mine.Goal), map[string]any{"status": "closed"})
	holds(t, "other goal", store.row(t, other.Goal), map[string]any{"status": "active"})
}

func TestAFailureInsideEndIsAFailure(t *testing.T) {
	for name, fail := range map[string]func(*memoryRows){
		"reading the step": func(m *memoryRows) { m.failRead = "workRecorderStep" },
		"reading the run":  func(m *memoryRows) { m.failRead = "workRecorderRun" },
		"ending the step":  func(m *memoryRows) { m.failWrite = "workStepEnd" },
		"the heartbeat":    func(m *memoryRows) { m.failWrite = "workRunTouch" },
		"closing the run":  func(m *memoryRows) { m.failWrite = "workRunClose" },
		"closing the goal": func(m *memoryRows) { m.failWrite = "workGoalClose" },
	} {
		t.Run(name, func(t *testing.T) {
			r, store, at := fixture()
			o := chat
			o.Surface = "page"
			ticket := begin(t, r, o, pause)
			*at = at.Add(3 * time.Second)
			fail(store)
			if err := r.End(t.Context(), ticket, "done", "", ""); err == nil {
				t.Fatal("the failure was not said")
			}
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "active"})
		})
	}
}

func TestEndingAStepAgain(t *testing.T) {
	type outcome struct{ status, refusal, errorRef string }
	for _, c := range []struct {
		first  outcome
		others []outcome
	}{
		{outcome{status: "done"}, []outcome{{status: "failed", errorRef: "ERR-1"}, {status: "refused", refusal: "not_allowed"}}},
		{outcome{status: "refused", refusal: "not_allowed"}, []outcome{{status: "done"}, {status: "refused", refusal: "other"}}},
		{outcome{status: "failed", errorRef: "ERR-1"}, []outcome{{status: "done"}, {status: "failed", errorRef: "ERR-2"}}},
	} {
		t.Run(c.first.status, func(t *testing.T) {
			r, store, at := fixture()
			o := chat
			o.Surface = "page"
			ticket := begin(t, r, o, pause)
			end(t, r, ticket, c.first.status, c.first.refusal, c.first.errorRef)
			step, run, goal := store.row(t, ticket.Step), store.row(t, ticket.Run), store.row(t, ticket.Goal)
			*at = at.Add(time.Minute)
			end(t, r, ticket, c.first.status, c.first.refusal, c.first.errorRef)
			if n := store.made("workStepEnd"); n != 1 {
				t.Errorf("the step was written %d times", n)
			}
			for what, pair := range map[string][2]map[string]any{"step": {step, store.row(t, ticket.Step)},
				"run": {run, store.row(t, ticket.Run)}, "goal": {goal, store.row(t, ticket.Goal)}} {
				if !maps.Equal(pair[0], pair[1]) {
					t.Errorf("ending again changed the %s from %v to %v", what, pair[0], pair[1])
				}
			}
			before := store.count()
			for _, other := range c.others {
				if err := r.End(t.Context(), ticket, other.status, other.refusal, other.errorRef); err == nil {
					t.Errorf("%+v was taken after %+v", other, c.first)
				}
			}
			if store.count() != before {
				t.Errorf("a refused outcome wrote %v", store.writes[before:])
			}
		})
	}
}

// Two calls can hold one ticket at the same moment. The first to write the step
// stands, and the other is judged by what it finds there: with the same outcome
// it is taken and writes no step, with another it is refused and writes nothing.
func TestTwoEndsOfOneStepAtOnce(t *testing.T) {
	type outcome struct{ status, refusal, errorRef string }
	done, refused, failed := outcome{status: "done"}, outcome{status: "refused", refusal: "not_allowed"}, outcome{status: "failed", errorRef: "ERR-1"}
	for name, c := range map[string]struct {
		first, held outcome
		taken       bool
	}{
		"both done":                       {done, done, true},
		"both refused":                    {refused, refused, true},
		"both failed":                     {failed, failed, true},
		"done, then failed":               {done, failed, false},
		"failed, then done":               {failed, done, false},
		"refused, then for another cause": {refused, outcome{status: "refused", refusal: "other"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, store, at := fixture()
			o := chat
			o.Surface = "page"
			ticket := begin(t, r, o, pause)
			*at = at.Add(3 * time.Second)
			// The held call has read the step and not yet written it.
			settled := 0
			store.before = func(mutation string) {
				if mutation == "workStepEnd" {
					store.before = nil
					*at = at.Add(time.Second)
					end(t, r, ticket, c.first.status, c.first.refusal, c.first.errorRef)
					settled = len(store.writes)
				}
			}
			err := r.End(t.Context(), ticket, c.held.status, c.held.refusal, c.held.errorRef)
			if store.before != nil {
				t.Fatal("no other call came between")
			}
			if (err == nil) != c.taken {
				t.Errorf("the second is answered %v", err)
			}
			if !c.taken && len(store.writes) != settled {
				t.Errorf("the one that was refused wrote %v", store.writes[settled:])
			}
			if n := store.made("workStepEnd"); n != 1 {
				t.Errorf("the step was written %d times", n)
			}
			step := store.row(t, ticket.Step)
			holds(t, "step", step, map[string]any{"status": c.first.status, "finishedAt": stored(*at)})
			if text(step, "refusal") != c.first.refusal || text(step, "errorRef") != c.first.errorRef {
				t.Errorf("the step reads %v, want what the first wrote: %+v", step, c.first)
			}
			ran := map[bool]string{true: "succeeded", false: "failed"}[c.first.status == "done"]
			holds(t, "run", store.row(t, ticket.Run), map[string]any{"status": ran, "heartbeatAt": stored(*at)})
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "closed"})
		})
	}
}

// An End that failed part way is finished by the same call again, without
// writing the step a second time.
func TestEndingAgainFinishesWhatFailed(t *testing.T) {
	for _, mutation := range []string{"workRunTouch", "workRunClose", "workGoalClose"} {
		t.Run(mutation, func(t *testing.T) {
			r, store, at := fixture()
			o := chat
			o.Surface = "page"
			ticket := begin(t, r, o, pause)
			*at = at.Add(3 * time.Second)
			ended := stored(*at)
			store.failWrite = mutation
			if err := r.End(t.Context(), ticket, "done", "", ""); err == nil {
				t.Fatal("the failure was not said")
			}
			store.failWrite = ""
			*at = at.Add(time.Minute)
			end(t, r, ticket, "done", "", "")
			holds(t, "run", store.row(t, ticket.Run), map[string]any{"status": "succeeded", "heartbeatAt": ended})
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "closed"})
			holds(t, "step", store.row(t, ticket.Step), map[string]any{"status": "done", "finishedAt": ended})
			if n := store.made("workStepEnd"); n != 1 {
				t.Errorf("the step was written %d times", n)
			}
		})
	}
}

// Whether a heartbeat may be left as it is takes a read of the run, and a read
// that fails is not a yes.
func TestEndingAgainSaysThatTheRunCouldNotBeRead(t *testing.T) {
	r, store, at := fixture()
	ticket := begin(t, r, chat, pause)
	*at = at.Add(3 * time.Second)
	store.failWrite = "workRunTouch"
	if err := r.End(t.Context(), ticket, "done", "", ""); err == nil {
		t.Fatal("the failure was not said")
	}
	store.failWrite, store.failRead = "", "workRecorderRun"
	before := store.count()
	if err := r.End(t.Context(), ticket, "done", "", ""); err == nil {
		t.Error("ended again without reading the run")
	}
	if store.count() != before {
		t.Errorf("wrote %v", store.writes[before:])
	}
	store.failRead = ""
	end(t, r, ticket, "done", "", "")
	holds(t, "run", store.row(t, ticket.Run), map[string]any{"heartbeatAt": stored(*at)})
}

// atOnce is a run with n steps running, each with a node of its own to end it
// on, whose clock is a second ahead of the one before.
func atOnce(t *testing.T, r *Recorder, store *memoryRows, at time.Time, n int) ([]*Recorder, []Ticket) {
	t.Helper()
	first := begin(t, r, chat, pause)
	o := chat
	o.Goal, o.Run = first.Goal, first.Run
	nodes, tickets := []*Recorder{}, []Ticket{first}
	for i := range n {
		now := at.Add(time.Duration(i+1) * time.Second)
		nodes = append(nodes, &Recorder{rows: store, now: func() time.Time { return now }})
		if i > 0 {
			tickets = append(tickets, begin(t, r, o, pause))
		}
	}
	return nodes, tickets
}

// Steps of one run that end at the same moment on several nodes leave the time
// of the last of them, whichever is written last.
func TestAHeartbeatNeverGoesBack(t *testing.T) {
	r, store, at := fixture()
	nodes, tickets := atOnce(t, r, store, *at, 2)
	// The later step ends while the earlier one's heartbeat is on its way.
	store.before = func(mutation string) {
		if mutation == "workRunTouch" {
			store.before = nil
			end(t, nodes[1], tickets[1], "done", "", "")
		}
	}
	end(t, nodes[0], tickets[0], "done", "", "")
	holds(t, "run", store.row(t, tickets[0].Run), map[string]any{"heartbeatAt": stored(at.Add(2 * time.Second))})

	r, store, at = fixture()
	nodes, tickets = atOnce(t, r, store, *at, 8)
	var wait sync.WaitGroup
	for i, node := range nodes {
		wait.Go(func() {
			if err := node.End(context.Background(), tickets[i], "done", "", ""); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	holds(t, "run", store.row(t, tickets[0].Run), map[string]any{"heartbeatAt": stored(at.Add(8 * time.Second))})
}

// The latest step writes after all, however many earlier ones were written
// between its reading of the run and its turn.
func TestALaterHeartbeatIsWrittenOverEarlierOnes(t *testing.T) {
	r, store, at := fixture()
	nodes, tickets := atOnce(t, r, store, *at, 20)
	ended, last := 0, len(nodes)-1
	var earlier func(string)
	earlier = func(mutation string) {
		if mutation == "workRunTouch" && ended < last {
			store.before = nil
			end(t, nodes[ended], tickets[ended], "done", "", "")
			ended, store.before = ended+1, earlier
		}
	}
	store.before = earlier
	end(t, nodes[last], tickets[last], "done", "", "")
	if ended != last {
		t.Fatalf("%d of %d earlier steps ended first", ended, last)
	}
	holds(t, "run", store.row(t, tickets[0].Run), map[string]any{"heartbeatAt": stored(at.Add(20 * time.Second))})
}

// A step's end or a heartbeat that could not be written is a failure to say, and
// the same call again finishes it.
func TestAnEndThatCannotBeWrittenIsAFailure(t *testing.T) {
	for mutation, query := range map[string]string{"workStepEnd": "workRecorderStep", "workRunTouch": "workRecorderRun"} {
		for name, meet := range map[string]func(m *memoryRows, id string){
			"its turn was lost and the row cannot be read again": func(m *memoryRows, id string) {
				m.versions[id], m.failRead = m.versions[id].Add(time.Hour), query
			},
			"the version it read is refused": func(m *memoryRows, _ string) { m.failVersion = true },
		} {
			t.Run(mutation+": "+name, func(t *testing.T) {
				r, store, at := fixture()
				ticket := begin(t, r, chat, pause)
				*at = at.Add(3 * time.Second)
				store.before = func(made string) {
					if made == mutation {
						meet(store, map[string]string{"workStepEnd": ticket.Step, "workRunTouch": ticket.Run}[mutation])
					}
				}
				if err := r.End(t.Context(), ticket, "done", "", ""); err == nil {
					t.Fatal("the failure was not said")
				}
				store.before, store.failRead, store.failVersion = nil, "", false
				end(t, r, ticket, "done", "", "")
				holds(t, "step", store.row(t, ticket.Step), map[string]any{"status": "done", "finishedAt": stored(*at)})
				holds(t, "run", store.row(t, ticket.Run), map[string]any{"heartbeatAt": stored(*at)})
			})
		}
	}
}

// Ending an earlier step again does not take the run's heartbeat back.
func TestEndingAgainKeepsALaterHeartbeat(t *testing.T) {
	r, store, at := fixture()
	first := begin(t, r, chat, pause)
	end(t, r, first, "done", "", "")
	o := chat
	o.Goal, o.Run = first.Goal, first.Run
	*at = at.Add(time.Minute)
	end(t, r, begin(t, r, o, pause), "done", "", "")
	later := stored(*at)
	end(t, r, first, "done", "", "")
	holds(t, "run", store.row(t, first.Run), map[string]any{"heartbeatAt": later})
}

// A step's record is a record's id, never text that could carry an argument or
// a result.
func TestOnlyAnIDIsStoredAsARecord(t *testing.T) {
	r, store, _ := fixture()
	for name, record := range map[string]string{
		"201 characters":      strings.Repeat("é", 201),
		"a space":             "the studio",
		"a space of its own":  "a\u00a0b",
		"a new line":          "m1\nm2",
		"a tab":               "m1\t",
		"a control character": "m1\x00",
	} {
		if _, err := r.Begin(t.Context(), chat, Step{App: "fleet", Task: "fleetPause.pause", Record: record}); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if store.count() != 0 {
		t.Errorf("a refused record wrote %v", store.writes)
	}
	for _, record := range []string{strings.Repeat("é", 200), "v1:fleet:machine:m-1_A", ""} {
		begin(t, r, chat, Step{App: "fleet", Task: "fleetPause.pause", Record: record})
	}
}

// Moving a leaver's rows to somebody else must not make the record name them.
func TestARowOfWorkKeepsItsPerson(t *testing.T) {
	for _, concept := range []string{goalConcept, runConcept, stepConcept} {
		if _, stays := memql.OwnerStampedAtBirth(concept); !stays {
			t.Errorf("a transfer would move %s", concept)
		}
	}
}

func TestAPagePressIsItsOwnGoal(t *testing.T) {
	for _, c := range []struct{ status, run string }{{"done", "succeeded"}, {"refused", "failed"}, {"failed", "failed"}} {
		t.Run(c.status, func(t *testing.T) {
			r, store, _ := fixture()
			before := begin(t, r, chat, pause)
			o := chat
			o.Surface, o.Goal, o.Run = "page", before.Goal, before.Run
			ticket := begin(t, r, o, pause)
			if !ticket.Page || ticket.Goal == before.Goal || ticket.Run == before.Run {
				t.Fatalf("the page's ticket is %+v after %+v", ticket, before)
			}
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"surface": "page", "status": "active"})
			end(t, r, ticket, c.status, "", "")
			holds(t, "run", store.row(t, ticket.Run), map[string]any{"status": c.run})
			holds(t, "goal", store.row(t, ticket.Goal), map[string]any{"status": "closed"})
			holds(t, "chat's run", store.row(t, before.Run), map[string]any{"status": "running"})
			holds(t, "chat's goal", store.row(t, before.Goal), map[string]any{"status": "active"})
		})
	}
}

func TestTwoStepsAtOnceGetDifferentNumbers(t *testing.T) {
	r, store, _ := fixture()
	first := begin(t, r, chat, pause)
	o := chat
	o.Goal, o.Run = first.Goal, first.Run
	// A second node: its own recorder over the same rows and gates.
	other := &Recorder{rows: store, now: r.now}
	var wait sync.WaitGroup
	tickets := make([]Ticket, 8)
	for i := range tickets {
		node := []*Recorder{r, other}[i%2]
		wait.Go(func() {
			ticket, err := node.Begin(context.Background(), o, pause)
			if err != nil {
				t.Error(err)
			}
			tickets[i] = ticket
		})
	}
	wait.Wait()
	var seqs []int
	for _, ticket := range tickets {
		if ticket.Run != first.Run {
			t.Fatalf("%+v did not carry on with %+v", ticket, first)
		}
		seqs = append(seqs, store.row(t, ticket.Step)["seq"].(int))
	}
	slices.Sort(seqs)
	if want := []int{2, 3, 4, 5, 6, 7, 8, 9}; !slices.Equal(seqs, want) {
		t.Errorf("the steps are numbered %v, want %v", seqs, want)
	}
}

func TestAStatementIsBounded(t *testing.T) {
	r, store, _ := fixture()
	for name, statement := range map[string]string{
		"2,001 characters": strings.Repeat("é", 2001),
		"an empty one":     "",
		"only space":       " \n\t",
	} {
		o := chat
		o.Statement = statement
		if _, err := r.Begin(t.Context(), o, pause); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if store.count() != 0 {
		t.Errorf("a refused statement wrote %v", store.writes)
	}
	o := chat
	o.Statement = strings.Repeat("é", 2000)
	begin(t, r, o, pause)
}

func TestBeginNeedsWhoAndWhat(t *testing.T) {
	r, store, _ := fixture()
	for name, change := range map[string]func(*Origin, *Step){
		"no person":       func(o *Origin, _ *Step) { o.Person = "" },
		"no account":      func(o *Origin, _ *Step) { o.Account = "" },
		"no client":       func(o *Origin, _ *Step) { o.Client = "" },
		"no surface":      func(o *Origin, _ *Step) { o.Surface = "" },
		"another surface": func(o *Origin, _ *Step) { o.Surface = "mail" },
		"no app":          func(_ *Origin, s *Step) { s.App = "" },
		"no task":         func(_ *Origin, s *Step) { s.Task = "" },
	} {
		o, s := chat, pause
		change(&o, &s)
		if _, err := r.Begin(t.Context(), o, s); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if store.count() != 0 {
		t.Errorf("a refused call wrote %v", store.writes)
	}
}

// loaded is an engine booted on the real tree of this program, without a
// database.
func loaded(t *testing.T) *memql.MemQLEngine {
	t.Helper()
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	e, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	e.Logger = logger
	if err := e.Init(memorynodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	return e
}

// Only the app's own Go writes a row or runs the recorder's reads: the engine
// refuses a client's call of a server-only construct, and any write of a
// server-written concept that is not the server's.
func TestOnlyTheServerWritesWork(t *testing.T) {
	e := loaded(t)
	for _, name := range []string{goalConcept, runConcept, stepConcept} {
		c, err := memorynodes.DefaultRegistry().Get(name)
		if err != nil || c == nil {
			t.Errorf("%s is not loaded: %v", name, err)
		} else if !c.ServerWritten {
			t.Errorf("%s is not server-written", name)
		}
	}
	mutations := []string{"workGoalOpen", "workRunStart", "workStepBegin", "workStepEnd", "workRunTouch", "workRunClose", "workGoalClose"}
	queries := []string{"workRecorderGoal", "workRecorderRun", "workRecorderStep", "workRecorderLastStep",
		"workGoalsOfPerson", "workGoalsInAccount", "workRunsOfGoals", "workStepsOfRuns"}
	for _, name := range slices.Concat(mutations, queries) {
		if f, ok := e.Functions().Lookup(name); !ok {
			t.Errorf("%s is not loaded", name)
		} else if !f.ServerOnly {
			t.Errorf("%s can be called by a client", name)
		}
	}
}
