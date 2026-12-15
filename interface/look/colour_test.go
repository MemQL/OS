package look_test

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/look"
)

func TestContrast(t *testing.T) {
	if got := look.Contrast("#FFFFFF", "#000000"); got != 21 {
		t.Errorf("white on black %v, want 21", got)
	}
	got := look.Contrast("#FFFFFF", "#171717")
	if got < 17.9 || got > 18.0 {
		t.Errorf("#FFFFFF and #171717 %v, want between 17.9 and 18.0", got)
	}
	if look.Contrast("#171717", "#FFFFFF") != got {
		t.Error("the order of the two changes the ratio")
	}
}

var hexColour = regexp.MustCompile(`^#[0-9A-F]{6}$`)

func randomColour(r *rand.Rand) string {
	return fmt.Sprintf("#%02X%02X%02X", r.IntN(256), r.IntN(256), r.IntN(256))
}

func randomMode(r *rand.Rand) look.Mode {
	return look.Mode{Background: randomColour(r), Text: randomColour(r), Accent: randomColour(r), OnAccent: randomColour(r)}
}

// checkFloors fails the test for every floor p does not keep.
func checkFloors(t *testing.T, where string, p look.Palette) {
	t.Helper()
	at := func(name, fg string, floor float64, bgs ...string) {
		for _, bg := range bgs {
			if c := look.Contrast(fg, bg); c < floor {
				t.Errorf("%s: %s %s on %s is %.3f, below %v", where, name, fg, bg, c, floor)
			}
		}
	}
	surfaces := []string{p.Background, p.Surface, p.Sunken, p.Wash}
	for _, ink := range [][2]string{
		{"text", p.Text}, {"textQuiet", p.TextQuiet}, {"accentText", p.AccentText},
		{"problem", p.Problem}, {"success", p.Success},
	} {
		at(ink[0], ink[1], 4.5, surfaces...)
	}
	for _, line := range [][2]string{{"lineStrong", p.LineStrong}, {"focus", p.Focus}, {"accentEdge", p.AccentEdge}} {
		at(line[0], line[1], 3, surfaces...)
	}
	at("onAccent", p.OnAccent, 4.5, p.Accent)
	at("onBrand", p.OnBrand, 4.5, p.Brand)
	for name, c := range map[string]string{
		"background": p.Background, "surface": p.Surface, "text": p.Text, "textQuiet": p.TextQuiet,
		"line": p.Line, "lineStrong": p.LineStrong, "accent": p.Accent, "accentEdge": p.AccentEdge,
		"onAccent": p.OnAccent, "focus": p.Focus, "problem": p.Problem, "success": p.Success,
		"sunken": p.Sunken, "wash": p.Wash, "accentText": p.AccentText, "shade": p.Shade,
		"brand": p.Brand, "onBrand": p.OnBrand,
	} {
		if !hexColour.MatchString(c) {
			t.Errorf("%s: %s %q is not #RRGGBB in upper case", where, name, c)
		}
	}
}

// passingMode draws modes until one passes Kit.Check in the given place, the
// other mode neutral. Few random kits pass whole, so each mode is drawn alone.
func passingMode(r *rand.Rand, dark bool) look.Mode {
	for {
		k, m := look.Neutral(), randomMode(r)
		if dark {
			k.Dark = m
		} else {
			k.Light = m
		}
		if k.Check() == nil {
			return m
		}
	}
}

// darkness is how far a colour is from black, by luminance: its contrast
// with black, which grows with its luminance.
func darkness(c string) float64 { return look.Contrast(c, "#000000") }

func TestDeriveKeepsEveryFloor(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	var taken, replaced int
	for i := range 2000 {
		k := look.Kit{Light: passingMode(r, false), Dark: passingMode(r, true)}
		if err := k.Check(); err != nil {
			t.Fatalf("kit %+v: %v", k, err)
		}
		// Half the kits suggest an accent ink, which Derive takes or replaces.
		if i%2 == 0 {
			k.Light.AccentText, k.Dark.AccentText = randomColour(r), randomColour(r)
		}
		for _, l := range look.Looks() {
			for _, dark := range []bool{false, true} {
				m, name := k.Light, "light"
				if dark {
					m, name = k.Dark, "dark"
				}
				where := fmt.Sprintf("%s %s %+v", l.ID, name, m)
				p := look.Derive(l, m, dark)
				checkFloors(t, where, p)
				// In dark every channel moves toward black. In light the sunken
				// moves toward the text channel by channel, which for a
				// coloured kit may round a hair lighter, so only dark is held
				// here; TestSunkenGoesIntoThePageInBothModes holds light.
				if dark && darkness(p.Sunken) > darkness(p.Background) {
					t.Errorf("%s: sunken %s is lighter than the background %s", where, p.Sunken, p.Background)
				}
				// The brand's area stays dark in dark: onBrand is the text and
				// holds 4.5 on it, so its luminance is at most 1.05/4.5 - 0.05,
				// under 0.20. (checkFloors holds onBrand on brand in both modes.)
				if lum := darkness(p.Brand)*0.05 - 0.05; dark && lum > 0.20 {
					t.Errorf("%s: brand %s has a luminance of %.3f in dark, above 0.20", where, p.Brand, lum)
				}
				if dark && p.OnBrand != p.Text {
					t.Errorf("%s: onBrand %s in dark, want the text %s", where, p.OnBrand, p.Text)
				}
				switch {
				case m.AccentText == "":
				case p.AccentText == m.AccentText:
					taken++
				default:
					replaced++
				}
			}
		}
		if t.Failed() {
			return
		}
	}
	if taken == 0 || replaced == 0 {
		t.Errorf("of the suggested inks, %d were taken and %d replaced; want some of each", taken, replaced)
	}
}

func TestSunkenGoesIntoThePageInBothModes(t *testing.T) {
	k := look.Neutral()
	for _, l := range look.Looks() {
		for _, dark := range []bool{false, true} {
			m := k.Light
			if dark {
				m = k.Dark
			}
			p := look.Derive(l, m, dark)
			if darkness(p.Sunken) >= darkness(p.Background) {
				t.Errorf("%s dark=%v: sunken %s is not darker than the background %s", l.ID, dark, p.Sunken, p.Background)
			}
		}
	}
	// In dark the well goes toward black by the look's sink: the neutral
	// dark background #171717 by 0.05 is #161616.
	if got := look.Derive(quiet(t), k.Dark, true).Sunken; got != "#161616" {
		t.Errorf("quiet dark sunken %s, want #161616", got)
	}
}

func TestDeriveKeepsTheKitsOwnColours(t *testing.T) {
	k := look.Neutral()
	for _, l := range look.Looks() {
		for _, dark := range []bool{false, true} {
			m := k.Light
			if dark {
				m = k.Dark
			}
			p := look.Derive(l, m, dark)
			if p.Background != m.Background || p.Text != m.Text || p.Accent != m.Accent || p.OnAccent != m.OnAccent {
				t.Errorf("%s dark=%v: %+v does not keep %+v", l.ID, dark, p, m)
			}
		}
	}
}

// TestDeriveIsStable holds one palette still. textQuiet and lineStrong are
// darker than before the wash, which their floors on it require.
func TestDeriveIsStable(t *testing.T) {
	got := look.Derive(quiet(t), look.Neutral().Light, false)
	want := look.Palette{
		Background: "#FFFFFF", Surface: "#F8F8F8", Text: "#171717", TextQuiet: "#666666",
		Line: "#E3E3E3", LineStrong: "#848484", Accent: "#404040", AccentEdge: "#404040",
		OnAccent: "#FFFFFF", Focus: "#404040", Problem: "#B42318", Success: "#067647",
		Sunken: "#F3F3F3", Wash: "#E8E8E8", AccentText: "#404040", Shade: "#171717",
		Brand: "#404040", OnBrand: "#FFFFFF",
	}
	if got != want {
		t.Errorf("Derive(quiet, Neutral().Light) =\n%#v\nwant\n%#v", got, want)
	}
}

func TestHardKits(t *testing.T) {
	m := look.Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#FFFFFF", OnAccent: "#171717"}
	for _, l := range look.Looks() {
		p := look.Derive(l, m, false)
		if p.AccentEdge == p.Accent {
			t.Errorf("%s: accentEdge is the accent, %s, the same as the background", l.ID, p.Accent)
		}
		for _, bg := range []string{p.Background, p.Surface, p.Sunken, p.Wash} {
			if c := look.Contrast(p.AccentEdge, bg); c < 3 {
				t.Errorf("%s: accentEdge %s on %s is %.3f", l.ID, p.AccentEdge, bg, c)
			}
			if c := look.Contrast(p.Focus, bg); c < 3 {
				t.Errorf("%s: focus %s on %s is %.3f", l.ID, p.Focus, bg, c)
			}
		}
	}
}

func TestDeriveReturnsForModesThatFailTheCheck(t *testing.T) {
	modes := map[string]look.Mode{
		"malformed text":         {Background: "#FFFFFF", Text: "nope", Accent: "#404040", OnAccent: "#FFFFFF"},
		"malformed background":   {Background: "nope", Text: "#171717", Accent: "#404040", OnAccent: "#FFFFFF"},
		"empty":                  {},
		"text equals background": {Background: "#808080", Text: "#808080", Accent: "#404040", OnAccent: "#FFFFFF"},
	}
	for name, m := range modes {
		t.Run(name, func(t *testing.T) {
			for _, l := range look.Looks() {
				for _, dark := range []bool{false, true} {
					done := make(chan struct{})
					go func() {
						defer close(done)
						look.Derive(l, m, dark)
					}()
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Fatalf("%s dark=%v: Derive did not return within one second", l.ID, dark)
					}
				}
			}
		})
	}
}

func TestDeriveWritesEveryColourInUpperCase(t *testing.T) {
	k := look.Kit{
		Light: look.Mode{Background: "#fafafa", Text: "#1a1a1a", Accent: "#0b5cad", OnAccent: "#ffffff"},
		Dark:  look.Mode{Background: "#1a1a1a", Text: "#fafafa", Accent: "#9ecbff", OnAccent: "#0a0a0a"},
	}
	if err := k.Check(); err != nil {
		t.Fatalf("the lower-case kit fails its check: %v", err)
	}
	for _, l := range look.Looks() {
		for _, dark := range []bool{false, true} {
			m := k.Light
			if dark {
				m = k.Dark
			}
			where := fmt.Sprintf("%s dark=%v", l.ID, dark)
			p := look.Derive(l, m, dark)
			checkFloors(t, where, p)
			own := [][2]string{{p.Background, m.Background}, {p.Text, m.Text}, {p.Accent, m.Accent}, {p.OnAccent, m.OnAccent}}
			for _, c := range own {
				if c[0] != strings.ToUpper(c[1]) {
					t.Errorf("%s: %s, want %s", where, c[0], strings.ToUpper(c[1]))
				}
			}
		}
	}
}

// lime is a light mode whose accent is a pale lime, which no ink may be on a
// light page.
var lime = look.Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#C6F432", OnAccent: "#171717"}

func TestAccentTextTakesTheKitsSuggestionWhenItKeepsTheFloors(t *testing.T) {
	m := lime
	m.AccentText = "#3d5c00"
	for _, l := range look.Looks() {
		p := look.Derive(l, m, false)
		if p.AccentText != "#3D5C00" {
			t.Errorf("%s: accentText %s, want the suggestion #3D5C00", l.ID, p.AccentText)
		}
		checkFloors(t, l.ID, p)
	}
}

func TestAccentTextReplacesASuggestionThatBreaksAFloor(t *testing.T) {
	cases := map[string]string{
		"a pale lime on a light page": "#D4FF4F",
		"not #RRGGBB":                 "#3D5",
		"a name":                      "olive",
		"none":                        "",
	}
	for name, suggestion := range cases {
		t.Run(name, func(t *testing.T) {
			m := lime
			m.AccentText = suggestion
			for _, l := range look.Looks() {
				p := look.Derive(l, m, false)
				// Replaced, the ink is the one worked out with no suggestion.
				if worked := look.Derive(l, lime, false).AccentText; suggestion != "" && p.AccentText != worked {
					t.Errorf("%s: accentText %s, want the worked-out %s", l.ID, p.AccentText, worked)
				}
				if p.AccentText == p.Accent {
					t.Errorf("%s: accentText is the pale accent %s", l.ID, p.Accent)
				}
				checkFloors(t, l.ID, p)
			}
		})
	}
	// Worked out, the accent ink is the accent moved toward the text: the
	// accent itself when it already holds 4.5.
	dark := look.Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#0B5CAD", OnAccent: "#FFFFFF"}
	if p := look.Derive(quiet(t), dark, false); p.AccentText != "#0B5CAD" {
		t.Errorf("accentText %s, want the accent #0B5CAD", p.AccentText)
	}
}

func TestShadeIsTheTextInLightAndBlackInDark(t *testing.T) {
	k := look.Kit{
		Light: look.Mode{Background: "#fafafa", Text: "#1a1a2e", Accent: "#0b5cad", OnAccent: "#ffffff"},
		Dark:  look.Mode{Background: "#1a1a2e", Text: "#fafafa", Accent: "#9ecbff", OnAccent: "#0a0a0a"},
	}
	for _, l := range look.Looks() {
		if got := look.Derive(l, k.Light, false).Shade; got != "#1A1A2E" {
			t.Errorf("%s light: shade %s, want #1A1A2E", l.ID, got)
		}
		if got := look.Derive(l, k.Dark, true).Shade; got != "#000000" {
			t.Errorf("%s dark: shade %s, want #000000", l.ID, got)
		}
	}
}

func TestKitSuggestionsLeaveTheCheckAlone(t *testing.T) {
	k := look.Neutral()
	k.Light.AccentText = "not a colour"
	k.Light.Series = []string{"#123456", "nope"}
	if err := k.Check(); err != nil {
		t.Fatalf("Check judged a suggestion: %v", err)
	}
}
