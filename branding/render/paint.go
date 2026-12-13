package render

import (
	"image"
	"math"
	"strconv"
	"strings"
)

// Color is a straight (not premultiplied) 16-bit color.
type Color struct{ R, G, B, A uint16 }

// scale is v × f / 65535, rounded: how coverage and opacity reduce a channel.
func scale(v, f uint32) uint32 { return (v*f + 32767) / 65535 }

// unit16 turns a fraction into 16 bits.
func unit16(f float64) uint16 { return uint16(math.Round(min(max(f, 0), 1) * 0xffff)) }

var named = func() map[string]Color {
	const table = "aliceblue f0f8ff antiquewhite faebd7 aqua 00ffff aquamarine 7fffd4 azure f0ffff beige f5f5dc bisque ffe4c4 " +
		"black 000000 blanchedalmond ffebcd blue 0000ff blueviolet 8a2be2 brown a52a2a burlywood deb887 cadetblue 5f9ea0 " +
		"chartreuse 7fff00 chocolate d2691e coral ff7f50 cornflowerblue 6495ed cornsilk fff8dc crimson dc143c cyan 00ffff " +
		"darkblue 00008b darkcyan 008b8b darkgoldenrod b8860b darkgray a9a9a9 darkgreen 006400 darkgrey a9a9a9 darkkhaki bdb76b " +
		"darkmagenta 8b008b darkolivegreen 556b2f darkorange ff8c00 darkorchid 9932cc darkred 8b0000 darksalmon e9967a " +
		"darkseagreen 8fbc8f darkslateblue 483d8b darkslategray 2f4f4f darkslategrey 2f4f4f darkturquoise 00ced1 darkviolet 9400d3 " +
		"deeppink ff1493 deepskyblue 00bfff dimgray 696969 dimgrey 696969 dodgerblue 1e90ff firebrick b22222 floralwhite fffaf0 " +
		"forestgreen 228b22 fuchsia ff00ff gainsboro dcdcdc ghostwhite f8f8ff gold ffd700 goldenrod daa520 gray 808080 green 008000 " +
		"greenyellow adff2f grey 808080 honeydew f0fff0 hotpink ff69b4 indianred cd5c5c indigo 4b0082 ivory fffff0 khaki f0e68c " +
		"lavender e6e6fa lavenderblush fff0f5 lawngreen 7cfc00 lemonchiffon fffacd lightblue add8e6 lightcoral f08080 lightcyan e0ffff " +
		"lightgoldenrodyellow fafad2 lightgray d3d3d3 lightgreen 90ee90 lightgrey d3d3d3 lightpink ffb6c1 lightsalmon ffa07a " +
		"lightseagreen 20b2aa lightskyblue 87cefa lightslategray 778899 lightslategrey 778899 lightsteelblue b0c4de lightyellow ffffe0 " +
		"lime 00ff00 limegreen 32cd32 linen faf0e6 magenta ff00ff maroon 800000 mediumaquamarine 66cdaa mediumblue 0000cd " +
		"mediumorchid ba55d3 mediumpurple 9370db mediumseagreen 3cb371 mediumslateblue 7b68ee mediumspringgreen 00fa9a " +
		"mediumturquoise 48d1cc mediumvioletred c71585 midnightblue 191970 mintcream f5fffa mistyrose ffe4e1 moccasin ffe4b5 " +
		"navajowhite ffdead navy 000080 oldlace fdf5e6 olive 808000 olivedrab 6b8e23 orange ffa500 orangered ff4500 orchid da70d6 " +
		"palegoldenrod eee8aa palegreen 98fb98 paleturquoise afeeee palevioletred db7093 papayawhip ffefd5 peachpuff ffdab9 peru cd853f " +
		"pink ffc0cb plum dda0dd powderblue b0e0e6 purple 800080 rebeccapurple 663399 red ff0000 rosybrown bc8f8f royalblue 4169e1 " +
		"saddlebrown 8b4513 salmon fa8072 sandybrown f4a460 seagreen 2e8b57 seashell fff5ee sienna a0522d silver c0c0c0 skyblue 87ceeb " +
		"slateblue 6a5acd slategray 708090 slategrey 708090 snow fffafa springgreen 00ff7f steelblue 4682b4 tan d2b48c teal 008080 " +
		"thistle d8bfd8 tomato ff6347 turquoise 40e0d0 violet ee82ee wheat f5deb3 white ffffff whitesmoke f5f5f5 yellow ffff00 " +
		"yellowgreen 9acd32"
	fields := strings.Fields(table)
	m := make(map[string]Color, len(fields)/2+1)
	for i := 0; i < len(fields); i += 2 {
		c, _ := hexColor(fields[i+1])
		m[fields[i]] = c
	}
	m["transparent"] = Color{}
	return m
}()

// hexColor reads 3, 4, 6 or 8 hex digits.
func hexColor(s string) (Color, bool) {
	if len(s) == 3 || len(s) == 4 {
		var b strings.Builder
		for _, r := range s {
			b.WriteRune(r)
			b.WriteRune(r)
		}
		s = b.String()
	}
	if len(s) == 6 {
		s += "ff"
	}
	if len(s) != 8 {
		return Color{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return Color{}, false
	}
	ch := func(shift uint) uint16 { return uint16(v>>shift&0xff) * 257 }
	return Color{ch(24), ch(16), ch(8), ch(0)}, true
}

// ParseColor reads a CSS color: a name, hex digits, rgb() or hsl(). It does
// not resolve currentColor, which depends on where the color is used.
func ParseColor(s string) (Color, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(s, "#") {
		return hexColor(s[1:])
	}
	if c, ok := named[s]; ok {
		return c, true
	}
	open := strings.IndexByte(s, '(')
	if open < 0 || !strings.HasSuffix(s, ")") {
		return Color{}, false
	}
	fn, inner := strings.TrimSpace(s[:open]), s[open+1:len(s)-1]
	var args []string
	alpha := "1"
	if strings.Contains(inner, ",") {
		args = strings.Split(inner, ",")
		if len(args) == 4 {
			alpha, args = args[3], args[:3]
		}
	} else {
		if slash := strings.IndexByte(inner, '/'); slash >= 0 {
			alpha, inner = inner[slash+1:], inner[:slash]
		}
		args = strings.Fields(inner)
	}
	if len(args) != 3 {
		return Color{}, false
	}
	a, ok := fraction(alpha, 1)
	if !ok {
		return Color{}, false
	}
	switch fn {
	case "rgb", "rgba":
		var c [3]uint16
		for i, arg := range args {
			f, ok := fraction(arg, 255)
			if !ok {
				return Color{}, false
			}
			c[i] = unit16(f)
		}
		return Color{c[0], c[1], c[2], unit16(a)}, true
	case "hsl", "hsla":
		h, ok := hue(args[0])
		sat, ok1 := percent(args[1])
		lum, ok2 := percent(args[2])
		if !ok || !ok1 || !ok2 {
			return Color{}, false
		}
		r, g, b := hslToRGB(h, sat, lum)
		return Color{unit16(r), unit16(g), unit16(b), unit16(a)}, true
	}
	return Color{}, false
}

// fraction reads a number out of max, or a percentage, as a fraction.
func fraction(s string, max float64) (float64, bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "%") {
		return percent(s)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v / max, true
}

func percent(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasSuffix(s, "%") {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s[:len(s)-1]), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v / 100, true
}

// hue reads an angle, in degrees unless it names its unit, as turns.
func hue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	unit := 360.0
	for suffix, turn := range map[string]float64{"deg": 360, "grad": 400, "rad": 2 * math.Pi, "turn": 1} {
		if strings.HasSuffix(s, suffix) && !(suffix == "rad" && strings.HasSuffix(s, "grad")) {
			s, unit = strings.TrimSuffix(s, suffix), turn
			break
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	v = math.Mod(v/unit, 1)
	if v < 0 {
		v++
	}
	return v, true
}

func hslToRGB(h, s, l float64) (float64, float64, float64) {
	s, l = min(max(s, 0), 1), min(max(l, 0), 1)
	if s == 0 {
		return l, l, l
	}
	q := l + s - mul(l, s)
	if l < 0.5 {
		q = mul(l, 1+s)
	}
	p := 2*l - q
	channel := func(t float64) float64 {
		t = math.Mod(t+1, 1)
		switch {
		case t < 1.0/6:
			return p + mul(mul(q-p, 6), t)
		case t < 0.5:
			return q
		case t < 2.0/3:
			return p + mul(mul(q-p, 2.0/3-t), 6)
		}
		return p
	}
	return channel(h + 1.0/3), channel(h), channel(h - 1.0/3)
}

// Paint gives the premultiplied color of each pixel it covers.
type Paint interface {
	shade(x, y int) (r, g, b, a uint32)
}

// Solid paints one color.
type Solid Color

func (c Solid) shade(int, int) (r, g, b, a uint32) {
	a = uint32(c.A)
	return scale(uint32(c.R), a), scale(uint32(c.G), a), scale(uint32(c.B), a), a
}

// Spread is what a gradient paints beyond its ends.
type Spread int

const (
	Pad Spread = iota
	Reflect
	Repeat
)

// Stop is a gradient's color at an offset from 0 to 1.
type Stop struct {
	Offset float64
	Color  Color
}

type gradient struct {
	radial                 bool
	x1, y1, x2, y2, r      float64 // a line's ends, or a circle's center and focus
	ex, ey, c0, dx, dy, ln float64 // what each pixel's offset needs
	stops                  []Stop
	spread                 Spread
	inv                    Matrix
}

// stopsFor clamps offsets into order, or reports that there is nothing to paint.
func stopsFor(stops []Stop) ([]Stop, bool) {
	if len(stops) == 0 {
		return nil, false
	}
	out := make([]Stop, len(stops))
	last := 0.0
	for i, s := range stops {
		s.Offset = max(last, min(max(s.Offset, 0), 1))
		out[i], last = s, s.Offset
	}
	return out, true
}

// NewLinear paints along the line from (x1, y1) to (x2, y2), in the space m
// maps to pixels. It returns nil when there is nothing to paint.
func NewLinear(x1, y1, x2, y2 float64, stops []Stop, spread Spread, m Matrix) Paint {
	stops, ok := stopsFor(stops)
	if !ok {
		return nil
	}
	dx, dy := x2-x1, y2-y1
	ln := mul(dx, dx) + mul(dy, dy)
	if len(stops) == 1 || ln == 0 {
		return Solid(stops[len(stops)-1].Color)
	}
	inv, ok := m.Inverse()
	if !ok {
		return nil
	}
	return &gradient{x1: x1, y1: y1, dx: dx, dy: dy, ln: ln, stops: stops, spread: spread, inv: inv}
}

// NewRadial paints from the focus (fx, fy) out to the circle around (cx, cy).
func NewRadial(cx, cy, r, fx, fy float64, stops []Stop, spread Spread, m Matrix) Paint {
	stops, ok := stopsFor(stops)
	if !ok {
		return nil
	}
	if len(stops) == 1 || !(r > 0) {
		return Solid(stops[len(stops)-1].Color)
	}
	inv, ok := m.Inverse()
	if !ok {
		return nil
	}
	// A focus outside the circle moves just inside its edge, as SVG 1.1 says.
	ex, ey := fx-cx, fy-cy
	if d := hypot(ex, ey); d > 0.999*r {
		k := 0.999 * r / d
		ex, ey = mul(ex, k), mul(ey, k)
		fx, fy = cx+ex, cy+ey
	}
	return &gradient{radial: true, x1: cx, y1: cy, x2: fx, y2: fy, r: r, ex: ex, ey: ey,
		c0: mul(ex, ex) + mul(ey, ey) - mul(r, r), stops: stops, spread: spread, inv: inv}
}

func (g *gradient) shade(x, y int) (r, gr, b, a uint32) {
	u, v := g.inv.Apply(float64(x)+0.5, float64(y)+0.5)
	var t float64
	if g.radial {
		dx, dy := u-g.x2, v-g.y2
		if d2 := mul(dx, dx) + mul(dy, dy); d2 > 0 {
			k := mul(g.ex, dx) + mul(g.ey, dy)
			s := (math.Sqrt(mul(k, k)-mul(d2, g.c0)) - k) / d2
			t = 1 / s
		}
	} else {
		t = (mul(u-g.x1, g.dx) + mul(v-g.y1, g.dy)) / g.ln
	}
	switch g.spread {
	case Repeat:
		t -= math.Floor(t)
	case Reflect:
		t = math.Mod(math.Abs(t), 2)
		if t > 1 {
			t = 2 - t
		}
	}
	c := g.at(t)
	al := uint32(c.A)
	return scale(uint32(c.R), al), scale(uint32(c.G), al), scale(uint32(c.B), al), al
}

// at interpolates the straight colors of the stops around t.
func (g *gradient) at(t float64) Color {
	s := g.stops
	if !(t > s[0].Offset) {
		return s[0].Color
	}
	for i := 1; i < len(s); i++ {
		if t < s[i].Offset {
			span := s[i].Offset - s[i-1].Offset
			w := uint32(math.Round((t - s[i-1].Offset) / span * 0xffff))
			mix := func(a, b uint16) uint16 { return uint16((uint32(a)*(0xffff-w) + uint32(b)*w + 32767) / 0xffff) }
			a, b := s[i-1].Color, s[i].Color
			return Color{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), mix(a.A, b.A)}
		}
	}
	return s[len(s)-1].Color
}

func pixel(img *image.RGBA64, i int) (r, g, b, a uint32) {
	p := img.Pix[i : i+8 : i+8]
	return uint32(p[0])<<8 | uint32(p[1]), uint32(p[2])<<8 | uint32(p[3]), uint32(p[4])<<8 | uint32(p[5]), uint32(p[6])<<8 | uint32(p[7])
}

func setPixel(img *image.RGBA64, i int, r, g, b, a uint32) {
	p := img.Pix[i : i+8 : i+8]
	p[0], p[1], p[2], p[3] = uint8(r>>8), uint8(r), uint8(g>>8), uint8(g)
	p[4], p[5], p[6], p[7] = uint8(b>>8), uint8(b), uint8(a>>8), uint8(a)
}

// over composites a premultiplied source onto the pixel at i.
func over(dst *image.RGBA64, i int, r, g, b, a uint32) {
	if a == 0 && r == 0 && g == 0 && b == 0 {
		return
	}
	dr, dg, db, da := pixel(dst, i)
	k := 0xffff - a
	setPixel(dst, i, min(r+scale(dr, k), 0xffff), min(g+scale(dg, k), 0xffff), min(b+scale(db, k), 0xffff), min(a+scale(da, k), 0xffff))
}

func maskAt(m *image.Alpha16, x, y int) uint32 {
	i := m.PixOffset(x, y)
	return uint32(m.Pix[i])<<8 | uint32(m.Pix[i+1])
}

// Fill paints p through the coverage in mask, within r, onto dst.
func Fill(dst *image.RGBA64, mask *image.Alpha16, r image.Rectangle, p Paint, opacity uint16) {
	if p == nil || opacity == 0 {
		return
	}
	r = r.Intersect(dst.Bounds()).Intersect(mask.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			f := scale(maskAt(mask, x, y), uint32(opacity))
			if f == 0 {
				continue
			}
			sr, sg, sb, sa := p.shade(x, y)
			over(dst, dst.PixOffset(x, y), scale(sr, f), scale(sg, f), scale(sb, f), scale(sa, f))
		}
	}
}

// Composite lays src onto dst within r, at an opacity, through mask if any.
func Composite(dst, src *image.RGBA64, r image.Rectangle, opacity uint16, mask *image.Alpha16) {
	r = r.Intersect(dst.Bounds()).Intersect(src.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			f := uint32(opacity)
			if mask != nil {
				f = scale(f, maskAt(mask, x, y))
			}
			if f == 0 {
				continue
			}
			sr, sg, sb, sa := pixel(src, src.PixOffset(x, y))
			over(dst, dst.PixOffset(x, y), scale(sr, f), scale(sg, f), scale(sb, f), scale(sa, f))
		}
	}
}
