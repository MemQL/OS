package look

import (
	"fmt"
	"testing"

	builtin "github.com/MemQL/OS/branding/kits"
)

// namedKits are the kits a screen is known to wear: the seven built-in ones,
// the neutral one, a kit whose accent is white, and one whose accent is
// light with a dark ink on it.
func namedKits(t *testing.T) map[string]Kit {
	t.Helper()
	mode := func(m builtin.Mode) Mode {
		return Mode{Background: m.Background, Text: m.Text, Accent: m.Accent, OnAccent: m.OnAccent, AccentText: m.AccentText, Series: m.Series}
	}
	out := map[string]Kit{
		"neutral": Neutral(),
		"white accent": {
			Light: Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#FFFFFF", OnAccent: "#171717"},
			Dark:  Mode{Background: "#171717", Text: "#F5F5F5", Accent: "#FFFFFF", OnAccent: "#171717"},
		},
		"light accent, dark ink": {
			Light: Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#C6F432", OnAccent: "#171717"},
			Dark:  Mode{Background: "#101408", Text: "#EEF5DC", Accent: "#D4FF4F", OnAccent: "#141A05"},
		},
	}
	for _, k := range builtin.Builtin() {
		out[k.ID] = Kit{Light: mode(k.Light), Dark: mode(k.Dark)}
	}
	for name, k := range out {
		if err := k.Check(); err != nil {
			t.Fatalf("kit %s fails its check: %v", name, err)
		}
	}
	return out
}

// TestTheBrandsAreaIsTheAccentInLightAndADeepTintInDark holds the brand's
// large area to its rule for every look and every named kit: onBrand holds
// 4.5 on it in both modes; in light it is the accent, with onAccent; in dark
// it stays dark (a relative luminance of at most 0.18), is not the page, and
// carries the kit's text.
func TestTheBrandsAreaIsTheAccentInLightAndADeepTintInDark(t *testing.T) {
	looks := Looks()
	for name, k := range namedKits(t) {
		for _, l := range looks {
			for _, dark := range []bool{false, true} {
				m := k.Light
				if dark {
					m = k.Dark
				}
				where := fmt.Sprintf("%s, %s, dark=%v", name, l.ID, dark)
				p := Derive(l, m, dark)
				if c := Contrast(p.OnBrand, p.Brand); c < 4.5 {
					t.Errorf("%s: onBrand %s on brand %s is %.3f, below 4.5", where, p.OnBrand, p.Brand, c)
				}
				if !dark {
					if p.Brand != p.Accent || p.OnBrand != p.OnAccent {
						t.Errorf("%s: brand %s with %s, want the accent %s with %s", where, p.Brand, p.OnBrand, p.Accent, p.OnAccent)
					}
					continue
				}
				rgb, ok := parse(p.Brand)
				if !ok {
					t.Fatalf("%s: brand %q is not #RRGGBB", where, p.Brand)
				}
				if lum := luminance(rgb); lum > 0.18 {
					t.Errorf("%s: brand %s has a luminance of %.3f, above 0.18", where, p.Brand, lum)
				}
				if p.Brand == p.Background {
					t.Errorf("%s: brand %s is the background", where, p.Brand)
				}
				if p.OnBrand != p.Text {
					t.Errorf("%s: onBrand %s, want the text %s", where, p.OnBrand, p.Text)
				}
			}
		}
	}
}

// TestTheDarkBrandIsTheBackgroundMovedTowardTheAccent holds one dark brand
// still: Evergreen's background #0A1210 moved toward its accent #52DCAC by
// 0.32, with its text #E7EFE9 holding 4.5 on it at once.
func TestTheDarkBrandIsTheBackgroundMovedTowardTheAccent(t *testing.T) {
	k := namedKits(t)["evergreen"]
	l, _ := ByID("quiet")
	p := Derive(l, k.Dark, true)
	if want := mix("#0A1210", "#52DCAC", 0.32); p.Brand != want {
		t.Errorf("evergreen dark brand %s, want %s", p.Brand, want)
	}
}
