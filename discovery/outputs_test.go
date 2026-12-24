package discovery

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

func listing() (App, Binding, *memql.Function) {
	a := App{Domain: "demo", Provider: "demo", Resource: "app:demo"}
	b := Binding{Channel: "query", Operation: "items", Subject: "item", Intent: "list", Shape: "page",
		Effect: "List items.", Outputs: []string{"id", "state", "name", "extra", "who", "stamp", "inner", "plain"},
		Inputs: map[string]string{"accountId": Account}}
	f := &memql.Function{Name: "items", Origin: "unified:demo/queries.memql:items", FunctionKind: "query", Enabled: true,
		BoundConcept: "v1:demo:item", Description: "List the items.",
		ArgsSchema: &memql.ArgsSchemaConfig{Fields: []*memql.FunctionArgsField{{Name: "accountId", Type: "string"}}}}
	return a, b, f
}

// Parse with the Engine, including its private annotations.
func listedConcept(t *testing.T) nodes.Registry {
	t.Helper()
	raw := `concept item {
  owner string! @description("Private owner note")
  /// Visible name.
  name string
  state enum("draft", "ready") @description("Draft or ready.")
  extra string @secret @description("Hidden value.")
  who string @pii @description("Personal value.")
  stamp string @serverSet @description("Server stamp.")
  inner string @internal @description("Internal value.")
  notes string @description("Unlisted notes.")
  plain string
}`
	c, err := nodes.ParseConceptMemQL([]byte(raw), "v1/demo/item")
	if err != nil {
		t.Fatal(err)
	}
	return nodes.NewRegistry(map[string]*nodes.Concept{c.Name: c})
}

func TestOutputsCarryOnlyTheirOwnPublicDocumentation(t *testing.T) {
	a, b, f := listing()
	concepts := listedConcept(t)
	task, why := compileInstalled(a, b, f, concepts)
	if why != "" {
		t.Fatal(why)
	}
	want := []FieldDoc{
		{Name: "state", Documentation: "Draft or ready.", Choices: []string{"draft", "ready"}},
		{Name: "name", Documentation: "Visible name."},
	}
	if !slices.EqualFunc(task.Fields, want, func(x, y FieldDoc) bool {
		return x.Name == y.Name && x.Documentation == y.Documentation && slices.Equal(x.Choices, y.Choices)
	}) {
		t.Fatalf("wrong documentation %+v", task.Fields)
	}
	raw, _ := json.Marshal(task)
	for _, private := range []string{"Visible name", "Draft or ready", "Hidden", "Personal", "Server stamp", "Internal", "Unlisted", "Private owner"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("documentation escaped into the answer", private)
		}
	}

	// Only the permitted outputs, and only from the concept the operation
	// declares in its own domain.
	b.Outputs = []string{"id", "name"}
	if task, _ := compileInstalled(a, b, f, concepts); len(task.Fields) != 1 || task.Fields[0].Name != "name" {
		t.Fatal("documented a field outside the outputs", task.Fields)
	}
	_, b, _ = listing()
	for _, bound := range []string{"", "v1:other:item", "v1:demo:missing", "demo:item"} {
		f.BoundConcept = bound
		task, why := compileInstalled(a, b, f, concepts)
		if why != "" || task.Fields != nil {
			t.Fatal("documentation from another concept", bound, why)
		}
	}
	f.BoundConcept = "v1:demo:item"
	if task, why := compileInstalled(a, b, f, nil); why != "" || task.Fields != nil {
		t.Fatal("documentation without a registry", why)
	}
}

func TestWritesKeepTheirFormDocumentationSeparate(t *testing.T) {
	a, b, f := declaredForm()
	task, why := compileInstalled(a, b, f, itemConcept(t, `name string @description("Original name.")`))
	if why != "" || task.Fields != nil {
		t.Fatal("a builtin write has no bound outputs", why, task.Fields)
	}
}
