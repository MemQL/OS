package render

import (
	"math"
	"strings"
)

// length is a length in user units, or a percentage of a reference length.
type length struct {
	v       float64
	percent bool
}

// of resolves a length against what a percentage is of.
func (l length) of(ref float64) float64 {
	if l.percent {
		return mul(l.v, ref) / 100
	}
	return l.v
}

var units = map[string]float64{"": 1, "px": 1, "in": 96, "cm": 96 / 2.54, "mm": 96 / 25.4, "q": 96 / 101.6,
	"pt": 96.0 / 72, "pc": 16, "em": 16, "rem": 16, "ex": 8}

// parseLength reads a number with an optional unit or percent sign.
func parseLength(s string) (length, bool) {
	sc := scanner{s: strings.TrimSpace(s)}
	v, ok := sc.number()
	if !ok {
		return length{}, false
	}
	unit := strings.ToLower(sc.s[sc.i:])
	if unit == "%" {
		return length{v: v, percent: true}, true
	}
	f, ok := units[unit]
	if !ok {
		return length{}, false
	}
	return length{v: mul(v, f)}, true
}

// parseNumber reads a plain number and nothing else.
func parseNumber(s string) (float64, bool) {
	sc := scanner{s: strings.TrimSpace(s)}
	v, ok := sc.number()
	return v, ok && sc.done()
}

// parseFraction reads a number or a percentage as a fraction, clamped to [0, 1].
func parseFraction(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	percent := strings.HasSuffix(s, "%")
	v, ok := parseNumber(strings.TrimSuffix(s, "%"))
	if !ok {
		return 0, false
	}
	if percent {
		v /= 100
	}
	return min(max(v, 0), 1), true
}

// viewport is the width and height percentages are of.
type viewport struct{ w, h float64 }

// diag is the normalized diagonal that other percentages are of.
func (v viewport) diag() float64 { return math.Sqrt((mul(v.w, v.w) + mul(v.h, v.h)) / 2) }

type paintKind uint8

const (
	paintNone paintKind = iota
	paintColor
	paintCurrent
	paintURL
)

// paint is a fill or stroke as specified: a color, currentColor, or a paint
// server with what to use if it is missing.
type paint struct {
	kind     paintKind
	color    Color
	url      string
	fallback *paint
}

// parseURL reads url(#id), returning the id and what follows.
func parseURL(v string) (id, rest string, ok bool) {
	if len(v) < 4 || !strings.EqualFold(v[:4], "url(") {
		return "", "", false
	}
	end := strings.IndexByte(v, ')')
	if end < 0 {
		return "", "", false
	}
	ref := strings.Trim(strings.TrimSpace(v[4:end]), `"'`)
	if len(ref) < 2 || ref[0] != '#' {
		return "", "", false
	}
	return ref[1:], strings.TrimSpace(v[end+1:]), true
}

func parsePaint(v string) (paint, bool) {
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "none", "context-fill", "context-stroke":
		return paint{kind: paintNone}, true
	case "currentcolor":
		return paint{kind: paintCurrent}, true
	}
	if id, rest, ok := parseURL(v); ok {
		p := paint{kind: paintURL, url: id}
		if rest != "" {
			fb, ok := parsePaint(rest)
			if !ok || fb.kind == paintURL {
				return paint{}, false
			}
			p.fallback = &fb
		}
		return p, true
	}
	c, ok := ParseColor(v)
	return paint{kind: paintColor, color: c}, ok
}

// style is an element's computed style, as far as drawing goes.
type style struct {
	// Inherited.
	fill, stroke               paint
	fillOpacity, strokeOpacity float64
	fillRule, clipRule         FillRule
	strokeWidth                length
	lineCap                    Cap
	lineJoin                   Join
	miterLimit                 float64
	dashes                     []length
	dashOffset                 length
	color                      Color
	visible                    bool
	strokeFirst                bool
	markers                    bool

	// Not inherited.
	opacity     float64
	clipPath    string
	mask        string
	alphaMask   bool
	display     bool
	stopColor   paint
	stopOpacity float64
	nonScaling  bool
	overflow    bool // overflow: visible, so a viewport does not clip
	cssGeometry bool // a style sheet sets geometry, which only attributes do here
	unsupported string
}

var black = Color{A: 0xffff}

var initialStyle = style{
	fill:          paint{kind: paintColor, color: black},
	fillOpacity:   1,
	strokeOpacity: 1,
	strokeWidth:   length{v: 1},
	miterLimit:    4,
	color:         black,
	visible:       true,
	opacity:       1,
	display:       true,
	stopColor:     paint{kind: paintColor, color: black},
	stopOpacity:   1,
}

// property knows how to copy one property between styles and how to read
// a value of it; parse reports false for a value it does not accept.
type property struct {
	name      string
	inherited bool
	copy      func(dst, src *style)
	parse     func(s *style, v string) bool
}

func keyword(v string, words ...string) int {
	v = strings.ToLower(strings.TrimSpace(v))
	for i, w := range words {
		if v == w {
			return i
		}
	}
	return -1
}

func unsupportedUnless(what string, ok func(v string) bool) func(s *style, v string) bool {
	return func(s *style, v string) bool {
		if !ok(strings.ToLower(strings.TrimSpace(v))) && s.unsupported == "" {
			s.unsupported = what
		}
		return true
	}
}

func oneOf(words ...string) func(string) bool {
	return func(v string) bool { return keyword(v, words...) >= 0 }
}

func markerParse(s *style, v string) bool {
	if keyword(v, "none") >= 0 {
		return true // the other two may still be set
	}
	if _, _, ok := parseURL(strings.TrimSpace(v)); ok {
		s.markers = true
		return true
	}
	return false
}

func refParse(field func(*style) *string, what string) func(s *style, v string) bool {
	return func(s *style, v string) bool {
		v = strings.TrimSpace(v)
		if keyword(v, "none") >= 0 {
			*field(s) = ""
			return true
		}
		if id, rest, ok := parseURL(v); ok && rest == "" {
			*field(s) = id
			return true
		}
		if s.unsupported == "" {
			s.unsupported = what
		}
		return true
	}
}

func geometry(name string) property {
	return property{name: name, copy: func(dst, src *style) { dst.cssGeometry = src.cssGeometry },
		parse: func(s *style, v string) bool { s.cssGeometry = true; return true }}
}

// properties are applied in this order; the first unsupported one names
// what is wrong with an element.
var properties = []property{
	{"fill", true, func(d, s *style) { d.fill = s.fill }, func(s *style, v string) bool {
		p, ok := parsePaint(v)
		if ok {
			s.fill = p
		}
		return ok
	}},
	{"fill-opacity", true, func(d, s *style) { d.fillOpacity = s.fillOpacity }, func(s *style, v string) bool {
		f, ok := parseFraction(v)
		if ok {
			s.fillOpacity = f
		}
		return ok
	}},
	{"fill-rule", true, func(d, s *style) { d.fillRule = s.fillRule }, func(s *style, v string) bool {
		k := keyword(v, "nonzero", "evenodd")
		if k >= 0 {
			s.fillRule = FillRule(k)
		}
		return k >= 0
	}},
	{"stroke", true, func(d, s *style) { d.stroke = s.stroke }, func(s *style, v string) bool {
		p, ok := parsePaint(v)
		if ok {
			s.stroke = p
		}
		return ok
	}},
	{"stroke-opacity", true, func(d, s *style) { d.strokeOpacity = s.strokeOpacity }, func(s *style, v string) bool {
		f, ok := parseFraction(v)
		if ok {
			s.strokeOpacity = f
		}
		return ok
	}},
	{"stroke-width", true, func(d, s *style) { d.strokeWidth = s.strokeWidth }, func(s *style, v string) bool {
		l, ok := parseLength(v)
		if ok && l.v >= 0 {
			s.strokeWidth = l
		}
		return ok && l.v >= 0
	}},
	{"stroke-linecap", true, func(d, s *style) { d.lineCap = s.lineCap }, func(s *style, v string) bool {
		k := keyword(v, "butt", "round", "square")
		if k >= 0 {
			s.lineCap = Cap(k)
		}
		return k >= 0
	}},
	{"stroke-linejoin", true, func(d, s *style) { d.lineJoin = s.lineJoin }, func(s *style, v string) bool {
		k := keyword(v, "miter", "round", "bevel")
		if k >= 0 {
			s.lineJoin = Join(k)
		}
		return k >= 0
	}},
	{"stroke-miterlimit", true, func(d, s *style) { d.miterLimit = s.miterLimit }, func(s *style, v string) bool {
		f, ok := parseNumber(v)
		if ok && f >= 1 {
			s.miterLimit = f
		}
		return ok && f >= 1
	}},
	{"stroke-dasharray", true, func(d, s *style) { d.dashes = s.dashes }, func(s *style, v string) bool {
		if keyword(v, "none") >= 0 {
			s.dashes = nil
			return true
		}
		var out []length
		for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || cssSpace(byte(r)) }) {
			l, ok := parseLength(f)
			if !ok || l.v < 0 {
				return false
			}
			out = append(out, l)
		}
		if len(out) == 0 {
			return false
		}
		s.dashes = out
		return true
	}},
	{"stroke-dashoffset", true, func(d, s *style) { d.dashOffset = s.dashOffset }, func(s *style, v string) bool {
		l, ok := parseLength(v)
		if ok {
			s.dashOffset = l
		}
		return ok
	}},
	{"color", true, func(d, s *style) { d.color = s.color }, nil}, // read before the others; see computeStyle
	{"visibility", true, func(d, s *style) { d.visible = s.visible }, func(s *style, v string) bool {
		k := keyword(v, "visible", "hidden", "collapse")
		if k >= 0 {
			s.visible = k == 0
		}
		return k >= 0
	}},
	{"paint-order", true, func(d, s *style) { d.strokeFirst = s.strokeFirst }, func(s *style, v string) bool {
		if keyword(v, "normal") >= 0 {
			s.strokeFirst = false
			return true
		}
		// The parts named come first, then the rest in their usual order.
		fields := strings.Fields(strings.ToLower(v))
		seen := map[string]bool{}
		for _, f := range fields {
			if keyword(f, "fill", "stroke", "markers") < 0 || seen[f] {
				return false
			}
			seen[f] = true
		}
		order := fields
		for _, f := range []string{"fill", "stroke", "markers"} {
			if !seen[f] {
				order = append(order, f)
			}
		}
		for _, f := range order {
			if f == "fill" || f == "stroke" {
				s.strokeFirst = f == "stroke"
				break
			}
		}
		return true
	}},
	{"marker", true, func(d, s *style) { d.markers = s.markers }, markerParse},
	{"marker-start", true, func(d, s *style) { d.markers = s.markers }, markerParse},
	{"marker-mid", true, func(d, s *style) { d.markers = s.markers }, markerParse},
	{"marker-end", true, func(d, s *style) { d.markers = s.markers }, markerParse},
	{"clip-rule", true, func(d, s *style) { d.clipRule = s.clipRule }, func(s *style, v string) bool {
		k := keyword(v, "nonzero", "evenodd")
		if k >= 0 {
			s.clipRule = FillRule(k)
		}
		return k >= 0
	}},

	{"opacity", false, func(d, s *style) { d.opacity = s.opacity }, func(s *style, v string) bool {
		f, ok := parseFraction(v)
		if ok {
			s.opacity = f
		}
		return ok
	}},
	{"display", false, func(d, s *style) { d.display = s.display }, func(s *style, v string) bool {
		s.display = keyword(v, "none") < 0
		return true
	}},
	{"clip-path", false, func(d, s *style) { d.clipPath = s.clipPath },
		refParse(func(s *style) *string { return &s.clipPath }, "CSS clip shapes")},
	{"mask", false, func(d, s *style) { d.mask = s.mask },
		refParse(func(s *style) *string { return &s.mask }, "CSS masks")},
	{"mask-type", false, func(d, s *style) { d.alphaMask = s.alphaMask }, func(s *style, v string) bool {
		k := keyword(v, "luminance", "alpha")
		if k >= 0 {
			s.alphaMask = k == 1
		}
		return k >= 0
	}},
	{"stop-color", false, func(d, s *style) { d.stopColor = s.stopColor }, func(s *style, v string) bool {
		p, ok := parsePaint(v)
		if ok && (p.kind == paintColor || p.kind == paintCurrent) {
			s.stopColor = p
			return true
		}
		return false
	}},
	{"stop-opacity", false, func(d, s *style) { d.stopOpacity = s.stopOpacity }, func(s *style, v string) bool {
		f, ok := parseFraction(v)
		if ok {
			s.stopOpacity = f
		}
		return ok
	}},
	{"vector-effect", false, func(d, s *style) { d.nonScaling = s.nonScaling }, func(s *style, v string) bool {
		k := keyword(v, "none", "non-scaling-stroke")
		if k >= 0 {
			s.nonScaling = k == 1
		} else if s.unsupported == "" {
			s.unsupported = "vector effects other than non-scaling strokes"
		}
		return true
	}},
	{"overflow", false, func(d, s *style) { d.overflow = s.overflow }, func(s *style, v string) bool {
		k := keyword(v, "visible", "auto", "hidden", "scroll", "clip")
		if k >= 0 {
			s.overflow = k < 2
		}
		return k >= 0
	}},
	{"filter", false, func(d, s *style) { d.unsupported = s.unsupported }, unsupportedUnless("filters", oneOf("none"))},
	{"mix-blend-mode", false, func(d, s *style) { d.unsupported = s.unsupported }, unsupportedUnless("blend modes", oneOf("normal"))},
	{"transform", false, func(d, s *style) { d.unsupported = s.unsupported }, unsupportedUnless("transforms in style sheets", oneOf("none"))},
	{"transform-origin", false, func(d, s *style) { d.unsupported = s.unsupported },
		unsupportedUnless("transform origins", oneOf("0 0", "0px 0px", "0 0 0", "left top", "top left"))},
	geometry("x"), geometry("y"), geometry("width"), geometry("height"), geometry("cx"), geometry("cy"),
	geometry("r"), geometry("rx"), geometry("ry"), geometry("d"),
}

var propertyIndex = func() map[string]int {
	m := make(map[string]int, len(properties))
	for i, p := range properties {
		m[p.name] = i
	}
	return m
}()

// presentation attributes set the same properties as style sheets, with the
// least weight. Geometry and transforms are read as attributes instead.
var presentation = set("fill", "fill-opacity", "fill-rule", "stroke", "stroke-opacity", "stroke-width",
	"stroke-linecap", "stroke-linejoin", "stroke-miterlimit", "stroke-dasharray", "stroke-dashoffset",
	"color", "visibility", "paint-order", "marker-start", "marker-mid", "marker-end", "clip-rule",
	"opacity", "display", "clip-path", "mask", "mask-type", "stop-color", "stop-opacity", "vector-effect",
	"overflow", "filter", "transform-origin")

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// computeStyle works out an element's style from what the cascade gave it
// and its parent's style.
func computeStyle(n *node, parent *style) *style {
	s := *parent
	for _, p := range properties {
		if !p.inherited {
			p.copy(&s, &initialStyle)
		}
	}
	// color first: currentColor elsewhere means this element's own color.
	if vals := n.decls["color"]; len(vals) > 0 {
		for _, v := range vals {
			if wide(&s, parent, properties[propertyIndex["color"]], v) {
				break
			}
			if keyword(v, "currentcolor") >= 0 {
				s.color = parent.color
				break
			}
			if c, ok := ParseColor(v); ok {
				s.color = c
				break
			}
		}
	}
	for _, p := range properties {
		vals := n.decls[p.name]
		if p.parse == nil || len(vals) == 0 {
			continue
		}
		for _, v := range vals {
			if wide(&s, parent, p, v) || p.parse(&s, v) {
				break
			}
		}
	}
	return &s
}

// wide applies the keywords every property takes.
func wide(s, parent *style, p property, v string) bool {
	switch keyword(v, "inherit", "initial", "unset", "revert", "revert-layer") {
	case 0:
		p.copy(s, parent)
	case 1:
		p.copy(s, &initialStyle)
	case 2, 3, 4:
		if p.inherited {
			p.copy(s, parent)
		} else {
			p.copy(s, &initialStyle)
		}
	default:
		return false
	}
	return true
}
