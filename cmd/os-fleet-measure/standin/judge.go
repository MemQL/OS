package standin

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/MemQL/OS/fleet/machine/measure"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
)

var Judges = map[string]measure.Judge{"suggestion": suggestion, "wizard": wizard, "order": order, "variant": variant, "ring": ring, "types": types}

func fail(name, why string, real bool) measure.Verdict {
	return measure.Verdict{Asked: true, Problems: []measure.Problem{{Check: name, Says: why, Real: real}}}
}
func order(_ json.RawMessage, b []byte) measure.Verdict {
	var a struct{ Order []string }
	json.Unmarshal(b, &a)
	for _, v := range []string{"status", "count", "name"} {
		if !slices.Contains(a.Order, v) {
			return fail("reach", "missing "+v, false)
		}
	}
	return measure.Verdict{Asked: true, Did: a.Order[0] == "status"}
}
func types(_ json.RawMessage, b []byte) measure.Verdict {
	var v struct {
		Text, Choice string
		Number       float64
		Whole        int
		Flag         bool
		List         []struct{ ID string }
	}
	json.Unmarshal(b, &v)
	return measure.Verdict{Asked: true, Did: v.Text == "Ready" && v.Number == 2.5 && v.Whole == 3 && v.Flag && v.Choice == "one" && len(v.List) == 1 && v.List[0].ID == "a"}
}
func variant(_ json.RawMessage, b []byte) measure.Verdict {
	var a struct{ Starter, Align, Actions string }
	json.Unmarshal(b, &a)
	shape := sample.Shape()
	for _, s := range generate.Starters(shape) {
		if s.Origin.Choices["name"] != a.Starter {
			continue
		}
		arr := s.Arrangement
		arr.Options.Align = a.Align
		arr.Options.Actions = a.Actions
		if err := screen.Check(screen.Normalize(arr, shape), shape); err != nil {
			return fail("arrangement", err.Error(), true)
		}
		return measure.Verdict{Asked: true, Did: a.Starter == "top-bar" && a.Align == "start" && a.Actions == "start"}
	}
	return fail("starter", "unexpected starter", false)
}
func ring(with json.RawMessage, b []byte) measure.Verdict {
	var pages []Page
	var a struct{ Screens []Page }
	if json.Unmarshal(with, &pages) != nil || len(pages) == 0 || json.Unmarshal(b, &a) != nil || len(a.Screens) != len(pages) {
		return fail("reach", "missing screens", false)
	}
	good := true
	for i, p := range a.Screens {
		want := pages[i]
		if p.ID != want.ID || p.Next != want.Next {
			return fail("reach", "wrong screen or link", false)
		}
		if !slices.Equal(p.Fields, want.Fields) || !slices.Equal(p.Operations, want.Operations) {
			return fail("scope", "unexpected operation or input on "+p.ID, false)
		}
		step := screen.Step{ID: p.ID, Title: p.Title, Lead: p.Lead, Actions: []screen.Action{{ID: "continue", Label: p.Button, Weight: "primary", Does: p.Next}}}
		for _, f := range p.Fields {
			step.Fields = append(step.Fields, screen.Field{ID: strings.ToLower(f), Kind: "text", Label: f, Required: true})
		}
		for _, op := range p.Operations {
			step.Facts = append(step.Facts, screen.Fact{ID: strings.ToLower(op), Label: op})
		}
		content := screen.Contents{Format: 1, Screen: "campaigns/" + p.ID, Steps: []screen.Step{step}}
		if err := content.Check(); err != nil {
			return fail("contents", err.Error(), true)
		}
		good = good && len(strings.Fields(p.Button)) <= 4 && strings.TrimSpace(p.Lead) != ""
	}
	return measure.Verdict{Asked: true, Did: good}
}
