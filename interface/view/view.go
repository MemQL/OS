// Package view assembles one screen for a browser: its contents, one of its
// arrangements, a look's values, a brand and the colours worked out from the
// brand's kit, in one JSON document. It is the format Go hands to the page.
package view

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
)

// Format is the version of the view this package writes.
const Format = 1

// The ways to draw a view may name. Canvas comes in a later milestone.
var draws = []string{"plain"}

// Densities are the rooms a view may be drawn in, from the tightest.
var Densities = []string{"compact", "normal", "roomy"}

// maxBrandName is the most characters a brand's name may have.
const maxBrandName = 80

// Brand is what a screen shows of whom it belongs to.
type Brand struct {
	Name string `json:"name"`           // 1 to 80 characters
	Mark string `json:"mark,omitempty"` // an address on the page's own origin (it starts with "/"), or a "data:image/" address
}

// Colours are a look's palette for light and for dark, worked out from a kit.
type Colours struct {
	Light look.Palette `json:"light"`
	Dark  look.Palette `json:"dark"`
}

// LookValues are a look without how its colours are worked out, which never
// goes to a browser.
type LookValues struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Family     string          `json:"family"`
	Skin       bool            `json:"skin"`
	Type       look.Type       `json:"type"`
	BrandSizes look.BrandSizes `json:"brandSizes"`
	Space      []int           `json:"space"`
	Shape      look.Shape      `json:"shape"`
	Control    look.Control    `json:"control"`
	Motion     look.Motion     `json:"motion"`
}

// View is one screen, ready for a browser to draw.
type View struct {
	Format      int                `json:"format"`
	Screen      string             `json:"screen"`
	Version     string             `json:"version"` // the arrangement's ID
	Contents    screen.Contents    `json:"contents"`
	Arrangement screen.Arrangement `json:"arrangement"`
	Look        LookValues         `json:"look"`
	Density     string             `json:"density"` // the room: one of Densities
	Brand       Brand              `json:"brand"`
	Colours     Colours            `json:"colours"`
	Draw        string             `json:"draw"` // "plain"
}

// Values returns the look's values a browser needs. They share the look's
// maps and slices.
func Values(l look.Look) LookValues {
	return LookValues{
		ID:         l.ID,
		Name:       l.Name,
		Family:     l.Family,
		Skin:       l.Skin,
		Type:       l.Type,
		BrandSizes: l.BrandSizes,
		Space:      l.Space,
		Shape:      l.Shape,
		Control:    l.Control,
		Motion:     l.Motion,
	}
}

// Assemble puts one screen together for a browser, in the room density. It
// refuses contents, an arrangement, a look, a brand or a kit that fails its
// check, an arrangement made for other contents, a density not one of
// Densities, and a way to draw other than "plain". A kit's own colours are
// kept as given, in either case.
func Assemble(c screen.Contents, a screen.Arrangement, l look.Look, density string, b Brand, k look.Kit, draw string) (View, error) {
	if err := c.Check(); err != nil {
		return View{}, fmt.Errorf("contents: %w", err)
	}
	if err := screen.Check(a, c.Shape()); err != nil {
		return View{}, fmt.Errorf("arrangement: %w", err)
	}
	if err := l.Check(); err != nil {
		return View{}, fmt.Errorf("look %s: %w", l.ID, err)
	}
	if !slices.Contains(Densities, density) {
		return View{}, fmt.Errorf("density %q is not one of %v", density, Densities)
	}
	if err := b.check(); err != nil {
		return View{}, fmt.Errorf("brand: %w", err)
	}
	if err := k.Check(); err != nil {
		return View{}, fmt.Errorf("kit: %w", err)
	}
	if !slices.Contains(draws, draw) {
		return View{}, fmt.Errorf("draw %q is not one of %v", draw, draws)
	}
	return View{
		Format:      Format,
		Screen:      c.Screen,
		Version:     a.ID(),
		Contents:    c,
		Arrangement: a,
		Look:        Values(l),
		Density:     density,
		Brand:       b,
		Colours: Colours{
			Light: look.Derive(l, k.Light, false),
			Dark:  look.Derive(l, k.Dark, true),
		},
		Draw: draw,
	}, nil
}

// check holds the brand to its limits. A mark must come from the page's own
// origin: a path from its root, but not "//" or "/\", which a browser reads
// as another host, or an image written into the address itself.
func (b Brand) check() error {
	if n := utf8.RuneCountInString(b.Name); n < 1 || n > maxBrandName {
		return fmt.Errorf("name is %d characters, not 1 to %d", n, maxBrandName)
	}
	m := b.Mark
	switch {
	case m == "", strings.HasPrefix(m, "data:image/"):
		return nil
	case strings.HasPrefix(m, "//"), strings.HasPrefix(m, `/\`):
		return errors.New("mark is on another host")
	case strings.HasPrefix(m, "/"):
		return nil
	}
	return fmt.Errorf("mark %q is neither a path on the page's own origin nor a data:image/ address", m)
}
