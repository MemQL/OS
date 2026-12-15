package screen_test

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

func addPasskey(t testing.TB) screen.Shape {
	t.Helper()
	return screenOf(t, "identity/add-passkey").Shape()
}

func signIn(t testing.TB) screen.Shape {
	t.Helper()
	return screenOf(t, "identity/sign-in").Shape()
}

// baseA is the design's example, for add-passkey's shape.
func baseA(t testing.TB) screen.Arrangement {
	s := addPasskey(t)
	return screen.Arrangement{
		Format: 1,
		Screen: s.Screen,
		Shape:  s.Hash,
		Frame:  "split",
		Regions: map[screen.Region][]screen.Role{
			"aside": {"brand"},
			"main":  {"title", "lead", "notices", "fields", "actions"},
		},
		Options: screen.Options{
			Align: "start", Surface: "panel", Width: "narrow",
			Actions: "full", Alternatives: "divider", Notices: "inline",
			Brand: "mark-and-name", BrandSize: "large", Progress: "none", AsideSide: "start",
			Collection: "cards",
		},
	}
}

func baseB(t testing.TB) screen.Arrangement {
	a := baseA(t)
	a.Frame = "top"
	a.Regions = map[screen.Region][]screen.Role{"bar": {"brand"}, "main": a.Regions["main"]}
	a.Options.BrandSize = "small"
	return a
}

func baseC(t testing.TB) screen.Arrangement {
	a := baseA(t)
	a.Frame = "full"
	a.Regions = map[screen.Region][]screen.Role{"backdrop": {"brand"}, "main": a.Regions["main"]}
	return a
}

func baseD(t testing.TB) screen.Arrangement {
	a := baseA(t)
	a.Frame = "center"
	a.Regions = map[screen.Region][]screen.Role{"main": {"brand", "title", "lead", "notices", "fields", "actions"}}
	a.Options.BrandSize = "medium"
	return a
}

// with returns a copy of a whose regions can be changed without touching a.
func with(a screen.Arrangement, change func(*screen.Arrangement)) screen.Arrangement {
	regions := map[screen.Region][]screen.Role{}
	for r, roles := range a.Regions {
		regions[r] = slices.Clone(roles)
	}
	a.Regions = regions
	change(&a)
	return a
}

func TestCheckAcceptsTheBases(t *testing.T) {
	s := addPasskey(t)
	for name, a := range map[string]screen.Arrangement{"A": baseA(t), "B": baseB(t), "C": baseC(t), "D": baseD(t)} {
		if err := screen.Check(a, s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type refusal struct {
	name string
	base func(testing.TB) screen.Arrangement
	edit func(*screen.Arrangement)
	rule int
}

func refusals(t testing.TB) []refusal {
	main := func(roles ...screen.Role) func(*screen.Arrangement) {
		return func(a *screen.Arrangement) { a.Regions["main"] = roles }
	}
	return []refusal{
		{"frame grid", baseA, func(a *screen.Arrangement) { a.Frame = "grid" }, 1},
		{"format 2", baseA, func(a *screen.Arrangement) { a.Format = 2 }, 1},
		{"collection huge", baseA, func(a *screen.Arrangement) { a.Options.Collection = "huge" }, 1},
		{"no collection", baseA, func(a *screen.Arrangement) { a.Options.Collection = "" }, 1},
		{"a third region footer", baseA, func(a *screen.Arrangement) { a.Regions["footer"] = []screen.Role{"legal"} }, 1},
		{"the shape hash of sign-in", baseA, func(a *screen.Arrangement) { a.Shape = signIn(t).Hash }, 1},
		{"screen identity/sign-in", baseA, func(a *screen.Arrangement) { a.Screen = "identity/sign-in" }, 1},
		{"align center and actions start", baseA, func(a *screen.Arrangement) { a.Options.Align, a.Options.Actions = "center", "start" }, 1},
		{"actions center", baseA, func(a *screen.Arrangement) { a.Options.Actions = "center" }, 1},
		{"an unknown role", baseA, main("title", "lead", "notices", "fields", "actions", "footnote"), 1},
		{"a region of another frame", baseA, func(a *screen.Arrangement) { a.Regions["bar"] = []screen.Role{} }, 1},

		{"title left out of main", baseA, main("lead", "notices", "fields", "actions"), 2},
		{"lead twice in main", baseA, main("title", "lead", "lead", "notices", "fields", "actions"), 2},
		{"alternatives added to main", baseA, main("title", "lead", "notices", "fields", "actions", "alternatives"), 2},
		{"title moved to aside", baseA, func(a *screen.Arrangement) {
			a.Regions["aside"] = []screen.Role{"brand", "title"}
			a.Regions["main"] = []screen.Role{"lead", "notices", "fields", "actions"}
		}, 2},
		{"aside empty and brand first in main", baseA, func(a *screen.Arrangement) {
			a.Regions["aside"] = []screen.Role{}
			a.Regions["main"] = []screen.Role{"brand", "title", "lead", "notices", "fields", "actions"}
		}, 2},
		{"frame rail with the rail holding brand", baseA, func(a *screen.Arrangement) {
			a.Frame = "rail"
			a.Regions["rail"] = a.Regions["aside"]
			delete(a.Regions, "aside")
		}, 2},

		{"lead before title", baseA, main("lead", "title", "notices", "fields", "actions"), 3},
		{"actions before fields", baseA, main("title", "lead", "notices", "actions", "fields"), 3},
		{"notices between title and lead", baseA, main("title", "notices", "lead", "fields", "actions"), 3},

		{"center with asideSide end", baseD, func(a *screen.Arrangement) { a.Options.AsideSide = "end" }, 4},
		{"bar with brandSize large", baseB, func(a *screen.Arrangement) { a.Options.BrandSize = "large" }, 4},
		{"full with surface plain", baseC, func(a *screen.Arrangement) { a.Options.Surface = "plain" }, 4},
		{"progress dots without progress", baseA, func(a *screen.Arrangement) { a.Options.Progress = "dots" }, 4},
		{"alternatives quiet without alternatives", baseA, func(a *screen.Arrangement) { a.Options.Alternatives = "quiet" }, 4},
		{"collection tiles without a list", baseA, func(a *screen.Arrangement) { a.Options.Collection = "tiles" }, 4},
		{"collection rows without a list", baseA, func(a *screen.Arrangement) { a.Options.Collection = "rows" }, 4},
	}
}

func TestCheckRefuses(t *testing.T) {
	s := addPasskey(t)
	for _, tc := range refusals(t) {
		t.Run(tc.name, func(t *testing.T) {
			err := screen.Check(with(tc.base(t), tc.edit), s)
			var p *screen.Problem
			if !errors.As(err, &p) {
				t.Fatalf("Check = %v, want a *Problem", err)
			}
			if p.Rule != tc.rule {
				t.Fatalf("rule %d (%s), want rule %d", p.Rule, p.Reason, tc.rule)
			}
			if p.Reason == "" || !strings.HasPrefix(p.Error(), "rule ") {
				t.Fatalf("Error() = %q", p.Error())
			}
		})
	}
}

func TestCheckProgressCombinations(t *testing.T) {
	s := screen.Shape{Screen: "a/b", Roles: []screen.Role{"brand", "title", "progress"}}
	a := screen.Arrangement{
		Format: 1, Screen: "a/b", Frame: "center",
		Regions: map[screen.Region][]screen.Role{"main": {"brand", "progress", "title"}},
		Options: baseA(t).Options,
	}
	a.Options.BrandSize = "medium"
	a.Options.AsideSide = "start"
	for value, rule := range map[string]int{"none": 1, "steps": 1, "dots": 0, "bar": 0} {
		b := with(a, func(b *screen.Arrangement) { b.Options.Progress = value })
		err := screen.Check(b, s)
		var p *screen.Problem
		switch {
		case rule == 0 && err != nil:
			t.Errorf("progress %s in main: %v", value, err)
		case rule != 0 && (!errors.As(err, &p) || p.Rule != rule):
			t.Errorf("progress %s in main: %v, want rule %d", value, err, rule)
		}
	}
	rail := with(a, func(b *screen.Arrangement) {
		b.Frame = "rail"
		b.Regions = map[screen.Region][]screen.Role{"rail": {"progress"}, "main": {"brand", "title"}}
		b.Options.Progress = "steps"
	})
	if err := screen.Check(rail, s); err != nil {
		t.Fatalf("progress steps in a rail: %v", err)
	}
	rail.Options.Progress = "dots"
	var p *screen.Problem
	if err := screen.Check(rail, s); !errors.As(err, &p) || p.Rule != 4 {
		t.Fatalf("progress dots in a rail: %v, want rule 4", err)
	}
}

func TestFrameRegions(t *testing.T) {
	want := map[screen.Frame][]screen.Region{
		"center": {"main"},
		"split":  {"aside", "main"},
		"top":    {"bar", "main"},
		"rail":   {"rail", "main"},
		"full":   {"backdrop", "main"},
	}
	for f, regions := range want {
		if got := screen.FrameRegions(f); !slices.Equal(got, regions) {
			t.Errorf("FrameRegions(%s) = %v, want %v", f, got, regions)
		}
	}
	if got := screen.FrameRegions("grid"); got != nil {
		t.Errorf("FrameRegions(grid) = %v", got)
	}
}

func TestParseArrangement(t *testing.T) {
	a := baseA(t)
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	got, err := screen.ParseArrangement(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID() != a.ID() || !maps.EqualFunc(got.Regions, a.Regions, slices.Equal) {
		t.Fatalf("a round trip changed A: %+v", got)
	}
	unknown := strings.Replace(string(data), `"format":1`, `"format":1,"colour":"red"`, 1)
	if _, err := screen.ParseArrangement([]byte(unknown)); err == nil {
		t.Fatal("an unknown field was accepted")
	}
	if _, err := screen.ParseArrangement(append(data, data...)); err == nil {
		t.Fatal("data after the arrangement was accepted")
	}
}

// An arrangement saved before room left it holds density among its options:
// it is refused as an unknown field, and one without collection fails the
// checks.
func TestParseArrangementRefusesTheFormerDensity(t *testing.T) {
	data, err := json.Marshal(baseA(t))
	if err != nil {
		t.Fatal(err)
	}
	withDensity := strings.Replace(string(data), `"options":{`, `"options":{"density":"normal",`, 1)
	if withDensity == string(data) {
		t.Fatal("the case changes nothing")
	}
	if _, err := screen.ParseArrangement([]byte(withDensity)); err == nil || !strings.Contains(err.Error(), "density") {
		t.Fatalf("an arrangement with density: %v, want it refused as an unknown field", err)
	}
	without := strings.Replace(string(data), `,"collection":"cards"`, "", 1)
	if without == string(data) {
		t.Fatal("the arrangement has no collection to leave out")
	}
	a, err := screen.ParseArrangement([]byte(without))
	if err != nil {
		t.Fatal(err)
	}
	var p *screen.Problem
	if err := screen.Check(a, addPasskey(t)); !errors.As(err, &p) || p.Rule != 1 {
		t.Fatalf("an arrangement without collection: %v, want rule 1", err)
	}
}

// listShape is a shape with a list and the actions of a step.
func listShape() screen.Shape {
	return screen.Shape{Screen: "a/b", Hash: "list", Roles: []screen.Role{"brand", "title", "actions", "collection"}}
}

func TestCheckTakesEveryCollectionForAList(t *testing.T) {
	s := listShape()
	a := screen.Arrangement{
		Format: 1, Screen: s.Screen, Shape: s.Hash, Frame: "center",
		Regions: map[screen.Region][]screen.Role{"main": {"brand", "title", "actions", "collection"}},
		Options: baseD(t).Options,
	}
	var values []string
	for _, o := range screen.AllOptions {
		if o.Name == "collection" {
			values = o.Values
		}
	}
	if !slices.Equal(values, []string{"cards", "tiles", "rows"}) {
		t.Fatalf("collection takes %v, want cards, tiles, rows", values)
	}
	for _, value := range values {
		b := with(a, func(b *screen.Arrangement) { b.Options.Collection = value })
		if err := screen.Check(b, s); err != nil {
			t.Errorf("collection %s for a list: %v", value, err)
		}
		if n := screen.Normalize(b, s); n.Options.Collection != value {
			t.Errorf("Normalize changed collection %s to %s for a list", value, n.Options.Collection)
		}
	}
	b := with(a, func(b *screen.Arrangement) { b.Options.Collection = "grid" })
	var p *screen.Problem
	if err := screen.Check(b, s); !errors.As(err, &p) || p.Rule != 1 {
		t.Errorf("collection grid: %v, want rule 1", err)
	}
	for _, value := range values {
		b := with(baseA(t), func(b *screen.Arrangement) { b.Options.Collection = value })
		if n := screen.Normalize(b, addPasskey(t)); n.Options.Collection != "cards" {
			t.Errorf("Normalize kept collection %s for a screen with no list", value)
		}
	}
}

func TestDensityIsNoLongerAnOption(t *testing.T) {
	for _, o := range screen.AllOptions {
		if o.Name == "density" {
			t.Fatal("density is still an option of the arrangement")
		}
	}
	var o screen.Options
	if o.Set("density", "normal") {
		t.Error(`Set("density") accepted a name that is no longer an option`)
	}
}

func TestParseArrangementSizeLimit(t *testing.T) {
	data, err := json.Marshal(baseA(t))
	if err != nil {
		t.Fatal(err)
	}
	pad := func(n int) []byte { return append(slices.Clone(data), strings.Repeat(" ", n-len(data))...) }
	if _, err := screen.ParseArrangement(pad(8192)); err != nil {
		t.Fatalf("8192 bytes refused: %v", err)
	}
	_, err = screen.ParseArrangement(pad(8193))
	var p *screen.Problem
	if !errors.As(err, &p) || p.Rule != 6 {
		t.Fatalf("8193 bytes: %v, want rule 6", err)
	}
}

func sortedOrders(orders [][]screen.Role) []string {
	var out []string
	for _, o := range orders {
		names := make([]string, len(o))
		for i, r := range o {
			names[i] = string(r)
		}
		out = append(out, strings.Join(names, " "))
	}
	slices.Sort(out)
	return out
}

func TestMainOrders(t *testing.T) {
	s := addPasskey(t)
	got := sortedOrders(screen.MainOrders(s, s.Roles))
	want := []string{"brand notices title lead fields actions", "brand title lead notices fields actions"}
	if !slices.Equal(got, want) {
		t.Fatalf("add-passkey: %v, want %v", got, want)
	}

	collection := screen.Shape{Screen: "a/b", Roles: []screen.Role{"brand", "title", "actions", "collection"}}
	got = sortedOrders(screen.MainOrders(collection, []screen.Role{"title", "actions", "collection"}))
	want = []string{"title actions collection", "title collection actions"}
	if !slices.Equal(got, want) {
		t.Fatalf("collection and actions: %v, want %v", got, want)
	}

	collection.Roles = []screen.Role{"brand", "title", "notices", "actions", "collection"}
	got = sortedOrders(screen.MainOrders(collection, []screen.Role{"title", "notices", "actions", "collection"}))
	want = []string{
		"notices title actions collection",
		"notices title collection actions",
		"title collection notices actions",
		"title notices actions collection",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("with notices: %v, want %v", got, want)
	}
}
