package branding

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An SVG original may later be served as a page or inlined into one. It may
// draw, and nothing else: no script, no links, no animation, nothing loaded
// from elsewhere, and nothing that stalls a renderer.
const (
	maxSVGBytes    = 2 << 20
	maxSVGDepth    = 64
	maxSVGElements = 50_000
	maxSVGDrawn    = 200_000 // elements drawn once every reference is expanded
)

const (
	svgSpace   = "http://www.w3.org/2000/svg"
	xlinkSpace = "http://www.w3.org/1999/xlink"
	xmlSpace   = "http://www.w3.org/XML/1998/namespace"
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Shapes, text, paint servers, clipping, masking, markers and filters, except
// a filter that loads an image.
var svgElements = set("svg", "g", "defs", "symbol", "use", "title", "desc", "metadata", "switch", "style",
	"path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "text", "tspan", "textPath",
	"linearGradient", "radialGradient", "stop", "pattern", "clipPath", "mask", "marker", "filter",
	"feBlend", "feColorMatrix", "feComponentTransfer", "feComposite", "feConvolveMatrix", "feDiffuseLighting",
	"feDisplacementMap", "feDistantLight", "feDropShadow", "feFlood", "feFuncA", "feFuncB", "feFuncG", "feFuncR",
	"feGaussianBlur", "feMerge", "feMergeNode", "feMorphology", "feOffset", "fePointLight", "feSpecularLighting",
	"feSpotLight", "feTile", "feTurbulence")

// Design tools keep their own notes in these namespaces. Renderers ignore them.
var editorSpaces = set("http://www.inkscape.org/namespaces/inkscape", "http://sodipodi.sourceforge.net/DTD/sodipodi-0.dtd",
	"http://www.w3.org/1999/02/22-rdf-syntax-ns#", "http://creativecommons.org/ns#", "http://web.resource.org/cc/",
	"http://purl.org/dc/elements/1.1/", "http://www.bohemiancoding.com/sketch/ns", "http://www.serif.com/", "adobe:ns:meta/")

func editorSpace(space string) bool {
	return editorSpaces[space] || strings.HasPrefix(space, "http://ns.adobe.com/")
}

// svgNode is an element as the reference check sees it: what it contains and,
// for use, what it draws again.
type svgNode struct {
	children []int
	use      string
}

// inspectSVG checks an SVG drawing and returns its size: its view box, or
// its width and height in pixels when it has none.
func inspectSVG(data []byte) (width, height float64, err error) {
	if len(data) > maxSVGBytes {
		return 0, 0, invalid("an SVG may be at most 2 MiB")
	}
	data = bytes.TrimPrefix(data, utf8BOM)
	if !utf8.Valid(data) {
		return 0, 0, invalid("expected an SVG in UTF-8")
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	var (
		nodes  []svgNode
		open   []int
		ids    = map[string]int{}
		sheet  *strings.Builder // the text of the style element being read
		closed bool
	)
	for first := true; ; first = false {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, 0, invalid("expected a well-formed SVG in UTF-8")
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			if t.Target != "xml" || !first {
				return 0, 0, invalid("SVG processing instructions are not allowed")
			}
		case xml.Directive:
			return 0, 0, invalid("SVG document types and entities are not allowed")
		case xml.CharData:
			if len(open) == 0 && len(bytes.TrimSpace(t)) > 0 {
				return 0, 0, invalid("expected nothing but the drawing")
			}
			if sheet != nil {
				sheet.Write(t)
			}
		case xml.StartElement:
			if closed || len(open) == 0 && (t.Name.Space != svgSpace || t.Name.Local != "svg") {
				return 0, 0, invalid("expected one svg element in the SVG namespace")
			}
			if sheet != nil || len(open) >= maxSVGDepth || len(nodes) >= maxSVGElements {
				return 0, 0, invalid("the SVG is nested too deep or has too many elements")
			}
			if t.Name.Space != svgSpace && !editorSpace(t.Name.Space) || t.Name.Space == svgSpace && !svgElements[t.Name.Local] {
				return 0, 0, invalid("the SVG uses an element a brand drawing may not")
			}
			n := svgNode{}
			for _, a := range t.Attr {
				if err := checkAttr(a); err != nil {
					return 0, 0, err
				}
				if a.Name.Local == "id" && a.Name.Space == "" {
					if _, taken := ids[a.Value]; !taken {
						ids[a.Value] = len(nodes)
					}
				}
				if t.Name.Space == svgSpace && t.Name.Local == "use" && a.Name.Local == "href" && (a.Name.Space == "" || a.Name.Space == xlinkSpace) {
					n.use = a.Value[1:]
				}
			}
			if len(open) == 0 {
				if width, height, err = svgSize(t.Attr); err != nil {
					return 0, 0, err
				}
			} else {
				parent := open[len(open)-1]
				nodes[parent].children = append(nodes[parent].children, len(nodes))
			}
			open = append(open, len(nodes))
			nodes = append(nodes, n)
			if t.Name.Space == svgSpace && t.Name.Local == "style" {
				sheet = &strings.Builder{}
			}
		case xml.EndElement:
			if sheet != nil {
				if err := checkCSS(sheet.String()); err != nil {
					return 0, 0, err
				}
				sheet = nil
			}
			open = open[:len(open)-1]
			closed = len(open) == 0
		}
	}
	if !closed {
		return 0, 0, invalid("expected a complete SVG")
	}
	if err := drawnWithin(nodes, ids, maxSVGDrawn); err != nil {
		return 0, 0, err
	}
	return width, height, nil
}

// checkAttr refuses an attribute that could run script or reach outside the
// drawing: an event handler, a reference to anything but an element of the
// same drawing, a base address, or a script address in any value.
func checkAttr(a xml.Attr) error {
	space, local, value := a.Name.Space, a.Name.Local, a.Value
	if space == "xmlns" || space == "" && local == "xmlns" {
		return nil // a namespace declaration names a namespace and loads nothing
	}
	switch {
	case space != "" && !strings.Contains(space, ":"):
		return invalid("the SVG uses an undeclared namespace prefix")
	case strings.HasPrefix(strings.ToLower(local), "on"):
		return invalid("SVG event handlers are not allowed")
	case space == xmlSpace && local != "space" && local != "lang":
		return invalid("the SVG sets an xml attribute a drawing may not")
	case local == "href" && (space == "" || space == xlinkSpace) && !fragment(value):
		return invalid("an SVG may refer only to its own elements")
	case scriptAddress(value):
		return invalid("SVG values may not hold script addresses")
	case space == "" && local == "style":
		return checkCSS(value)
	case space == "" && strings.ContainsRune(value, '\\'):
		return invalid("SVG attributes may not hold escapes")
	}
	return checkURLs(value)
}

// fragment reports whether a reference names an element of the same document.
func fragment(ref string) bool {
	if len(ref) < 2 || ref[0] != '#' {
		return false
	}
	for _, r := range ref[1:] {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_-.:", r) {
			return false
		}
	}
	return true
}

func scriptAddress(value string) bool {
	squeezed := strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, value))
	return strings.Contains(squeezed, "javascript:") || strings.Contains(squeezed, "vbscript:")
}

// CSS functions and rules that load or compute content.
var cssRefused = []string{"@import", "expression(", "image-set(", "image(", "cross-fade(", "element(", "src("}

// checkCSS refuses a style sheet or style attribute that could load anything
// or hide what it does behind an escape.
func checkCSS(css string) error {
	if strings.ContainsRune(css, '\\') || scriptAddress(css) {
		return invalid("SVG styles may not hold escapes or script addresses")
	}
	lower := strings.ToLower(css)
	for _, refused := range cssRefused {
		if strings.Contains(lower, refused) {
			return invalid("SVG styles may not load or compute content")
		}
	}
	return checkURLs(css)
}

// checkURLs refuses every url() that does not name an element of the same
// drawing.
func checkURLs(value string) error {
	lower := strings.ToLower(value)
	for {
		i := strings.Index(lower, "url(")
		if i < 0 {
			return nil
		}
		lower = lower[i+4:]
		if !strings.HasPrefix(strings.TrimLeft(lower, " \t\r\n\f'\""), "#") {
			return invalid("an SVG may refer only to its own elements")
		}
	}
}

// svgSize reads the drawing's size from its view box, or from its width and
// height in pixels.
func svgSize(attrs []xml.Attr) (float64, float64, error) {
	values := map[string]string{}
	for _, a := range attrs {
		if a.Name.Space == "" {
			values[a.Name.Local] = a.Value
		}
	}
	if box, ok := values["viewBox"]; ok {
		f := strings.FieldsFunc(box, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
		if len(f) != 4 {
			return 0, 0, invalid("expected a view box of four numbers")
		}
		var n [4]float64
		for i, s := range f {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
				return 0, 0, invalid("expected a view box of four numbers")
			}
			n[i] = v
		}
		if n[2] <= 0 || n[3] <= 0 {
			return 0, 0, invalid("expected a view box with a positive width and height")
		}
		return n[2], n[3], nil
	}
	w, wok := pixels(values["width"])
	h, hok := pixels(values["height"])
	if !wok || !hok {
		return 0, 0, invalid("expected a view box, or a width and height in pixels")
	}
	return w, h, nil
}

func pixels(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "px"), 64)
	return v, err == nil && v > 0 && !math.IsInf(v, 0)
}

// drawnWithin counts the elements drawn once every use is expanded, and
// refuses a use that draws itself.
func drawnWithin(nodes []svgNode, ids map[string]int, limit int) error {
	const visiting, done = 1, 2
	state := make([]byte, len(nodes))
	drawn := make([]int, len(nodes))
	var visit func(int) error
	visit = func(i int) error {
		switch state[i] {
		case visiting:
			return invalid("an SVG reference draws itself")
		case done:
			return nil
		}
		state[i] = visiting
		refs := nodes[i].children
		if target, ok := ids[nodes[i].use]; ok && nodes[i].use != "" {
			refs = append(refs[:len(refs):len(refs)], target)
		}
		total := 1
		for _, r := range refs {
			if err := visit(r); err != nil {
				return err
			}
			if total += drawn[r]; total > limit {
				return invalid("the SVG draws too many elements once its references are expanded")
			}
		}
		drawn[i], state[i] = total, done
		return nil
	}
	if len(nodes) == 0 {
		return invalid("expected a complete SVG")
	}
	return visit(0)
}
