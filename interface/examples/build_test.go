package examples

import (
	"strings"
	"testing"
)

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
	}
	if got := build(drafts()); len(got) != 4 {
		t.Fatalf("the drafts as they are build %d kinds, want 4", len(got))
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
