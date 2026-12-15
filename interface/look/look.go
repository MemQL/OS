// Package look holds what a screen is painted with: the looks, which set type,
// space, shape, controls and motion, and the colours a look works out from a
// brand kit's four colours for light and for dark, each held to a contrast
// floor.
package look

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// Look is one way to paint every screen.
type Look struct {
	Format     int        `json:"format"`
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Family     string     `json:"family"` // one of Families()
	Place      int        `json:"place"`  // 1 or more; orders the looks of a family
	Label      string     `json:"label"`  // 1 to 40 characters, the line shown under the name
	Skin       bool       `json:"skin"`   // whether the look has a skin stylesheet for the plain way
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
// toward the text each derived colour starts, how far toward the accent the
// wash starts, and the colours for a problem and a success in each mode.
type Colour struct {
	Raise      float64  `json:"raise"`
	Sink       float64  `json:"sink"`
	Wash       float64  `json:"wash"`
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

// families are the families of looks, in the order Looks returns them.
var families = []string{"plain", "soft", "strong", "character"}

// maxLabel is the most characters a look's label may have.
const maxLabel = 40

// minLine and MaxLine bound a look's line width in pixels. The skin checker
// counts a look's line as MaxLine, the most a look may set it.
const (
	minLine = 1
	MaxLine = 3
)

// Families returns the families of looks, in order.
func Families() []string { return slices.Clone(families) }

// A look that fails its check stops the program at start.
func init() { Looks() }

// Looks returns the looks that ship, one for each file looks/<id>.json,
// ordered by family, in the order of Families, then by place. Each call
// returns fresh copies, so a caller may change one.
func Looks() []Look {
	names, err := fs.Glob(files, "looks/*.json")
	if err != nil {
		panic(err)
	}
	looks := make([]Look, 0, len(names))
	for _, name := range names {
		looks = append(looks, load(strings.TrimSuffix(path.Base(name), ".json")))
	}
	if err := order(looks); err != nil {
		panic(err)
	}
	return looks
}

// order sorts looks that pass their check by family, in the order of
// Families, then by place. It reports two looks of one family at one place.
func order(looks []Look) error {
	slices.SortFunc(looks, func(a, b Look) int {
		return cmp.Or(
			cmp.Compare(slices.Index(families, a.Family), slices.Index(families, b.Family)),
			cmp.Compare(a.Place, b.Place),
		)
	})
	for i := 1; i < len(looks); i++ {
		if a, b := looks[i-1], looks[i]; a.Family == b.Family && a.Place == b.Place {
			return fmt.Errorf("looks %s and %s are both %s, place %d", a.ID, b.ID, a.Family, a.Place)
		}
	}
	return nil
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
	if !slices.Contains(families, l.Family) {
		return fmt.Errorf("family %q is not one of %v", l.Family, families)
	}
	if l.Place < 1 {
		return fmt.Errorf("place %d, below 1", l.Place)
	}
	if n := utf8.RuneCountInString(l.Label); n < 1 || n > maxLabel {
		return fmt.Errorf("label is %d characters, not 1 to %d", n, maxLabel)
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
	if w := l.Shape.Line; w < minLine || w > MaxLine {
		return fmt.Errorf("line width %d, not %d to %d", w, minLine, MaxLine)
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
		"raise": l.Colour.Raise, "sink": l.Colour.Sink, "wash": l.Colour.Wash, "line": l.Colour.Line, "lineStrong": l.Colour.LineStrong, "quiet": l.Colour.Quiet,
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
