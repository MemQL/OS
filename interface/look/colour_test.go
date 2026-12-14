package look_test

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"testing"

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
	at("text", p.Text, 4.5, p.Surface)
	at("textQuiet", p.TextQuiet, 4.5, p.Background, p.Surface)
	at("problem", p.Problem, 4.5, p.Background, p.Surface)
	at("success", p.Success, 4.5, p.Background, p.Surface)
	at("lineStrong", p.LineStrong, 3, p.Background, p.Surface)
	at("focus", p.Focus, 3, p.Background, p.Surface)
	at("accentEdge", p.AccentEdge, 3, p.Background, p.Surface)
	at("onAccent", p.OnAccent, 4.5, p.Accent)
	for name, c := range map[string]string{
		"background": p.Background, "surface": p.Surface, "text": p.Text, "textQuiet": p.TextQuiet,
		"line": p.Line, "lineStrong": p.LineStrong, "accent": p.Accent, "accentEdge": p.AccentEdge,
		"onAccent": p.OnAccent, "focus": p.Focus, "problem": p.Problem, "success": p.Success,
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

func TestDeriveKeepsEveryFloor(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		k := look.Kit{Light: passingMode(r, false), Dark: passingMode(r, true)}
		if err := k.Check(); err != nil {
			t.Fatalf("kit %+v: %v", k, err)
		}
		for _, l := range look.Looks() {
			checkFloors(t, fmt.Sprintf("%s light %+v", l.ID, k.Light), look.Derive(l, k.Light, false))
			checkFloors(t, fmt.Sprintf("%s dark %+v", l.ID, k.Dark), look.Derive(l, k.Dark, true))
		}
		if t.Failed() {
			return
		}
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

func TestDeriveIsStable(t *testing.T) {
	got := look.Derive(quiet(t), look.Neutral().Light, false)
	want := look.Palette{
		Background: "#FFFFFF", Surface: "#F8F8F8", Text: "#171717", TextQuiet: "#6F6F6F",
		Line: "#E3E3E3", LineStrong: "#8D8D8D", Accent: "#404040", AccentEdge: "#404040",
		OnAccent: "#FFFFFF", Focus: "#404040", Problem: "#B42318", Success: "#067647",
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
		for _, bg := range []string{p.Background, p.Surface} {
			if c := look.Contrast(p.AccentEdge, bg); c < 3 {
				t.Errorf("%s: accentEdge %s on %s is %.3f", l.ID, p.AccentEdge, bg, c)
			}
			if c := look.Contrast(p.Focus, bg); c < 3 {
				t.Errorf("%s: focus %s on %s is %.3f", l.ID, p.Focus, bg, c)
			}
		}
	}
}
