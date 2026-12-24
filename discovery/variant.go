package discovery

import (
	"context"
	"slices"
)

// Options restricts an input to the ordered values the handler supports.
// narrow also checks them against the installed field contract.
func Options(field string, values []string) func(context.Context, Request) []Variant {
	return func(context.Context, Request) []Variant {
		choices := make([]any, len(values))
		for i, v := range values {
			choices[i] = v
		}
		return []Variant{{Choices: map[string][]any{field: choices}}}
	}
}

// Narrow can remove optional inputs and bind an exact operand or restrict the
// declared options. Neither a missing required field nor a widened choice is safe.
func narrow(t Task, v Variant) (Task, bool) {
	if v.Intent != "" {
		t.Intent = v.Intent
		t.ID = t.Operation + "." + v.Intent
	}
	if v.Effect != "" {
		t.Effect = v.Effect
	}
	fields := make([]Input, 0, len(t.Inputs))
	used := 0
	for _, field := range t.Inputs {
		key := field.Name
		if slices.Contains(v.Require, key) {
			field.Required = true
			used++
		}
		if slices.Contains(v.Omit, key) {
			if field.Required {
				return Task{}, false
			}
			used++
			continue
		}
		if choices, ok := v.Choices[key]; ok {
			if len(choices) == 0 || field.Source != Person {
				return Task{}, false
			}
			for _, item := range choices {
				if !allows(field, item) {
					return Task{}, false
				}
			}
			field.Choices = choices
			used++
		}
		value, ok := v.Fixed[key]
		if field.Source == Fixed {
			if !ok || !allows(field, value) {
				return Task{}, false
			}
			field.Value = value
			field.Choices = nil
			used++
		} else if ok {
			return Task{}, false
		}
		fields = append(fields, field)
	}
	t.Inputs = fields
	return t, used == len(v.Omit)+len(v.Fixed)+len(v.Choices)+len(v.Require)
}
func allows(f Input, v any) bool {
	switch x := v.(type) {
	case string:
		if x == "" || f.Type != "string" && f.Type != "enum" {
			return false
		}
	case bool:
		if f.Type != "bool" && f.Type != "boolean" {
			return false
		}
	default:
		return false
	}
	return len(f.Choices) == 0 || slices.Contains(f.Choices, v)
}
