package standin

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/MemQL/OS/fleet/machine/measure"
)

func TestWizardContract(t *testing.T) {
	cases, err := WizardCases()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 6 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		if err := measure.CheckSchema(c.Request.Schema); err != nil {
			t.Fatal(err)
		}
		var in EditRequest
		if err := json.Unmarshal([]byte(c.Request.Messages[1].Text), &in); err != nil {
			t.Fatal(err)
		}
		var expected Appearance
		if err := json.Unmarshal(c.Judge.With, &expected); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(in.Kits, expected.Kit) || !slices.Contains(in.Looks, expected.Look) {
			t.Fatal("expected an unavailable option")
		}
		if !slices.Contains(in.Kits, "graphite") && (bytes.Contains(c.Request.Schema, []byte("graphite")) || expected.Kit != in.Current.Kit) {
			t.Fatal("admitted a missing kit")
		}
		if v := Judges["wizard"](c.Judge.With, c.Judge.With); !v.Did || len(v.Problems) != 0 {
			t.Fatal(v)
		}
		if v := Judges["wizard"](c.Judge.With, []byte(`{"look":"unlisted","kit":"unlisted","density":"normal"}`)); v.Did || len(v.Problems) == 0 {
			t.Fatal("accepted a wrong edit")
		}
	}
}
func TestWizardRejectsInvalidInputs(t *testing.T) {
	v := EditRequest{Current: Appearance{Look: "tidy", Kit: "custom", Density: "normal"}, Looks: []string{"tidy"}, Kits: []string{"custom"}, Request: "Less space"}
	for _, change := range []func(*EditRequest){
		func(r *EditRequest) { r.Current.Kit = "absent" },
		func(r *EditRequest) { r.Current.Density = "invisible" },
		func(r *EditRequest) { r.Request = "" },
		func(r *EditRequest) { r.Looks = []string{"tidy", "tidy"} },
		func(r *EditRequest) { r.Kits = []string{"custom", "mistyped id"} },
	} {
		bad := v
		change(&bad)
		if _, err := WizardRequest(bad); err == nil {
			t.Fatal("accepted invalid options")
		}
	}
}

func TestSingleEditOffersOnlyPermittedChanges(t *testing.T) {
	examples, err := SuggestionCases()
	if err != nil {
		t.Fatal(err)
	}
	if len(examples) != 6 {
		t.Fatalf("expected the six edits, got %d", len(examples))
	}
	for _, example := range examples {
		var in EditRequest
		if err := json.Unmarshal([]byte(example.Request.Messages[1].Text), &in); err != nil {
			t.Fatal(err)
		}
		var expected struct{ Desired Appearance }
		if err := json.Unmarshal(example.Judge.With, &expected); err != nil {
			t.Fatal(err)
		}
		task, choices, err := SuggestionRequest(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := measure.CheckSchema(task.Schema); err != nil {
			t.Fatal(err)
		}
		if choices["keep"] != in.Current {
			t.Fatal("keep changed a value")
		}
		for choice, target := range choices {
			if !slices.Contains(in.Looks, target.Look) || !slices.Contains(in.Kits, target.Kit) {
				t.Fatal("offered unlisted value")
			}
			if choice != "preset-classic" {
				changes := 0
				if target.Look != in.Current.Look {
					changes++
				}
				if target.Kit != in.Current.Kit {
					changes++
				}
				if target.Density != in.Current.Density {
					changes++
				}
				if changes > 1 {
					t.Fatal("changed more than one field")
				}
			}
		}
		if !slices.Contains(in.Kits, "graphite") {
			if choices["preset-classic"].Kit != in.Current.Kit || bytes.Contains(task.Schema, []byte("kit-graphite")) {
				t.Fatal("replaced private kit")
			}
		}
		accepted := 0
		judge := Judges[example.Judge.Name]
		for k, target := range choices {
			v := judge(example.Judge.With, raw(node{"edit": k}))
			if len(v.Problems) == 0 {
				if target != expected.Desired {
					t.Fatal("wrong edit passed")
				}
				accepted++
			}
		}
		if accepted == 0 {
			t.Error("expected edit cannot be chosen", example.ID)
		}
		if len(judge(example.Judge.With, raw(node{"edit": "unknown"})).Problems) == 0 {
			t.Error("accepted unknown edit")
		}
	}
}
