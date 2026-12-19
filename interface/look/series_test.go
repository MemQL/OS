package look

import (
	"fmt"
	"math"
	"strings"
	"testing"

	builtin "github.com/MemQL/OS/branding/kits"
)

// TestOklchOfKnownColours holds the conversion to known values: white is a
// lightness of 1 with no chroma, black a lightness of 0, and pure red a
// lightness of 0.628 with a chroma of 0.258 at a hue of 29.23 degrees. Each
// comes back to where it started.
func TestOklchOfKnownColours(t *testing.T) {
	for _, c := range []struct {
		hex     string
		L, C, h float64
	}{
		{"#FFFFFF", 1, 0, 0},
		{"#000000", 0, 0, 0},
		{"#FF0000", 0.627955, 0.257683, 29.2339},
	} {
		rgb, _ := parse(c.hex)
		L, C, h := toOklch(rgb)
		if math.Abs(L-c.L) > 1e-4 || math.Abs(C-c.C) > 1e-4 || math.Abs(h-c.h) > 1e-2 {
			t.Errorf("%s: oklch(%.6f %.6f %.4f), want oklch(%.6f %.6f %.4f)", c.hex, L, C, h, c.L, c.C, c.h)
		}
		if back := fromOklch(L, C, h); back != rgb {
			t.Errorf("%s: back as #%X", c.hex, back[:])
		}
	}
}

// TestOklchRoundTrips takes colours across the sRGB cube to OKLCH and back:
// each channel comes back within one step of where it started.
func TestOklchRoundTrips(t *testing.T) {
	for r := 0; r < 256; r += 5 {
		for g := 0; g < 256; g += 5 {
			for b := 0; b < 256; b += 5 {
				rgb := [3]byte{byte(r), byte(g), byte(b)}
				back := fromOklch(toOklch(rgb))
				for i := range rgb {
					if d := int(back[i]) - int(rgb[i]); d < -1 || d > 1 {
						t.Fatalf("#%X came back as #%X", rgb[:], back[:])
					}
				}
			}
		}
	}
}

// TestFromOklchLowersTheChromaUntilTheColourFits asks for a chroma no sRGB
// colour has at that lightness and hue: the colour that comes back keeps the
// lightness and the hue, with the most chroma that fits, so one channel is at
// an end of its range.
func TestFromOklchLowersTheChromaUntilTheColourFits(t *testing.T) {
	for _, h := range []float64{20, 140, 200, 267, 330} {
		rgb := fromOklch(0.7, 0.4, h)
		L, C, hue := toOklch(rgb)
		if math.Abs(L-0.7) > 0.01 || math.Abs(hue-h) > 2 || C >= 0.4 {
			t.Errorf("hue %v: #%X is oklch(%.3f %.3f %.1f), want a lightness of 0.7 at that hue, with less chroma", h, rgb[:], L, C, hue)
		}
		if lo, hi := min(rgb[0], rgb[1], rgb[2]), max(rgb[0], rgb[1], rgb[2]); lo > 1 && hi < 254 {
			t.Errorf("hue %v: #%X has room for more chroma", h, rgb[:])
		}
	}
}

// TestTheBuiltInKitsSeriesBeginWithTheirFirstSuggestion holds series1 of
// every built-in kit, in every look and both modes, to the kit's first
// suggested colour when that keeps 3 to 1 on the four surfaces, and to
// another colour when it does not.
func TestTheBuiltInKitsSeriesBeginWithTheirFirstSuggestion(t *testing.T) {
	taken := 0
	for name, k := range namedKits(t) {
		for _, dark := range []bool{false, true} {
			m := k.Light
			if dark {
				m = k.Dark
			}
			if len(m.Series) == 0 {
				continue
			}
			first := strings.ToUpper(m.Series[0])
			for _, l := range Looks() {
				p := Derive(l, m, dark)
				holds := true
				for _, s := range []string{p.Background, p.Surface, p.Sunken, p.Wash} {
					holds = holds && Contrast(first, s) >= 3
				}
				switch {
				case holds && p.Series1 != first:
					t.Errorf("%s %s dark=%v: series1 %s, want the first suggestion %s", name, l.ID, dark, p.Series1, first)
				case !holds && p.Series1 == first:
					t.Errorf("%s %s dark=%v: series1 is the first suggestion %s, which breaks the floor", name, l.ID, dark, first)
				case holds:
					taken++
				}
			}
		}
	}
	if taken == 0 {
		t.Error("no built-in kit's first suggestion was taken")
	}
}

// apart is the Oklab distance between two "#RRGGBB" colours.
func apart(t *testing.T, a, b string) float64 {
	t.Helper()
	ca, okA := parse(a)
	cb, okB := parse(b)
	if !okA || !okB {
		t.Fatalf("%q or %q is not #RRGGBB", a, b)
	}
	return distance(toOklab(ca), toOklab(cb))
}

// TestTheEightOfTheBuiltInKitsAreApart holds the rule that keeps the eight
// apart: for each of the eight built-in kits, in every look and both modes,
// every two of the eight are at least seriesApart apart in Oklab.
func TestTheEightOfTheBuiltInKitsAreApart(t *testing.T) {
	// 0.05 is the least distance the design holds the eight to; a smaller
	// seriesApart would let this test pass with the eight too close.
	if seriesApart < 0.05 {
		t.Fatalf("seriesApart %v, want at least 0.05", seriesApart)
	}
	kits := builtin.Builtin()
	if len(kits) != 8 {
		t.Fatalf("%d built-in kits, want 8", len(kits))
	}
	for _, k := range kits {
		for _, l := range Looks() {
			for _, dark := range []bool{false, true} {
				m := Mode{Background: k.Light.Background, Text: k.Light.Text, Accent: k.Light.Accent, OnAccent: k.Light.OnAccent, AccentText: k.Light.AccentText, Series: k.Light.Series}
				if dark {
					m = Mode{Background: k.Dark.Background, Text: k.Dark.Text, Accent: k.Dark.Accent, OnAccent: k.Dark.OnAccent, AccentText: k.Dark.AccentText, Series: k.Dark.Series}
				}
				p := Derive(l, m, dark)
				eight := [8]string{p.Series1, p.Series2, p.Series3, p.Series4, p.Series5, p.Series6, p.Series7, p.Series8}
				for i, c := range eight {
					for j, d := range eight[:i] {
						if x := apart(t, c, d); x < seriesApart {
							t.Errorf("%s %s dark=%v: series%d %s and series%d %s are %.3f apart, under %v", k.ID, l.ID, dark, j+1, d, i+1, c, x, seriesApart)
						}
					}
				}
			}
		}
	}
}

// TestASuggestionTooCloseToAnEarlierOneWaitsBehindTheTurns: a second
// suggestion within seriesApart of the first is not series2; the accent and
// the turns come before it, and with them the eight are full without it. One
// just farther than seriesApart is taken in its place.
func TestASuggestionTooCloseToAnEarlierOneWaitsBehindTheTurns(t *testing.T) {
	m := Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#0B5CAD", OnAccent: "#FFFFFF"}
	quiet, _ := ByID("quiet")
	const first, close, far = "#5B780C", "#5E7A10", "#2A52D8"
	if x := apart(t, first, close); x >= seriesApart {
		t.Fatalf("%s and %s are %.3f apart, not within %v", first, close, x, seriesApart)
	}
	m.Series = []string{first, close}
	p := Derive(quiet, m, false)
	eight := [8]string{p.Series1, p.Series2, p.Series3, p.Series4, p.Series5, p.Series6, p.Series7, p.Series8}
	if p.Series1 != first || p.Series2 != m.Accent {
		t.Errorf("series1 %s and series2 %s, want the first suggestion %s and then the accent %s", p.Series1, p.Series2, first, m.Accent)
	}
	for i, c := range eight {
		if c == close {
			t.Errorf("series%d is %s, the suggestion within %v of %s, before the turns ran out", i+1, c, seriesApart, first)
		}
	}
	m.Series = []string{first, far}
	if p := Derive(quiet, m, false); p.Series2 != far {
		t.Errorf("series2 %s, want the second suggestion %s, %.3f from the first", p.Series2, far, apart(t, first, far))
	}
}

// TestNoSeriesSitsOnTheTextOrLineStrong: with a grey accent, which is near
// lineStrong, and an accent near the text (near-black in light, near-white in
// dark), no colour of the eight is within seriesApart of the text or of
// lineStrong, the dashed line of the period before, in any look or mode, and
// the eight are still eight.
func TestNoSeriesSitsOnTheTextOrLineStrong(t *testing.T) {
	kits := map[string]Kit{
		"grey": {
			Light: Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#808080", OnAccent: "#000000"},
			Dark:  Mode{Background: "#171717", Text: "#F5F5F5", Accent: "#808080", OnAccent: "#000000"},
		},
		"near the text": {
			Light: Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#111111", OnAccent: "#FFFFFF"},
			Dark:  Mode{Background: "#171717", Text: "#F5F5F5", Accent: "#F0F0F0", OnAccent: "#171717"},
		},
	}
	nearSome := false
	for name, k := range kits {
		if err := k.Check(); err != nil {
			t.Fatalf("the %s kit fails its check: %v", name, err)
		}
		for _, l := range Looks() {
			for _, dark := range []bool{false, true} {
				m := k.Light
				if dark {
					m = k.Dark
				}
				p := Derive(l, m, dark)
				where := fmt.Sprintf("%s %s dark=%v", name, l.ID, dark)
				nearSome = nearSome || apart(t, m.Accent, p.Text) < seriesApart || apart(t, m.Accent, p.LineStrong) < seriesApart
				eight := [8]string{p.Series1, p.Series2, p.Series3, p.Series4, p.Series5, p.Series6, p.Series7, p.Series8}
				for i, c := range eight {
					for _, own := range [][2]string{{"text", p.Text}, {"lineStrong", p.LineStrong}} {
						if x := apart(t, c, own[1]); x < seriesApart {
							t.Errorf("%s: series%d %s is %.3f from the %s %s", where, i+1, c, x, own[0], own[1])
						}
					}
					for j, d := range eight[:i] {
						if c == d {
							t.Errorf("%s: series%d and series%d are both %s", where, j+1, i+1, c)
						}
					}
				}
			}
		}
	}
	if !nearSome {
		t.Error("no accent was near the text or lineStrong: the case is not tested")
	}
}

// TestTheNeutralKitsSeriesStartFromItsAccent: the neutral kit suggests no
// colour, so series1 is its accent #404040, which holds 3 to 1 as it is, in
// every look where the accent is not within seriesApart of the text or
// lineStrong; where it is, the accent waits and series1 is another colour.
func TestTheNeutralKitsSeriesStartFromItsAccent(t *testing.T) {
	const accent = "#404040"
	took, waited := 0, 0
	for _, l := range Looks() {
		p := Derive(l, Neutral().Light, false)
		waits := apart(t, accent, p.Text) < seriesApart || apart(t, accent, p.LineStrong) < seriesApart
		switch {
		case !waits && p.Series1 != accent:
			t.Errorf("%s: series1 %s, want the accent %s", l.ID, p.Series1, accent)
		case waits && p.Series1 == accent:
			t.Errorf("%s: series1 is the accent %s, within %v of the text %s or lineStrong %s", l.ID, accent, seriesApart, p.Text, p.LineStrong)
		case waits:
			waited++
		default:
			took++
		}
	}
	if took == 0 {
		t.Error("the accent was series1 in no look")
	}
	t.Logf("the accent is series1 in %d looks and waits in %d", took, waited)
}
