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

// listShape is a shape with a collection and a step's actions, as a screen
// that lists things has.
var listShape = screen.Shape{
	Screen: "test/list",
	Roles: []screen.Role{screen.RoleBrand, screen.RoleTitle, screen.RoleLead, screen.RoleNotices,
		screen.RoleFields, screen.RoleActions, screen.RoleCollection},
	Hash: "list",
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
		if w := m.Arrangement.Options.Width; w != "wide" {
			t.Errorf("%s: width %q, want wide", name, w)
		}
	}
}

// TestStartersWithoutAListAreUnchanged holds the starters of the sign-in
// screens to the ids they had before starters were made for a list.
func TestStartersWithoutAListAreUnchanged(t *testing.T) {
	want := map[string][]string{
		"identity/sign-in": {
			"11af5cddb7c72e8a1282a0f7799678378fd0b2446941512e609e956f88a420f4",
			"aa9fbd5f8bbad7462ca1cca5d74e324f2e66755fdc11ac090944d36114fb088c",
			"43fab9eeedb4a7816ffe93f63ee2eda95a77d686803d1c6a1c3def1513856ef5",
			"1b8a7d7ed86c049c834e795cb554d25772fec3bcf26b76421d649c1fe4e69b38",
			"cc5284986e30abac6d6aa74a9aee11161c342851cd8430217f483013ab723a3e",
			"09fdb0c4cf5da44d2bad9a7da940ac3755d206b8d2617200b8df267f4f0fdd07",
			"e0f740cb3f1100c0df0a2654e304c4d4c54caebd7ce8cb75c9a2206dec211c88",
			"ed98a68c5296aebac88e7182abd346c24777c651f16e46301aa5b579fceea4b2",
		},
		"identity/add-passkey": {
			"eaf8aead68a3ca715bd32e680aacd1f0e0a33e676fc6048e303746014491c819",
			"c68a45529780354172ce0a2a2af6cb4619d6e99ec9fad980c3b846e6425b756d",
			"c87256502064cc51902ae1dd8c965be1b5177b76981f393b943abe07f459ff62",
			"16029aee50fdf654d512b4e483669570181a2cb7b6c0ea566b522d2d39fa7570",
			"2f61445c379c9fdbfda3834aa0cbd9434c2c1a0ea86b3ced46d9d103b3966a9d",
			"1345f553241a8b351ecfd190d95b5ca8eccc11c218373b9bf913bd3d65775eb5",
			"a65539d73e13375939b9a0fa744c587c87616c7ac04e66911a404d3bc61a10a9",
			"7d8f01e11f241de229bfb9a51ac3e6be97bac1eb4dd9339cd80afb2837d70c5b",
		},
		"identity/signed-out": {
			"932a207be7be4233247a8e140c861e76155168380f739213978612e42341d4a7",
			"34a3a24a64d73d9c7954904c48be7261bc7e19b32245d02abe98dfaec469fe1b",
			"1e3c994f1a8e15aaba3a828b582085180ae46f0cbe7b8c92a77e634b83649a99",
			"2dab369012fa1095e06fd39e8214096254f4d2f098b2b6d447c1a1b1a5854b64",
			"100b4e0c9374734161744ece75b32a377687a7adf2587b81f6af27621b1eb89b",
			"6fc1c02228713303f61fc411aa1f3fb09ce64499baeed809cd1f8b93823ba8b4",
			"de989cb2cdcf569302c0abcb1da8f18aa1e102ec79ff5db1aab9a05bec9f5f7f",
			"e0434ccf1bb8d4dc2b105b033a5f1bda9c1ed6ea147ea63a970021c7d9632ef0",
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
