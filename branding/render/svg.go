package render

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"sort"
	"strings"
)

const (
	svgSpace   = "http://www.w3.org/2000/svg"
	xlinkSpace = "http://www.w3.org/1999/xlink"

	maxSVGBytes    = 4 << 20
	maxSVGDepth    = 64
	maxSVGElements = 50_000
)

// node is an element of the drawing in the SVG namespace. Elements of any
// other namespace, such as a design tool's notes, are left out with all
// they contain: nothing draws them.
type node struct {
	tag       string
	attr      map[string]string
	parent    *node
	kids      []*node
	id        string
	classes   []string
	href      string
	transform Matrix
	text      strings.Builder // a style element's sheet
	decls     map[string][]string
	doc       *style // the style the element has where it sits in the document
}

// Drawing is an SVG drawing read for rendering.
type Drawing struct {
	root *node
	ids  map[string]*node
	box  [4]float64
}

var errNotDrawing = errors.New("expected an SVG drawing")

// ReadSVG reads an SVG drawing. With dark, its prefers-color-scheme: dark
// rules apply, as they would on a dark screen.
func ReadSVG(data []byte, dark bool) (*Drawing, error) {
	if len(data) > maxSVGBytes {
		return nil, ErrTooComplex
	}
	d := &Drawing{ids: map[string]*node{}}
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	var stack []*node
	var order []*node
	foreign, done := 0, false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errNotDrawing
		}
		switch t := tok.(type) {
		case xml.Directive:
			return nil, errNotDrawing
		case xml.StartElement:
			if done {
				return nil, errNotDrawing
			}
			if foreign > 0 || len(stack) > 0 && t.Name.Space != svgSpace {
				foreign++
				continue
			}
			if len(stack) == 0 && (t.Name.Space != svgSpace || t.Name.Local != "svg") {
				return nil, errNotDrawing
			}
			if len(stack) >= maxSVGDepth || len(order) >= maxSVGElements {
				return nil, ErrTooComplex
			}
			n := newNode(t)
			if len(stack) > 0 {
				n.parent = stack[len(stack)-1]
				n.parent.kids = append(n.parent.kids, n)
			} else {
				d.root = n
			}
			if _, taken := d.ids[n.id]; n.id != "" && !taken {
				d.ids[n.id] = n
			}
			stack = append(stack, n)
			order = append(order, n)
		case xml.EndElement:
			if foreign > 0 {
				foreign--
				continue
			}
			stack = stack[:len(stack)-1]
			done = len(stack) == 0
		case xml.CharData:
			if foreign == 0 && len(stack) > 0 && stack[len(stack)-1].tag == "style" {
				stack[len(stack)-1].text.Write(t)
			}
		}
	}
	if !done {
		return nil, errNotDrawing
	}
	box, ok := viewBox(d.root.attr["viewBox"])
	if !ok {
		w, wok := parseLength(d.root.attr["width"])
		h, hok := parseLength(d.root.attr["height"])
		if !wok || !hok || w.percent || h.percent || !(w.v > 0) || !(h.v > 0) {
			return nil, errNotDrawing
		}
		box = [4]float64{0, 0, w.v, h.v}
	}
	d.box = box

	var rules []rule
	for _, n := range order {
		if n.tag != "style" || keyword(n.attr["type"], "", "text/css") < 0 {
			continue
		}
		if media, ok := n.attr["media"]; ok {
			if match, err := mediaMatches(media, dark); err != nil || !match {
				if err != nil {
					return nil, err
				}
				continue
			}
		}
		if err := parseSheet(stripComments(n.text.String()), dark, &rules, 0); err != nil {
			return nil, err
		}
	}
	index := indexRules(rules)
	steps := maxMatchSteps
	for _, n := range order {
		cascade(n, rules, index, &steps)
		if steps < 0 {
			return nil, ErrTooComplex
		}
	}
	for _, n := range order {
		parent := &initialStyle
		if n.parent != nil {
			parent = n.parent.doc
		}
		n.doc = computeStyle(n, parent)
	}
	return d, nil
}

func newNode(t xml.StartElement) *node {
	n := &node{tag: t.Name.Local, attr: map[string]string{}}
	var xlinkHref string
	for _, a := range t.Attr {
		switch {
		case a.Name.Space == "":
			n.attr[a.Name.Local] = a.Value
		case a.Name.Space == xlinkSpace && a.Name.Local == "href":
			xlinkHref = a.Value
		}
	}
	ref, ok := n.attr["href"]
	if !ok {
		ref = xlinkHref
	}
	if strings.HasPrefix(ref, "#") {
		n.href = ref[1:]
	}
	n.id = n.attr["id"]
	n.classes = strings.Fields(n.attr["class"])
	n.transform, _ = ParseTransform(n.attr["transform"])
	return n
}

// ViewBox is the area of the drawing's own coordinates that it shows.
func (d *Drawing) ViewBox() (x, y, w, h float64) { return d.box[0], d.box[1], d.box[2], d.box[3] }

// candidate is a value the cascade may give a property, with its weight.
type candidate struct {
	value     string
	important bool
	origin    int // presentation attribute, style sheet, style attribute
	spec      int
	order     int
}

func (a candidate) stronger(b candidate) bool {
	switch {
	case a.important != b.important:
		return a.important
	case a.origin != b.origin:
		return a.origin > b.origin
	case a.spec != b.spec:
		return a.spec > b.spec
	}
	return a.order > b.order
}

// cascade gathers what presentation attributes, style sheets and the style
// attribute say about each of n's properties, strongest first.
func cascade(n *node, rules []rule, index ruleIndex, steps *int) {
	found := map[string][]candidate{}
	for name, v := range n.attr {
		if presentation[name] {
			found[name] = append(found[name], candidate{value: strings.TrimSpace(v), order: -1})
		}
	}
	for _, i := range index.candidates(n) {
		spec := -1
		for _, s := range rules[i].selectors {
			if s.spec > spec && s.matches(n, steps) {
				spec = s.spec
			}
		}
		if spec < 0 {
			continue
		}
		for _, d := range rules[i].decls {
			found[d.prop] = append(found[d.prop], candidate{value: d.value, important: d.important, origin: 1, spec: spec, order: i})
		}
	}
	if s, ok := n.attr["style"]; ok {
		for i, d := range parseDecls(s) {
			found[d.prop] = append(found[d.prop], candidate{value: d.value, important: d.important, origin: 2, order: i})
		}
	}
	n.decls = make(map[string][]string, len(found))
	for prop, cands := range found {
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].stronger(cands[j]) })
		vals := make([]string, len(cands))
		for i, c := range cands {
			vals[i] = c.value
		}
		n.decls[prop] = vals
	}
}

// viewBox reads four numbers with a positive width and height.
func viewBox(s string) ([4]float64, bool) {
	var b [4]float64
	sc := scanner{s: s}
	for i := range b {
		sc.separator()
		v, ok := sc.number()
		if !ok {
			return b, false
		}
		b[i] = v
	}
	sc.space()
	return b, sc.done() && b[2] > 0 && b[3] > 0
}

// Fit maps the box (x, y, w, h) into the box (tx, ty, tw, th): as large as
// it fits, and centered.
func Fit(x, y, w, h, tx, ty, tw, th float64) Matrix {
	s := min(tw/w, th/h)
	return Matrix{s, 0, 0, s, tx + (tw-mul(w, s))/2 - mul(x, s), ty + (th-mul(h, s))/2 - mul(y, s)}
}

// viewBoxTransform maps a view box into a viewport of w × h as
// preserveAspectRatio says.
func viewBoxTransform(box [4]float64, par string, w, h float64) Matrix {
	fields := strings.Fields(par)
	if len(fields) > 0 && fields[0] == "defer" {
		fields = fields[1:]
	}
	align, slice := "xMidYMid", false
	if len(fields) > 0 {
		align = fields[0]
	}
	if len(fields) > 1 {
		slice = fields[1] == "slice"
	}
	sx, sy := w/box[2], h/box[3]
	if align == "none" {
		return Matrix{sx, 0, 0, sy, -mul(box[0], sx), -mul(box[1], sy)}
	}
	s := min(sx, sy)
	if slice {
		s = max(sx, sy)
	}
	place := func(axis string, room, size, origin float64) float64 {
		free := room - mul(size, s)
		switch {
		case strings.Contains(align, axis+"Min"):
			free = 0
		case strings.Contains(align, axis+"Max"):
		default:
			free /= 2
		}
		return free - mul(origin, s)
	}
	return Matrix{s, 0, 0, s, place("x", w, box[2], box[0]), place("Y", h, box[3], box[1])}
}

// lengthAttr reads an attribute as a length against ref, or def.
func (n *node) lengthAttr(name string, ref, def float64) float64 {
	if l, ok := parseLength(n.attr[name]); ok {
		return l.of(ref)
	}
	return def
}

// radius reads rx or ry: a length that is not negative, or nothing.
func (n *node) radius(name string, ref float64) (float64, bool) {
	l, ok := parseLength(n.attr[name])
	if !ok || l.v < 0 {
		return 0, false
	}
	return l.of(ref), true
}

var shapes = set("path", "rect", "circle", "ellipse", "line", "polyline", "polygon")

// outline is a shape element's geometry in its own user space, or nil when
// it draws nothing.
func (n *node) outline(vp viewport) *Path {
	p := &Path{}
	switch n.tag {
	case "path":
		p = ParsePathData(n.attr["d"])
	case "rect":
		x, y := n.lengthAttr("x", vp.w, 0), n.lengthAttr("y", vp.h, 0)
		w, h := n.lengthAttr("width", vp.w, 0), n.lengthAttr("height", vp.h, 0)
		if !(w > 0 && h > 0) {
			return nil
		}
		rx, rxOK := n.radius("rx", vp.w)
		ry, ryOK := n.radius("ry", vp.h)
		switch {
		case rxOK && !ryOK:
			ry = rx
		case ryOK && !rxOK:
			rx = ry
		}
		rx, ry = min(rx, w/2), min(ry, h/2)
		if !(rx > 0 && ry > 0) {
			p.MoveTo(x, y)
			p.LineTo(x+w, y)
			p.LineTo(x+w, y+h)
			p.LineTo(x, y+h)
			p.Close()
			return p
		}
		p.MoveTo(x+rx, y)
		p.LineTo(x+w-rx, y)
		p.arcTo(x+w-rx, y, rx, ry, 0, false, true, x+w, y+ry)
		p.LineTo(x+w, y+h-ry)
		p.arcTo(x+w, y+h-ry, rx, ry, 0, false, true, x+w-rx, y+h)
		p.LineTo(x+rx, y+h)
		p.arcTo(x+rx, y+h, rx, ry, 0, false, true, x, y+h-ry)
		p.LineTo(x, y+ry)
		p.arcTo(x, y+ry, rx, ry, 0, false, true, x+rx, y)
		p.Close()
	case "circle", "ellipse":
		cx, cy := n.lengthAttr("cx", vp.w, 0), n.lengthAttr("cy", vp.h, 0)
		var rx, ry float64
		if n.tag == "circle" {
			rx = n.lengthAttr("r", vp.diag(), 0)
			ry = rx
		} else {
			var xok, yok bool
			rx, xok = n.radius("rx", vp.w)
			ry, yok = n.radius("ry", vp.h)
			switch {
			case xok && !yok:
				ry = rx
			case yok && !xok:
				rx = ry
			}
		}
		if !(rx > 0 && ry > 0) {
			return nil
		}
		p.MoveTo(cx+rx, cy)
		p.arcTo(cx+rx, cy, rx, ry, 0, false, true, cx, cy+ry)
		p.arcTo(cx, cy+ry, rx, ry, 0, false, true, cx-rx, cy)
		p.arcTo(cx-rx, cy, rx, ry, 0, false, true, cx, cy-ry)
		p.arcTo(cx, cy-ry, rx, ry, 0, false, true, cx+rx, cy)
		p.Close()
	case "line":
		p.MoveTo(n.lengthAttr("x1", vp.w, 0), n.lengthAttr("y1", vp.h, 0))
		p.LineTo(n.lengthAttr("x2", vp.w, 0), n.lengthAttr("y2", vp.h, 0))
	case "polyline", "polygon":
		sc := scanner{s: n.attr["points"]}
		for {
			sc.separator()
			xy, ok := sc.numbers(2)
			if !ok {
				break
			}
			if p.Empty() {
				p.MoveTo(xy[0], xy[1])
			} else {
				p.LineTo(xy[0], xy[1])
			}
		}
		if n.tag == "polygon" && !p.Empty() {
			p.Close()
		}
	}
	if p.Empty() {
		return nil
	}
	return p
}

// conditionsHold decides the conditional processing attributes: no
// extension is supported, and the language is English.
func conditionsHold(n *node) bool {
	if _, ok := n.attr["requiredExtensions"]; ok {
		return false
	}
	langs, ok := n.attr["systemLanguage"]
	if !ok {
		return true
	}
	for _, l := range strings.Split(langs, ",") {
		l = strings.ToLower(strings.TrimSpace(l))
		if l == "en" || strings.HasPrefix(l, "en-") {
			return true
		}
	}
	return false
}
