package contract

import "testing"

func TestNullableScalarsAreOnlyForTypedTasks(t *testing.T) {
	object := func(field string) []byte {
		return []byte(`{"type":"object","additionalProperties":false,"required":["x"],"properties":{"x":` + field + `}}`)
	}
	for field, value := range map[string]string{
		`{"type":["string","null"]}`:  `""`,
		`{"type":["integer","null"]}`: `0`,
	} {
		if _, err := Compile(object(field)); err == nil {
			t.Fatal("ordinary request accepted", field)
		}
		s, err := CompileTask(object(field))
		if err != nil {
			t.Fatal(err)
		}
		for _, answer := range []string{`{"x":null}`, `{"x":` + value + `}`} {
			if err := Validate(s, []byte(answer)); err != nil {
				t.Fatal(err)
			}
		}
		for _, answer := range []string{`{}`, `{"x":false}`, `{"x":null,"y":null}`} {
			if err := Validate(s, []byte(answer)); err == nil {
				t.Fatal("accepted invalid answer", answer)
			}
		}
	}
	for _, field := range []string{
		`{"type":["null","string"]}`, `{"type":["integer","boolean"]}`,
		`{"type":["number","null"]}`, `{"type":["string","integer","null"]}`,
		`{"type":["string","null"],"$ref":"#/properties/x"}`,
	} {
		if _, err := CompileTask(object(field)); err == nil {
			t.Fatal("unsupported type or keyword", field)
		}
	}
}
