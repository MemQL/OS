package generate_test

import (
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
)

func TestSpaceIsValidAndDistinct(t *testing.T) {
	s := shapeOf(t, "identity/add-passkey")
	space := generate.Space(s)
	if len(space) <= 1000 {
		t.Fatalf("%d arrangements, want more than 1000", len(space))
	}
	ids := map[string]bool{}
	for _, a := range space {
		if err := screen.Check(a, s); err != nil {
			t.Fatalf("%+v: %v", a, err)
		}
		if ids[a.ID()] {
			t.Fatalf("id %s twice", a.ID())
		}
		ids[a.ID()] = true
	}
	for _, m := range generate.Starters(s) {
		if !ids[m.ID] {
			t.Errorf("starter %s is not in the space", m.Origin.Choices["name"])
		}
	}
}

func TestSpaceOfAListHoldsEveryCollection(t *testing.T) {
	seen := map[string]int{}
	for _, a := range generate.Space(listShape) {
		seen[a.Options.Collection]++
	}
	for _, value := range []string{"cards", "tiles", "rows"} {
		if seen[value] == 0 {
			t.Errorf("no arrangement of the list draws it as %s: %v", value, seen)
		}
	}
	if len(seen) != 3 {
		t.Errorf("collections %v, want cards, tiles and rows only", seen)
	}
	for _, a := range generate.Space(shapeOf(t, "identity/sign-in")) {
		if a.Options.Collection != "cards" {
			t.Fatalf("sign-in, which has no list, has collection %q", a.Options.Collection)
		}
	}
}

// The space of a screen with a piece holds every value of the piece's
// option, and of every other piece's option the first only.
func TestSpaceOfAPieceHoldsEveryValueOfItsOption(t *testing.T) {
	for name, shapes := range pieceShapes() {
		for _, s := range shapes {
			seen := map[string]map[string]int{}
			for _, a := range generate.Space(s) {
				for _, option := range pieceOptions {
					v, _ := a.Options.Get(option)
					if seen[option] == nil {
						seen[option] = map[string]int{}
					}
					seen[option][v]++
				}
			}
			for _, option := range pieceOptions {
				want := []string{firstValue(t, option)}
				if option == name {
					want = optionValues(t, option)
				}
				var got []string
				for _, v := range optionValues(t, option) {
					if seen[option][v] > 0 {
						got = append(got, v)
					}
				}
				if !slices.Equal(got, want) || len(seen[option]) != len(want) {
					t.Errorf("%v: %s takes %v, want %v", s.Roles, option, seen[option], want)
				}
			}
		}
	}
	for _, a := range generate.Space(shapeOf(t, "identity/sign-in")) {
		for _, option := range pieceOptions {
			if v, _ := a.Options.Get(option); v != firstValue(t, option) {
				t.Fatalf("sign-in, which has no piece, has %s %q", option, v)
			}
		}
	}
}

// More offers a screen with a piece other values of the piece's option than
// the starters' first.
func TestMoreOffersEveryValueOfAPiece(t *testing.T) {
	for name, shapes := range pieceShapes() {
		s := shapes[0]
		seen := map[string]bool{}
		for _, m := range generate.More(s, arrangements(generate.Starters(s)), nil, 1, 24) {
			v, _ := m.Arrangement.Options.Get(name)
			seen[v] = true
		}
		for _, v := range optionValues(t, name)[1:] {
			if !seen[v] {
				t.Errorf("24 more versions of a screen with %s draw it only as %v", name, seen)
				break
			}
		}
	}
}

func TestMoreOffersEveryCollectionForAList(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range generate.More(listShape, arrangements(generate.Starters(listShape)), nil, 1, 24) {
		seen[m.Arrangement.Options.Collection] = true
	}
	if !seen["tiles"] || !seen["rows"] {
		t.Errorf("24 more versions of a list draw it only as %v", seen)
	}
}

func TestSpaceIsTheSameEachTimeAndOwnedByTheCaller(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	first := generate.Space(s)
	first[0].Regions[screen.RegionMain] = nil
	second := generate.Space(s)
	if len(first) != len(second) {
		t.Fatalf("%d then %d arrangements", len(first), len(second))
	}
	if err := screen.Check(second[0], s); err != nil {
		t.Fatalf("changing one result changed the next: %v", err)
	}
	for i := 1; i < len(first); i++ {
		if first[i].ID() != second[i].ID() {
			t.Fatalf("arrangement %d differs between calls", i)
		}
	}
}

func TestSpaceKeepsShapesApart(t *testing.T) {
	// Two shapes with the same hash but other roles do not share a space.
	a := screen.Shape{Screen: "test/x", Roles: []screen.Role{"brand", "title"}}
	b := screen.Shape{Screen: "test/x", Roles: []screen.Role{"brand", "title", "lead"}}
	for _, s := range []screen.Shape{a, b} {
		for _, arr := range generate.Space(s) {
			if err := screen.Check(arr, s); err != nil {
				t.Fatalf("%v: %v", s.Roles, err)
			}
		}
	}
}

func TestDistance(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	starters := map[string]screen.Arrangement{}
	for _, m := range generate.Starters(s) {
		starters[m.Origin.Choices["name"]] = m.Arrangement
	}
	panel, split := starters["centered-panel"], starters["split-brand"]
	if d := generate.Distance(panel, panel); d != 0 {
		t.Errorf("Distance(a, a) = %d", d)
	}
	for _, a := range starters {
		for _, b := range starters {
			if generate.Distance(a, b) != generate.Distance(b, a) {
				t.Fatalf("Distance is not symmetric")
			}
		}
	}
	if d := generate.Distance(panel, split); d < 8 {
		t.Errorf("centered-panel to split-brand = %d, want at least 8", d)
	}
}

func TestDistanceWeights(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	a := generate.Starters(s)[0].Arrangement // centered-panel
	cases := []struct {
		name   string
		change func(*screen.Arrangement)
		want   int
	}{
		{"surface", func(b *screen.Arrangement) { b.Options.Surface = "plain" }, 2},
		{"align", func(b *screen.Arrangement) { b.Options.Align = "start" }, 2},
		{"asideSide", func(b *screen.Arrangement) { b.Options.AsideSide = "end" }, 2},
		{"brand", func(b *screen.Arrangement) { b.Options.Brand = "mark" }, 2},
		{"collection", func(b *screen.Arrangement) { b.Options.Collection = "rows" }, 2},
		{"figures", func(b *screen.Arrangement) { b.Options.Figures = "hero" }, 2},
		{"shares", func(b *screen.Arrangement) { b.Options.Shares = "bars" }, 2},
		{"calendar", func(b *screen.Arrangement) { b.Options.Calendar = "week" }, 2},
		{"links", func(b *screen.Arrangement) { b.Options.Links = "layers" }, 2},
		{"process", func(b *screen.Arrangement) { b.Options.Process = "down" }, 2},
		{"groups", func(b *screen.Arrangement) { b.Options.Groups = "panes" }, 2},
		{"width", func(b *screen.Arrangement) { b.Options.Width = "wide" }, 1},
		{"actions", func(b *screen.Arrangement) { b.Options.Actions = "center" }, 1},
		{"alternatives", func(b *screen.Arrangement) { b.Options.Alternatives = "quiet" }, 1},
		{"notices", func(b *screen.Arrangement) { b.Options.Notices = "banner" }, 1},
		{"brandSize", func(b *screen.Arrangement) { b.Options.BrandSize = "large" }, 1},
		{"progress", func(b *screen.Arrangement) { b.Options.Progress = "bar" }, 1},
		{"order of main", func(b *screen.Arrangement) {
			b.Regions = map[screen.Region][]screen.Role{"main": {"brand", "notices", "title", "lead", "actions"}}
		}, 3},
		{"brand's region and order of main", func(b *screen.Arrangement) {
			b.Regions = map[screen.Region][]screen.Role{"main": {"title", "lead", "notices", "actions"}, "backdrop": {"brand"}}
		}, 4 + 3},
		{"frame", func(b *screen.Arrangement) {
			b.Frame = screen.FrameFull
			b.Regions = map[screen.Region][]screen.Role{"main": a.Regions["main"], "backdrop": {}}
		}, 8},
	}
	for _, c := range cases {
		b := a
		c.change(&b)
		if got := generate.Distance(a, b); got != c.want {
			t.Errorf("%s: distance %d, want %d", c.name, got, c.want)
		}
	}
}
