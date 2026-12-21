package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

func TestBindingsFailClosed(t *testing.T) {
	b := Binding{
		Channel: "builtin", Operation: "revise",
		Subject: "record", Intent: "update",
		Effect: "Change the record.", Shape: "one",
		Outputs: []string{"status"},
		Inputs:  map[string]string{"accountId": Account, "status": Person},
	}
	f := &memql.Function{
		Name: "revise", Origin: "unified:demo/builtins.memql:revise", Enabled: true, Type: memql.FunctionTypeBuiltin, FunctionKind: "builtin",
		Executor: "integration.demo.revise",
		RequiresCapability: memql.CapabilityRequirement{
			Verb:     "execute",
			Resource: "app:demo/manage"},
		BuiltinArgs: &memql.BuiltinArgContract{
			Fields: []*memql.FunctionArgsField{
				{Name: "accountId", Type: "string"}, {Name: "status", Type: "string",
					Description: "State", Enum: []any{"open", "closed"}}}},
	}
	a := App{Domain: "demo", Provider: "demo"}
	task, why := compile(a, b, f)
	if why != "" || len(task.Inputs) != 2 || task.Inputs[0].Source != Account || task.Inputs[1].Description != "State" || len(task.Inputs[1].Choices) != 2 || !task.Inputs[1].Required {
		t.Fatalf("bad contract: %+v %s", task, why)
	}
	bad := func() {
		t.Helper()
		if _, why := compile(a, b, f); why == "" {
			t.Fatal("accepted unsafe contract")
		}
	}
	f.BuiltinArgs.Fields[0].Nested = []*memql.FunctionArgsField{{Name: "key", Secret: true}}
	bad()
	f.BuiltinArgs.Fields[0].Nested = nil
	f.BuiltinArgs.Fields[1].Redact = true
	bad()
	f.BuiltinArgs.Fields[1].Redact = false
	b.Channel = "query"
	bad()
	b.Channel = "builtin"
	b.OptionalPrevious = "product"
	f.BuiltinArgs.Fields = append(f.BuiltinArgs.Fields, &memql.FunctionArgsField{Name: "product", Type: "string", Optional: true})
	compiled, why := compile(a, b, f)
	if why != "" || compiled.Inputs[2].Source != Previous {
		t.Fatal("missing optional result")
	}
	f.BuiltinArgs.Fields[2].Optional = false
	bad()
	f.BuiltinArgs.Fields[2].Optional = true
	f.BuiltinArgs.Fields[2].Secret = true
	bad()
	f.BuiltinArgs.Fields = f.BuiltinArgs.Fields[:2]
	if _, why := compile(a, b, f); why != "" {
		t.Fatal("previous contract rejected")
	}
	f.ServerOnly = true
	bad()
	f.ServerOnly = false
	f.Enabled = false
	bad()
	f.Enabled = true
	f.BuiltinArgs.Fields[1].Secret = true
	bad()
	f.BuiltinArgs.Fields[1].Secret = false
	f.RequiresCapability.Resource = ""
	bad()
	f.RequiresCapability.Resource = "app:demo/manage"
	f.Origin = "unified:other/builtins.memql:revise"
	bad()
	f.Origin = "unified:demo/builtins.memql:revise"
	b.Inputs["status"] = "guessed"
	bad()
	delete(b.Inputs, "status")
	bad()
}
func TestOwnershipContractsStayDistinct(t *testing.T) {
	assign := ownershipTask(memql.OwnershipOffer{Action: "assign", Scope: "organization"})
	bound := ownershipTask(memql.OwnershipOffer{Action: "assign", Scope: "organization", Bound: true})
	transfer := ownershipTask(memql.OwnershipOffer{Action: "transfer", Scope: "organization"})
	if assign.ID == transfer.ID || assign.Intent == transfer.Intent || assign.Effect == transfer.Effect || len(assign.Inputs) != 1 || len(bound.Inputs) != 0 {
		t.Fatalf("%+v %+v %+v", assign, bound, transfer)
	}
	raw, _ := json.Marshal([]Task{assign, bound, transfer})
	if strings.Contains(string(raw), "@") || strings.Contains(string(raw), "Digest") {
		t.Fatal("private state leaked")
	}
}

func TestVariantsOnlyNarrow(t *testing.T) {
	task := Task{Operation: "change", Inputs: []Input{
		{Name: "id", Source: Record, Type: "string", Required: true},
		{Name: "mode", Source: Fixed, Type: "string", Required: true, Choices: []any{"run", "stop"}},
		{Name: "after", Source: Cursor, Type: "string"},
	}}
	allowed := Variant{Intent: "start", Fixed: map[string]any{"mode": "run"}, Omit: []string{"after"}}
	ok, valid := narrow(task, allowed)
	if !valid || len(ok.Inputs) != 2 || ok.Inputs[1].Value != "run" || ok.ID != "change.start" {
		t.Fatal("fixed intent unavailable")
	}
	for _, bad := range []Variant{{}, {Fixed: map[string]any{"mode": "other"}}, {Fixed: allowed.Fixed, Omit: []string{"id"}}, {Fixed: map[string]any{"id": "another", "mode": "run"}}, {Fixed: allowed.Fixed, Choices: map[string][]any{"id": {"other"}}}} {
		if _, valid := narrow(task, bad); valid {
			t.Fatal("changed input authority")
		}
	}
}

// The protected channel handles only the reviewed opaque top-level object.
// Changing the executor, shape or confidentiality must close the route.
func TestStructuredOperandsStayInTheReviewedAdapter(t *testing.T) {
	a := App{Domain: "demo", Provider: "worker", ID: "example"}
	b := Binding{Operation: "change", Subject: "example", Intent: "edit", Effect: "Edit preferences.", Channel: "builtin", Adapter: "replace", Shape: "one", Inputs: map[string]string{"values": Adapter}, Outputs: []string{"ok"}}
	arg := &memql.FunctionArgsField{Name: "values", Type: "object", Optional: true}
	f := &memql.Function{Name: b.Operation, Origin: "unified:demo/builtins.memql:change", Enabled: true, Type: memql.FunctionTypeBuiltin, Executor: "integration.worker.replace", RequiresCapability: memql.CapabilityRequirement{Verb: "execute", Resource: "app:demo"}, BuiltinArgs: &memql.BuiltinArgContract{Fields: []*memql.FunctionArgsField{arg}}}
	task, why := compile(a, b, f)
	if why != "" || task.Channel != Adapter || task.Adapter != "example.replace" || len(task.Inputs) != 1 || task.Inputs[0].Source != Adapter {
		t.Fatal("missing adapter", why)
	}
	fixed, ok := narrow(task, Variant{Require: []string{"values"}})
	if !ok || !fixed.Inputs[0].Required || task.Inputs[0].Required {
		t.Fatal("failed to narrow one alternative")
	}
	for _, v := range []Variant{{Require: []string{"unknown"}}, {Require: []string{"values"}, Omit: []string{"values"}}, {Fixed: map[string]any{"values": "raw"}}} {
		if _, ok := narrow(task, v); ok {
			t.Fatal("unsafe variant")
		}
	}
	bad := func() {
		t.Helper()
		if _, reason := compile(a, b, f); reason == "" {
			t.Fatal("accepted a changed contract")
		}
	}
	b.Inputs["values"] = Person
	bad()
	b.Inputs["values"] = Adapter
	b.Adapter = ""
	bad()
	b.Adapter = "other"
	bad()
	b.Adapter = "replace"
	arg.Type = "string"
	bad()
	arg.Type = "object"
	arg.Secret = true
	bad()
	arg.Secret = false
	arg.Redact = true
	bad()
	arg.Redact = false
	arg.Nested = []*memql.FunctionArgsField{{Name: "private", Secret: true}}
	bad()
	arg.Nested = nil
	f.Executor = "integration.worker.replace.more"
	bad()
}

func TestPrivateOptionalFilterNeverBecomesAnInput(t *testing.T) {
	a := App{Domain: "demo", Provider: "demo"}
	b := Binding{Operation: "list", Channel: "builtin", Subject: "item", Intent: "list", Effect: "View items.", Shape: "many", Outputs: []string{"items"}, OmitRedacted: "searchKey"}
	field := &memql.FunctionArgsField{Name: "searchKey", Type: "string", Optional: true, Redact: true}
	f := &memql.Function{Name: b.Operation, Origin: "unified:demo/builtins.memql:list", Enabled: true, Type: memql.FunctionTypeBuiltin, Executor: "integration.demo.list", RequiresCapability: memql.CapabilityRequirement{Verb: "read", Resource: "app:demo"}, BuiltinArgs: &memql.BuiltinArgContract{}}
	check := func(want bool) {
		t.Helper()
		task, why := compile(a, b, f)
		if (why == "") != want || len(task.Inputs) != 0 {
			t.Fatal("unexpected private filter contract", why)
		}
	}
	check(true)
	f.BuiltinArgs.Fields = []*memql.FunctionArgsField{field}
	check(true)
	field.Optional = false
	check(false)
	field.Optional = true
	field.Secret = true
	check(false)
	field.Secret = false
	field.Redact = false
	check(false)
	field.Redact = true
	field.Name = "otherKey"
	check(false)
	field.Name = "searchKey"
	b.Inputs = map[string]string{"searchKey": Person}
	check(false)
	b.Inputs = nil
	f.BuiltinArgs.Fields = append(f.BuiltinArgs.Fields, field)
	check(false)
}

func TestOwnershipTasksDescribeConsequencesAndInputs(t *testing.T) {
	for _, o := range []memql.OwnershipOffer{{Action: "claim"}, {Action: "defer"}, {Action: "assign", Scope: "organization"}, {Action: "assign", Scope: "organization", Bound: true}, {Action: "transfer", Scope: "organization"}, {Action: "transfer", Scope: "instance"}, {Action: "cancel", Scope: "organization"}, {Action: "disable"}, {Action: "enable"}, {Action: "snooze"}} {
		task := ownershipTask(o)
		if task.Label == "" || task.Effect == "" || task.Adapter != "ownerSettings" || task.Confirm != (o.Action == "claim" || o.Action == "assign" || o.Action == "transfer" || o.Action == "disable" || o.Action == "cancel") {
			t.Fatalf("incomplete %s", task.ID)
		}
		if o.Action == "assign" && strings.Contains(strings.ToLower(task.Label+task.Effect), "transfer") {
			t.Error("ambiguous assignment")
		}
		if o.Action == "transfer" && !strings.Contains(strings.ToLower(task.Label), o.Scope) {
			t.Error("missing role")
		}
		if o.Action == "assign" && o.Bound && len(task.Inputs) != 0 {
			t.Error("editable bound recipient")
		}
		if o.Action == "transfer" && (len(task.Inputs) != 1 || task.Inputs[0].Type != "email" || task.Inputs[0].Source != Person || !task.Inputs[0].Required) {
			t.Error("unrecognized recipient contract")
		}
	}
}

// namingStandIn is the engine as myApps uses it to name an app's kinds and
// pages: the fixture's functions and concepts, and a fresh holder for failed
// authorization reads each time one is asked for.
type namingStandIn struct {
	functions map[string]*memql.Function
	concepts  nodes.Registry
	holders   int
}

func (s *namingStandIn) OrganizationReadContext(ctx context.Context) (context.Context, *auth.ReadFailures) {
	s.holders++
	return auth.ContextWithReadFailures(ctx)
}

func (s *namingStandIn) DiscoverableFunction(_ context.Context, name string) (*memql.Function, bool) {
	f, ok := s.functions[name]
	return f, ok
}

func (s *namingStandIn) Concepts() nodes.Registry { return s.concepts }

// myApps never reads the tasks Identity's answer carries beyond its
// bindings: its account tasks and its ownership offers, whose plan is read
// under a lock held across the instance. appForMe alone decides them, so a
// page that only they decide is left out of myApps, which names part of what
// the answer offers and never more. The request carries no engine, so any
// other way to them would fail the test as well.
func TestMyAppsNeverReadsIdentitysCarriedTasks(t *testing.T) {
	carried, plans := 0, 0
	keepCarried, keepPlan := identityCarried, ownershipPlan
	t.Cleanup(func() { identityCarried, ownershipPlan = keepCarried, keepPlan })
	identityCarried = func(_ context.Context, _ *memql.MemQLEngine, _ Request, d *Description) error {
		carried++
		for _, id := range identityExtraTaskIDs() {
			d.Tasks = append(d.Tasks, Task{ID: id})
		}
		return nil
	}
	ownershipPlan = func(context.Context, *memql.MemQLEngine) (memql.OwnershipPlan, error) {
		plans++
		return memql.OwnershipPlan{}, nil
	}
	identity := apps["identity"]
	// No engine decides workflows here, and no workflow is a carried task.
	identity.Protected = nil
	owner := Request{Session: memql.DiscoverySession{Person: "owner", Role: auth.RoleOwner,
		Account: memql.PersonAccount{AccountID: "self", Primary: true, Role: string(auth.RoleOwner)}}}
	_, pages := summaryOf(context.Background(), &namingStandIn{}, identity, owner)
	if carried != 0 || plans != 0 {
		t.Errorf("myApps read Identity's carried tasks %d times and the ownership plan %d times", carried, plans)
	}
	for _, p := range pages {
		if p.ID == "myAccounts" || p.ID == "ownership" {
			t.Errorf("myApps named %s, which only the carried tasks decide", p.ID)
		}
	}
}

// Each app's names are decided under a holder of their own for failed
// authorization reads. A read that fails names nothing of its app, and
// reaches neither another app's names nor the request's holder, whose
// failure would refuse myApps and with it the list of apps.
func TestAFailedReadNamesNothingOfItsOwnAppAlone(t *testing.T) {
	healthy, functions, concepts := pageFixture(t)
	// No engine decides workflows here, and kinds need none.
	healthy.Protected = nil
	failing := healthy
	failing.ID = "failing"
	failing.Tasks = slices.Clone(healthy.Tasks)
	failing.Tasks[0].Check = func(ctx context.Context, _ Request) bool {
		auth.NoteReadFailure(ctx, errors.New("grants unavailable"))
		return false
	}
	e := &namingStandIn{functions: functions, concepts: concepts}
	ctx, failures := auth.ContextWithReadFailures(context.Background())
	owner := Request{Session: memql.DiscoverySession{Person: "owner", Role: auth.RoleOwner}}
	if kinds, pages := summaryOf(ctx, e, failing, owner); kinds != nil || pages != nil {
		t.Errorf("an app whose read failed is named %v %v", kinds, pages)
	}
	kinds, pages := summaryOf(ctx, e, healthy, owner)
	if !reflect.DeepEqual(kinds, []KindName{{ID: "item", Name: "item", Plural: "items"}, {ID: "note", Name: "note", Plural: "notes"}}) ||
		!reflect.DeepEqual(pages, []PageName{{ID: "settings", Name: "Settings"}}) {
		t.Errorf("the other app is named %v %v", kinds, pages)
	}
	if err := failures.Err(); err != nil {
		t.Errorf("the failed read reached the request's holder: %v", err)
	}
	if e.holders != 2 {
		t.Errorf("two apps were named under %d holders of their own", e.holders)
	}
}
