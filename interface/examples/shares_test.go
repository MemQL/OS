package examples

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/pieces"
	"github.com/MemQL/OS/interface/screen"
)

// The shares kind: its name, group and screen, its ways in order with their
// labels, after figures in All and not in the welcome's kinds.
func TestSharesIsAKindOfAllButNotTheWelcomes(t *testing.T) {
	k, ok := ByID("shares")
	if !ok {
		t.Fatal("no kind shares")
	}
	if k.Name != "Shares of a whole" || k.Group != "numbers" || k.Contents.Screen != "example/shares" || k.Room != "" {
		t.Errorf("shares is %q, group %q, screen %q, room %q", k.Name, k.Group, k.Contents.Screen, k.Room)
	}
	var ways [][2]string
	for _, w := range k.Ways {
		ways = append(ways, [2]string{w.ID, w.Label})
	}
	want := [][2]string{{"pie", "A pie"}, {"bars", "Bars"}, {"parts", "One bar in parts"}, {"table", "A table"}}
	if !slices.Equal(ways, want) {
		t.Errorf("ways %v, want %v", ways, want)
	}
	all := All()
	i := slices.IndexFunc(all, func(k Kind) bool { return k.ID == "shares" })
	if i < 1 || all[i-1].ID != "figures" {
		t.Errorf("shares is not the kind after figures in All")
	}
	for _, k := range Kinds() {
		if k.ID == "shares" {
			t.Error("the welcome offers shares before its own task joins it")
		}
	}
	if _, ok := Known()["shares"]; ok {
		t.Error("the taste knows shares")
	}
}

// Each way is the starter top-bar with only shares changed: it passes the
// checks, and the ways differ from each other and from the starter in that
// option alone.
func TestSharesWaysAreTheTopBarWithOnlySharesChanged(t *testing.T) {
	k, ok := ByID("shares")
	if !ok {
		t.Fatal("no kind shares")
	}
	shape := k.Contents.Shape()
	i := slices.IndexFunc(generate.Starters(shape), func(m generate.Made) bool { return m.Origin.Choices["name"] == "top-bar" })
	if i < 0 {
		t.Fatal("no starter top-bar for shares")
	}
	starter := generate.Starters(shape)[i].Arrangement
	ids := map[string]string{}
	for _, w := range k.Ways {
		if err := screen.Check(w.Arrangement, shape); err != nil {
			t.Errorf("%s: %v", w.ID, err)
		}
		if other, ok := ids[w.Arrangement.ID()]; ok {
			t.Errorf("ways %s and %s are one arrangement", other, w.ID)
		}
		ids[w.Arrangement.ID()] = w.ID
		if got, _ := w.Arrangement.Options.Get("shares"); got != w.ID {
			t.Errorf("way %s draws shares as %q", w.ID, got)
		}
		if w.Arrangement.Frame != starter.Frame {
			t.Errorf("way %s: frame %s, want the starter's %s", w.ID, w.Arrangement.Frame, starter.Frame)
		}
		for _, o := range screen.AllOptions {
			if o.Name == "shares" {
				continue
			}
			got, _ := w.Arrangement.Options.Get(o.Name)
			was, _ := starter.Options.Get(o.Name)
			if got != was {
				t.Errorf("way %s: option %s is %q, the starter's %q", w.ID, o.Name, got, was)
			}
		}
	}
}

// The example's data is checked as the catalogue is built: data the check
// refuses stops the start.
func TestSharesDataIsCheckedAtStart(t *testing.T) {
	d := drafts()
	i := slices.IndexFunc(d, func(d draft) bool { return d.kind.ID == "shares" })
	if i < 0 {
		t.Fatal("no draft shares")
	}
	if got := build(d); len(got) != len(d) {
		t.Fatalf("the drafts build %d kinds", len(got))
	}
	d[i].kind.State.Pieces = map[string]json.RawMessage{"shares": json.RawMessage(`{"total":1,"slices":[{"id":"a","label":"A","value":2}]}`)}
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, `kind "shares": the data for shares`) {
			t.Fatalf("build panicked with %q", msg)
		}
	}()
	build(d)
}

// The example, as the page is handed it, is at most 16 KiB of JSON.
func TestSharesExampleIsAtMost16KiB(t *testing.T) {
	k, ok := ByID("shares")
	if !ok {
		t.Fatal("no kind shares")
	}
	raw, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16*1024 {
		t.Fatalf("the shares example is %d bytes as JSON, over 16 KiB", len(raw))
	}
	t.Logf("the shares example is %d bytes as JSON", len(raw))
}

// The contents hold the words the kind needs and the step's piece; the
// sample is nine or ten slices with their period before, and a whole a
// little above their sum, so the example folds into other and draws the
// share before.
func TestSharesSampleAgrees(t *testing.T) {
	k, ok := ByID("shares")
	if !ok {
		t.Fatal("no kind shares")
	}
	for _, w := range screen.PieceWords[screen.RoleShares] {
		if k.Contents.Words[w] == "" {
			t.Errorf("the contents lack the word %s", w)
		}
	}
	step := k.Contents.Steps[0]
	if step.Shares == nil || step.Title == "" || step.Lead == "" || k.State.Step != step.ID {
		t.Fatalf("the step %+v, the state at %q", step, k.State.Step)
	}
	if err := pieces.Check("shares", k.State.Pieces["shares"]); err != nil {
		t.Fatal(err)
	}
	var s pieces.Shares
	if err := json.Unmarshal(k.State.Pieces["shares"], &s); err != nil {
		t.Fatal(err)
	}
	if n := len(s.Slices); n < 9 || n > 10 {
		t.Errorf("%d slices, want nine or ten, so the example folds them", n)
	}
	sum, before := 0.0, 0.0
	for _, sl := range s.Slices {
		if sl.Before == nil {
			t.Errorf("the slice %s has no value before", sl.ID)
			continue
		}
		sum += sl.Value
		before += *sl.Before
	}
	if s.Before == nil || s.Unit == "" {
		t.Fatalf("the whole before %v, the unit %q", s.Before, s.Unit)
	}
	for what, got := range map[string][2]float64{"the total": {s.Total, sum}, "the total before": {*s.Before, before}} {
		if over := (got[0] - got[1]) / got[0]; over <= 0 || over > 0.05 || math.IsNaN(over) {
			t.Errorf("%s %v against the slices' %v: want a little above their sum", what, got[0], got[1])
		}
	}
}
