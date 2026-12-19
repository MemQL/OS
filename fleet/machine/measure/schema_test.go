package measure

import (
	"strings"
	"testing"
)

// The schemas a call may carry: objects whose every property is required and
// that take no other, arrays with a longest length, strings, numbers, whole
// numbers, true or false, and fixed choices; at most eight levels deep and 16
// KiB. It is the set a runtime can hold a model to while it writes.

func TestCheckSchema_TakesEveryPartOfTheSupportedSet(t *testing.T) {
	for name, schema := range map[string]string{
		"an order of fixed choices": orderSchema,
		"every kind of value": `{"type":"object","additionalProperties":false,
			"required":["text","number","whole","flag","choice","list"],
			"properties":{
				"text":{"type":"string"},
				"number":{"type":"number"},
				"whole":{"type":"integer"},
				"flag":{"type":"boolean"},
				"choice":{"type":"string","enum":["one","two"]},
				"list":{"type":"array","maxItems":4,"items":{"type":"object","additionalProperties":false,
					"required":["id"],"properties":{"id":{"type":"string","enum":["a","b"]}}}}}}`,
		"an object with no property": `{"type":"object","additionalProperties":false,"required":[],"properties":{}}`,
		"whole numbers to pick from": `{"type":"object","additionalProperties":false,"required":["n"],"properties":{"n":{"type":"integer","enum":[1,2,3]}}}`,
		"eight levels":               nested(8),
	} {
		if err := CheckSchema([]byte(schema)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
}

func TestCheckSchema_RefusesWhatIsOutsideTheSet(t *testing.T) {
	object := func(inner string) string {
		return `{"type":"object","additionalProperties":false,"required":["x"],"properties":{"x":` + inner + `}}`
	}
	for name, tc := range map[string]struct{ schema, want string }{
		"not JSON":                           {`{"type":`, "JSON"},
		"not an object at the top":           {`{"type":"string"}`, "object"},
		"an object that takes more":          {`{"type":"object","required":["x"],"properties":{"x":{"type":"string"}}}`, "additionalProperties"},
		"extra properties allowed outright":  {`{"type":"object","additionalProperties":true,"required":["x"],"properties":{"x":{"type":"string"}}}`, "additionalProperties"},
		"a property that is not required":    {`{"type":"object","additionalProperties":false,"required":[],"properties":{"x":{"type":"string"}}}`, "x"},
		"a required name with no property":   {`{"type":"object","additionalProperties":false,"required":["x","y"],"properties":{"x":{"type":"string"}}}`, "y"},
		"an array with no longest length":    {object(`{"type":"array","items":{"type":"string"}}`), "maxItems"},
		"an array of anything":               {object(`{"type":"array","maxItems":2}`), "items"},
		"a reference":                        {object(`{"$ref":"#/properties/x"}`), "$ref"},
		"one of several":                     {object(`{"oneOf":[{"type":"string"},{"type":"number"}]}`), "oneOf"},
		"any of several":                     {object(`{"anyOf":[{"type":"string"},{"type":"number"}]}`), "anyOf"},
		"a pattern":                          {object(`{"type":"string","pattern":"^a"}`), "pattern"},
		"a type it does not know":            {object(`{"type":"null"}`), "null"},
		"several types":                      {object(`{"type":["string","null"]}`), "type"},
		"no type":                            {object(`{}`), "type"},
		"choices with none":                  {object(`{"type":"string","enum":[]}`), "enum"},
		"a choice of another type":           {object(`{"type":"string","enum":["a",1]}`), "enum"},
		"choices for true or false":          {object(`{"type":"boolean","enum":[true]}`), "enum"},
		"nine levels":                        {nested(9), "8 levels"},
		"the same property twice in require": {`{"type":"object","additionalProperties":false,"required":["x","x"],"properties":{"x":{"type":"string"}}}`, "twice"},
		"more than 16 KiB":                   {object(`{"type":"string","enum":["` + strings.Repeat("a", 17*1024) + `"]}`), "16384"},
	} {
		err := CheckSchema([]byte(tc.schema))
		if err == nil {
			t.Errorf("%s: taken", name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want one naming %q", name, err, tc.want)
		}
	}
}

// A refusal says where in the schema it is, so a long schema can be fixed.
func TestCheckSchema_ARefusalSaysWhere(t *testing.T) {
	schema := `{"type":"object","additionalProperties":false,"required":["screens"],"properties":{"screens":{"type":"array","maxItems":2,
		"items":{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string","pattern":"x"}}}}}}`
	err := CheckSchema([]byte(schema))
	if err == nil || !strings.Contains(err.Error(), "screens[].title") {
		t.Fatalf("error = %v, want one naming screens[].title", err)
	}
}

// nested returns a schema of the given number of levels: objects inside
// objects, with a string at the bottom.
func nested(levels int) string {
	schema := `{"type":"string"}`
	for i := 1; i < levels; i++ {
		schema = `{"type":"object","additionalProperties":false,"required":["in"],"properties":{"in":` + schema + `}}`
	}
	return schema
}
