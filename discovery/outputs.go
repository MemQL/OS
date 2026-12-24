package discovery

import (
	"bytes"
	"encoding/json"
	"strings"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// FieldDoc is the installed public description of one permitted output.
// It carries no value. A private or unfamiliar annotation omits the field.
type FieldDoc struct {
	Name, Documentation string
	Choices             []string
}

// Describe permitted outputs only from the concept the operation declares it
// reads, in the app's own domain. A name never matches across concepts.
func documentOutputs(a App, f *memql.Function, outputs []string, concepts nodes.Registry) []FieldDoc {
	if f == nil || concepts == nil || a.Domain == "" || !strings.HasPrefix(f.BoundConcept, "v1:"+a.Domain+":") {
		return nil
	}
	c, err := concepts.Get(f.BoundConcept)
	if err != nil || c == nil || c.Name != f.BoundConcept {
		return nil
	}
	raw, err := c.DefinitionSchema()
	var schema struct{ Properties map[string]json.RawMessage }
	if err != nil || json.Unmarshal(raw, &schema) != nil {
		return nil
	}
	var docs []FieldDoc
	for _, name := range outputs {
		property, ok := schema.Properties[name]
		var field struct {
			Type, Description string
			MaxLength         *int
			Enum              []string
		}
		dec := json.NewDecoder(bytes.NewReader(property))
		dec.DisallowUnknownFields()
		if !ok || dec.Decode(&field) != nil || field.Type != "string" {
			continue
		}
		if text := strings.TrimSpace(field.Description); text != "" {
			docs = append(docs, FieldDoc{Name: name, Documentation: text, Choices: field.Enum})
		}
	}
	return docs
}
