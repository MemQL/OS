package fields

// fields_test.go -- a declaration's rules, and its round trip through the
// forms it is held in: decoded JSON, the DSL's parser and the stored form.

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
)

// thirteen is a declaration in its stored form: two sealed fields, one number
// from 1 to 9999 and two enums among them.
func thirteen() []map[string]any {
	return []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "band", "required": true, "enum": []string{"low", "mid", "high"}},
		{"name": "street", "required": true, "maxLength": 200},
		{"name": "town", "required": true, "maxLength": 120},
		{"name": "region", "required": true, "maxLength": 60},
		{"name": "postcode", "required": true, "maxLength": 20},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
		{"name": "homepage", "maxLength": 300},
		{"name": "contact", "maxLength": 320, "format": "email"},
		{"name": "permit", "maxLength": 60, "sealed": true},
		{"name": "taxId", "maxLength": 20, "sealed": true},
		{"name": "referral", "maxLength": 200},
		{"name": "notes", "maxLength": 4000},
	}
}

// decoded is v as decoded JSON holds it: lists as []any, objects as
// map[string]any and numbers as float64.
func decoded(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// parsed is v as the DSL's parser hands a builtin an argument: rendered into a
// call and read back, numbers as int64.
func parsed(t *testing.T, v any) any {
	t.Helper()
	stmt, err := parser.RenderCall("builtin declare", map[string]any{"fields": v})
	if err != nil {
		t.Fatal(err)
	}
	node, err := parser.ParseExpression(stmt)
	if err != nil {
		t.Fatalf("the parser refused %s: %v", stmt, err)
	}
	call, ok := node.(*parser.FunctionCallExpr)
	if !ok {
		t.Fatalf("%s parses as %#v", stmt, node)
	}
	return call.Args["fields"]
}

// judged is what Parse and then Check make of a declaration.
func judged(raw any) error {
	decl, err := Parse(raw)
	if err != nil {
		return err
	}
	return Check(decl)
}

// TestADeclarationKeepsItsRules: a declaration of thirteen fields passes and
// survives each form it is held in; each broken rule is refused, and the
// refusal names the field that broke it.
func TestADeclarationKeepsItsRules(t *testing.T) {
	for name, raw := range map[string]any{"decoded JSON": decoded(t, thirteen()), "the parser": parsed(t, thirteen())} {
		decl, err := Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := Check(decl); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := Values(decl); !reflect.DeepEqual(got, thirteen()) {
			t.Fatalf("%s: Values(Parse(...)) = %v, want %v", name, got, thirteen())
		}
	}
	if decl, err := Parse(nil); decl != nil || err != nil {
		t.Fatalf("Parse(nil) = %v, %v, want no declaration", decl, err)
	}
	if decl, err := Parse(decoded(t, []any{})); err != nil || decl == nil || len(decl) != 0 || Check(decl) != nil {
		t.Fatalf("Parse([]) = %#v, %v, want an empty declaration", decl, err)
	}
	if got := Values([]Field{}); got == nil || len(got) != 0 {
		t.Fatalf("Values of an empty declaration = %#v, want an empty list", got)
	}

	many := make([]map[string]any, Max+1)
	for i := range many {
		many[i] = map[string]any{"name": fmt.Sprintf("field%d", i+1)}
	}
	if err := judged(decoded(t, many[:Max])); err != nil {
		t.Fatalf("%d fields: %v", Max, err)
	}

	long := "a" + strings.Repeat("b", 64)
	change := func(i int, edit func(f map[string]any)) []map[string]any {
		decl := thirteen()
		edit(decl[i])
		return decl
	}
	rename := func(i int, name string) []map[string]any {
		return change(i, func(f map[string]any) { f["name"] = name })
	}
	for _, c := range []struct {
		label, names string
		decl         []map[string]any
	}{
		{"33 fields", "field33", many},
		{"a name with a capital", "Segment", rename(0, "Segment")},
		{"a name with an underscore", "tax_id", rename(10, "tax_id")},
		{"a name of 65 characters", long, rename(12, long)},
		{"a keyword", "in", rename(12, "in")},
		{"a field of the application", "companyName", rename(12, "companyName")},
		{"a stamped name", "submissionId", rename(12, "submissionId")},
		{"the store's stamp", "storeId", rename(12, "storeId")},
		{"the argument the fields travel in", "details", rename(12, "details")},
		{"a name declared twice", "street", rename(3, "street")},
		{"maxLength past the surface's", "notes", change(12, func(f map[string]any) { f["maxLength"] = 4097 })},
		{"a negative maxLength", "notes", change(12, func(f map[string]any) { f["maxLength"] = -1 })},
		{"a number with one bound", "branches", change(6, func(f map[string]any) { delete(f, "maximum") })},
		{"a minimum above the maximum", "branches", change(6, func(f map[string]any) { f["minimum"], f["maximum"] = 5, 1 })},
		{"a bound on text", "notes", change(12, func(f map[string]any) { f["minimum"] = 1 })},
		{"a sealed number", "branches", change(6, func(f map[string]any) { f["sealed"] = true })},
		{"an unknown format", "contact", change(8, func(f map[string]any) { f["format"] = "phone" })},
		{"a format on a number", "branches", change(6, func(f map[string]any) { f["format"] = "email" })},
		{"a number with an enum", "branches", change(6, func(f map[string]any) { f["enum"] = []string{"1", "2"} })},
		{"an empty enum", "segment", change(0, func(f map[string]any) { f["enum"] = []string{} })},
		{"an unknown key", "notes", change(12, func(f map[string]any) { f["sealedd"] = true })},
		{"required as text", "notes", change(12, func(f map[string]any) { f["required"] = "yes" })},
		{"a bound that is not whole", "branches", change(6, func(f map[string]any) { f["minimum"] = 1.5 })},
		{"an enum of numbers", "segment", change(0, func(f map[string]any) { f["enum"] = []int{1, 2} })},
	} {
		for form, raw := range map[string]any{"decoded JSON": decoded(t, c.decl), "the parser": parsed(t, c.decl)} {
			err := judged(raw)
			if err == nil {
				t.Errorf("%s, from %s: accepted", c.label, form)
				continue
			}
			if !strings.Contains(err.Error(), strconv.Quote(c.names)) {
				t.Errorf("%s, from %s: %q does not name the field %q", c.label, form, err, c.names)
			}
		}
	}

	for _, raw := range []any{"segment", map[string]any{"name": "segment"}, []any{"segment"}, []any{map[string]any{"required": true}}} {
		if decl, err := Parse(raw); err == nil {
			t.Errorf("Parse(%#v) = %v, want a refusal", raw, decl)
		}
	}
}

// The pack's own fields are the application's three, with the bounds the
// surface counts their bytes by.
func TestThePackIsTheApplicationsThreeFields(t *testing.T) {
	want := []map[string]any{
		{"name": "companyName", "required": true, "maxLength": 200},
		{"name": "applicantName", "required": true, "maxLength": 120},
		{"name": "applicantEmail", "required": true, "maxLength": 320, "format": "email"},
	}
	if got := Values(Pack); !reflect.DeepEqual(got, want) {
		t.Fatalf("Pack is %v, want %v", got, want)
	}
}
