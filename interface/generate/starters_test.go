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

// savedStarterIDs are the ids of the catalogue's starters before the six
// pieces' options joined, by screen, in the order the starters are made. A
// choice, a vote or a person's own choice saved then names a starter by one
// of them.
var savedStarterIDs = map[string][]string{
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
	"os/home": {
		"fdaa25021041ce68abcac220a5d93e70701bfec3bfe1251cc67197124df68ea2",
		"ddc0c09d84a301bc47ad051263c1b2fa787c80b34e267a7d4862162d872c73bf",
		"cb3d2cccd6d71bb21b147bfc13d87dd6dfe5ca02a1649d5ad04414d95ce94666",
		"0604f1a8125beccee5d617b7531dc4044c94502e98ea8e0f8e9ccca059de795d",
		"a19e9f64f0832153b63263b1f2b84933d0b7ad31e0efa1136ffdf6b522a44add",
		"236b4026e369609b7a325d897397367411c5ee3c160e22ef4dc640b311e838d7",
		"7a76cdb18b770926a1cbbeec1e9ec70ab4e0e6258e562afa4b392613e1beab50",
		"37ab63e93f8d1644682a5a54554644dc3aca03995b58def62b0a9919a90d3924",
	},
	"os/look": {
		"b602887956be171a745ee600efbf6e45b1c67d1079fe8e74248d453ee07aa47a",
		"97f5bf1a11386f874129ce940b25dff22725ea2876312900ae802c0477936033",
		"2a41ca550a3d321b2f6b407a347aa409b9bc0b7fde03c3f1a1b273348ac3545b",
		"6f1bcab8b14624407e3a864a4c22f3934c6f062b17fb95550aefabe603aa79e1",
		"5c9eb105e54658e7673adf6992c4b24d37d78a391ce44d405bbc5f80e6665188",
		"89bc79e77dd0370dbaa40da92fcaa080ee3b1b5eade819321a4c908995de48a5",
		"df18c9b65c49c0e4086440bfb36356c3324454df4077194b678d0c56c4e31a47",
		"3fe91b58fe8e8217c953758eecc761cc0eeecb5a76662c5df0c561fb5d940c0a",
	},
	"os/sandbox": {
		"eb1a1c7effd25823f6e7f91cb68657e405b64a58dc03f48218cb91a152013b50",
		"47fff273b572e638612c5c597b9beeb1463b97f3380e704e886806e6dc1a9426",
		"3384115e69eaccfd0b928b165b59276c8ca4c2189e788895173ef382a945207a",
		"cfe66f93b6f0720193eede899aef4308402c32a8fdea7f565cb7f537b25e306d",
		"f645ee777beca7fd2788f447d244f087e0606942e5c40b80ae9849a7ceef1ab2",
		"99e8b96f41c414296c19aa25e13a89d2010d8efbc3914f6c1302ca426368022a",
		"aab6a4e1db61e661abf78faa830f678bcfce8c11471caf1189333905a0d8e918",
		"92f09ef0ab0d43307573a5b20b9600b070151a4e7d75211026159cd8df38a306",
	},
	"os/screens": {
		"2eada0884819ca2d96917731db68486bc18257861338b459dcc7f9c26eeee97c",
		"13ae9f0bd88eff3c9bf1b9b9f5f4ee65a33bac4257903a10f1fbbf42e26c7c2f",
		"8721eaf8d6577f65648f460e1ab41c7db06ce242af6e15e764d958eefdc5ff3c",
		"b63398e19dc2abd7db772c8166d22b5dc827e566d330d699de959af05614545e",
		"e14722bd03257197523e644e1a0b1ff2ada414fa7334945b941efe45d0fbe8b7",
		"a135066aa4b2120b495cfa874d9be795f63a16f9a2c130de54632273f325618b",
		"57b5015d969f9c98ed7018490b042b921b7eafd4dc679b144a96d9db35cea294",
		"f5a770d0a349fa8038ae30df277d9ed0fc55888f254a5506235ea3e12f137e37",
	},
}

// No starter of the catalogue places a piece, so each keeps the id it was
// saved under.
func TestEveryStarterOfTheCatalogueKeepsItsSavedID(t *testing.T) {
	for name, ids := range savedStarterIDs {
		e, ok := catalogue.Screen(name)
		if !ok {
			t.Errorf("no screen %s in the catalogue", name)
			continue
		}
		var got []string
		for _, m := range generate.Starters(e.Contents.Shape()) {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, ids) {
			t.Errorf("%s: starter ids\n%v\nwant the saved\n%v", name, got, ids)
		}
	}
}
