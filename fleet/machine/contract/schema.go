// Package contract holds only the shared data limits and schema checks.
// It has no model, runtime or instance dependencies.
package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

const (
	MaxSchemaBytes   = 16 * 1024
	MaxSchemaLevels  = 8
	MaxAnswerBytes   = 16 * 1024
	MaxMessagesBytes = 32 * 1024

	// Room is how many tokens every model has for a question and its answer together, and
	// MaxRoom the most that one has on a machine with the memory for it. A question that says
	// it needs more than Room can have MaxTalkBytes of messages, and goes only where there is as much.
	Room, MaxRoom = 8192, 32768
	MaxTalkBytes  = 128 * 1024
)

// Compile refuses unknown keywords before the schema compiler sees them.
// In particular a schema cannot instruct the compiler to fetch a reference.
func Compile(raw []byte) (*jsonschema.Schema, error) {
	return compile(raw, false)
}

// CompileTask also accepts nullable string and integer fields for typed
// extraction. Each property is still required, even when its value is null.
func CompileTask(raw []byte) (*jsonschema.Schema, error) {
	return compile(raw, true)
}

func compile(raw []byte, allowNullable bool) (*jsonschema.Schema, error) {
	if len(raw) > MaxSchemaBytes {
		return nil, fmt.Errorf("schema exceeds %d", MaxSchemaBytes)
	}
	if err := UniqueJSON(raw); err != nil {
		return nil, err
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("JSON object: %w", err)
	}
	if err := checkNode(v, "root", 1, allowNullable); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("response.json", bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	return c.Compile("response.json")
}

func checkNode(m map[string]any, p string, n int, allowNullable bool) error {
	fail := func(s string) error { return fmt.Errorf("%s: %s", p, s) }
	if n > MaxSchemaLevels {
		return fail("schema exceeds 8 levels")
	}
	t, _ := m["type"].(string)
	// A required extraction field may be explicitly absent. Keep the
	// accepted grammar closed, including the order of the two alternatives.
	if types, ok := m["type"].([]any); allowNullable && ok && n > 1 && len(m) == 1 &&
		len(types) == 2 && types[1] == "null" && (types[0] == "string" || types[0] == "integer") {
		return nil
	}
	for k := range m {
		if k == "type" || t == "object" && (k == "required" || k == "properties" || k == "additionalProperties") || t == "array" && (k == "maxItems" || k == "items") || (t == "integer" || t == "number" || t == "string") && k == "enum" {
			continue
		}
		return fail("unsupported keyword " + k)
	}
	if n == 1 && t != "object" {
		return fail("expected object type")
	}
	switch t {
	case "object":
		if m["additionalProperties"] != false {
			return fail("additionalProperties must be false")
		}
		props, ok := m["properties"].(map[string]any)
		if !ok {
			return fail("missing properties")
		}
		req, ok := m["required"].([]any)
		if !ok {
			return fail("missing required")
		}
		seen := map[string]bool{}
		for _, x := range req {
			k, ok := x.(string)
			if !ok || props[k] == nil {
				return fail("unknown required property " + k)
			}
			if seen[k] {
				return fail(k + " required twice")
			}
			seen[k] = true
		}
		for k, x := range props {
			if !seen[k] {
				return fail(k + " must be required")
			}
			sub, _ := x.(map[string]any)
			if err := checkNode(sub, p+"."+k, n+1, allowNullable); err != nil {
				return err
			}
		}
	case "array":
		if limit, ok := m["maxItems"].(float64); !ok || limit < 0 || limit != math.Trunc(limit) {
			return fail("invalid maxItems")
		}
		sub, ok := m["items"].(map[string]any)
		if !ok {
			return fail("missing items")
		}
		return checkNode(sub, p+"[]", n+1, allowNullable)
	case "string", "integer", "number", "boolean":
		if values, present := m["enum"]; present {
			a, ok := values.([]any)
			if !ok || len(a) == 0 {
				return fail("empty enum")
			}
			for _, v := range a {
				_, text := v.(string)
				number, num := v.(float64)
				if t == "string" && !text || t != "string" && !num || t == "integer" && number != math.Trunc(number) {
					return fail("wrong enum type")
				}
			}
		}
	default:
		return fail("unsupported type " + t)
	}
	return nil
}

// UniqueJSON rejects repeated names before decoding into maps and structs.
// A later field must never silently replace the one an earlier check saw.
func UniqueJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var read func() error
	read = func() error {
		t, err := d.Token()
		if err != nil {
			return err
		}
		if t != json.Delim('{') && t != json.Delim('[') {
			return nil
		}
		keys := map[string]bool{}
		for d.More() {
			if t == json.Delim('{') {
				k, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := k.(string)
				if !ok || keys[name] {
					return fmt.Errorf("invalid or repeated JSON key %q", k)
				}
				keys[name] = true
			}
			if err := read(); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	if err := read(); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("data after JSON value")
	}
	return nil
}

// Validate applies the same bounds on both sides of a completion.
func Validate(s *jsonschema.Schema, answer []byte) error {
	if len(answer) > MaxAnswerBytes {
		return fmt.Errorf("answer exceeds %d", MaxAnswerBytes)
	}
	if err := UniqueJSON(answer); err != nil {
		return err
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(answer))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return err
	}
	return s.Validate(v)
}
