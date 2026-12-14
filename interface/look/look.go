// Package look holds what a screen is painted with: the looks, which set type,
// space, shape, controls and motion, and the colours a look works out from a
// brand kit's four colours for light and for dark, each held to a contrast
// floor.
package look

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
)

// Look is one way to paint every screen.
type Look struct {
	Format     int        `json:"format"`
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       Type       `json:"type"`
	BrandSizes BrandSizes `json:"brandSizes"`
	Space      []int      `json:"space"` // ten steps in pixels, ascending, the first 0
	Shape      Shape      `json:"shape"`
	Control    Control    `json:"control"`
	Motion     Motion     `json:"motion"`
	Colour     Colour     `json:"colour"` // how colours are worked out; never sent to a browser
}

// Type is a look's text.
type Type struct {
	Text     string             `json:"text"`     // font stack
	Display  string             `json:"display"`  // font stack
	Size     map[string]int     `json:"size"`     // pixels at the browser's default text size; keys: small body lead title
	Weight   map[string]int     `json:"weight"`   // keys: regular strong
	Leading  map[string]float64 `json:"leading"`  // keys: tight body
	Tracking map[string]float64 `json:"tracking"` // em; keys: title body
}

// BrandSizes are the mark's height and the name's text size, in pixels; keys:
// small medium large.
type BrandSizes struct {
	Mark map[string]int `json:"mark"`
	Name map[string]int `json:"name"`
}

// Shape is the corner radius of a control and of a panel, and the line width.
type Shape struct {
	Control int `json:"control"`
	Panel   int `json:"panel"`
	Line    int `json:"line"`
}

// Control is the height of a control, by density, and its padding.
type Control struct {
	Height map[string]int `json:"height"` // keys: compact normal roomy
	Pad    int            `json:"pad"`
}

// Motion is in milliseconds.
type Motion struct {
	Fast  int    `json:"fast"`
	Base  int    `json:"base"`
	Curve string `json:"curve"`
}

// Colour says how Derive works out a palette: how far from the background
// toward the text each derived colour starts, and the colours for a problem
// and a success in each mode.
type Colour struct {
	Raise      float64  `json:"raise"`
	Line       float64  `json:"line"`
	LineStrong float64  `json:"lineStrong"`
	Quiet      float64  `json:"quiet"`
	Problem    ModePair `json:"problem"`
	Success    ModePair `json:"success"`
}

// ModePair is one colour for light and one for dark.
type ModePair struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

//go:embed looks/*.json
var files embed.FS

// order is the order Looks returns the looks in.
var order = []string{"quiet", "paper"}

// A look that fails its check stops the program at start.
func init() { Looks() }

// Looks returns the looks that ship: quiet, then paper. Each call returns
// fresh copies, so a caller may change one.
func Looks() []Look {
	looks := make([]Look, 0, len(order))
	for _, id := range order {
		looks = append(looks, load(id))
	}
	return looks
}

// ByID returns the look with this id.
func ByID(id string) (Look, bool) {
	for _, l := range Looks() {
		if l.ID == id {
			return l, true
		}
	}
	return Look{}, false
}

func load(id string) Look {
	data, err := files.ReadFile("looks/" + id + ".json")
	if err != nil {
		panic(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l Look
	if err := dec.Decode(&l); err != nil {
		panic(fmt.Sprintf("look %s: %v", id, err))
	}
	if l.ID != id {
		panic(fmt.Sprintf("look %s: the file names id %q", id, l.ID))
	}
	if err := l.Check(); err != nil {
		panic(fmt.Sprintf("look %s: %v", id, err))
	}
	return l
}

// Check reports the first way the look breaks the house rules or its format.
func (l Look) Check() error {
	if l.Format != 1 {
		return fmt.Errorf("format %d, want 1", l.Format)
	}
	for _, density := range []string{"compact", "normal", "roomy"} {
		if h, ok := l.Control.Height[density]; !ok || h < 44 {
			return fmt.Errorf("control height %s is %d, below 44", density, h)
		}
	}
	if b := l.Type.Size["body"]; b < 16 {
		return fmt.Errorf("body text is %d, below 16", b)
	}
	if s := l.Type.Size["small"]; s < 12 {
		return fmt.Errorf("small text is %d, below 12", s)
	}
	for name, sizes := range map[string]map[string]int{"mark": l.BrandSizes.Mark, "name": l.BrandSizes.Name} {
		s, m, g := sizes["small"], sizes["medium"], sizes["large"]
		if !(0 < s && s < m && m < g) {
			return fmt.Errorf("brand %s sizes %d %d %d do not ascend", name, s, m, g)
		}
	}
	if m := l.BrandSizes.Mark["small"]; m < 16 {
		return fmt.Errorf("the smallest mark is %d, below 16", m)
	}
	if len(l.Space) != 10 || l.Space[0] != 0 {
		return errors.New("space needs ten steps, the first 0")
	}
	for i := 1; i < len(l.Space); i++ {
		if l.Space[i] <= l.Space[i-1] {
			return fmt.Errorf("space step %d is %d, not above %d", i, l.Space[i], l.Space[i-1])
		}
	}
	for name, t := range map[string]float64{
		"raise": l.Colour.Raise, "line": l.Colour.Line, "lineStrong": l.Colour.LineStrong, "quiet": l.Colour.Quiet,
	} {
		if !(t > 0 && t < 1) {
			return fmt.Errorf("colour %s is %v, not between 0 and 1", name, t)
		}
	}
	for name, c := range map[string]string{
		"problem.light": l.Colour.Problem.Light, "problem.dark": l.Colour.Problem.Dark,
		"success.light": l.Colour.Success.Light, "success.dark": l.Colour.Success.Dark,
	} {
		if _, ok := parse(c); !ok {
			return fmt.Errorf("colour %s %q is not #RRGGBB", name, c)
		}
	}
	return nil
}
