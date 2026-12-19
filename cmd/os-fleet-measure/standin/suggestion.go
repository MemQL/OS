package standin

import (
	"encoding/json"

	"github.com/MemQL/OS/fleet/machine/measure"
	"github.com/MemQL/OS/interface/suggest"
)

// SuggestionRequest limits the model to naming one edit. The caller holds
// all resulting settings, including any restricted palette. A real preview
// must discard an answer if either the selection or the catalogue changed.
func SuggestionRequest(in EditRequest) (measure.Request, map[string]Appearance, error) {
	req, err := WizardRequest(in)
	if err != nil {
		return measure.Request{}, nil, err
	}
	input := suggest.Input{Current: suggest.Appearance(in.Current), Looks: in.Looks, Kits: in.Kits, Request: in.Request}
	choices := map[string]Appearance{}
	for id, next := range suggest.Choices(input, densities) {
		choices[id] = Appearance(next)
	}
	prompt, body, schema := suggest.Question(input, densities)
	req.Messages[0].Text, req.Messages[1].Text, req.Schema = prompt, string(body), schema
	if err := measure.CheckSchema(req.Schema); err != nil {
		return measure.Request{}, nil, err
	}
	return req, choices, nil
}

type expectation struct {
	Current EditRequest
	Desired Appearance
}

func SuggestionCases() ([]measure.Case, error) {
	cases, err := WizardCases()
	if err != nil {
		return nil, err
	}
	for i := range cases {
		c := &cases[i]
		var expected expectation
		if err := json.Unmarshal([]byte(c.Request.Messages[1].Text), &expected.Current); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(c.Judge.With, &expected.Desired); err != nil {
			return nil, err
		}
		c.Kind = "suggestion"
		c.Judge = measure.JudgeRef{Name: "suggestion", With: raw(expected)}
		c.Request, _, err = SuggestionRequest(expected.Current)
		if err != nil {
			return nil, err
		}
	}
	return cases, nil
}

func suggestion(with json.RawMessage, answer []byte) measure.Verdict {
	var expected expectation
	var got struct{ Edit string }
	if json.Unmarshal(with, &expected) != nil || json.Unmarshal(answer, &got) != nil {
		return fail("selection", "invalid edit", false)
	}
	_, choices, err := SuggestionRequest(expected.Current)
	next, ok := choices[got.Edit]
	if err != nil || !ok || next != expected.Desired {
		return fail("selection", "unexpected selection", false)
	}
	return measure.Verdict{Asked: true, Did: true}
}
