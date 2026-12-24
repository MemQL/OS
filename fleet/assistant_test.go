package fleet

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/fleet/queue"
)

var readAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// oneMachine is Fleet's storage with one machine in it. It counts the
// transactions opened on it, and how often one ended the request for work that
// the machine has open. Each of them finds the machine as it is in stored, and
// what one that was committed made of it is in changed. reads has the answers to
// further queries, by how a query begins: the row it finds, or its error.
type oneMachine struct {
	opened, ended            int
	stored, written, changed []byte
	reads                    map[string]any
}

func (m *oneMachine) Connect(context.Context) (driver.Conn, error) { return m, nil }
func (*oneMachine) Driver() driver.Driver                          { return nil }
func (m *oneMachine) Prepare(query string) (driver.Stmt, error)    { return machineQuery{m, query}, nil }
func (*oneMachine) Close() error                                   { return nil }
func (m *oneMachine) Begin() (driver.Tx, error)                    { m.opened++; m.written = nil; return m, nil }
func (m *oneMachine) Commit() error                                { m.changed = m.written; return nil }
func (*oneMachine) Rollback() error                                { return nil }

type machineQuery struct {
	*oneMachine
	query string
}

func (machineQuery) NumInput() int { return -1 }
func (q machineQuery) Exec(args []driver.Value) (driver.Result, error) {
	switch {
	case strings.Contains(q.query, "INTO fleet_machine("):
		q.written = []byte(args[2].(string))
	case strings.Contains(q.query, "SET generation=generation+1"):
		q.ended++
	}
	return driver.RowsAffected(1), nil
}
func (q machineQuery) Query([]driver.Value) (driver.Rows, error) {
	for start, answer := range q.reads {
		if !strings.HasPrefix(q.query, start) {
			continue
		}
		if err, failed := answer.(error); failed {
			return nil, err
		}
		return &storedRows{answer.([]driver.Value)}, nil
	}
	switch {
	case strings.Contains(q.query, "FROM fleet_account"):
		return &storedRows{{int64(0), "{}"}}, nil
	case strings.Contains(q.query, "FROM fleet_machine"):
		return &storedRows{{q.stored, readAt.Add(-time.Second)}}, nil
	}
	return &storedRows{}, nil
}

type storedRows [][]driver.Value

func (r *storedRows) Columns() []string {
	if len(*r) == 0 {
		return nil
	}
	return make([]string, len((*r)[0]))
}
func (*storedRows) Close() error { return nil }
func (r *storedRows) Next(out []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	copy(out, (*r)[0])
	*r = (*r)[1:]
	return nil
}

const theOwner = "v1:identity:user:u1"

// ownersCall is a call of the machine's owner, whose token has these claims
// beside their name.
func ownersCall(claims map[string]any) context.Context { return callOf(theOwner, claims) }

func callOf(person string, claims map[string]any) context.Context {
	all := map[string]any{"sub": person}
	for name, value := range claims {
		all[name] = value
	}
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: person, Role: auth.RoleOwner})
	return auth.ContextWithSessionAccount(ctx, person, auth.SessionAccount{Account: "a1", SetBy: auth.SessionAccountChosen})
}

// through marks a call as an assistant's, for that person.
func through(ctx context.Context, person string) context.Context {
	return auth.ContextWithAssistantSession(ctx, auth.AssistantCaller{UserID: person, SessionID: "s1", Label: "helper", Account: "a1"})
}

// asked is a call to each of Fleet's methods that its owner may make.
var asked = map[string]map[string]any{
	"machines": nil, "pair": nil, "settings": nil,
	"pause": {"id": "m1", "paused": true}, "rename": {"id": "m1", "name": "attic"},
	"revoke": {"id": "m1"}, "manageRevoke": {"id": "m1"}, "private": {"id": "m1"},
	"share": {"id": "m1", "share": map[string]any{"People": []string{"u3"}}},
	"ask":   {"request": map[string]any{}}, "collect": {"ticket": "1"}, "cancel": {"ticket": "1"},
}

// withOneMachine is Fleet over that storage.
func withOneMachine(t *testing.T) (*provider, *oneMachine) {
	t.Helper()
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	engine.Logger = logger
	if err := engine.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(queue.StoredMachine{Agent: queue.Agent{Account: "a1", ID: "m1"}, Owner: queue.Actor{Account: "a1", Person: "u1"},
		Name: "studio", Models: []queue.Offer{{Name: "small-model", Context: 4096}}, Share: queue.Share{People: []string{"u2"}}})
	if err != nil {
		t.Fatal(err)
	}
	store := &oneMachine{stored: stored}
	db := sql.OpenDB(store)
	t.Cleanup(func() { db.Close() })
	return &provider{engine: engine, db: db, now: func() time.Time { return readAt }, resolve: func(context.Context, queue.Actor) (queue.Access, error) {
		return queue.Access{Role: "owner"}, nil
	}}, store
}

// An assistant reads the machines and pauses one exactly as its person does.
// Everything else Fleet does is refused to it before the storage is opened.
func TestFleetAdmitsAnAssistantForWhatItOffers(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	offered := map[string]string{"machines": `"name":"studio"`, "pause": `{"ok":true}`}
	for method, says := range offered {
		own, err := p.run(ownersCall(nil), method, asked[method])
		if err != nil || len(own) != 1 || !strings.Contains(string(own[0].Payload), says) {
			t.Fatalf("the person's own %s: %v %v", method, own, err)
		}
		if got, err := p.run(helper, method, asked[method]); err != nil || !reflect.DeepEqual(got, own) {
			t.Errorf("%s through the assistant: %v %v, want %v", method, got, err, own)
		}
	}
	store.opened = 0
	for method := range operations {
		if offered[method] != "" {
			continue
		}
		if rows, err := p.run(helper, method, asked[method]); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || store.opened != 0 {
			t.Fatalf("an assistant's %s: %v %v, with the storage opened %d times", method, rows, err, store.opened)
		}
	}
	// fleetPairCode runs the method pair. There is no method pairCode.
	if _, err := p.run(helper, "pairCode", nil); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Error("an assistant's pairCode:", err)
	}
}

// An assistant may try again after a failure that had paused or resumed the
// machine. The second time leaves the machine as the first did, and does not end
// the request for work it has open: a machine whose request is ended stays away
// for minutes. A call that is refused leaves everything as it was.
func TestAMachineMayBePausedTwice(t *testing.T) {
	const another = "v1:identity:user:u2"
	p, store := withOneMachine(t)
	claims := map[string]any{"class": "assistant"}
	helper, strangers := through(ownersCall(claims), theOwner), through(callOf(another, claims), another)
	for _, paused := range []bool{true, false} {
		store.ended = 0
		if rows, err := p.run(strangers, "pause", map[string]any{"id": "m1", "paused": paused}); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil || store.ended != 0 {
			t.Errorf("paused=%v by another person's assistant: %v %v, the machine is %s and its request was ended %d times", paused, rows, err, store.changed, store.ended)
		}
		var machine queue.StoredMachine
		_, err := p.run(helper, "pause", map[string]any{"id": "m1", "paused": paused})
		if err != nil || json.Unmarshal(store.changed, &machine) != nil || machine.Paused != paused || store.ended != 1 {
			t.Fatalf("paused=%v: %v, the machine is %s and its request was ended %d times", paused, err, store.changed, store.ended)
		}
		store.stored, store.changed = store.changed, nil
		if _, err := p.run(helper, "pause", map[string]any{"id": "m1", "paused": paused}); err != nil || store.changed != nil || store.ended != 1 {
			t.Errorf("paused=%v a second time: %v, the machine is %s and its request was ended %d times in all", paused, err, store.changed, store.ended)
		}
	}
}

// Every call that no assistant brought is let in or refused as
// auth.RequirePersonSession decides, whatever the method.
func TestAPersonIsAdmittedAsBefore(t *testing.T) {
	p, store := withOneMachine(t)
	for what, ctx := range map[string]context.Context{
		"a signed-in person":      ownersCall(nil),
		"a personal access token": ownersCall(map[string]any{"pat_id": "p1"}),
		"a badge":                 ownersCall(map[string]any{"class": "badge"}),
		"an assistant's token that came in another way": ownersCall(map[string]any{"class": "assistant"}),
		"the person's borrowed authority":               auth.ContextWithUserActor(ownersCall(nil), theOwner),
		"the cluster":                                   auth.ContextWithSystemActor(ownersCall(nil), "test"),
		"nobody":                                        context.Background(),
	} {
		_, refused := auth.RequirePersonSession(ctx)
		if (refused == nil) != (what == "a signed-in person") {
			t.Fatalf("%s: %v", what, refused)
		}
		for method := range operations {
			store.opened = 0
			_, err := p.run(ctx, method, asked[method])
			if (store.opened == 0) != (refused != nil) || refused != nil && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s of %s: %v, with the storage opened %d times", method, what, err, store.opened)
			}
			// There is no ticket to cancel.
			if refused == nil && err != nil && method != "cancel" {
				t.Errorf("%s of %s: %v", method, what, err)
			}
		}
	}
	if _, err := p.run(ownersCall(nil), "pause", map[string]any{"other": "m1"}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Error("a person's argument that no method takes:", err)
	}
}

// The catalogue asks Fleet who is calling before it shows a machine, so Fleet
// knows the person behind an assistant. The calls other apps make in Go stay
// the person's.
func TestFleetKnowsThePersonBehindAnAssistant(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	for what, ctx := range map[string]context.Context{"the person": ownersCall(nil), "the assistant": helper} {
		if a, err := p.actor(ctx); err != nil || a != (queue.Actor{Account: "a1", Person: "u1"}) {
			t.Errorf("%s acts as %v, %v", what, a, err)
		}
	}
	if a, err := p.actor(through(ownersCall(nil), "v1:identity:user:u2")); err == nil {
		t.Error("one person's session under another person's assistant acts as", a)
	}
	for what, call := range map[string]func(context.Context) error{
		"Ask":     func(ctx context.Context) error { _, err := p.Ask(ctx, []byte(`{}`)); return err },
		"Collect": func(ctx context.Context) error { _, err := p.Collect(ctx, "1"); return err },
		"Cancel":  func(ctx context.Context) error { return p.Cancel(ctx, "1") },
		"Resolve": func(ctx context.Context) error { _, err := p.Resolve(ctx, "1", "a", "b", false); return err },
	} {
		store.opened = 0
		if err := call(helper); !errors.Is(err, denied) || store.opened != 0 {
			t.Errorf("an assistant's %s: %v, with the storage opened %d times", what, err, store.opened)
		}
		if err := call(ownersCall(nil)); errors.Is(err, denied) || store.opened == 0 {
			t.Errorf("the person's own %s: %v, with the storage opened %d times", what, err, store.opened)
		}
	}
}

// fleetsMarks is what Fleet offers: a list, and a change in two forms.
func fleetsMarks(t *testing.T) (list, pause discovery.Mark) {
	t.Helper()
	var offered []string
	for _, m := range discovery.Marks() {
		if m.App != "fleet" {
			continue
		}
		offered = append(offered, m.Operation)
		switch m.Operation {
		case "fleetMachines":
			list = m
		case "fleetPause":
			pause = m
		}
	}
	if slices.Sort(offered); !slices.Equal(offered, []string{"fleetMachines", "fleetPause"}) || list.Offered.Read == nil || pause.Offered.Action == nil {
		t.Fatalf("Fleet offers %q: %+v %+v", offered, list, pause)
	}
	return list, pause
}

// A machine can be paused, and one that is paused resumed. The mark has the
// words of both, and they are those the catalogue has for the machine as it is.
func TestFleetOffersAPauseInTheCataloguesWords(t *testing.T) {
	want := []discovery.OfferedIntent{
		{Intent: "pause", Effect: "Stop assigning work to this machine. The job it is working on is taken back and waits for a machine. It fails when none takes it in time, or at once if this was its last try."},
		{Intent: "resume", Effect: "Allow this machine to receive work again. It can take five minutes until the machine asks for work."},
	}
	_, pause := fleetsMarks(t)
	own := discovery.OfferedIntent{Intent: pause.Intent, Effect: pause.Effect}
	if marked := append([]discovery.OfferedIntent{own}, pause.Offered.Action.Intents...); !slices.Equal(marked, want) {
		t.Errorf("the mark has %q, want %q", marked, want)
	}
	for i, paused := range []bool{false, true} {
		variants := pauseChoice(t.Context(), discovery.Request{Facts: machineChoices{own: true, paused: paused}})
		if len(variants) != 1 {
			t.Fatalf("paused=%v: %+v", paused, variants)
		}
		form := own
		if variants[0].Intent != "" {
			form = discovery.OfferedIntent{Intent: variants[0].Intent, Effect: variants[0].Effect}
		}
		if form != want[i] || variants[0].Fixed["paused"] != !paused {
			t.Errorf("paused=%v: the catalogue has %+v, want %q", paused, variants[0], want[i])
		}
	}
}

// What Fleet marks is in its answer: the rows, where a row's id is, and each
// field. Whose machine it is, whom it is lent to and its models stay out.
func TestFleetOffersWhatItAnswers(t *testing.T) {
	list, _ := fleetsMarks(t)
	read := list.Offered.Read
	p, _ := withOneMachine(t)
	rows, err := p.run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), "machines", nil)
	if err != nil {
		t.Fatal(err)
	}
	var answer map[string][]map[string]any
	if err := json.Unmarshal(rows[0].Payload, &answer); err != nil || len(answer[read.Rows]) != 1 {
		t.Fatalf("no rows under %q: %s %v", read.Rows, rows[0].Payload, err)
	}
	machine := answer[read.Rows][0]
	var id any = machine
	for _, step := range strings.Split(read.Key, ".") {
		at, _ := id.(map[string]any)
		id = at[step]
	}
	if id != "m1" {
		t.Errorf("the id at %q is %v", read.Key, id)
	}
	for _, field := range read.Fields {
		if _, ok := machine[field.Name]; !ok {
			t.Errorf("a machine has no %q", field.Name)
		}
		delete(machine, field.Name)
	}
	if kept := slices.Sorted(maps.Keys(machine)); !slices.Equal(kept, []string{"agent", "models", "owner", "share"}) {
		t.Errorf("kept back: %v", kept)
	}
}

// A machine's values are at every moment what an assistant is told that they
// are. With each step stand the words that explain what the step does to them.
// The queue keeps the time of a machine's last contact while it is offline. The
// upkeep of the nodes takes it, as TestFleetDatabaseLive shows.
func TestAMachineIsWhatAnAssistantIsTold(t *testing.T) {
	type values struct{ online, available, paused, revoked, seen bool }
	type words map[string]string // for a value, what its sentence has to say
	now := readAt
	person := func(id string) queue.Actor { return queue.Actor{Account: "a1", Person: id} }
	machine, owner := queue.Agent{Account: "a1", ID: "m1"}, person("u1")
	q := queue.New("a1", func() time.Time { return now }, func(a queue.Actor) queue.Access {
		return queue.Access{Role: map[string]string{"u1": "owner", "u2": "user"}[a.Person]}
	})
	settings := queue.DefaultSettings()
	settings.Models[queue.Small] = []string{"chosen-model"}
	inTouch := func(models ...queue.Offer) func() bool {
		return func() bool { return q.Offer(machine, "", models) }
	}
	ready := inTouch(queue.Offer{Name: "chosen-model", Tested: true, Context: 4096})
	noModel := words{"online": "in touch in the last minutes", "available": "when it has no tested AI model that the account's Fleet settings name"}
	for _, step := range []struct {
		what string
		does func() bool
		is   values
		told words
	}{
		{"is paired and was never in touch", func() bool {
			return q.Configure(owner, settings) && q.PairNamed(owner, machine, "studio")
		}, values{}, nil},
		{"is in touch, with no model", inTouch(), values{online: true, seen: true}, noModel},
		{"has a model that the settings do not name", inTouch(queue.Offer{Name: "other-model", Tested: true, Context: 4096}), values{online: true, seen: true}, noModel},
		{"has a named model that is not tested", inTouch(queue.Offer{Name: "chosen-model", Context: 4096}), values{online: true, seen: true}, noModel},
		{"has a named model that is tested", ready, values{online: true, available: true, seen: true}, nil},
		{"is at work", func() bool {
			asked := q.Ask(owner, queue.Request{Purpose: "test", Reference: "r1", Size: queue.Small, Messages: []queue.Message{{Role: "user", Text: "Change it."}},
				Schema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["edit"],"properties":{"edit":{"type":"string"}}}`)})
			job, taken := q.Take(machine)
			return taken && job.Ticket == asked.Ticket
		}, values{online: true, available: true, seen: true}, words{"available": "busy or not"}},
		{"has been quiet for two minutes", func() bool { now = now.Add(2 * time.Minute); return true },
			values{seen: true}, words{"available": "false when online is false", "seen": "null soon after online turns false"}},
		{"is in touch again", ready, values{online: true, available: true, seen: true}, nil},
		{"is paused by its owner", func() bool { return q.Pause(owner, machine, true) },
			values{paused: true}, words{"online": "always false while paused or revoked is true", "seen": "so also while paused", "paused": "Whether its owner paused it here"}},
		{"is resumed, and not yet in touch", func() bool { return q.Pause(owner, machine, false) }, values{}, words{"paused": "until they resume it"}},
		{"is in touch after that", ready, values{online: true, available: true, seen: true}, nil},
		{"is paused on the machine itself, whose program signs off", func() bool { return q.Bye(machine) },
			values{}, words{"paused": "a pause made on the machine itself shows as online false"}},
		{"is in touch once more", ready, values{online: true, available: true, seen: true}, nil},
		{"loses its access", func() bool { return q.Revoke(owner, machine) },
			values{revoked: true, seen: true}, words{"online": "always false while paused or revoked is true", "revoked": "taken away for good"}},
		{"cannot come back as the same machine", func() bool { return !q.Offer(machine, "", nil) && !q.PairNamed(owner, machine, "studio") },
			values{revoked: true, seen: true}, words{"revoked": "it has to be paired again, as a new machine"}},
	} {
		if !step.does() {
			t.Fatalf("a machine that %s: it did not happen", step.what)
		}
		m := q.Machines(owner)[0]
		if is := (values{m.Online, m.Available, m.Paused, m.Revoked, !m.Seen.IsZero()}); is != step.is {
			t.Errorf("a machine that %s is %+v, want %+v", step.what, is, step.is)
		}
		for value, says := range step.told {
			offeredtest.Says(t, "fleetMachines.list", value, says)
		}
	}

	// A new pairing is a machine of its own, and may have the old one's name.
	again := queue.Agent{Account: "a1", ID: "m2"}
	if !q.PairNamed(owner, again, "studio") || !q.Offer(again, "", nil) || !q.Share(owner, again, queue.Share{People: []string{"u2"}}) {
		t.Fatal("no second machine")
	}
	if list := q.Machines(owner); len(list) != 2 || list[0].Name != list[1].Name || list[1].Seen.IsZero() {
		t.Errorf("the owner's machines are %+v", list)
	}
	offeredtest.Says(t, "fleetMachines.list", "name", "two machines can have the same one")
	// Somebody it is lent to is not told when it was last in touch.
	if list := q.Machines(person("u2")); len(list) != 1 || !list[0].Online || !list[0].Seen.IsZero() {
		t.Errorf("somebody it is shared with is told %+v", list)
	}
	offeredtest.Says(t, "fleetMachines.list", "seen", "for a machine that is only shared with the person")
}

// The door for assistants cuts this answer down to the fields of Fleet's mark.
// Its tests read the answer from a file, so the file has to hold what Fleet
// answers.
func TestTheFileTheDoorsTestsReadIsFleetsAnswer(t *testing.T) {
	p, _ := withOneMachine(t)
	rows, err := p.run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), "machines", nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	file, err := os.ReadFile("testdata/assistant/fleetMachines.json")
	var kept, answered any
	if err == nil {
		err = json.Unmarshal(file, &kept)
	}
	if err != nil || json.Unmarshal(rows[0].Payload, &answered) != nil || !reflect.DeepEqual(kept, answered) {
		t.Errorf("the file does not hold what Fleet answers (%v):\n%s", err, rows[0].Payload)
	}
}
