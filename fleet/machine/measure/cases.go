package measure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
)

var id = regexp.MustCompile("^[a-z][a-z0-9-]*$")

// LoadCases checks the entire suite before the first call.
func LoadCases(files fs.FS, dir string) ([]Case, error) {
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Case
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := path.Join(dir, e.Name())
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		if err := uniqueJSON(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		var c Case
		if err = d.Decode(&c); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if d.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("%s: data after case", name)
		}
		if err = c.check(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("%s: repeated id %s", name, c.ID)
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no cases in %s", dir)
	}
	return out, nil
}
func (c Case) check() error {
	r := c.Request
	switch {
	case c.Format != Format:
		return fmt.Errorf("unsupported format %d", c.Format)
	case !id.MatchString(c.ID):
		return fmt.Errorf("invalid id")
	case !id.MatchString(c.Kind):
		return fmt.Errorf("invalid kind")
	case !id.MatchString(c.Judge.Name):
		return fmt.Errorf("invalid judge")
	case c.Says == "" || r.Purpose == "" || r.Reference == "":
		return fmt.Errorf("missing description, purpose or reference")
	case r.AnswerWithin < 1 || r.AnswerWithin > 600:
		return fmt.Errorf("answerWithin must be 1 to 600")
	case r.Size != "small" && r.Size != "medium" && r.Size != "large":
		return fmt.Errorf("invalid size")
	case r.Machines != "own" && r.Machines != "any":
		return fmt.Errorf("invalid machines")
	case len(r.Messages) == 0:
		return fmt.Errorf("no message")
	}
	for _, m := range r.Messages {
		if m.Role != "system" && m.Role != "assistant" && m.Role != "user" {
			return fmt.Errorf("invalid role")
		}
		if strings.TrimSpace(m.Text) == "" {
			return fmt.Errorf("no text")
		}
	}
	if data, _ := json.Marshal(r.Messages); len(data) > MaxMessagesBytes {
		return fmt.Errorf("messages exceed %d", MaxMessagesBytes)
	}
	return CheckSchema(r.Schema)
}

// CheckSchema refuses unknown keywords before the schema compiler sees them.
// In particular a schema cannot instruct the compiler to fetch a reference.
func CheckSchema(raw []byte) error {
	if len(raw) > MaxSchemaBytes {
		return fmt.Errorf("schema exceeds %d", MaxSchemaBytes)
	}
	if err := uniqueJSON(raw); err != nil {
		return err
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("JSON object: %w", err)
	}
	if err := checkNode(v, "root", 1); err != nil {
		return err
	}
	_, err := compile(raw)
	return err
}
func compile(raw []byte) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	if err := c.AddResource("response.json", bytes.NewReader(raw)); err != nil {
		return nil, err
	}
	return c.Compile("response.json")
}
func checkNode(m map[string]any, p string, n int) error {
	fail := func(s string) error { return fmt.Errorf("%s: %s", p, s) }
	if n > MaxSchemaLevels {
		return fail("schema exceeds 8 levels")
	}
	t, _ := m["type"].(string)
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
			if err := checkNode(sub, p+"."+k, n+1); err != nil {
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
		return checkNode(sub, p+"[]", n+1)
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

// uniqueJSON rejects repeated names before decoding into maps and structs.
// A later field must never silently replace the one an earlier check saw.
func uniqueJSON(data []byte) error {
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
