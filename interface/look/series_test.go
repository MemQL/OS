package look

import (
	"math"
	"strings"
	"testing"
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
