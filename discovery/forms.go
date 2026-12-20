package discovery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// Form pins a reviewed write to its executor and execute capability. An
// optional concept supplies metadata for same-named person inputs only.
// UseDescription is for operations with a single, public effect. Operations
// with multiple intents keep their separate effects in the provider.
type Form struct {
	Method, Resource, Concept string
	UseDescription            bool
}

// Both the signed-in offer and coverage report use the installed declarations.
func compileInstalled(a App, b Binding, f *memql.Function, concepts nodes.Registry) (Task, string) {
	task, why := compileForm(a, b, f, concepts)
	if why == "" {
		task.Fields = documentOutputs(a, f, task.Outputs, concepts)
	}
	return task, why
}

// A mismatch must remove the offer and appear as a gap, not fall back to
// rendering a generic write.
func compileForm(a App, b Binding, f *memql.Function, concepts nodes.Registry) (Task, string) {
	form := b.Form
	if form == nil {
		return compile(a, b, f)
	}
	if f == nil || !b.Confirm || b.Channel != "builtin" || b.Adapter != "" ||
		f.Executor != "integration."+a.Provider+"."+form.Method || f.RequiresCapability.Verb != "execute" ||
		f.RequiresCapability.Resource != form.Resource {
		return Task{}, "form authority changed"
	}
	args := f.BuiltinArgs
	if args == nil || args.Profile != memql.BuiltinArgProfileObject || args.StringKey != "" || args.AdditionalProperties == nil || *args.AdditionalProperties {
		return Task{}, "form argument contract changed"
	}
	if form.UseDescription {
		if b.Effect != "" {
			return Task{}, "ambiguous form effect"
		}
		b.Effect = strings.TrimSpace(f.Description)
	}
	task, why := compile(a, b, f)
	if why != "" {
		return Task{}, why
	}
	var schema struct {
		Properties map[string]json.RawMessage
		Required   []string
	}
	if form.Concept != "" {
		if concepts == nil || form.Concept != "v1:"+a.Domain+":"+b.Subject {
			return Task{}, "invalid form concept"
		}
		c, err := concepts.Get(form.Concept)
		if err != nil || c == nil || c.Name != form.Concept {
			return Task{}, "missing form concept"
		}
		raw, err := c.DefinitionSchema()
		if err != nil || json.Unmarshal(raw, &schema) != nil || schema.Properties == nil {
			return Task{}, "invalid form schema"
		}
	}
	for i := range task.Inputs {
		in := &task.Inputs[i]
		if in.Source != Person {
			continue
		}
		if in.Type != "string" || in.MaxLength < 0 || in.Minimum != nil || in.Maximum != nil || in.Format != "" || in.Pattern != "" {
			return Task{}, "unsupported form input"
		}
		if form.Concept != "" {
			if !mergeField(in, schema.Properties[in.Name]) {
				return Task{}, "incompatible form field"
			}
			in.Required = in.Required || slices.Contains(schema.Required, in.Name)
		}
		if in.MaxLength > 0 {
			// Include the bound in the guidance the editor compares again at confirmation.
			unit := "characters"
			if in.MaxLength == 1 {
				unit = "character"
			}
			in.Description = strings.TrimSpace(fmt.Sprintf("%s (%d %s max)", in.Description, in.MaxLength, unit))
		}
	}
	return task, ""
}

// Accept just the public text and choice vocabulary supported by the
// reviewed editor. Unknown annotations (including private, server-stamped,
// credential and blob fields) cannot cross this boundary.
func mergeField(in *Input, raw json.RawMessage) bool {
	var field struct {
		Type, Description string
		MaxLength         *int
		Enum              []string
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&field) != nil || field.Type != "string" || len(in.Choices) != len(field.Enum) {
		return false
	}
	for i, choice := range field.Enum {
		if in.Choices[i] != choice {
			return false
		}
	}
	if field.MaxLength != nil {
		if *field.MaxLength <= 0 {
			return false
		}
		if in.MaxLength == 0 || *field.MaxLength < in.MaxLength {
			in.MaxLength = *field.MaxLength
		}
	}
	if in.Description == "" {
		in.Description = field.Description
	}
	return true
}
