package preview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

// NamedKit is a brand kit the gallery offers: its name in the gallery, the
// brand a screen shows, and its colours.
type NamedKit struct {
	Name  string     `json:"name"`
	Brand view.Brand `json:"brand"`
	Kit   look.Kit   `json:"kit"`
}

// SampleKits returns the three kits the gallery always offers: Neutral,
// Harbor and Ember. None has a mark.
func SampleKits() []NamedKit {
	mode := func(background, text, accent, onAccent string) look.Mode {
		return look.Mode{Background: background, Text: text, Accent: accent, OnAccent: onAccent}
	}
	return []NamedKit{
		{Name: "Neutral", Brand: view.Brand{Name: "Example"}, Kit: look.Neutral()},
		{Name: "Harbor", Brand: view.Brand{Name: "Harbor"}, Kit: look.Kit{
			Light: mode("#F7F9FC", "#101828", "#1D4ED8", "#FFFFFF"),
			Dark:  mode("#0B1220", "#E6EAF2", "#7AA2FF", "#0B1220"),
		}},
		{Name: "Ember", Brand: view.Brand{Name: "Ember"}, Kit: look.Kit{
			Light: mode("#FFF8F1", "#2A1708", "#C2410C", "#FFFFFF"),
			Dark:  mode("#1C1410", "#F6E9DD", "#FDBA74", "#2A1708"),
		}},
	}
}

// kitFile is a kit as a file holds it. The name is both the kit's name in the
// gallery and the brand's name.
type kitFile struct {
	Name  string    `json:"name"`
	Mark  string    `json:"mark,omitempty"`
	Light look.Mode `json:"light"`
	Dark  look.Mode `json:"dark"`
}

// ReadKit reads a kit from a JSON file of the form
// {"name", "mark", "light", "dark"}, where light and dark each hold
// background, text, accent and onAccent. A kit that fails Kit.Check, or whose
// brand a view may not carry, is refused with an error naming the file.
func ReadKit(path string) (NamedKit, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return NamedKit{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f kitFile
	if err := dec.Decode(&f); err != nil {
		return NamedKit{}, fmt.Errorf("kit %s: %w", path, err)
	}
	k := NamedKit{Name: f.Name, Brand: view.Brand{Name: f.Name, Mark: f.Mark}, Kit: look.Kit{Light: f.Light, Dark: f.Dark}}
	if err := k.Kit.Check(); err != nil {
		return NamedKit{}, fmt.Errorf("kit %s: %w", path, err)
	}
	if _, err := colours(k); err != nil {
		return NamedKit{}, fmt.Errorf("kit %s: %w", path, err)
	}
	return k, nil
}

// colours works out the kit's colours in each look, by look id. It assembles
// a view of the first screen for each, so a kit it accepts is one a view may
// carry.
func colours(k NamedKit) (map[string]view.Colours, error) {
	c := identity.Screens()[0]
	a := generate.Starters(c.Shape())[0].Arrangement
	out := map[string]view.Colours{}
	for _, l := range look.Looks() {
		v, err := view.Assemble(c, a, l, "normal", k.Brand, k.Kit, "plain", "")
		if err != nil {
			return nil, err
		}
		out[l.ID] = v.Colours
	}
	return out, nil
}
