package generate_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/catalogue"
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

// listShape is a shape with a collection and a step's actions, as a screen
// that lists things has.
var listShape = screen.Shape{
	Screen: "test/list",
	Roles: []screen.Role{screen.RoleBrand, screen.RoleTitle, screen.RoleLead, screen.RoleNotices,
		screen.RoleFields, screen.RoleActions, screen.RoleCollection},
	Hash: "list",
}

func TestEveryStarterFitsEveryScreenOfTheCatalogue(t *testing.T) {
	for _, e := range catalogue.All() {
		s := e.Contents.Shape()
		made := generate.Starters(s)
		if len(made) == 0 {
			t.Errorf("%s has no starter", s.Screen)
		}
		checkMade(t, s, made)
		for _, m := range made {
			if c := m.Arrangement.Options.Collection; c != "cards" {
				t.Errorf("%s %s: collection %q, want cards", s.Screen, m.Origin.Choices["name"], c)
			}
		}
	}
}

func TestStartersOfAListScreen(t *testing.T) {
	made := generate.Starters(listShape)
	if len(made) < 6 {
		t.Fatalf("%d starters, want at least 6: %v", len(made), names(made))
	}
	checkMade(t, listShape, made)
	for _, m := range made {
		name := m.Origin.Choices["name"]
		if screen.Normalize(m.Arrangement, listShape).ID() != m.Arrangement.ID() {
			t.Errorf("%s is not in normal form", name)
		}
		main := m.Arrangement.Regions[screen.RegionMain]
		if a, c := slices.Index(main, screen.RoleActions), slices.Index(main, screen.RoleCollection); a < 0 || c < 0 || a > c {
			t.Errorf("%s: main = %v, want actions before collection", name, main)
		}
		if c := m.Arrangement.Options.Collection; c != "cards" {
			t.Errorf("%s: collection %q, want cards", name, c)
		}
		if w := m.Arrangement.Options.Width; w != "wide" {
			t.Errorf("%s: width %q, want wide", name, w)
		}
	}
}

// TestStartersWithoutAListAreUnchanged holds the starters of the sign-in
// screens to the ids they had before starters were made for a list. The ids
// changed once since, on purpose, when density left the options and
// collection joined them.
func TestStartersWithoutAListAreUnchanged(t *testing.T) {
	want := map[string][]string{
		"identity/sign-in": {
			"145651eeb46813c351e41946312a545b0eb78aa66a90294fb1e776294739e24b",
			"03af6c5be503a3db9fbf1acf86d3e2c892ab0fbf876e677c59c3ca7b7e875e17",
			"14e5bab4d207b39dbb5250b94d45ca7aa1e619e55785cf0c33914a3044c8577b",
			"c344f033c6714bf0b5c96e3248479ef741c113efd40b860462e4d3c2309a2283",
			"e5881ceac3323f0fed5396bc537296021f088e31f734d3efac479617fe676dec",
			"2db4c023f8873ea95eedfec2b7d19a39b5c2d801756bc8ccd5799a69fa0cf723",
			"977f66bcc9923e9dceedee83b0635a449b0f2607ff55853a81998894ded0a1c6",
			"be90b010d24cd81c62dce3a37582604b7fc4ceced3b61117862f28462c6f4a7f",
		},
		"identity/add-passkey": {
			"767da10df5b2460ff7cb53cc8df4dc416779b6a63837d16b440b2f7bbd9c7407",
			"e717f4c03cee36a3867117dcf90f04d8d7a5ee8aa4b424ac4a961d247f3bfa8d",
			"a57243fdc693ee23ce6f14ab4f58cb06c3b469bad057973dda155b310aba5377",
			"90c5b0ca3825122bb22d7889dbf91ef659668df160f9af1fddd248e212dcab05",
			"c68a008377226e77f8481f910ebecc6b05671fa7fe12956540a757499d88f5df",
			"a0b7f460e4ebc6a1629ce69334f7926c99485f569c6af889341601e0e983fffe",
			"b1affc9bd429330c86d6c973844252445cd07fcc64f41c8352b12d26a57ca141",
			"d979b0819b09e3f76d4327ca3f7e13eeb4e3fba1ad3a7af1f5dd184c55628bc3",
		},
		"identity/signed-out": {
			"0dde24179fa47126daec66aeb8b163608a81d6e1a1fb70dc05808eb0b2c13ab8",
			"eb8287fcde2f0d0ea99a4d47421276082cdcab61210d8db854f76123213a77ef",
			"2bad94b0d9aefb19ff51a0aec86625943d730266f9db9afda58fa96c60829780",
			"9652f4dc9a0c8cee6842237b673930c456760e1c2a1ad0e0b3c6c4e71c4e441a",
			"f6b3362371d29c8f533c0363d7fa021cb3ec8d9704a129fc83a9886476b6245b",
			"f656346d32f12961afe7729bba8c6647bc354e53940c89c2b7cc950f194a4d15",
			"16d0fc9e52bcaaed990a51ef5f2e27ccd12717d9198b8e74a28db571f9ae0328",
			"e68f62e02eb7509954a069ed0732493a282d619186520d92ab536ea4a34ee35d",
		},
	}
	for name, ids := range want {
		var got []string
		for _, m := range generate.Starters(shapeOf(t, name)) {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, ids) {
			t.Errorf("%s: starter ids\n%v\nwant\n%v", name, got, ids)
		}
	}
}
