package discovery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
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

// Whoever owns the instance has a say in what its own organization decides for itself, and in no
// other account.
func TestWhoHelpsRunTheInstance(t *testing.T) {
	discoverytest.RolesDecide(t)
	for account, own := range map[string]bool{"v1:accounts:account:self": true, "self": true, "v1:accounts:account:client": false, "client": false, "": false} {
		for role, want := range map[auth.Role]bool{auth.RoleDeveloper: true, auth.RoleAdmin: true, auth.RoleOwner: !own, auth.RoleWriter: false, "viewer": false, "": false} {
			if got := HelpsRunInstance(role, account); got != want {
				t.Errorf("%q in %q: %v", role, account, got)
			}
		}
	}
}

// Only whoever owns the instance is it, in their own call and in the instance's own organization.
func TestInstanceOwnerIn(t *testing.T) { discoverytest.BothWays(t, testInstanceOwnerIn) }

func testInstanceOwnerIn(t *testing.T) {
	as := func(access *auth.AccessContext) context.Context { return auth.ContextWithAccess(t.Context(), access) }
	owner := as(&auth.AccessContext{UserId: thePerson, Role: auth.RoleOwner})
	for _, c := range []struct {
		what            string
		ctx             context.Context
		account, person string
		is              bool
	}{
		{"the owner", owner, "v1:accounts:account:self", thePerson, true},
		{"the owner by their short id", owner, "self", "u1", true},
		{"the owner in another account", owner, "v1:accounts:account:client", thePerson, false},
		{"the owner in no account", owner, "", thePerson, false},
		{"the owner, for somebody else", owner, "self", somebodyElse, false},
		{"the owner, for nobody", owner, "self", "", false},
		{"a developer", as(&auth.AccessContext{UserId: thePerson, Role: auth.RoleDeveloper}), "self", thePerson, false},
		{"the server", as(&auth.AccessContext{UserId: thePerson, Role: auth.RoleOwner, Synthetic: true}), "self", thePerson, false},
		{"the server for nobody", as(&auth.AccessContext{Role: auth.RoleOwner}), "self", "", false},
		{"nobody", t.Context(), "self", thePerson, false},
	} {
		if got := InstanceOwnerIn(c.ctx, c.account, c.person); got != c.is {
			t.Errorf("%s: %v", c.what, got)
		}
	}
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

// The words of a touch come from a builtin that is no task. An assistant gets in
// for it because the action it words is offered, and for as long as that is so.
func TestAdmitLetsAnAssistantAskForTheWordsOfATouch(t *testing.T) {
	share, says := runs("fleet", "fleetShare", "integration.fleet.share"), runs("fleet", "fleetShareSays", "integration.fleet.shareSays")
	action := func(touch string) *Offered { return &Offered{Action: &OfferedAction{Touch: touch}} }
	for _, c := range []struct {
		what     string
		offered  *Offered
		says     *memql.Function
		admitted bool
	}{
		{"the words of an action that is offered", action("fleetShareSays"), says, true},
		{"an action that is made at once", action(""), says, false},
		{"an action that is not offered", nil, says, false},
		{"another builtin's words", action("fleetPauseSays"), says, false},
		{"words of that name from elsewhere", action("fleetShareSays"), runs("other", "fleetShareSays", "integration.fleet.shareSays"), false},
		{"words that are what a task runs that is not offered", action("fleetShareSays"), runs("fleet", "fleetShareSays", "integration.fleet.pause"), false},
	} {
		t.Run(c.what, func(t *testing.T) {
			emptyRegistry(t)
			a := machinesApp()
			a.Tasks = append(a.Tasks, Binding{Channel: "builtin", Operation: "fleetShare", Subject: "machine", Intent: "share", Outputs: []string{"ok"}, Offered: c.offered})
			Register(a)
			e := knowing(t, runs("fleet", "fleetPause", "integration.fleet.pause"), share, c.says)
			_, method, _ := strings.Cut(strings.TrimPrefix(c.says.Executor, "integration."), ".")
			person, err := Admit(through(session(thePerson, "assistant"), thePerson), e, "fleet", method)
			if c.admitted != (err == nil && person == thePerson) || !c.admitted && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("the assistant: %q %v", person, err)
			}
			if person, err := Admit(session(thePerson, ""), e, "fleet", method); person != thePerson || err != nil {
				t.Errorf("the person: %q %v", person, err)
			}
		})
	}
}

// A change that the person approves with a touch is closed to an assistant whose call
// runs with no approval, whoever sent it. A program that forgets to ask the person
// opens nothing then.
func TestAdmitWantsAnApprovalForAChangeWithATouch(t *testing.T) {
	emptyRegistry(t)
	a := machinesApp()
	action := func(operation, intent, touch string) Binding {
		return Binding{Channel: "builtin", Operation: operation, Subject: "machine", Intent: intent, Outputs: []string{"ok"}, Offered: &Offered{Action: &OfferedAction{Touch: touch}}}
	}
	a.Tasks = append(a.Tasks[:1], action("fleetPause", "pause", ""), action("fleetShare", "share", "fleetShareSays"), action("fleetRemove", "remove", "fleetRemoveSays"),
		action("fleetGive", "give", ""), action("fleetGiveAway", "giveAway", "fleetShareSays"),
		action("fleetHand", "hand", "fleetShareSays"), action("fleetHandOver", "handOver", ""))
	Register(a)
	e := knowing(t, runs("fleet", "fleetMachines", "integration.fleet.machines"), runs("fleet", "fleetPause", "integration.fleet.pause"),
		runs("fleet", "fleetShare", "integration.fleet.share"), runs("fleet", "fleetShareSays", "integration.fleet.shareSays"),
		runs("fleet", "fleetRemove", "integration.fleet.remove"), runs("fleet", "fleetRemoveSays", "integration.fleet.remove"),
		runs("fleet", "fleetGive", "integration.fleet.give"), runs("fleet", "fleetGiveAway", "integration.fleet.give"),
		runs("fleet", "fleetHand", "integration.fleet.hand"), runs("fleet", "fleetHandOver", "integration.fleet.hand"))
	helper := through(session(thePerson, "assistant"), thePerson)
	approved := auth.ContextWithAssistantSession(session(thePerson, "assistant"),
		auth.AssistantCaller{UserID: thePerson, SessionID: "s1", Label: "helper", Account: "a1", Approval: "q1"})
	for _, c := range []struct {
		what, method string
		without      bool // whether an assistant gets in for it without an approval
	}{
		{"a read", "machines", true},
		{"a change that is made at once", "pause", true},
		{"the words of a change with a touch", "shareSays", true},
		{"a change with a touch", "share", false},
		{"a change that its own words run as well", "remove", false},
		{"what a task without a touch runs and one with it", "give", false},
		{"what a task with a touch runs and one without", "hand", false},
	} {
		for who, in := range map[string]struct {
			ctx  context.Context
			gets bool
		}{"an assistant": {helper, c.without}, "an assistant with an approval": {approved, true}, "the person": {session(thePerson, ""), true}} {
			person, err := Admit(in.ctx, e, "fleet", c.method)
			if in.gets != (err == nil && person == thePerson) || !in.gets && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s, for %s: %q %v", who, c.what, person, err)
			}
		}
	}
	// It opens nothing that is not offered.
	if person, err := Admit(approved, e, "fleet", "settings"); person != "" || !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("with an approval, for what no task runs: %q %v", person, err)
	}
}
