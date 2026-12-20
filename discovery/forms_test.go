package discovery

import (
	"encoding/json"
	"strings"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

func declaredForm() (App, Binding, *memql.Function) {
	a := App{Domain: "demo", Provider: "demo", Resource: "app:demo"}
	b := Binding{Channel: "builtin", Operation: "save", Subject: "item", Intent: "create", Shape: "one", Confirm: true,
		Form:   &Form{Method: "save", Resource: "app:demo/edit", Concept: "v1:demo:item"},
		Effect: "Create an item.", Outputs: []string{"saved"},
		Inputs: map[string]string{"owner": Account, "name": Person, "state": Person}}
	f := &memql.Function{Name: "save", Origin: "unified:demo/builtins.memql:save", Type: memql.FunctionTypeBuiltin,
		Enabled: true, Executor: "integration.demo.save", Description: "Implementation details",
		RequiresCapability: memql.CapabilityRequirement{Verb: "execute", Resource: "app:demo/edit"},
		BuiltinArgs: &memql.BuiltinArgContract{Profile: memql.BuiltinArgProfileObject, AdditionalProperties: new(bool), Fields: []*memql.FunctionArgsField{
			{Name: "owner", Type: "string"},
			{Name: "name", Type: "string", Optional: true},
			{Name: "state", Type: "string", Enum: []any{"draft", "ready"}},
		}}}
	return a, b, f
}

// Parse declarations with the Engine. No browser fixtures or schema snapshots.
func itemConcept(t *testing.T, name string) nodes.Registry {
	t.Helper()
	raw := `concept item {
  owner string! @description("Private owner note")
  // Discard this developer note.
  ` + name + `
  state enum("draft", "ready")
  extra string @secret
}`
	c, err := nodes.ParseConceptMemQL([]byte(raw), "v1/demo/item")
	if err != nil {
		t.Fatal(err)
	}
	return nodes.NewRegistry(map[string]*nodes.Concept{c.Name: c})
}

func TestFormReadsCurrentConcept(t *testing.T) {
	a, b, f := declaredForm()
	old := itemConcept(t, `name string @description("Original name.")`)
	changed := itemConcept(t, `name string! @maxLength(12) @description("Short name.")`)
	for _, tc := range []struct {
		schema   nodes.Registry
		hint     string
		required bool
		limit    int
	}{
		{old, "Original name.", false, 0}, {changed, "Short name.", true, 12}, {old, "Original name.", false, 0},
	} {
		task, why := compileInstalled(a, b, f, tc.schema)
		if why != "" || len(task.Inputs) != 3 || task.Effect != b.Effect {
			t.Fatal("missing task", why)
		}
		name := task.Inputs[1]
		if name.Name != "name" || name.Required != tc.required || name.MaxLength != tc.limit || !strings.Contains(name.Description, tc.hint) {
			t.Fatalf("wrong declaration: %+v", name)
		}
		if tc.limit > 0 && !strings.Contains(name.Description, "12 characters") {
			t.Fatal("a changed limit must be visible at review")
		}
		raw, _ := json.Marshal(task)
		for _, secret := range []string{"Private owner", "developer note", "extra", "Implementation details"} {
			if strings.Contains(string(raw), secret) {
				t.Fatal("private or unrelated documentation escaped")
			}
		}
	}
	arg := f.BuiltinArgs.Fields[1]
	arg.Description = "Only for this action."
	arg.MaxLength = 8
	f.BuiltinArgs.Fields[1], f.BuiltinArgs.Fields[2] = f.BuiltinArgs.Fields[2], arg
	task, why := compileInstalled(a, b, f, changed)
	if why != "" || task.Inputs[2].Name != "name" || task.Inputs[2].MaxLength != 8 || !strings.Contains(task.Inputs[2].Description, arg.Description) || strings.Contains(task.Inputs[2].Description, "Short name.") {
		t.Fatal("operation order, narrower bound or documentation lost", why)
	}
}

func TestFormRejectsUnsafeJoins(t *testing.T) {
	a, b, f := declaredForm()
	for _, decl := range []string{"other string", "name int", "name string @secret", "name string @pii", "name string @internal", "name string @serverSet", "name string @secretName", "name string @minLength(3)", "name enum(\"x\",\"y\")"} {
		if task, why := compileInstalled(a, b, f, itemConcept(t, decl)); why == "" || task.ID != "" {
			t.Errorf("accepted %s", decl)
		}
	}
	good := itemConcept(t, "name string")
	if _, why := compileInstalled(a, b, f, nodes.NewRegistry(nil)); why == "" {
		t.Error("accepted missing concept")
	}
	f.BuiltinArgs.Fields[2].Enum = []any{"draft", "ready", "extra"}
	if _, why := compileInstalled(a, b, f, good); why == "" {
		t.Error("expanded allowed choices")
	}
	f.BuiltinArgs.Fields[2].Enum = []any{"draft", "ready"}
	b.Form.Concept = "v1:elsewhere:item"
	if _, why := compileInstalled(a, b, f, good); why == "" {
		t.Error("accepted foreign concept")
	}
}

func TestFormReadsOnlyReviewedAction(t *testing.T) {
	a, b, f := declaredForm()
	b.Form.Concept = ""
	b.Form.UseDescription = true
	b.Effect = ""
	for _, effect := range []string{"Change the label.", "Give the device a new name."} {
		f.Description = effect
		task, why := compileInstalled(a, b, f, nil)
		if why != "" || task.Effect != effect {
			t.Fatal("wrong review", why)
		}
	}
	for _, change := range []func(*memql.Function){
		func(v *memql.Function) { v.Description = " " },
		func(v *memql.Function) { v.Executor = "integration.demo.erase" },
		func(v *memql.Function) { v.RequiresCapability.Resource = "app:demo/other" },
		func(v *memql.Function) { v.RequiresCapability.Verb = "read" },
		func(v *memql.Function) { v.ServerOnly = true },
		func(v *memql.Function) { v.BuiltinArgs.Profile = memql.BuiltinArgProfileStringOrObject },
		func(v *memql.Function) { open := true; v.BuiltinArgs.AdditionalProperties = &open },
		func(v *memql.Function) { v.BuiltinArgs.Fields[1].Redact = true },
	} {
		_, _, next := declaredForm()
		change(next)
		if task, why := compileInstalled(a, b, next, nil); why == "" || task.ID != "" {
			t.Fatal("accepted changed authority or private input")
		}
	}
}

func TestReviewedBuiltinUsesInstalledDescriptionAndExactAuthority(t *testing.T) {
	a, b, f := declaredForm()
	b.Form = nil
	b.Endpoint = &Endpoint{Method: "save", Verb: "execute", Resource: "app:demo/edit"}
	b.Effect = ""
	for _, copy := range []string{"Read this report.", "Read the selected period."} {
		f.Description = copy
		got, why := compileInstalled(a, b, f, nil)
		if why != "" || got.Effect != copy {
			t.Fatalf("current public description missing: %s", why)
		}
	}
	for _, change := range []func(*memql.Function){
		func(fn *memql.Function) { fn.Executor = "integration.demo.other" },
		func(fn *memql.Function) { fn.RequiresCapability.Verb = "read" },
		func(fn *memql.Function) { fn.RequiresCapability.Resource = "app:demo" },
		func(fn *memql.Function) { fn.Description = " " },
		func(fn *memql.Function) { fn.BuiltinArgs.AdditionalProperties = nil },
	} {
		_, _, fn := declaredForm()
		change(fn)
		if _, why := compileInstalled(a, b, fn, nil); why == "" {
			t.Error("changed declaration was still offered")
		}
	}
}

func TestReviewedPrivateFieldsFailClosed(t *testing.T) {
	a, b, f := declaredForm()
	b.Form = nil
	b.Endpoint = &Endpoint{Method: "save", Resource: "app:demo/edit", Verb: "execute"}
	b.PrivateFields = []string{"firstKey", "secondKey"}
	x := &memql.FunctionArgsField{Name: "firstKey", Type: "string", Redact: true, Optional: true}
	y := &memql.FunctionArgsField{Name: "secondKey", Type: "string", Redact: true, Optional: true}
	fields := f.BuiltinArgs.Fields
	check := func(expect bool, private ...*memql.FunctionArgsField) {
		t.Helper()
		f.BuiltinArgs.Fields = append(fields, private...)
		task, why := compileInstalled(a, b, f, nil)
		if expect != (why == "") {
			t.Fatal("unexpected handling of protected arguments", why)
		}
		for _, field := range task.Inputs {
			if strings.HasSuffix(field.Name, "Key") {
				t.Fatal("private field exposed")
			}
		}
	}
	check(true, x, y)
	check(false, x)
	check(false, x, x)
	y.Redact = false
	check(false, x, y)
	y.Redact = true
	y.Optional = false
	check(false, x, y)
	y.Optional = true
	y.Secret = true
	check(false, x, y)
	y.Secret = false
	b.Confirm = false
	check(false, x, y)
	b.Confirm = true
	b.Inputs[y.Name] = Person
	check(false, x, y)
}

func TestReviewedAppHandlersStayBound(t *testing.T) {
	for _, example := range []struct{ domain, provider, operation, method, verb, resource string }{
		{"pipelines", "pipelines", "listPlatformRepositories", "listPlatformRepositories", "read", "app:pipelines"},
		{"branding", "branding", "brandKitSelectDefault", "selectDefault", "execute", "app:branding/manage"},
		{"interface", "interfaceStore", "interfaceAppearanceRead", "appearanceRead", "execute", "app:interface"},
	} {
		a, b, f := declaredForm()
		b.Form = nil
		a.Domain, a.Provider = example.domain, example.provider
		if a.Domain == "pipelines" {
			f.BuiltinArgs = &memql.BuiltinArgContract{Profile: memql.BuiltinArgProfileNone}
			b.Inputs = nil
		}
		b.Operation, f.Name = example.operation, example.operation
		f.Origin = "unified:" + a.Domain + "/builtins.memql:" + b.Operation
		f.Executor = "integration." + a.Provider + "." + example.method
		f.RequiresCapability = memql.CapabilityRequirement{Verb: example.verb, Resource: example.resource}
		if a.Domain == "pipelines" {
			zero := f.BuiltinArgs
			f.BuiltinArgs = &memql.BuiltinArgContract{Profile: memql.BuiltinArgProfileObject, AdditionalProperties: new(bool)}
			if _, why := compile(a, b, f); why == "" {
				t.Fatal("an object is not a zero-argument operation")
			}
			f.BuiltinArgs = zero
		}
		if _, why := compile(a, b, f); why != "" {
			t.Fatalf("valid %s: %s", b.Operation, why)
		}
		f.Executor += "Other"
		if _, why := compile(a, b, f); why == "" {
			t.Errorf("substituted handler for %s", b.Operation)
		}
		f.Executor = strings.TrimSuffix(f.Executor, "Other")
		f.RequiresCapability.Resource = "app:other"
		if _, why := compile(a, b, f); why == "" {
			t.Errorf("changed authority for %s", b.Operation)
		}
	}
}
