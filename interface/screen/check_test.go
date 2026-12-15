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
			Collection: "cards", Figures: "tiles", Shares: "pie", Calendar: "month",
			Links: "web", Process: "across", Groups: "board",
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
	cases := []refusal{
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
	// Each piece's option: a value it does not know and none at all are
	// refused as unknown; any value but the first, for a screen without the
	// piece, changes nothing and is not the normal form.
	for _, name := range pieceOptions {
		values := optionValues(t, name)
		set := func(value string) func(*screen.Arrangement) {
			return func(a *screen.Arrangement) { a.Options.Set(name, value) }
		}
		cases = append(cases,
			refusal{name + " huge", baseA, set("huge"), 1},
			refusal{"no " + name, baseA, set(""), 1},
		)
		for _, value := range values[1:] {
			cases = append(cases, refusal{name + " " + value + " without the piece", baseA, set(value), 4})
		}
	}
	return cases
}

// pieceOptions are the options of the six pieces, in the option table's
// order: each is named as its role is.
var pieceOptions = []string{"figures", "shares", "calendar", "links", "process", "groups"}

// optionValues returns the values of the option of the name, in order.
func optionValues(t testing.TB, name string) []string {
	t.Helper()
	for _, o := range screen.AllOptions {
		if o.Name == name {
			return o.Values
		}
	}
	t.Fatalf("no option %s", name)
	return nil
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

// pieceShape is a shape with the pieces and the roles a screen of pieces
// may have beside them.
func pieceShape(pieces ...screen.Role) screen.Shape {
	roles := []screen.Role{"brand", "title"}
	return screen.Shape{Screen: "a/b", Hash: "pieces", Roles: append(roles, pieces...)}
}

// centerOf is an arrangement of the shape in the frame center, every role
// in main in the order given.
func centerOf(t testing.TB, s screen.Shape, main ...screen.Role) screen.Arrangement {
	o := baseD(t).Options
	return screen.Arrangement{
		Format: 1, Screen: s.Screen, Shape: s.Hash, Frame: "center",
		Regions: map[screen.Region][]screen.Role{"main": main},
		Options: o,
	}
}

func TestThePiecesOptionsFollowCollection(t *testing.T) {
	want := map[string][]string{
		"figures":  {"tiles", "hero", "grid", "table"},
		"shares":   {"pie", "bars", "parts", "table"},
		"calendar": {"month", "week", "agenda", "line"},
		"links":    {"web", "layers", "outline", "table"},
		"process":  {"across", "down", "lanes", "steps"},
		"groups":   {"board", "panes", "table"},
	}
	var names []string
	for _, o := range screen.AllOptions {
		names = append(names, o.Name)
	}
	at := slices.Index(names, "collection")
	if at < 0 || !slices.Equal(names[at+1:], pieceOptions) {
		t.Fatalf("options %v, want the six pieces' after collection: %v", names, pieceOptions)
	}
	for _, name := range pieceOptions {
		if got := optionValues(t, name); !slices.Equal(got, want[name]) {
			t.Errorf("option %s takes %v, want %v", name, got, want[name])
		}
	}
}

// Each piece's option takes every one of its values for a screen with the
// piece, keeps it when normalised, refuses another; and for a screen
// without the piece it is normalised to its first value.
func TestEveryPieceTakesEachValueOfItsOption(t *testing.T) {
	for _, name := range pieceOptions {
		role := screen.Role(name)
		s := pieceShape(role)
		a := centerOf(t, s, "brand", "title", role)
		values := optionValues(t, name)
		for _, value := range values {
			b := with(a, func(b *screen.Arrangement) { b.Options.Set(name, value) })
			if err := screen.Check(b, s); err != nil {
				t.Errorf("%s %s for a screen with it: %v", name, value, err)
			}
			if got, _ := screen.Normalize(b, s).Options.Get(name); got != value {
				t.Errorf("Normalize changed %s %s to %s for a screen with it", name, value, got)
			}
			without := with(baseA(t), func(b *screen.Arrangement) { b.Options.Set(name, value) })
			if got, _ := screen.Normalize(without, addPasskey(t)).Options.Get(name); got != values[0] {
				t.Errorf("Normalize kept %s %s for a screen without it, want %s", name, got, values[0])
			}
		}
		b := with(a, func(b *screen.Arrangement) { b.Options.Set(name, "spiral") })
		var p *screen.Problem
		if err := screen.Check(b, s); !errors.As(err, &p) || p.Rule != 1 {
			t.Errorf("%s spiral: %v, want rule 1", name, err)
		}
	}
}

// A piece goes in main only: an aside, a bar, a rail or a backdrop that
// holds one is refused under rule 2.
func TestAPieceOutsideMainIsRefused(t *testing.T) {
	for _, name := range pieceOptions {
		role := screen.Role(name)
		s := pieceShape(role, "progress")
		base := centerOf(t, s, "brand", "progress", "title", role)
		base.Options.Progress = "dots"
		if err := screen.Check(base, s); err != nil {
			t.Fatalf("%s in main: %v", name, err)
		}
		for frame, regions := range map[screen.Frame]map[screen.Region][]screen.Role{
			"split": {"aside": {"brand", role}, "main": {"progress", "title"}},
			"top":   {"bar": {"brand", role}, "main": {"progress", "title"}},
			"rail":  {"rail": {"progress", role}, "main": {"brand", "title"}},
			"full":  {"backdrop": {"brand", role}, "main": {"progress", "title"}},
		} {
			a := with(base, func(a *screen.Arrangement) {
				a.Frame = frame
				a.Regions = regions
			})
			var p *screen.Problem
			err := screen.Check(screen.Normalize(a, s), s)
			if !errors.As(err, &p) || p.Rule != 2 || !strings.Contains(p.Reason, name) {
				t.Errorf("%s in the %s frame's side: %v, want rule 2 naming it", name, frame, err)
			}
		}
	}
}

// The pieces read after facts and before fields, in the order figures,
// shares, calendar, links, process, groups.
func TestReadingOrderWithPieces(t *testing.T) {
	all := []screen.Role{"brand", "title", "lead", "notices", "fields", "actions", "facts", "collection",
		"figures", "shares", "calendar", "links", "process", "groups"}
	s := screen.Shape{Screen: "a/b", Hash: "all", Roles: all}
	got := sortedOrders(screen.MainOrders(s, all))
	want := []string{
		"brand notices title lead facts figures shares calendar links process groups fields actions collection",
		"brand notices title lead facts figures shares calendar links process groups fields collection actions",
		"brand title lead facts figures shares calendar links process groups notices fields actions collection",
		"brand title lead facts figures shares calendar links process groups notices fields collection actions",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("every role: %v, want %v", got, want)
	}
	if got, want := screen.MainOrder, []screen.Role{"brand", "progress", "title", "lead", "facts",
		"figures", "shares", "calendar", "links", "process", "groups",
		"fields", "collection", "actions", "alternatives", "legal"}; !slices.Equal(got, want) {
		t.Fatalf("MainOrder = %v, want %v", got, want)
	}

	// With no fields, notices come before the actions, after the pieces.
	s = screen.Shape{Screen: "a/b", Hash: "pieces", Roles: []screen.Role{"brand", "title", "notices", "actions", "figures", "groups"}}
	got = sortedOrders(screen.MainOrders(s, []screen.Role{"title", "notices", "actions", "figures", "groups"}))
	want = []string{"notices title figures groups actions", "title figures groups notices actions"}
	if !slices.Equal(got, want) {
		t.Fatalf("pieces, notices and actions: %v, want %v", got, want)
	}

	s = pieceShape("figures", "shares")
	for _, main := range [][]screen.Role{
		{"brand", "title", "shares", "figures"},
		{"brand", "figures", "title", "shares"},
	} {
		var p *screen.Problem
		if err := screen.Check(centerOf(t, s, main...), s); !errors.As(err, &p) || p.Rule != 3 {
			t.Errorf("main %v: %v, want rule 3", main, err)
		}
	}
	if err := screen.Check(centerOf(t, s, "brand", "title", "figures", "shares"), s); err != nil {
		t.Errorf("figures then shares: %v", err)
	}
	s = screen.Shape{Screen: "a/b", Hash: "pieces", Roles: []screen.Role{"brand", "title", "fields", "process"}}
	var p *screen.Problem
	if err := screen.Check(centerOf(t, s, "brand", "title", "fields", "process"), s); !errors.As(err, &p) || p.Rule != 3 {
		t.Errorf("a piece after fields: %v, want rule 3", err)
	}
}

// An arrangement saved before the pieces' options were added lacks them: it
// reads with each at its first value, passes the checks and keeps the id it
// was saved under. Only an option left out is filled: one written empty
// stays empty and fails rule 1.
func TestAnArrangementWithoutThePiecesOptionsReadsWithTheirFirstValues(t *testing.T) {
	former := formerJSON(t, baseA(t))
	a, err := screen.ParseArrangement([]byte(former))
	if err != nil {
		t.Fatalf("an arrangement without the six options does not read: %v", err)
	}
	if a.Options != baseA(t).Options {
		t.Errorf("read with options %+v, want A's %+v", a.Options, baseA(t).Options)
	}
	if err := screen.Check(a, addPasskey(t)); err != nil {
		t.Errorf("an arrangement without the six options: %v, want it to pass", err)
	}
	if got, want := a.ID(), hashOf([]byte(former)); got != want || got != pinnedA {
		t.Errorf("ID = %s, want the hash it was saved under %s, A's %s", got, want, pinnedA)
	}

	s := pieceShape("figures")
	hero := centerOf(t, s, "brand", "title", "figures")
	hero.Options.Figures = "hero"
	data, err := json.Marshal(hero)
	if err != nil {
		t.Fatal(err)
	}
	without := strings.Replace(string(data), `,"groups":"board"`, "", 1)
	if without == string(data) {
		t.Fatalf("no groups to leave out: %s", data)
	}
	if a, err = screen.ParseArrangement([]byte(without)); err != nil {
		t.Fatal(err)
	}
	if a.Options != hero.Options {
		t.Errorf("groups left out: options %+v, want %+v", a.Options, hero.Options)
	}

	empty := strings.Replace(formerJSON(t, baseA(t)), `"collection":"cards"`, `"collection":"cards","figures":""`, 1)
	if a, err = screen.ParseArrangement([]byte(empty)); err != nil {
		t.Fatal(err)
	}
	var p *screen.Problem
	if err := screen.Check(a, addPasskey(t)); !errors.As(err, &p) || p.Rule != 1 || !strings.Contains(p.Reason, "figures") {
		t.Errorf("figures written empty: %v, want rule 1 naming figures", err)
	}
}
