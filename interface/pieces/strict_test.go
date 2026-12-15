package pieces

import (
	"errors"
	"strings"
	"testing"
)

// standIn puts a check for the role "stand-in" in the table for the test's
// life: it decodes the data into sample and reports what it read.
func standIn(t *testing.T) *[]sample {
	t.Helper()
	var read []sample
	checks["stand-in"] = func(data []byte) error {
		var s sample
		if err := decode(data, &s); err != nil {
			return err
		}
		if s.Label == "" {
			return errors.New("no label")
		}
		read = append(read, s)
		return nil
	}
	t.Cleanup(func() { delete(checks, "stand-in") })
	return &read
}

// sample is a kind's data, as a kind's type names its fields.
type sample struct {
	Label string  `json:"label"`
	Items []item  `json:"items,omitempty"`
	Total *int    `json:"total"`
	Extra *sample `json:"extra,omitempty"`
}

type item struct {
	ID     string            `json:"id"`
	AllDay bool              `json:"allDay"`
	By     map[string]string `json:"by,omitempty"`
}

func TestGoodDataReachesItsKindsCheck(t *testing.T) {
	read := standIn(t)
	good := ` {"label":"Visits","items":[{"id":"a","allDay":true,"by":{"Mon":"x","mon":"y"}}],"total":null,"extra":{"label":"More","total":3}} `
	if err := Check("stand-in", []byte(good)); err != nil {
		t.Fatalf("good data refused: %v", err)
	}
	if len(*read) != 1 || (*read)[0].Label != "Visits" || !(*read)[0].Items[0].AllDay || *(*read)[0].Extra.Total != 3 {
		t.Fatalf("the kind read %+v", *read)
	}
	if err := Check("stand-in", []byte(`{"label":""}`)); err == nil || !strings.Contains(err.Error(), "no label") {
		t.Fatalf("the kind's own limit was not applied: %v", err)
	}
}

// Before a kind reads the data, and as a kind decodes it, the data is held
// to what a browser reads the same way: one value, no key twice in an
// object, and every key the exact name of a field.
func TestDataIsReadStrictly(t *testing.T) {
	read := standIn(t)
	refused := map[string]string{
		"two values":                  `{"label":"A"} {"label":"B"}`,
		"data after the value":        `{"label":"A"}]`,
		"a key twice":                 `{"label":"A","label":"B"}`,
		"a key twice, deep":           `{"label":"A","items":[{"id":"a","id":"b"}]}`,
		"two keys equal but for case": `{"label":"A","Label":"B"}`,
		"a key in another case":       `{"Label":"A"}`,
		"a deep key in another case":  `{"label":"A","items":[{"id":"a","allday":true}]}`,
		"an unknown field":            `{"label":"A","colour":"red"}`,
		"an unknown deep field":       `{"label":"A","extra":{"label":"B","colour":"red"}}`,
		"a string for a number":       `{"label":"A","total":"3"}`,
	}
	for name, data := range refused {
		err := Check("stand-in", []byte(data))
		if err == nil {
			t.Errorf("%s: %s was taken", name, data)
			continue
		}
		t.Logf("%s: %v", name, err)
	}
	if len(*read) != 0 {
		t.Fatalf("the kind read refused data: %+v", *read)
	}
}
