package look

import (
	"encoding/hex"
	"math"
	"slices"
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
	Sunken     string `json:"sunken"`
	Wash       string `json:"wash"`
	AccentText string `json:"accentText"`
	Shade      string `json:"shade"`
	Brand      string `json:"brand"`
	OnBrand    string `json:"onBrand"`
	Series1    string `json:"series1"`
	Series2    string `json:"series2"`
	Series3    string `json:"series3"`
	Series4    string `json:"series4"`
	Series5    string `json:"series5"`
	Series6    string `json:"series6"`
	Series7    string `json:"series7"`
	Series8    string `json:"series8"`
}

// brandTint is how far a dark brand's area moves from the background toward
// the accent.
const brandTint = 0.32

// seriesTurns are the steps, in degrees, by which the accent's hue is turned
// for the colours of series after the kit's own and the accent: each step far
// from those before it, so neighbours differ most.
var seriesTurns = [...]float64{150, 75, 225, 300, 30, 190, 260}

const (
	// seriesChroma is the least chroma of a turned colour, so that a grey
	// accent still gives colours.
	seriesChroma = 0.12
	// seriesDarkest and seriesLightest bound the lightness of a turned
	// colour. At the lightness of white or of black no colour has chroma,
	// and every turn of such an accent would be the same grey.
	seriesDarkest, seriesLightest = 0.5, 0.8
	// seriesApart is the distance in Oklab under which two colours for series
	// are too close to tell apart in a chart.
	seriesApart = 0.05
)

// seriesBetween are the hues halfway between neighbouring turns, the accent's
// own hue among them, tried when the turns leave fewer than eight colours
// apart: an accent too near the text or lineStrong waits, and the seven
// turns alone are seven. A hue a few degrees past a turn would be too close
// to it.
var seriesBetween = func() (out [len(seriesTurns) + 1]float64) {
	hues := append([]float64{0, 360}, seriesTurns[:]...)
	slices.Sort(hues)
	for i := range out {
		out[i] = (hues[i] + hues[i+1]) / 2
	}
	return out
}()

// Derive works out a palette from a kit's mode, which should pass Kit.Check.
// The kit's own four colours keep their value, written in upper case. The
// surfaces are the background, the surface, the sunken and the wash. The
// surface starts from the background toward the kit's text by the look's
// raise, and the wash toward the kit's accent by its wash, each halved until
// the text on it holds 4.5. The sunken is a well, darker than the background
// in both modes: in light it is worked out as the surface is, by the look's
// sink; in dark it is the background moved toward black by the sink, on which
// the text only gains contrast. Each other derived
// colour starts where the look says and moves toward the kit's text until it
// keeps its floor on all four surfaces: textQuiet, accentText, problem and
// success at least 4.5; lineStrong, focus and accentEdge at least 3.
// accentText is the kit's suggestion when it is #RRGGBB and keeps its floor,
// and otherwise starts from the accent. shade, for shadows, is the kit's text
// in light and black in dark. brand is the colour of the brand's large areas,
// a panel beside the content or a backdrop, and onBrand the ink on it: in
// light the kit's accent and onAccent; in dark the background moved toward
// the kit's accent by 0.32, halved until the kit's text holds 4.5 on it, and
// the kit's text, so the area is a deep tint of the accent and stays dark.
// series1 to series8 are colours for the series of a chart, each holding 3
// on the four surfaces, as a mark that is not text: see series.
// Every loop has a fixed number of steps: a surface reaches the background,
// and each other colour reaches the text, which keeps every floor. For a mode
// that fails Kit.Check the colours are not specified, but Derive still
// returns.
func Derive(l Look, m Mode, dark bool) Palette {
	bg, text := m.Background, m.Text
	p := Palette{Background: upper(bg), Text: upper(text), Accent: upper(m.Accent), OnAccent: upper(m.OnAccent)}

	// raise is the colour t of the way from the background toward a colour,
	// halved until the text on it holds 4.5. Halving 64 times takes any t in
	// (0, 1) to the background.
	raise := func(toward string, t float64) string {
		for range 64 {
			if c := mix(bg, toward, t); Contrast(text, c) >= 4.5 {
				return c
			}
			t /= 2
		}
		return mix(bg, toward, 0)
	}
	p.Surface = raise(text, l.Colour.Raise)
	// The well goes into the page: toward the text in light, toward black in
	// dark, where the text on it only gains contrast.
	p.Sunken = raise(text, l.Colour.Sink)
	if dark {
		p.Sunken = mix(bg, "#000000", l.Colour.Sink)
	}
	p.Wash = raise(m.Accent, l.Colour.Wash)

	surfaces := []string{bg, p.Surface, p.Sunken, p.Wash}
	on := func(c string, floor float64) bool {
		for _, s := range surfaces {
			if Contrast(c, s) < floor {
				return false
			}
		}
		return true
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
	if _, ok := parse(m.AccentText); ok && on(m.AccentText, 4.5) {
		p.AccentText = upper(m.AccentText)
	} else {
		p.AccentText = fromStart(m.Accent, 0, 0.05, 4.5)
	}
	p.Shade = upper(text)
	p.Brand, p.OnBrand = p.Accent, p.OnAccent
	if dark {
		p.Shade = "#000000"
		p.Brand, p.OnBrand = raise(m.Accent, brandTint), p.Text
	}
	s := series(m, func(c string) string { return fromStart(c, 0, 0.02, 3) }, p.Text, p.LineStrong)
	p.Series1, p.Series2, p.Series3, p.Series4 = s[0], s[1], s[2], s[3]
	p.Series5, p.Series6, p.Series7, p.Series8 = s[4], s[5], s[6], s[7]
	return p
}

// series works out the eight colours for series of a mode. The candidates, in
// order, are the kit's suggestions that are #RRGGBB, then the accent, then the
// accent's hue turned by each of seriesTurns, at the accent's lightness held
// between seriesDarkest and seriesLightest and a chroma of at least
// seriesChroma, lowered until the colour fits in sRGB. keep takes each to the
// floor: a colour that holds it stays as it is, any other moves toward the
// text until it does. The first suggestion is series1. Any other colour
// closer than seriesApart to one taken, or to a colour of away (the text and
// lineStrong), waits: should fewer than eight be left, the hues of
// seriesBetween are tried, and then the colours that waited, in order,
// skipping only one equal to a colour taken. For a mode that fails Kit.Check
// they are not specified, but there are eight.
func series(m Mode, keep func(string) string, away ...string) [8]string {
	var taken, waiting []string
	var near [][3]float64
	for _, c := range away {
		if rgb, ok := parse(c); ok {
			near = append(near, toOklab(rgb))
		}
	}
	try := func(c string, mayWait bool) {
		if len(taken) == 8 {
			return
		}
		c = keep(c)
		for _, t := range taken {
			if t == c {
				return
			}
		}
		rgb, _ := parse(c)
		lab := toOklab(rgb)
		for _, n := range near {
			if mayWait && distance(n, lab) < seriesApart {
				waiting = append(waiting, c)
				return
			}
		}
		taken, near = append(taken, c), append(near, lab)
	}
	first := true
	for _, c := range m.Series {
		if _, ok := parse(c); ok {
			try(c, !first)
			first = false
		}
	}
	try(m.Accent, true)
	accent, _ := parse(m.Accent)
	L, C, h := toOklch(accent)
	L, C = min(max(L, seriesDarkest), seriesLightest), max(C, seriesChroma)
	for _, turn := range seriesTurns {
		try(hexOf(fromOklch(L, C, h+turn)), true)
	}
	for _, turn := range seriesBetween {
		try(hexOf(fromOklch(L, C, h+turn)), true)
	}
	for _, c := range waiting {
		try(c, false)
	}
	var out [8]string
	for i := range out {
		out[i] = taken[min(i, len(taken)-1)]
	}
	return out
}

// toOklab converts an sRGB colour to Oklab: a lightness from 0 to 1, then a
// and b, the colour's place from green to red and from blue to yellow.
func toOklab(rgb [3]byte) [3]float64 {
	r, g, b := linear(rgb[0]), linear(rgb[1]), linear(rgb[2])
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

// fromOklab converts Oklab to linear sRGB, whose channels fall outside 0 to 1
// when the colour does not fit in sRGB.
func fromOklab(lab [3]float64) [3]float64 {
	l := lab[0] + 0.3963377774*lab[1] + 0.2158037573*lab[2]
	m := lab[0] - 0.1055613458*lab[1] - 0.0638541728*lab[2]
	s := lab[0] - 0.0894841775*lab[1] - 1.2914855480*lab[2]
	l, m, s = l*l*l, m*m*m, s*s*s
	return [3]float64{
		4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s,
	}
}

// toOklch is an sRGB colour's lightness, chroma and hue, in degrees from 0 to
// 360. A grey has a hue of 0.
func toOklch(rgb [3]byte) (L, C, h float64) {
	lab := toOklab(rgb)
	C = math.Hypot(lab[1], lab[2])
	if C < 1e-4 {
		return lab[0], 0, 0
	}
	h = math.Atan2(lab[2], lab[1]) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return lab[0], C, h
}

// fromOklch is the sRGB colour of a lightness, a chroma and a hue in degrees,
// its chroma lowered until it fits: halved toward the most that fits, in a
// fixed number of steps.
func fromOklch(L, C, h float64) [3]byte {
	L = min(max(L, 0), 1)
	a, b := math.Cos(h*math.Pi/180), math.Sin(h*math.Pi/180)
	at := func(c float64) [3]float64 { return fromOklab([3]float64{L, c * a, c * b}) }
	fits := func(lin [3]float64) bool {
		for _, v := range lin {
			if v < -1e-6 || v > 1+1e-6 {
				return false
			}
		}
		return true
	}
	lin := at(C)
	if !fits(lin) {
		lo, hi := 0.0, C
		for range 30 {
			if mid := (lo + hi) / 2; fits(at(mid)) {
				lo = mid
			} else {
				hi = mid
			}
		}
		lin = at(lo)
	}
	var out [3]byte
	for i, v := range lin {
		v = min(max(v, 0), 1)
		if v <= 0.0031308 {
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		out[i] = byte(math.Round(v * 255))
	}
	return out
}

// distance is how far apart two Oklab colours are.
func distance(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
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
	return hexOf(out)
}

// hexOf writes an sRGB colour as "#RRGGBB" in upper case.
func hexOf(rgb [3]byte) string {
	const digits = "0123456789ABCDEF"
	out := [7]byte{'#'}
	for i, v := range rgb {
		out[1+2*i], out[2+2*i] = digits[v>>4], digits[v&15]
	}
	return string(out[:])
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
func linear(channel byte) float64 { return linears[channel] }

// linears holds linear light for each of the 256 values of an sRGB channel,
// worked out once.
var linears = func() (out [256]float64) {
	for i := range out {
		c := float64(i) / 255
		if c <= 0.04045 {
			out[i] = c / 12.92
		} else {
			out[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return out
}()

func ratio(a, b float64) float64 {
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}
