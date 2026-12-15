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
			for _, name := range pieceOptions {
				if got, _ := m.Arrangement.Options.Get(name); got != firstValue(t, name) {
					t.Errorf("%s %s: %s %q, want %s", s.Screen, m.Origin.Choices["name"], name, got, firstValue(t, name))
				}
			}
		}
	}
}

// pieceOptions are the options of the six pieces, each named as its role is.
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

func firstValue(t testing.TB, name string) string {
	t.Helper()
	return optionValues(t, name)[0]
}

// pieceShapes are, for each piece, a shape with the piece alone and one with
// the piece beside a list and the actions of a step.
func pieceShapes() map[string][]screen.Shape {
	out := map[string][]screen.Shape{}
	for _, name := range pieceOptions {
		role := screen.Role(name)
		out[name] = []screen.Shape{
			{Screen: "test/" + name, Hash: name, Roles: []screen.Role{screen.RoleBrand, screen.RoleTitle, role}},
			{Screen: "test/" + name + "-list", Hash: name + "-list", Roles: []screen.Role{screen.RoleBrand, screen.RoleTitle,
				screen.RoleActions, screen.RoleCollection, role}},
		}
	}
	return out
}

// A screen with a piece has starters, each passing the checks, wide, with the
// piece's option at its first value and every other piece's at its own.
func TestStartersOfAScreenWithAPiece(t *testing.T) {
	for name, shapes := range pieceShapes() {
		for _, s := range shapes {
			made := generate.Starters(s)
			without := s
			without.Roles = slices.DeleteFunc(slices.Clone(s.Roles), func(r screen.Role) bool { return string(r) == name })
			want := names(generate.Starters(without))
			if len(want) < 6 {
				t.Fatalf("%v: %d starters without the piece, want at least 6: %v", without.Roles, len(want), want)
			}
			if got := names(made); !slices.Equal(got, want) {
				t.Fatalf("%v: starters %v, want the same as without the piece: %v", s.Roles, got, want)
			}
			checkMade(t, s, made)
			for _, m := range made {
				starter := m.Origin.Choices["name"]
				if w := m.Arrangement.Options.Width; w != "wide" {
					t.Errorf("%v %s: width %q, want wide", s.Roles, starter, w)
				}
				for _, other := range pieceOptions {
					if got, _ := m.Arrangement.Options.Get(other); got != firstValue(t, other) {
						t.Errorf("%v %s: %s %q, want %s", s.Roles, starter, other, got, firstValue(t, other))
					}
				}
				main := m.Arrangement.Regions[screen.RegionMain]
				if !slices.Contains(main, screen.Role(name)) {
					t.Errorf("%v %s: main %v does not hold %s", s.Roles, starter, main, name)
				}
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
// changed twice since, on purpose: when density left the options and
// collection joined them, and when the six pieces' options joined them.
func TestStartersWithoutAListAreUnchanged(t *testing.T) {
	want := map[string][]string{
		"identity/sign-in": {
			"8830299f2147441a3b82a2a971b349d8499fe87a511180e9998eb48ae947a185",
			"b4a51c2311d70b7499d6a8205ff3412a45b5e8f2c7082a946206d6ff0da6d876",
			"1321f2100cb2140bdcd9c3c7f27820815b4a991c0417f6fd948f67cbc6b43f2e",
			"cc496503c27aff69fc8b83e6928138caa82aa33135751ad9c1853c3d48b48326",
			"33f28da06f8d98023dc39457b036b27cbb72a9e9b150cce177d9e86b37b078b1",
			"94bb048e7b668da83da30c929a6b9e8f9e1c6740b23fba88055cdab35b63f21d",
			"a8715cc1eaaf27d7285cd355a0326ef0223f9202cf8434a478d01eb43792982b",
			"4fcd0f1bf61f71d4884e8f217b49dc67293bcaba4241c4e0edf52adb7888330e",
		},
		"identity/add-passkey": {
			"a48b48529c5f3f0f649e3312ef9545180419ea9691c7759ef26153b52c7b92c1",
			"e9aa9ab1b5a26aec0af3a021a011a4cfb4d03f9ad98eee88e86176d82e0f7999",
			"eeb78c0fdbd7cf97e2832c94a6b60dcf350871bbd1aec4e671ad2a3cf5189562",
			"7fc5c0456876e6d8b338c79b61d1e3ed0b1ecb4bb7c2c76cfa06fbaf9a1d8137",
			"7576144427fc11c6791f6244ad3ae20295f65c02e2f7de8faa7bc16dc7883f24",
			"6403e9dd2a15252f49fa5dc67f11d51ea883d6d8c65768a7e75277b6b6e2078e",
			"ddca956c74cd20909459348b6842e01ec9749956658693b5744a297563861272",
			"3140a82f8ebab2f22c005343490c98b1a2cdee0ca5724be9617f0375b3c83d17",
		},
		"identity/signed-out": {
			"1cd965aa0b47599ba07e6666fdadf668c7eb8310c593c5dc90bbaaf873aa1fd9",
			"003f0480b1fdc5aa53dc451fd2d470c7e75999c4c29805ea1d93234869be5a5b",
			"c24af83d0fc3daeb8c60c48f90b55b255c14bfc857209874ff5bf6ed26ef6eb8",
			"e9ee28bf8f4017481224e2b592f7eb9d6e54411ebe6f86bf3dfad7e655d245ec",
			"46f64d9639ba5e7c5e68e047ce94a0b039032aa6cd4fd098714b9286b4871ce8",
			"edbf7dc066d47b206a53a16da811d050b7081ceb167410f80e16aeb66f29a98f",
			"8ca2b1893aa18fecfb2300f1c90e8a9a668a4ee5928b30b309139406efe9a555",
			"ec50cd5e8f0c1ca083f84a03d065711a3f2e296764b00b8d4a6cba086366f8f2",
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
