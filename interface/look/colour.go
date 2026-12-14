package look

import (
	"encoding/hex"
	"fmt"
	"math"
	"strings"
)

// Palette is every colour a screen is painted with, in one mode, each
// "#RRGGBB" in upper case.
type Palette struct {
	Background string `json:"background"`
	Surface    string `json:"surface"`
	Text       string `json:"text"`
	TextQuiet  string `json:"textQuiet"`
	Line       string `json:"line"`
	LineStrong string `json:"lineStrong"`
	Accent     string `json:"accent"`
	AccentEdge string `json:"accentEdge"`
	OnAccent   string `json:"onAccent"`
	Focus      string `json:"focus"`
	Problem    string `json:"problem"`
	Success    string `json:"success"`
}

// Derive works out a palette from a kit's mode, which should pass Kit.Check.
// The kit's own four colours keep their value, written in upper case. Each
// derived colour starts where the look says and moves toward the kit's text
// until it keeps its floor: text on the surface at least 4.5; textQuiet,
// problem and success at least 4.5 on the background and on the surface;
// lineStrong, focus and accentEdge at least 3 on both. Every loop has a fixed
// number of steps: the surface reaches the background, and each other colour
// reaches the text, which keeps every floor. For a mode that fails Kit.Check
// the colours are not specified, but Derive still returns.
func Derive(l Look, m Mode, dark bool) Palette {
	bg, text := m.Background, m.Text
	p := Palette{Background: upper(bg), Text: upper(text), Accent: upper(m.Accent), OnAccent: upper(m.OnAccent)}

	// Halving 64 times takes any t in (0, 1) to the background.
	p.Surface = mix(bg, text, 0)
	for i, t := 0, l.Colour.Raise; i < 64; i, t = i+1, t/2 {
		if c := mix(bg, text, t); Contrast(text, c) >= 4.5 {
			p.Surface = c
			break
		}
	}
	on := func(c string, floor float64) bool {
		return Contrast(c, bg) >= floor && Contrast(c, p.Surface) >= floor
	}
	// fromStart moves t from start by step toward the text until c keeps
	// floor; its last step is the text itself.
	fromStart := func(from string, start, step, floor float64) string {
		last := int(math.Ceil(1 / step))
		for i := 0; ; i++ {
			t := min(start+float64(i)*step, 1)
			if i == last {
				t = 1
			}
			if c := mix(from, text, t); on(c, floor) || t == 1 {
				return c
			}
		}
	}

	p.Line = mix(bg, text, l.Colour.Line)
	p.LineStrong = fromStart(bg, l.Colour.LineStrong, 0.02, 3)
	p.TextQuiet = fromStart(bg, l.Colour.Quiet, 0.02, 4.5)
	p.Focus = fromStart(m.Accent, 0, 0.1, 3)
	problem, success := l.Colour.Problem.Light, l.Colour.Success.Light
	if dark {
		problem, success = l.Colour.Problem.Dark, l.Colour.Success.Dark
	}
	p.Problem = fromStart(problem, 0, 0.1, 4.5)
	p.Success = fromStart(success, 0, 0.1, 4.5)
	p.AccentEdge = p.LineStrong
	if on(m.Accent, 3) {
		p.AccentEdge = upper(m.Accent)
	}
	return p
}

// Contrast is the WCAG contrast ratio of two "#RRGGBB" colours, from 1 to 21.
// It is 0 when either is not "#RRGGBB", so no floor holds for it.
func Contrast(a, b string) float64 {
	ca, okA := parse(a)
	cb, okB := parse(b)
	if !okA || !okB {
		return 0
	}
	return ratio(luminance(ca), luminance(cb))
}

// mix is the colour t of the way from a to b, each sRGB channel on its own,
// rounded, in upper case.
func mix(a, b string, t float64) string {
	ca, _ := parse(a)
	cb, _ := parse(b)
	var out [3]byte
	for i := range out {
		out[i] = byte(math.Round(float64(ca[i]) + (float64(cb[i])-float64(ca[i]))*t))
	}
	return fmt.Sprintf("#%02X%02X%02X", out[0], out[1], out[2])
}

// upper writes a colour in upper case.
func upper(c string) string { return strings.ToUpper(c) }

func parse(c string) ([3]byte, bool) {
	var rgb [3]byte
	if len(c) != 7 || c[0] != '#' {
		return rgb, false
	}
	if _, err := hex.Decode(rgb[:], []byte(c[1:])); err != nil {
		return rgb, false
	}
	return rgb, true
}

// luminance is the WCAG relative luminance of an sRGB colour.
func luminance(rgb [3]byte) float64 {
	return 0.2126*linear(rgb[0]) + 0.7152*linear(rgb[1]) + 0.0722*linear(rgb[2])
}

// linear converts an sRGB channel to linear light.
func linear(channel byte) float64 {
	c := float64(channel) / 255
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func ratio(a, b float64) float64 {
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}
