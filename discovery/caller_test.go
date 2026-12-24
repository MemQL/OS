package discovery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

const thePerson, somebodyElse = "v1:identity:user:u1", "v1:identity:user:u2"

// session is a call whose verified token names the person and its class. A
// person's own token has none.
func session(person, class string) context.Context {
	claims := map[string]any{"sub": person}
	if class != "" {
		claims["class"] = class
	}
	return auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), claims), &auth.AccessContext{UserId: person, Role: auth.RoleOwner})
}

// through marks a call as an assistant's, for that person.
func through(ctx context.Context, person string) context.Context {
	return auth.ContextWithAssistantSession(ctx, auth.AssistantCaller{UserID: person, SessionID: "s1", Label: "helper", Account: "a1"})
}

// A person's session and an assistant's never stand in for each other. A call
// that carries both is the assistant's, and one that carries two people is
// nobody's.
func TestCaller(t *testing.T) {
	own, helper := session(thePerson, ""), through(session(thePerson, "assistant"), thePerson)
	instance := func(ctx context.Context) context.Context {
		ctx, err := memql.ContextAsInstance(ctx, "system:app:demo")
		if err != nil {
			t.Fatal(err)
		}
		return ctx
	}
	// Work that was recorded without the grant of whoever asked for it.
	restored := func(ctx context.Context) context.Context {
		ctx, err := auth.ContextWithPersistedOwner(ctx, thePerson, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ctx
	}
	for _, c := range []struct {
		what         string
		ctx          context.Context
		person       string
		viaAssistant bool
	}{
		{"a signed-in person", own, thePerson, false},
		{"a person through an assistant", helper, thePerson, true},
		{"a person the assistant's token names without the prefix", through(session(thePerson, "assistant"), "u1"), thePerson, true},
		{"an assistant's call with no actor yet", through(context.Background(), thePerson), thePerson, true},
		{"one person's two sessions", through(own, thePerson), thePerson, true},
		{"a person's session under another person's assistant", through(own, somebodyElse), "", false},
		{"an assistant acting for somebody else than its person", through(session(somebodyElse, "assistant"), thePerson), "", false},
		{"an assistant's token that came in another way", session(thePerson, "assistant"), "", false},
		{"nobody", context.Background(), "", false},
		{"no context", nil, "", false},
		{"the cluster acting within an assistant's call", instance(helper), "", false},
		{"the cluster acting within a person's call", instance(own), "", false},
		{"the person's authority borrowed within an assistant's call", auth.ContextWithUserActor(helper, thePerson), "", false},
		{"the person's authority borrowed within their own call", auth.ContextWithUserActor(own, thePerson), "", false},
		{"another person's authority borrowed within an assistant's call", auth.ContextWithUserActor(helper, somebodyElse), "", false},
		{"the person's recorded work restored within an assistant's call", restored(helper), "", false},
		{"the person's recorded work restored within their own call", restored(own), "", false},
	} {
		person, viaAssistant, err := Caller(c.ctx)
		if person != c.person || viaAssistant != c.viaAssistant || (err == nil) != (c.person != "") {
			t.Errorf("%s: %q, through an assistant %t, %v", c.what, person, viaAssistant, err)
		}
	}
}

// knowing is an engine that knows these builtins beside its own functions.
func knowing(t *testing.T, builtins ...*memql.Function) *memql.MemQLEngine {
	t.Helper()
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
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
	if err := e.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	for _, f := range builtins {
		if err := e.Functions().Upsert(f); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// machinesApp offers its list, and does not offer to pause or to rename.
func machinesApp() App {
	return App{ID: "fleet", Domain: "fleet", Resource: "app:fleet", Provider: "fleet", Tasks: []Binding{
		{Channel: "builtin", Operation: "fleetMachines", Subject: "machine", Intent: "list", Outputs: []string{"machines"},
			Offered: &Offered{Read: &OfferedRead{Rows: "machines", Key: "id", Fields: []OfferedField{{"name", "What the machine is called."}}}}},
		{Channel: "builtin", Operation: "fleetPause", Subject: "machine", Intent: "pause", Outputs: []string{"ok"}},
	}}
}

// runs is the installed builtin of that name, as the domain declares it.
func runs(domain, operation, executor string) *memql.Function {
	return &memql.Function{Name: operation, Type: memql.FunctionTypeBuiltin, Enabled: true, Origin: "unified:" + domain + "/builtins.memql:" + operation, Executor: executor}
}

// A provider lets a signed-in person in for every method, as before. An
// assistant gets in for what an app of that provider offers and nothing else.
func TestAdmit(t *testing.T) {
	emptyRegistry(t)
	Register(machinesApp())
	e := knowing(t, runs("fleet", "fleetMachines", "integration.fleet.machines"), runs("fleet", "fleetPause", "integration.fleet.pause"))
	empty, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	own, helper := session(thePerson, ""), through(session(thePerson, "assistant"), thePerson)
	for _, c := range []struct {
		what             string
		ctx              context.Context
		engine           *memql.MemQLEngine
		provider, method string
		admitted         bool
	}{
		{"a person, for what is offered", own, e, "fleet", "machines", true},
		{"a person, for what is not offered", own, e, "fleet", "pause", true},
		{"a person, for a provider no app registered", own, e, "other", "list", true},
		{"a person, without an engine", own, nil, "fleet", "machines", true},
		{"an assistant, for what is offered", helper, e, "fleet", "machines", true},
		{"an assistant, for what is not offered", helper, e, "fleet", "pause", false},
		{"an assistant, for a method no task runs", helper, e, "fleet", "settings", false},
		{"an assistant, for the name of the operation", helper, e, "fleet", "fleetMachines", false},
		{"an assistant, for a provider no app registered", helper, e, "other", "machines", false},
		{"an assistant, for no provider", helper, e, "", "machines", false},
		{"an assistant, for no method", helper, e, "fleet", "", false},
		{"an assistant, without an engine", helper, nil, "fleet", "machines", false},
		{"an assistant, on an engine that loaded nothing", helper, empty, "fleet", "machines", false},
		{"an assistant's token that came in another way", session(thePerson, "assistant"), e, "fleet", "machines", false},
		{"a person's session under another person's assistant", through(own, somebodyElse), e, "fleet", "machines", false},
		{"nobody", context.Background(), e, "fleet", "machines", false},
	} {
		person, err := Admit(c.ctx, c.engine, c.provider, c.method)
		if c.admitted && (person != thePerson || err != nil) {
			t.Errorf("%s: refused, %q %v", c.what, person, err)
		}
		if !c.admitted && (person != "" || !errors.Is(err, memql.ErrCapabilityNotHeld)) {
			t.Errorf("%s: %q %v, want the refusal %v", c.what, person, err, memql.ErrCapabilityNotHeld)
		}
	}
}

// Whatever is missing or in doubt between the method and the offer refuses the
// assistant. The person is admitted all the same.
func TestAdmitNeedsTheWholeWayToTheOffer(t *testing.T) {
	listed, paused := runs("fleet", "fleetMachines", "integration.fleet.machines"), runs("fleet", "fleetPause", "integration.fleet.pause")
	for _, c := range []struct {
		what      string
		apps      func(App) []App
		functions []*memql.Function
	}{
		{"an engine without the function", nil, []*memql.Function{paused}},
		{"a function without an executor", nil, []*memql.Function{runs("fleet", "fleetMachines", ""), paused}},
		{"a function that now runs another method", nil, []*memql.Function{runs("fleet", "fleetMachines", "integration.fleet.settings"), paused}},
		{"a function that now runs another provider", nil, []*memql.Function{runs("fleet", "fleetMachines", "integration.other.machines"), paused}},
		{"a function of that name from elsewhere", nil, []*memql.Function{runs("other", "fleetMachines", "integration.fleet.machines"), paused}},
		{"two functions of that name", nil, []*memql.Function{listed, runs("other", "fleetMachines", "integration.other.machines"), paused}},
		{"a task that runs the same method and is not offered", nil, []*memql.Function{listed, runs("fleet", "fleetPause", "integration.fleet.machines")}},
		{"two apps under one provider", func(a App) []App {
			again := a
			again.ID = "copy"
			return []App{a, again}
		}, []*memql.Function{listed, paused}},
		{"an app with no provider", func(a App) []App {
			a.Provider = ""
			return []App{a}
		}, []*memql.Function{listed, paused}},
	} {
		t.Run(c.what, func(t *testing.T) {
			emptyRegistry(t)
			registered := []App{machinesApp()}
			if c.apps != nil {
				registered = c.apps(machinesApp())
			}
			for _, a := range registered {
				Register(a)
			}
			e := knowing(t, c.functions...)
			if person, err := Admit(through(session(thePerson, "assistant"), thePerson), e, "fleet", "machines"); person != "" || !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("the assistant: %q %v", person, err)
			}
			if person, err := Admit(session(thePerson, ""), e, "fleet", "machines"); person != thePerson || err != nil {
				t.Errorf("the person: %q %v", person, err)
			}
		})
	}
}
