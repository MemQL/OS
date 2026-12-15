package examples

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/pieces"
	"github.com/MemQL/OS/interface/screen"
)

// The figures kind: its name, group and screen, its ways in order with their
// labels, in All right after the welcome's kinds before it, and offered by
// the welcome after the list, its four ways known to the taste.
func TestFiguresIsAKindTheWelcomeOffers(t *testing.T) {
	k, ok := ByID("figures")
	if !ok {
		t.Fatal("no kind figures")
	}
	if k.Name != "Counters and charts" || k.Group != "numbers" || k.Contents.Screen != "example/figures" || k.Room != "" {
		t.Errorf("figures is %q, group %q, screen %q, room %q", k.Name, k.Group, k.Contents.Screen, k.Room)
	}
	var ways [][2]string
	for _, w := range k.Ways {
		ways = append(ways, [2]string{w.ID, w.Label})
	}
	want := [][2]string{{"tiles", "Counters, then a chart"}, {"hero", "One big number"}, {"grid", "Small charts"}, {"table", "A table"}}
	if !slices.Equal(ways, want) {
		t.Errorf("ways %v, want %v", ways, want)
	}
	// Figures comes right after the welcome's kinds before it; later kinds
	// follow it.
	all, offered := All(), Kinds()
	at := slices.IndexFunc(offered, func(k Kind) bool { return k.ID == "figures" })
	if at < 0 || len(all) <= at || all[at].ID != "figures" {
		t.Errorf("figures is not the kind of All right after the welcome's kinds before it, %d", at)
	}
	if at < 1 || offered[at-1].ID != "list" {
		t.Errorf("the welcome does not offer figures after the list: at %d", at)
	}
	if got := Known()["figures"]; !slices.Equal(got, []string{"tiles", "hero", "grid", "table"}) {
		t.Errorf("the taste knows figures' ways as %v", got)
	}
}

// Each way is the starter top-bar with only figures changed: it passes the
// checks, and the ways differ from each other and from the starter in that
// option alone.
func TestFiguresWaysAreTheTopBarWithOnlyFiguresChanged(t *testing.T) {
	k, _ := ByID("figures")
	shape := k.Contents.Shape()
	i := slices.IndexFunc(generate.Starters(shape), func(m generate.Made) bool { return m.Origin.Choices["name"] == "top-bar" })
	if i < 0 {
		t.Fatal("no starter top-bar for figures")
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
		if got, _ := w.Arrangement.Options.Get("figures"); got != w.ID {
			t.Errorf("way %s draws figures as %q", w.ID, got)
		}
		if w.Arrangement.Frame != starter.Frame {
			t.Errorf("way %s: frame %s, want the starter's %s", w.ID, w.Arrangement.Frame, starter.Frame)
		}
		for _, o := range screen.AllOptions {
			if o.Name == "figures" {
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
func TestFiguresDataIsCheckedAtStart(t *testing.T) {
	d := drafts()
	i := slices.IndexFunc(d, func(d draft) bool { return d.kind.ID == "figures" })
	if i < 0 {
		t.Fatal("no draft figures")
	}
	if got := build(d); len(got) != len(d) {
		t.Fatalf("the drafts build %d kinds", len(got))
	}
	d[i].kind.State.Pieces = map[string]json.RawMessage{"figures": json.RawMessage(`{"period":"year","periods":[{"id":"day"}]}`)}
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, `kind "figures": the data for figures`) {
			t.Fatalf("build panicked with %q", msg)
		}
	}()
	build(d)
}

// The example, as the page is handed it, is at most 16 KiB of JSON.
func TestFiguresExampleIsAtMost16KiB(t *testing.T) {
	k, _ := ByID("figures")
	raw, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16*1024 {
		t.Fatalf("the figures example is %d bytes as JSON, over 16 KiB", len(raw))
	}
	t.Logf("the figures example is %d bytes as JSON", len(raw))
}

// The contents hold the words the kind needs, in the contents' own file, and
// the step's piece; the sample is three periods, a week first, every figure
// agreeing with the others.
func TestFiguresSampleAgrees(t *testing.T) {
	k, _ := ByID("figures")
	for _, w := range screen.PieceWords[screen.RoleFigures] {
		if k.Contents.Words[w] == "" {
			t.Errorf("the contents lack the word %s", w)
		}
	}
	step := k.Contents.Steps[0]
	if step.Figures == nil || step.Title == "" || step.Lead == "" || k.State.Step != step.ID {
		t.Fatalf("the step %+v, the state at %q", step, k.State.Step)
	}
	if err := pieces.Check("figures", k.State.Pieces["figures"]); err != nil {
		t.Fatal(err)
	}
	var f pieces.Figures
	if err := json.Unmarshal(k.State.Pieces["figures"], &f); err != nil {
		t.Fatal(err)
	}
	var periods []string
	for _, p := range f.Periods {
		periods = append(periods, p.ID)
	}
	if f.Period != "week" || !slices.Equal(periods, []string{"day", "week", "month"}) {
		t.Fatalf("periods %v, %q first; want day, week and month, week first", periods, f.Period)
	}
	year := regexp.MustCompile(`\b(19|20)[0-9]{2}\b`)
	firstAt := map[string]string{"day": "00:00", "week": "Mon", "month": "16 Nov"}
	lastAt := map[string]string{"day": "23:00", "week": "Sun", "month": "15 Dec"}
	missing := 0
	for _, p := range f.Periods {
		if len(p.Counters) != 4 || len(p.Series) != 2 {
			t.Errorf("%s: %d counters and %d series, want 4 and 2", p.ID, len(p.Counters), len(p.Series))
		}
		down := 0
		for _, c := range p.Counters {
			if c.Better == "down" {
				down++
			}
			if c.Value == nil || c.Before == nil {
				t.Errorf("%s: the counter %s lacks a value or the value before", p.ID, c.ID)
			}
		}
		if down != 2 || !slices.ContainsFunc(p.Counters, func(c pieces.Counter) bool { return c.Unit == "ms" }) {
			t.Errorf("%s: want a time in ms and two counters better down", p.ID)
		}
		for _, s := range p.Series {
			if len(s.Before) != len(s.Points) {
				t.Errorf("%s: %s has no period before", p.ID, s.ID)
			}
			if s.Points[0].At != firstAt[p.ID] || s.Points[len(s.Points)-1].At != lastAt[p.ID] {
				t.Errorf("%s: %s runs from %q to %q", p.ID, s.ID, s.Points[0].At, s.Points[len(s.Points)-1].At)
			}
			sum := func(points []pieces.Point) float64 {
				total := 0.0
				for _, pt := range points {
					if year.MatchString(pt.At) {
						t.Errorf("%s: %s: the time %q names a year", p.ID, s.ID, pt.At)
					}
					if pt.Value == nil {
						missing++
						continue
					}
					total += *pt.Value
				}
				return total
			}
			now, before := sum(s.Points), sum(s.Before)
			// A counter of the series' name is the sum of its points.
			i := slices.IndexFunc(p.Counters, func(c pieces.Counter) bool { return c.Label == s.Label })
			if i < 0 {
				t.Errorf("%s: no counter for the series %s", p.ID, s.Label)
				continue
			}
			c := p.Counters[i]
			if math.Abs(*c.Value-now) > 1e-9 || math.Abs(*c.Before-before) > 1e-9 {
				t.Errorf("%s: %s is %v, before %v; its points add up to %v, before %v", p.ID, c.Label, *c.Value, *c.Before, now, before)
			}
		}
	}
	if missing != 1 {
		t.Errorf("%d missing points, want one", missing)
	}
}
