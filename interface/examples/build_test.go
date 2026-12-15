package examples

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

// withFigures gives the list's step a figures piece, and its contents the
// words a figures piece needs.
func withFigures(d []draft) []draft {
	c := &d[3].kind.Contents
	c.Words = map[string]string{
		"table": "Table", "when": "When", "before": "Before", "change": "Change",
		"period": "Period", "day": "24 hours", "week": "7 days", "month": "30 days",
	}
	c.Steps[0].Figures = &screen.Piece{ID: "numbers", Label: "Numbers", Empty: "No numbers yet."}
	return d
}

// withData gives the list's state the data for the role.
func withData(d []draft, role, data string) []draft {
	s := &d[3].kind.State
	if s.Pieces == nil {
		s.Pieces = map[string]json.RawMessage{}
	}
	s.Pieces[role] = json.RawMessage(data)
	return d
}

// TestMistakesStopTheStart holds that a mistake in the data panics as the
// catalogue is built, naming what is wrong.
func TestMistakesStopTheStart(t *testing.T) {
	mistakes := map[string]struct {
		change func(d []draft) []draft
		says   string
	}{
		"contents that fail their check": {func(d []draft) []draft {
			d[1].kind.Contents.Steps[0].Title = ""
			return d
		}, "title is empty"},
		"a way that fails its check": {func(d []draft) []draft {
			d[1].ways[0].options = map[string]string{"width": "huge"}
			return d
		}, "width"},
		"an option that is not one": {func(d []draft) []draft {
			d[1].ways[0].options = map[string]string{"size": "large"}
			return d
		}, "size"},
		"a starter the shape cannot take": {func(d []draft) []draft {
			d[1].ways[0].starter = "rail-steps"
			return d
		}, "rail-steps"},
		"two ways that are one arrangement": {func(d []draft) []draft {
			d[3].ways[1] = d[3].ways[0]
			d[3].ways[1].id = "again"
			return d
		}, "same arrangement"},
		"a room that is not a way": {func(d []draft) []draft {
			d[3].kind.Room = "grid"
			return d
		}, "grid"},
		"a repeated kind id": {func(d []draft) []draft {
			d[2].kind.ID = "form"
			return d
		}, `"form"`},
		"a repeated way id": {func(d []draft) []draft {
			d[2].ways[1].id = d[2].ways[0].id
			return d
		}, `"centred"`},
		"a state at a step the contents lack": {func(d []draft) []draft {
			d[0].kind.State.Step = "elsewhere"
			return d
		}, "elsewhere"},
		"data for a piece the contents lack": {func(d []draft) []draft {
			return withData(d, "shares", `{}`)
		}, "data for shares, which is no piece of the contents"},
		"data for a role that is no piece's": {func(d []draft) []draft {
			return withData(d, "collection", `[]`)
		}, "data for collection, which is no piece of the contents"},
		"a piece with no data": {func(d []draft) []draft {
			return withFigures(d)
		}, "use figures and the state has no data for it"},
		"a piece whose data fails its check": {func(d []draft) []draft {
			return withData(withFigures(d), "figures", `{"periods":[]}`)
		}, "the data for figures: "},
		"a piece whose data is not one JSON value": {func(d []draft) []draft {
			return withData(withFigures(d), "figures", `{"periods":[]} {}`)
		}, "one JSON value"},
	}
	if got := build(drafts()); len(got) != len(drafts()) {
		t.Fatalf("the drafts as they are build %d kinds, want %d", len(got), len(drafts()))
	}
	for name, m := range mistakes {
		t.Run(name, func(t *testing.T) {
			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("build did not panic")
				}
				if msg, _ := r.(string); !strings.Contains(msg, m.says) {
					t.Fatalf("build panicked with %v, which does not say %q", r, m.says)
				}
			}()
			build(m.change(drafts()))
		})
	}
}

// The welcome offers the kinds of its list, in the list's order; a kind of
// All that is not in it is found by ByID and is not known to the taste.
func TestKindsKeepToTheWelcomesList(t *testing.T) {
	ids := func(kinds []Kind) []string {
		var out []string
		for _, k := range kinds {
			out = append(out, k.ID)
		}
		return out
	}
	if !slices.Equal(welcome, []string{"signin", "form", "detail", "list"}) {
		t.Fatalf("the welcome offers %v", welcome)
	}
	savedKinds, savedWelcome := kinds, welcome
	t.Cleanup(func() { kinds, welcome = savedKinds, savedWelcome })

	before := ids(All())
	d := drafts()
	extra := d[2]
	extra.kind.ID = "extra"
	kinds = build(append(d, extra))
	if got := ids(All()); !slices.Equal(got, append(slices.Clone(before), "extra")) {
		t.Fatalf("All() = %v", got)
	}
	if got := ids(Kinds()); !slices.Equal(got, []string{"signin", "form", "detail", "list"}) {
		t.Fatalf("Kinds() = %v, want the welcome's four", got)
	}
	if k, ok := ByID("extra"); !ok || k.ID != "extra" {
		t.Fatal("ByID does not find a kind the welcome does not offer")
	}
	if _, ok := Known()["extra"]; ok || len(Known()) != 4 {
		t.Fatalf("Known() = %v, want the welcome's four kinds", Known())
	}

	welcome = []string{"list", "extra", "signin"}
	if got := ids(Kinds()); !slices.Equal(got, welcome) {
		t.Fatalf("Kinds() = %v, want the welcome's list in its order %v", got, welcome)
	}
}

// A welcome's list that names a kind that is not one, or one twice, stops
// the start.
func TestTheWelcomesListNamesKinds(t *testing.T) {
	all := build(drafts())
	var every []string
	for _, k := range all {
		every = append(every, k.ID)
	}
	if got := offered(all, every); len(got) != len(all) {
		t.Fatalf("offered all %d kinds: %d kinds", len(all), len(got))
	}
	for list, says := range map[string][]string{
		`"menu"`: {"signin", "menu"},
		`"form"`: {"form", "detail", "form"},
	} {
		t.Run(list, func(t *testing.T) {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, list) {
					t.Fatalf("offered(%v) panicked with %q, which does not name %s", says, msg, list)
				}
			}()
			offered(all, says)
		})
	}
}

// A kind's copy shares no byte of a piece's data with the kind.
func TestCloneCopiesThePiecesData(t *testing.T) {
	k := Kind{ID: "k", State: State{Step: "s", Pieces: map[string]json.RawMessage{"figures": json.RawMessage(`{"period":"week"}`)}}}
	c := k.clone()
	c.State.Pieces["figures"][0] = '['
	c.State.Pieces["shares"] = json.RawMessage(`{}`)
	if string(k.State.Pieces["figures"]) != `{"period":"week"}` || len(k.State.Pieces) != 1 {
		t.Fatalf("a change to the copy reached the kind: %s", k.State.Pieces)
	}
	if none := (Kind{}).clone(); none.State.Pieces != nil {
		t.Fatalf("a kind with no data copies as %v", none.State.Pieces)
	}
}
