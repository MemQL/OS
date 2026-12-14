package generate_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

// shapeOf returns the shape of a sign-in screen, such as "identity/sign-in".
func shapeOf(t testing.TB, name string) screen.Shape {
	t.Helper()
	c, ok := identity.Screen(name)
	if !ok {
		t.Fatalf("no screen %q", name)
	}
	return c.Shape()
}

// railShape is a shape with progress, which no sign-in screen has.
var railShape = screen.Shape{
	Screen: "test/rail",
	Roles:  []screen.Role{screen.RoleBrand, screen.RoleTitle, screen.RoleActions, screen.RoleProgress},
	Hash:   "rail",
}

// smallestShape has only the two roles every screen has.
var smallestShape = screen.Shape{
	Screen: "test/smallest",
	Roles:  []screen.Role{screen.RoleBrand, screen.RoleTitle},
	Hash:   "smallest",
}

var signInStarters = []string{
	"centered-panel", "centered-plain", "split-brand", "split-brand-end",
	"top-bar", "top-bar-centered", "full-backdrop", "full-panel-brand",
}

// checkMade fails unless every version passes screen.Check for the shape,
// carries its own id, and no two share an id.
func checkMade(t *testing.T, s screen.Shape, made []generate.Made) {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range made {
		if err := screen.Check(m.Arrangement, s); err != nil {
			t.Errorf("%s %v: %v", s.Screen, m.Origin.Choices, err)
		}
		if m.ID != m.Arrangement.ID() {
			t.Errorf("%s %v: ID %s is not the arrangement's", s.Screen, m.Origin.Choices, m.ID)
		}
		if seen[m.ID] {
			t.Errorf("%s %v: id %s twice", s.Screen, m.Origin.Choices, m.ID)
		}
		seen[m.ID] = true
	}
}

func names(made []generate.Made) []string {
	var out []string
	for _, m := range made {
		out = append(out, m.Origin.Choices["name"])
	}
	return out
}

func TestStartersForSignIn(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	made := generate.Starters(s)
	if got := names(made); !slices.Equal(got, signInStarters) {
		t.Fatalf("starters = %v, want %v", got, signInStarters)
	}
	checkMade(t, s, made)
	for _, m := range made {
		want := generate.Origin{
			By: "rules", Generator: "rules/1", Seed: 0,
			Choices: map[string]string{"source": "starter", "name": m.Origin.Choices["name"]},
		}
		if m.Origin.By != want.By || m.Origin.Generator != want.Generator || m.Origin.Seed != want.Seed ||
			!maps.Equal(m.Origin.Choices, want.Choices) {
			t.Errorf("origin = %+v, want %+v", m.Origin, want)
		}
	}
	if generate.Generator != "rules/1" {
		t.Errorf("Generator = %q", generate.Generator)
	}
}

func TestStartersForAddPasskeyAndSignedOut(t *testing.T) {
	for _, name := range []string{"identity/add-passkey", "identity/signed-out"} {
		s := shapeOf(t, name)
		made := generate.Starters(s)
		if got := names(made); !slices.Equal(got, signInStarters) {
			t.Errorf("%s: starters = %v, want %v", name, got, signInStarters)
		}
		checkMade(t, s, made)
	}
}

func TestStartersPlaceNoticesAsTheRecipeSays(t *testing.T) {
	s := shapeOf(t, "identity/add-passkey")
	want := map[string][]screen.Role{
		"centered-panel":   {"brand", "title", "lead", "notices", "fields", "actions"},
		"centered-plain":   {"brand", "notices", "title", "lead", "fields", "actions"},
		"split-brand":      {"title", "lead", "notices", "fields", "actions"},
		"top-bar-centered": {"notices", "title", "lead", "fields", "actions"},
	}
	for _, m := range generate.Starters(s) {
		if roles, ok := want[m.Origin.Choices["name"]]; ok && !slices.Equal(m.Arrangement.Regions[screen.RegionMain], roles) {
			t.Errorf("%s: main = %v, want %v", m.Origin.Choices["name"], m.Arrangement.Regions[screen.RegionMain], roles)
		}
	}
}

func TestRailStarterNeedsProgress(t *testing.T) {
	made := generate.Starters(railShape)
	if len(made) != 9 {
		t.Fatalf("%d starters, want 9: %v", len(made), names(made))
	}
	checkMade(t, railShape, made)
	last := made[len(made)-1]
	if got := last.Origin.Choices["name"]; got != "rail-steps" {
		t.Fatalf("last starter = %q, want rail-steps", got)
	}
	if got := last.Arrangement.Regions[screen.RegionRail]; !slices.Equal(got, []screen.Role{screen.RoleProgress}) {
		t.Errorf("rail-steps rail = %v, want [progress]", got)
	}
	for _, m := range made[:len(made)-1] {
		if got := m.Arrangement.Options.Progress; got != "dots" {
			t.Errorf("%s: progress %q, want dots", m.Origin.Choices["name"], got)
		}
	}
}
