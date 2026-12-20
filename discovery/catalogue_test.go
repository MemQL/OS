package discovery

import (
	"encoding/json"
	"strings"
	"testing"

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
