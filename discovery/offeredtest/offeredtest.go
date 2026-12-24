// Package offeredtest holds what an app tells an assistant of its answers to
// what they are. Only tests import it.
package offeredtest

import (
	"encoding/json"
	"regexp"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"

	"github.com/MemQL/OS/discovery"
)

// Says holds what an app tells an assistant of a value to these words. A test
// that shows what the value does gives the words that tell it, so that neither
// changes alone. The task is an offered read, named as an assistant names it,
// such as "fleetMachines.list".
func Says(t *testing.T, task, value string, words ...string) {
	t.Helper()
	for _, m := range discovery.Marks() {
		if m.Operation+"."+m.Intent != task || m.Offered.Read == nil {
			continue
		}
		for _, field := range m.Offered.Read.Fields {
			if field.Name != value {
				continue
			}
			for _, word := range words {
				if !regexp.MustCompile(`(^|\W)` + regexp.QuoteMeta(word) + `(\W|$)`).MatchString(field.Says) {
					t.Errorf("of %q in %s an assistant is told %q, and not %q", value, task, field.Says, word)
				}
			}
			return
		}
	}
	t.Errorf("no assistant is told of %q in %s", value, task)
}

// Words are all the words a field of a kind can be, as its domain declares them
// in the DSL, which has to be loaded.
func Words(t *testing.T, kind, field string) []string {
	t.Helper()
	concept, err := nodes.DefaultRegistry().Get(kind)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := concept.DefinitionSchema()
	if err != nil {
		t.Fatal(err)
	}
	var schema struct{ Properties map[string]json.RawMessage }
	var declared struct{ Enum []string }
	if json.Unmarshal(raw, &schema) != nil || json.Unmarshal(schema.Properties[field], &declared) != nil || len(declared.Enum) == 0 {
		t.Fatalf("%s of %s is not one of a few words: %s", field, kind, schema.Properties[field])
	}
	return declared.Enum
}
