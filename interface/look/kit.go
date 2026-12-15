package look

import "fmt"

// Mode is a brand kit's four colours for light or for dark, each "#RRGGBB",
// and what the kit suggests beyond them. Check judges the four only. Derive
// takes the suggested accent ink only when it keeps its floor, and otherwise
// works the ink out from the accent. A suggested colour for series is taken
// as it is when it holds 3 to 1 on the four surfaces, and otherwise is moved
// toward the text until it does. The first is series1; a later one too near
// a colour taken, the text or lineStrong waits behind the colours worked out
// from the accent.
type Mode struct {
	Background string   `json:"background"`
	Text       string   `json:"text"`
	Accent     string   `json:"accent"`
	OnAccent   string   `json:"onAccent"`
	AccentText string   `json:"accentText,omitempty"` // the accent as ink
	Series     []string `json:"series,omitempty"`     // for series; one that breaks the floor moves toward the text
}

// Kit is a brand kit's colours.
type Kit struct {
	Light Mode `json:"light"`
	Dark  Mode `json:"dark"`
}

// Neutral is the kit a brand starts with.
func Neutral() Kit {
	return Kit{
		Light: Mode{Background: "#FFFFFF", Text: "#171717", Accent: "#404040", OnAccent: "#FFFFFF"},
		Dark:  Mode{Background: "#171717", Text: "#F5F5F5", Accent: "#D4D4D4", OnAccent: "#171717"},
	}
}

// Check holds a kit to the rule the branding app holds it to, written again
// here because an interface imports no app: per mode, four #RRGGBB colours;
// in light the background lighter than the text, in dark darker; text on the
// background at least 4.5; onAccent on the accent at least 4.5.
func (k Kit) Check() error {
	if err := k.Light.check("light", false); err != nil {
		return err
	}
	return k.Dark.check("dark", true)
}

func (m Mode) check(name string, dark bool) error {
	colours := [...]struct{ key, value string }{
		{"background", m.Background}, {"text", m.Text}, {"accent", m.Accent}, {"onAccent", m.OnAccent},
	}
	var lum [len(colours)]float64
	for i, c := range colours {
		rgb, ok := parse(c.value)
		if !ok {
			return fmt.Errorf("%s %s %q is not #RRGGBB", name, c.key, c.value)
		}
		lum[i] = luminance(rgb)
	}
	if (lum[0] > lum[1]) == dark {
		if dark {
			return fmt.Errorf("dark background %s is not darker than its text %s", m.Background, m.Text)
		}
		return fmt.Errorf("light background %s is not lighter than its text %s", m.Background, m.Text)
	}
	if c := ratio(lum[0], lum[1]); c < 4.5 {
		return fmt.Errorf("%s text on the background is %.2f, below 4.5", name, c)
	}
	if c := ratio(lum[2], lum[3]); c < 4.5 {
		return fmt.Errorf("%s onAccent on the accent is %.2f, below 4.5", name, c)
	}
	return nil
}
