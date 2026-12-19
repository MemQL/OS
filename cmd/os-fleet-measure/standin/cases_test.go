package standin

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/MemQL/OS/fleet/machine/measure"
)

func TestStoredCasesMatchDeclarations(t *testing.T) {
	cases, err := Build(os.DirFS("../../.."))
	if err != nil {
		t.Fatal(err)
	}
	kept, err := measure.LoadCases(os.DirFS("."), "cases")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != len(cases) || len(cases) != 8 {
		t.Fatal(len(kept), len(cases))
	}
	for i, c := range cases {
		a, _ := json.Marshal(c)
		b, _ := json.Marshal(kept[i])
		if !bytes.Equal(a, b) {
			t.Fatal("case no longer matches declarations", c.ID)
		}
		if Judges[c.Judge.Name] == nil {
			t.Fatal(c.Judge.Name)
		}
		if c.Kind == "ring" {
			var spec []Page
			json.Unmarshal(c.Judge.With, &spec)
			if len(spec) != 3 && len(spec) != 6 {
				t.Fatal(c.ID)
			}
			for j := range spec {
				spec[j].Title = spec[j].ID
				spec[j].Lead = "Review"
				spec[j].Button = "Continue"
			}
			data, _ := json.Marshal(map[string]any{"screens": spec})
			if v := ring(c.Judge.With, data); len(v.Problems) > 0 || !v.Did {
				t.Fatal(c.ID, v)
			}
			if v := ring(c.Judge.With, []byte(`{"screens":[]}`)); len(v.Problems) == 0 {
				t.Fatal("accepted missing screens")
			}
			spec[0].Fields = []string{"unknown"}
			data, _ = json.Marshal(map[string]any{"screens": spec})
			if v := ring(c.Judge.With, data); len(v.Problems) == 0 {
				t.Fatal("accepted unknown input")
			}
		}
	}
}
func TestJudges(t *testing.T) {
	if v := variant(nil, []byte(`{"starter":"top-bar","align":"start","actions":"start"}`)); len(v.Problems) != 0 || !v.Did {
		t.Fatal(v)
	}
	if v := variant(nil, []byte(`{"starter":"top-bar","align":"center","actions":"end"}`)); len(v.Problems) == 0 {
		t.Fatal("invalid alignment")
	}
	if v := order(nil, []byte(`{"order":["status","name","name"]}`)); len(v.Problems) == 0 {
		t.Fatal("repeated item")
	}
	if v := order(nil, []byte(`{"order":["status","name","count"]}`)); len(v.Problems) != 0 || !v.Did {
		t.Fatal(v)
	}
}
