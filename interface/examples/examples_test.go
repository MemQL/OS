package examples_test

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

type wantWay struct{ id, label string }

var want = []struct {
	id, name, group, screen, room string
	ways                          []wantWay
}{
	{"signin", "A sign-in", "entry", "identity/sign-in", "", []wantWay{
		{"panel", "In a panel, centred"}, {"bare", "Bare, left-aligned"}, {"split", "Split in two"}, {"backdrop", "On a backdrop"}}},
	{"form", "A form", "entry", "example/form", "", []wantWay{
		{"panel", "In a panel"}, {"bare", "Bare"}, {"split", "Beside the brand"}, {"bar", "Under a bar"}}},
	{"detail", "One thing", "things", "example/detail", "", []wantWay{
		{"centred", "Centred"}, {"start", "Left-aligned"}, {"split", "Beside the brand"}, {"bar", "Under a bar"}}},
	{"list", "A list", "things", "example/list", "rows", []wantWay{
		{"cards", "Cards"}, {"tiles", "Small tiles"}, {"rows", "Rows"}}},
	{"figures", "Counters and charts", "numbers", "example/figures", "", []wantWay{
		{"tiles", "Counters, then a chart"}, {"hero", "One big number"}, {"grid", "Small charts"}, {"table", "A table"}}},
}

func TestKindsInOrder(t *testing.T) {
	kinds := examples.Kinds()
	if len(kinds) != len(want) {
		t.Fatalf("%d kinds, want %d", len(kinds), len(want))
	}
	for i, w := range want {
		k := kinds[i]
		if k.ID != w.id || k.Name != w.name || k.Group != w.group || k.Room != w.room {
			t.Errorf("kind %d = %q %q %q room %q; want %q %q %q room %q", i, k.ID, k.Name, k.Group, k.Room, w.id, w.name, w.group, w.room)
		}
		if k.Contents.Screen != w.screen {
			t.Errorf("%s: screen %q, want %q", k.ID, k.Contents.Screen, w.screen)
		}
		var ways []wantWay
		for _, way := range k.Ways {
			ways = append(ways, wantWay{way.ID, way.Label})
		}
		if !slices.Equal(ways, w.ways) {
			t.Errorf("%s: ways %v, want %v", k.ID, ways, w.ways)
		}
	}
}

// All holds the five kinds first, in order, then any a later task adds;
// Kinds holds exactly the five the welcome offers, counters and charts after
// the list; each call a fresh copy.
func TestAllAndKindsHoldTheFiveKinds(t *testing.T) {
	var all, offered []string
	for _, k := range examples.All() {
		all = append(all, k.ID)
	}
	for _, k := range examples.Kinds() {
		offered = append(offered, k.ID)
	}
	ids := []string{"signin", "form", "detail", "list", "figures"}
	if len(all) < len(ids) || !slices.Equal(all[:len(ids)], ids) || !slices.Equal(offered, ids) {
		t.Fatalf("All() = %v and Kinds() = %v, want %v first in All() and exactly that in Kinds()", all, offered, ids)
	}
	for _, k := range examples.All() {
		if got, ok := examples.ByID(k.ID); !ok || got.ID != k.ID || len(got.Ways) != len(k.Ways) {
			t.Errorf("ByID(%q) = %q, %v", k.ID, got.ID, ok)
		}
	}
	first := examples.All()
	first[3].State.Items[0].Label = "changed"
	first[3].Ways[0].Arrangement.Regions[screen.RegionMain][0] = "changed"
	again := examples.All()
	if again[3].State.Items[0].Label == "changed" || again[3].Ways[0].Arrangement.Regions[screen.RegionMain][0] == "changed" {
		t.Fatal("a change to a kind All returned reached the catalogue")
	}
}

func TestSignInIsTheInstancesOwn(t *testing.T) {
	k, ok := examples.ByID("signin")
	if !ok {
		t.Fatal("no kind signin")
	}
	own, _ := identity.Screen("identity/sign-in")
	a, _ := json.Marshal(k.Contents)
	b, _ := json.Marshal(own)
	if string(a) != string(b) {
		t.Fatal("the sign-in kind's contents are not identity/sign-in's")
	}
	if k.State.Step != own.Steps[0].ID {
		t.Fatalf("the sign-in kind is at step %q, want the first, %q", k.State.Step, own.Steps[0].ID)
	}
}

func TestWaysPassTheirCheckAndDiffer(t *testing.T) {
	for _, k := range examples.All() {
		shape := k.Contents.Shape()
		ids := map[string]string{}
		for _, w := range k.Ways {
			if err := screen.Check(w.Arrangement, shape); err != nil {
				t.Errorf("%s %s: %v", k.ID, w.ID, err)
			}
			id := w.Arrangement.ID()
			if other, ok := ids[id]; ok {
				t.Errorf("%s: ways %s and %s are the same arrangement", k.ID, other, w.ID)
			}
			ids[id] = w.ID
		}
	}
}

// TestWaysDifferInWhatTheirLabelsSay holds what the labels promise: a kind's
// ways differ only in the frame and the options their labels name.
func TestWaysDifferInWhatTheirLabelsSay(t *testing.T) {
	type promise struct {
		frame   screen.Frame
		options map[string]string
	}
	promised := map[string]map[string]promise{
		"signin": {
			"panel":    {screen.FrameCenter, map[string]string{"align": "center", "surface": "panel"}},
			"bare":     {screen.FrameCenter, map[string]string{"align": "start", "surface": "plain"}},
			"split":    {screen.FrameSplit, nil},
			"backdrop": {screen.FrameFull, nil},
		},
		"form": {
			"panel": {screen.FrameCenter, map[string]string{"surface": "panel"}},
			"bare":  {screen.FrameCenter, map[string]string{"surface": "plain"}},
			"split": {screen.FrameSplit, nil},
			"bar":   {screen.FrameTop, nil},
		},
		"detail": {
			"centred": {screen.FrameCenter, map[string]string{"align": "center"}},
			"start":   {screen.FrameCenter, map[string]string{"align": "start"}},
			"split":   {screen.FrameSplit, nil},
			"bar":     {screen.FrameTop, nil},
		},
		"list": {
			"cards": {"", map[string]string{"collection": "cards"}},
			"tiles": {"", map[string]string{"collection": "tiles"}},
			"rows":  {"", map[string]string{"collection": "rows"}},
		},
		"figures": {
			"tiles": {"", map[string]string{"figures": "tiles"}},
			"hero":  {"", map[string]string{"figures": "hero"}},
			"grid":  {"", map[string]string{"figures": "grid"}},
			"table": {"", map[string]string{"figures": "table"}},
		},
	}
	for _, k := range examples.Kinds() {
		for _, w := range k.Ways {
			p := promised[k.ID][w.ID]
			if p.frame != "" && w.Arrangement.Frame != p.frame {
				t.Errorf("%s %s: frame %s, want %s", k.ID, w.ID, w.Arrangement.Frame, p.frame)
			}
			for name, value := range p.options {
				if got, _ := w.Arrangement.Options.Get(name); got != value {
					t.Errorf("%s %s: %s %q, want %q", k.ID, w.ID, name, got, value)
				}
			}
		}
		// Every option of the arrangement is the same in all the ways whose
		// label does not name it, except where the way's frame decides it.
		for _, o := range screen.AllOptions {
			values := map[string][]string{}
			for _, w := range k.Ways {
				if _, named := promised[k.ID][w.ID].options[o.Name]; named || frameDecides(w.Arrangement.Frame, o.Name) {
					continue
				}
				v, _ := w.Arrangement.Options.Get(o.Name)
				values[v] = append(values[v], w.ID)
			}
			if len(values) > 1 {
				t.Errorf("%s: option %s differs between ways whose labels do not name it: %v", k.ID, o.Name, values)
			}
		}
	}
}

// frameDecides reports whether the frame itself fixes the option, as
// screen.Normalize does: a backdrop is always on a panel, a brand in a bar or
// on a backdrop has its own size, and only a split or a rail has a side.
func frameDecides(f screen.Frame, option string) bool {
	switch option {
	case "surface":
		return f == screen.FrameFull
	case "brandSize":
		return f == screen.FrameFull || f == screen.FrameTop
	case "asideSide":
		return f != screen.FrameSplit && f != screen.FrameRail
	}
	return false
}

// TestSampleCopyStaysTrue holds that no sample value carries a year, which
// would make a date read as past, and that the form creates a project of its
// own, not one the list or the detail already shows.
func TestSampleCopyStaysTrue(t *testing.T) {
	year := regexp.MustCompile(`\b(19|20)[0-9]{2}\b`)
	var shown []string
	for _, k := range examples.All() {
		texts := slices.Collect(maps.Values(k.State.Values))
		texts = append(texts, slices.Collect(maps.Values(k.State.Facts))...)
		for _, options := range k.State.Options {
			for _, o := range options {
				texts = append(texts, o.Label)
			}
		}
		for _, item := range k.State.Items {
			texts = append(texts, item.Label, item.Note)
			texts = append(texts, item.Marks...)
			shown = append(shown, item.Label)
		}
		for _, s := range texts {
			if year.MatchString(s) {
				t.Errorf("%s: %q names a year", k.ID, s)
			}
		}
		if k.ID != "form" {
			shown = append(shown, k.Contents.Steps[0].Title)
		}
	}
	form, _ := examples.ByID("form")
	if name := form.State.Values["name"]; name == "" || slices.Contains(shown, name) {
		t.Errorf("the form's sample name %q is empty or a project another example shows", name)
	}
}

func TestContentsAndStateAreComplete(t *testing.T) {
	for _, k := range examples.All() {
		if err := k.Contents.Check(); err != nil {
			t.Errorf("%s: %v", k.ID, err)
			continue
		}
		i := slices.IndexFunc(k.Contents.Steps, func(s screen.Step) bool { return s.ID == k.State.Step })
		if i < 0 {
			t.Errorf("%s: state step %q is not a step of %s", k.ID, k.State.Step, k.Contents.Screen)
			continue
		}
		step := k.Contents.Steps[i]
		for _, f := range step.Facts {
			if k.State.Facts[f.ID] == "" {
				t.Errorf("%s: fact %s has no sample value", k.ID, f.ID)
			}
		}
		for _, f := range step.Fields {
			if f.Kind != "choice" {
				continue
			}
			options := f.Options
			if len(options) == 0 {
				for _, o := range k.State.Options[f.ID] {
					options = append(options, screen.FieldOption{ID: o.ID, Label: o.Label})
				}
				if len(options) < 2 {
					t.Errorf("%s: choice %s has %d sample options, want 2 or more", k.ID, f.ID, len(options))
				}
			}
			if !slices.ContainsFunc(options, func(o screen.FieldOption) bool { return o.ID == k.State.Values[f.ID] }) {
				t.Errorf("%s: choice %s is set to %q, not one of its options", k.ID, f.ID, k.State.Values[f.ID])
			}
		}
		if step.Collection != nil && len(k.State.Items) == 0 {
			t.Errorf("%s: list %s has no sample items", k.ID, step.Collection.ID)
		}
		if step.Collection == nil && len(k.State.Items) > 0 {
			t.Errorf("%s: sample items, but the step has no list", k.ID)
		}
	}
	list, _ := examples.ByID("list")
	if n := len(list.State.Items); n != 6 {
		t.Errorf("the list has %d items, want 6", n)
	}
	for _, item := range list.State.Items {
		if n := len(item.Marks); n < 1 || n > 2 {
			t.Errorf("item %s has %d marks, want one or two", item.ID, n)
		}
		for _, m := range item.Marks {
			if !slices.Contains([]string{"Active", "Due soon", "Paused"}, m) {
				t.Errorf("item %s has the mark %q", item.ID, m)
			}
		}
		if item.Note == "" {
			t.Errorf("item %s has no note", item.ID)
		}
	}
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// TestSampleTextKeepsTheLimits holds each sample text to the limit of the
// contents' text it stands beside: a fact's value to a fact's label, an
// option's label to a choice option's, an item's label to a list's label, its
// note to a list's empty text, a mark to a word, and a typed value to a
// field's label.
func TestSampleTextKeepsTheLimits(t *testing.T) {
	limit := func(what, s string, n int) {
		t.Helper()
		if s == "" || utf8.RuneCountInString(s) > n {
			t.Errorf("%s %q is not 1 to %d characters", what, s, n)
		}
	}
	for _, k := range examples.All() {
		for id, v := range k.State.Facts {
			limit(k.ID+" fact "+id, v, 60)
		}
		for id, v := range k.State.Values {
			limit(k.ID+" value "+id, v, 60)
		}
		for id, options := range k.State.Options {
			for _, o := range options {
				limit(k.ID+" option "+id, o.Label, 40)
			}
		}
		seen := map[string]bool{}
		for _, item := range k.State.Items {
			if !idPattern.MatchString(item.ID) || seen[item.ID] {
				t.Errorf("%s: item id %q is not an id, or is repeated", k.ID, item.ID)
			}
			seen[item.ID] = true
			limit(k.ID+" item label", item.Label, 80)
			limit(k.ID+" item note", item.Note, 240)
			for _, m := range item.Marks {
				limit(k.ID+" mark", m, 40)
			}
		}
	}
	// The cap on the welcome's kinds grows by 16 KiB as each kind joins it
	// (plan 4.7): 48 KiB for the four first kinds, 64 KiB with counters and
	// charts.
	raw, err := json.Marshal(examples.Kinds())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= 64*1024 {
		t.Fatalf("the kinds are %d bytes as JSON, not under 64 KiB", len(raw))
	}
	t.Logf("the welcome's %d kinds are %d bytes as JSON", len(examples.Kinds()), len(raw))
}

func TestStateUsesTheFlowStateNames(t *testing.T) {
	list, _ := examples.ByID("list")
	form, _ := examples.ByID("form")
	detail, _ := examples.ByID("detail")
	keys := func(v any) []string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(doc))
	}
	if got := keys(list.State); !slices.Equal(got, []string{"items", "step"}) {
		t.Errorf("the list's state has %v", got)
	}
	if got := keys(form.State); !slices.Equal(got, []string{"step", "values"}) {
		t.Errorf("the form's state has %v", got)
	}
	if got := keys(detail.State); !slices.Equal(got, []string{"facts", "step"}) {
		t.Errorf("the detail's state has %v", got)
	}
	if got := keys(list.State.Items[0]); !slices.Equal(got, []string{"id", "label", "marks", "note"}) {
		t.Errorf("an item has %v", got)
	}
	if got := keys(examples.Option{ID: "a", Label: "A"}); !slices.Equal(got, []string{"id", "label"}) {
		t.Errorf("an option has %v", got)
	}
	pieces := examples.State{Step: "s", Pieces: map[string]json.RawMessage{"figures": json.RawMessage(`{"period":"week"}`)}}
	if got := keys(pieces); !slices.Equal(got, []string{"pieces", "step"}) {
		t.Errorf("a state with a piece's data has %v", got)
	}
}

func TestEveryWayAssembles(t *testing.T) {
	brand := view.Brand{Name: "Example"}
	for _, l := range look.Looks() {
		for _, k := range examples.All() {
			for _, w := range k.Ways {
				if _, err := view.Assemble(k.Contents, w.Arrangement, l, "normal", brand, look.Neutral(), "plain", ""); err != nil {
					t.Errorf("%s %s in %s: %v", k.ID, w.ID, l.ID, err)
				}
			}
		}
	}
}

func TestKnownByIDAndCopies(t *testing.T) {
	known := examples.Known()
	if len(known) != len(want) {
		t.Fatalf("Known has %d kinds, want %d", len(known), len(want))
	}
	for _, w := range want {
		var ids []string
		for _, way := range w.ways {
			ids = append(ids, way.id)
		}
		if !slices.Equal(known[w.id], ids) {
			t.Errorf("Known[%s] = %v, want %v", w.id, known[w.id], ids)
		}
		k, ok := examples.ByID(w.id)
		if !ok || k.ID != w.id {
			t.Errorf("ByID(%q) = %q, %v", w.id, k.ID, ok)
		}
	}
	if _, ok := examples.ByID("menu"); ok {
		t.Error("ByID found a kind that does not exist")
	}

	known["list"][0] = "changed"
	if examples.Known()["list"][0] != "cards" {
		t.Error("a change to Known's result reached the catalogue")
	}

	first := examples.Kinds()
	first[0].ID = "changed"
	first[1].Contents.Steps[0].Title = "changed"
	first[1].Contents.Steps[0].Fields[2].Options[0].Label = "changed"
	first[1].State.Values["name"] = "changed"
	first[2].State.Facts["status"] = "changed"
	first[3].State.Items[0].Marks[0] = "changed"
	first[3].State.Items = first[3].State.Items[:1]
	first[3].Ways[0].Arrangement.Regions[screen.RegionMain][0] = "changed"
	first[3].Ways = nil
	byID, _ := examples.ByID("detail")
	byID.State.Facts["owner"] = "changed"

	again := examples.Kinds()
	switch {
	case again[0].ID != "signin",
		again[1].Contents.Steps[0].Title != "New project",
		again[1].Contents.Steps[0].Fields[2].Options[0].Label != "Everyone in the account",
		again[1].State.Values["name"] == "changed",
		again[2].State.Facts["status"] == "changed",
		again[2].State.Facts["owner"] == "changed",
		again[3].State.Items[0].Marks[0] == "changed",
		len(again[3].State.Items) != 6,
		len(again[3].Ways) != 3,
		again[3].Ways[0].Arrangement.Regions[screen.RegionMain][0] == "changed":
		t.Fatal("a change to a returned kind reached the catalogue")
	}
}

func TestExamplesAreNeverServed(t *testing.T) {
	var served []string
	for _, e := range catalogue.All() {
		served = append(served, e.Contents.Screen)
	}
	for _, c := range identity.Screens() {
		served = append(served, c.Screen)
	}
	for _, name := range served {
		if strings.HasPrefix(name, "example/") {
			t.Errorf("%s is served", name)
		}
	}
}
