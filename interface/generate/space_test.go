package generate_test

import (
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
		{"density", func(b *screen.Arrangement) { b.Options.Density = "roomy" }, 1},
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
