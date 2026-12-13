package render

import (
	"errors"
	"image"
	"math"
)

// Unsupported is the error for a drawing that uses something this renderer
// does not draw, such as text or filters. Drawing it anyway would show
// something other than what its author made.
type Unsupported struct{ Feature string }

func (u *Unsupported) Error() string {
	return "the drawing uses " + u.Feature + ", which cannot be drawn here"
}

// ErrTooComplex is the error for a drawing that would take too long or too
// much memory to draw.
var ErrTooComplex = errors.New("the drawing is too complex to draw")

const (
	maxCanvas    = 1024
	maxLayers    = 8  // transparent, clipped or masked groups inside one another
	maxRefs      = 8  // clip paths and masks inside one another
	maxNesting   = 64 // use elements inside one another
	maxDrawn     = 200_000
	maxPoints    = 1 << 20 // points one path may flatten or stroke to
	workPerPixel = 256
	flatTol      = 0.02 // how far a flattened curve may stray, in pixels: 1/50 keeps edges within a level or two of exact
)

// box is a rectangle as x, y, width and height.
type box [4]float64

func (b box) matrix() Matrix { return Matrix{b[2], 0, 0, b[3], b[0], b[1]} }

func rectPath(b box) *Path {
	p := &Path{}
	p.MoveTo(b[0], b[1])
	p.LineTo(b[0]+b[2], b[1])
	p.LineTo(b[0]+b[2], b[1]+b[3])
	p.LineTo(b[0], b[1]+b[3])
	p.Close()
	return p
}

type layer struct {
	img    *image.RGBA64
	dirty  image.Rectangle
	parent *layer
}

// alphaMask is coverage over the canvas; nothing outside rect is covered.
type alphaMask struct {
	img  *image.Alpha16
	rect image.Rectangle
}

type renderer struct {
	d       *Drawing
	bounds  image.Rectangle
	target  *layer
	rast    *Rasterizer
	cov     *image.Alpha16 // scratch coverage, kept clear
	layers  []*layer       // spare layers, clear
	masks   []*image.Alpha16
	depth   int
	work    int64
	budget  int64
	nesting int
	refs    int
	drawn   int
	inUse   map[*node]bool
}

// Render draws the drawing into dst, whose bounds must start at (0, 0),
// with m from the drawing's coordinates to dst's pixels. Only what lies in
// the view box is drawn.
func (d *Drawing) Render(dst *image.RGBA64, m Matrix) error {
	b := dst.Bounds()
	if b.Min != (image.Point{}) {
		return errors.New("render: the canvas must start at (0, 0)")
	}
	if b.Dx() > maxCanvas || b.Dy() > maxCanvas {
		return ErrTooComplex
	}
	if b.Empty() {
		return nil
	}
	r := &renderer{
		d: d, bounds: b, target: &layer{img: dst},
		rast:   NewRasterizer(b.Dx(), b.Dy()),
		cov:    image.NewAlpha16(b),
		budget: int64(workPerPixel)*int64(b.Dx()*b.Dy()) + 1<<22,
		inUse:  map[*node]bool{},
	}
	root := d.root
	st := root.doc
	if !st.display || !conditionsHold(root) {
		return nil
	}
	if _, ok := root.attr["transform"]; ok {
		return &Unsupported{"a transform on the drawing itself"}
	}
	if st.unsupported != "" {
		return &Unsupported{st.unsupported}
	}
	clip, err := r.boxMask(box(d.box), m)
	if err != nil {
		return err
	}
	vp := viewport{d.box[2], d.box[3]}
	return r.group(root, st, m, vp, clip, func() error { return r.kids(root.kids, st, m, vp) })
}

// points charges the points p flattens to at tol, and refuses a path too
// large to flatten and keep.
func (r *renderer) points(p *Path, tol float64) error {
	n := p.segments(tol)
	if n > maxPoints {
		return ErrTooComplex
	}
	return r.spend(int64(n))
}

// spend charges work to the budget.
func (r *renderer) spend(n int64) error {
	if r.work += n; r.work > r.budget {
		return ErrTooComplex
	}
	return nil
}

func rectArea(rect image.Rectangle) int64 { return int64(rect.Dx()) * int64(rect.Dy()) }

func (r *renderer) newMask() *alphaMask {
	if n := len(r.masks); n > 0 {
		m := r.masks[n-1]
		r.masks = r.masks[:n-1]
		return &alphaMask{img: m}
	}
	return &alphaMask{img: image.NewAlpha16(r.bounds)}
}

func clearAlpha(img *image.Alpha16, rect image.Rectangle) {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		i := img.PixOffset(rect.Min.X, y)
		clear(img.Pix[i : i+2*rect.Dx()])
	}
}

func (r *renderer) release(m *alphaMask) {
	if m != nil {
		clearAlpha(m.img, m.rect)
		r.masks = append(r.masks, m.img)
	}
}

func get16(p []uint8, i int) uint32 { return uint32(p[i])<<8 | uint32(p[i+1]) }

func put16(p []uint8, i int, v uint32) { p[i], p[i+1] = uint8(v>>8), uint8(v) }

// intersect multiplies a by b, consuming b.
func (r *renderer) intersect(a, b *alphaMask) *alphaMask {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	for y := a.rect.Min.Y; y < a.rect.Max.Y; y++ {
		for x := a.rect.Min.X; x < a.rect.Max.X; x++ {
			i := a.img.PixOffset(x, y)
			put16(a.img.Pix, i, scale(get16(a.img.Pix, i), get16(b.img.Pix, i)))
		}
	}
	r.work += rectArea(a.rect)
	keep := a.rect.Intersect(b.rect)
	clearOutside(a.img, a.rect, keep)
	a.rect = keep
	r.release(b)
	return a
}

// clearOutside clears what of rect lies outside keep.
func clearOutside(img *image.Alpha16, rect, keep image.Rectangle) {
	if keep.Empty() {
		clearAlpha(img, rect)
		return
	}
	clearAlpha(img, image.Rect(rect.Min.X, rect.Min.Y, rect.Max.X, keep.Min.Y))
	clearAlpha(img, image.Rect(rect.Min.X, keep.Max.Y, rect.Max.X, rect.Max.Y))
	clearAlpha(img, image.Rect(rect.Min.X, keep.Min.Y, keep.Min.X, keep.Max.Y))
	clearAlpha(img, image.Rect(keep.Max.X, keep.Min.Y, rect.Max.X, keep.Max.Y))
}

// coverage rasterizes a path into dst, which must be clear, and returns the
// rectangle it wrote.
func (r *renderer) coverage(p *Path, m Matrix, rule FillRule, dst *image.Alpha16) (image.Rectangle, error) {
	dev := p.Transform(m)
	if err := r.points(dev, flatTol); err != nil {
		return image.Rectangle{}, err
	}
	dev.Flatten(flatTol, func(pts []float64, _ bool) {
		r.rast.MoveTo(pts[0], pts[1])
		for i := 2; i < len(pts); i += 2 {
			r.rast.LineTo(pts[i], pts[i+1])
		}
	})
	rect := r.rast.Rasterize(rule, dst)
	return rect, r.spend(rectArea(rect))
}

// boxMask covers a rectangle of user space.
func (r *renderer) boxMask(b box, m Matrix) (*alphaMask, error) {
	mask := r.newMask()
	rect, err := r.coverage(rectPath(b), m, NonZero, mask.img)
	mask.rect = rect
	if err != nil {
		r.release(mask)
		return nil, err
	}
	return mask, nil
}

// fill paints a path through the coverage it has, and through mask.
func (r *renderer) fill(p *Path, m Matrix, rule FillRule, pt Paint, opacity float64, mask *alphaMask) error {
	op := unit16(opacity)
	if pt == nil || op == 0 {
		return nil
	}
	rect, err := r.coverage(p, m, rule, r.cov)
	defer clearAlpha(r.cov, rect)
	if err != nil {
		return err
	}
	paintRect := rect
	if mask != nil {
		paintRect = rect.Intersect(mask.rect)
		for y := paintRect.Min.Y; y < paintRect.Max.Y; y++ {
			for x := paintRect.Min.X; x < paintRect.Max.X; x++ {
				i := r.cov.PixOffset(x, y)
				put16(r.cov.Pix, i, scale(get16(r.cov.Pix, i), get16(mask.img.Pix, i)))
			}
		}
	}
	if err := r.spend(rectArea(paintRect)); err != nil {
		return err
	}
	Fill(r.target.img, r.cov, paintRect, pt, op)
	r.target.dirty = r.target.dirty.Union(paintRect)
	return nil
}

// push starts drawing into a fresh layer.
func (r *renderer) push() error {
	if r.depth >= maxLayers {
		return ErrTooComplex
	}
	r.depth++
	var l *layer
	if n := len(r.layers); n > 0 {
		l, r.layers = r.layers[n-1], r.layers[:n-1]
	} else {
		l = &layer{img: image.NewRGBA64(r.bounds)}
	}
	l.dirty, l.parent = image.Rectangle{}, r.target
	r.target = l
	return nil
}

// pop ends the current layer and returns it, still drawn on.
func (r *renderer) pop() *layer {
	l := r.target
	r.target = l.parent
	r.depth--
	return l
}

func (r *renderer) recycle(l *layer) {
	for y := l.dirty.Min.Y; y < l.dirty.Max.Y; y++ {
		i := l.img.PixOffset(l.dirty.Min.X, y)
		clear(l.img.Pix[i : i+8*l.dirty.Dx()])
	}
	r.layers = append(r.layers, l)
}

// group draws body, as one layer when opacity, a clip path, a mask or extra
// (a viewport's clip, which group consumes) calls for it.
func (r *renderer) group(n *node, st *style, m Matrix, vp viewport, extra *alphaMask, body func() error) error {
	opacity, mask, skip, err := r.effects(n, st, m, vp, extra, func() (box, bool) { return r.bbox(n, st, vp) })
	defer r.release(mask)
	if err != nil || skip {
		return err
	}
	if mask == nil && opacity == 1 {
		return body()
	}
	if err := r.push(); err != nil {
		return err
	}
	err = body()
	l := r.pop()
	defer r.recycle(l)
	if err != nil {
		return err
	}
	rect := l.dirty
	var mimg *image.Alpha16
	if mask != nil {
		rect, mimg = rect.Intersect(mask.rect), mask.img
	}
	if err := r.spend(rectArea(rect)); err != nil {
		return err
	}
	Composite(r.target.img, l.img, rect, unit16(opacity), mimg)
	r.target.dirty = r.target.dirty.Union(rect)
	return nil
}

// effects works out an element's opacity and the mask its clip path, its
// mask and extra make together. skip reports that nothing of it shows.
func (r *renderer) effects(n *node, st *style, m Matrix, vp viewport, extra *alphaMask, bbox func() (box, bool)) (float64, *alphaMask, bool, error) {
	mask := extra
	if !(st.opacity > 0) {
		return 0, mask, true, nil
	}
	if st.clipPath != "" {
		c, skip, err := r.clipMask(st.clipPath, m, vp, bbox)
		mask = r.intersect(mask, c)
		if err != nil || skip {
			return 0, mask, true, err
		}
	}
	if st.mask != "" {
		c, skip, err := r.maskMask(st.mask, m, vp, bbox)
		mask = r.intersect(mask, c)
		if err != nil || skip {
			return 0, mask, true, err
		}
	}
	if mask != nil && mask.rect.Empty() {
		return 0, mask, true, nil
	}
	return st.opacity, mask, false, nil
}

func (r *renderer) kids(kids []*node, st *style, m Matrix, vp viewport) error {
	for _, k := range kids {
		if err := r.draw(k, st, m, vp); err != nil {
			return err
		}
	}
	return nil
}

var drawable = set("g", "svg", "use", "switch", "text", "image", "foreignObject",
	"path", "rect", "circle", "ellipse", "line", "polyline", "polygon")

// draw renders n, a child of an element whose style is parent, with m from
// the parent's user space to pixels.
func (r *renderer) draw(n *node, parent *style, m Matrix, vp viewport) error {
	if !drawable[n.tag] || !conditionsHold(n) {
		return nil
	}
	st := computeStyle(n, parent)
	if !st.display {
		return nil
	}
	if r.drawn++; r.drawn > maxDrawn {
		return ErrTooComplex
	}
	switch n.tag {
	case "text":
		return &Unsupported{"text"}
	case "image", "foreignObject":
		return &Unsupported{"embedded content"}
	}
	if st.unsupported != "" {
		return &Unsupported{st.unsupported}
	}
	if st.cssGeometry && n.tag != "g" && n.tag != "switch" {
		return &Unsupported{"geometry set in style sheets"}
	}
	m = m.Multiply(n.transform)
	if det := mul(m[0], m[3]) - mul(m[1], m[2]); det == 0 || !finite(m) {
		return nil
	}
	switch n.tag {
	case "g":
		return r.group(n, st, m, vp, nil, func() error { return r.kids(n.kids, st, m, vp) })
	case "switch":
		for _, k := range n.kids {
			if drawable[k.tag] && conditionsHold(k) {
				return r.group(n, st, m, vp, nil, func() error { return r.draw(k, st, m, vp) })
			}
		}
		return nil
	case "svg":
		return r.viewport(n, st, m, vp, nil)
	case "use":
		return r.use(n, st, m, vp)
	}
	return r.shape(n, st, m, vp)
}

func finite(m Matrix) bool {
	for _, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// viewport draws a nested svg element, or a symbol or svg a use element
// shows: its view box fitted into its box, which clips what it draws.
func (r *renderer) viewport(n *node, st *style, m Matrix, vp viewport, use *node) error {
	x, y := n.lengthAttr("x", vp.w, 0), n.lengthAttr("y", vp.h, 0)
	w, h := n.lengthAttr("width", vp.w, vp.w), n.lengthAttr("height", vp.h, vp.h)
	if use != nil {
		w, h = use.lengthAttr("width", vp.w, w), use.lengthAttr("height", vp.h, h)
	}
	if !(w > 0 && h > 0) {
		return nil
	}
	inner := m.Multiply(Matrix{1, 0, 0, 1, x, y})
	ivp := viewport{w, h}
	if vb, ok := viewBox(n.attr["viewBox"]); ok {
		inner = inner.Multiply(viewBoxTransform(vb, n.attr["preserveAspectRatio"], w, h))
		ivp = viewport{vb[2], vb[3]}
	} else if _, given := n.attr["viewBox"]; given {
		return nil // a view box with no area shows nothing
	}
	var clip *alphaMask
	if !st.overflow {
		var err error
		if clip, err = r.boxMask(box{x, y, w, h}, m); err != nil {
			return err
		}
	}
	return r.group(n, st, m, vp, clip, func() error { return r.kids(n.kids, st, inner, ivp) })
}

// use draws the element a use element refers to, as if it were its child.
func (r *renderer) use(n *node, st *style, m Matrix, vp viewport) error {
	t := r.d.ids[n.href]
	if t == nil {
		return nil
	}
	if r.nesting >= maxNesting {
		return ErrTooComplex
	}
	r.nesting++
	defer func() { r.nesting-- }()
	m = m.Multiply(Matrix{1, 0, 0, 1, n.lengthAttr("x", vp.w, 0), n.lengthAttr("y", vp.h, 0)})
	return r.group(n, st, m, vp, nil, func() error {
		if t.tag != "symbol" && t.tag != "svg" {
			return r.draw(t, st, m, vp)
		}
		ts := computeStyle(t, st)
		if ts.unsupported != "" {
			return &Unsupported{ts.unsupported}
		}
		return r.viewport(t, ts, m.Multiply(t.transform), vp, n)
	})
}

// shape fills and strokes a basic shape or path.
func (r *renderer) shape(n *node, st *style, m Matrix, vp viewport) error {
	p := n.outline(vp)
	if p == nil || !st.visible {
		return nil
	}
	if st.markers {
		return &Unsupported{"markers"}
	}
	bbox := func() (box, bool) {
		x0, y0, x1, y1, ok := p.Bounds()
		return box{x0, y0, x1 - x0, y1 - y0}, ok
	}
	fill, err := r.paint(st.fill, st, m, vp, bbox)
	if err != nil {
		return err
	}
	stroke, err := r.paint(st.stroke, st, m, vp, bbox)
	if err != nil {
		return err
	}
	width := st.strokeWidth.of(vp.diag())
	if !(width > 0) || !(st.strokeOpacity > 0) {
		stroke = nil
	}
	if !(st.fillOpacity > 0) {
		fill = nil
	}
	if fill == nil && stroke == nil {
		return nil
	}
	opacity, mask, skip, err := r.effects(n, st, m, vp, nil, bbox)
	defer r.release(mask)
	if err != nil || skip {
		return err
	}
	paints := func(op float64, mask *alphaMask) error {
		doFill := func() error { return r.fill(p, m, st.fillRule, fill, mul(st.fillOpacity, op), mask) }
		doStroke := func() error {
			if stroke == nil {
				return nil
			}
			return r.stroke(p, m, st, width, vp, stroke, mul(st.strokeOpacity, op), mask)
		}
		first, second := doFill, doStroke
		if st.strokeFirst {
			first, second = doStroke, doFill
		}
		if err := first(); err != nil {
			return err
		}
		return second()
	}
	// One paint needs no layer: opacity and mask fold into it exactly.
	if fill == nil || stroke == nil || mask == nil && opacity == 1 {
		return paints(opacity, mask)
	}
	if err := r.push(); err != nil {
		return err
	}
	err = paints(1, nil)
	l := r.pop()
	defer r.recycle(l)
	if err != nil {
		return err
	}
	rect := l.dirty
	var mimg *image.Alpha16
	if mask != nil {
		rect, mimg = rect.Intersect(mask.rect), mask.img
	}
	Composite(r.target.img, l.img, rect, unit16(opacity), mimg)
	r.target.dirty = r.target.dirty.Union(rect)
	return r.spend(rectArea(rect))
}

// stroke paints the outline of p's stroke.
func (r *renderer) stroke(p *Path, m Matrix, st *style, width float64, vp viewport, pt Paint, opacity float64, mask *alphaMask) error {
	ref := vp.diag()
	sk := Stroke{Width: width, Cap: st.lineCap, Join: st.lineJoin, MiterLimit: st.miterLimit, DashOffset: st.dashOffset.of(ref)}
	for _, d := range st.dashes {
		sk.Dashes = append(sk.Dashes, d.of(ref))
	}
	path, outer, tol := p, m, flatTol
	if st.nonScaling {
		path, outer = p.Transform(m), Identity
	} else if s := m.Scale(); s > 0 {
		tol = flatTol / s
	} else {
		return nil
	}
	if err := r.points(path, tol); err != nil {
		return err
	}
	outline, err := sk.Outline(path, tol)
	if err != nil {
		return err
	}
	return r.fill(outline, outer, NonZero, pt, opacity, mask)
}

// paint turns a fill or stroke into what paints pixels, or nil for none.
func (r *renderer) paint(p paint, st *style, m Matrix, vp viewport, bbox func() (box, bool)) (Paint, error) {
	switch p.kind {
	case paintNone:
		return nil, nil
	case paintColor:
		return Solid(p.color), nil
	case paintCurrent:
		return Solid(st.color), nil
	}
	if t := r.d.ids[p.url]; t != nil {
		switch t.tag {
		case "linearGradient", "radialGradient":
			return r.gradient(t, m, vp, bbox)
		case "pattern":
			return nil, &Unsupported{"patterns"}
		}
	}
	if p.fallback == nil {
		return nil, nil
	}
	return r.paint(*p.fallback, st, m, vp, bbox)
}

// gradient builds a gradient paint, taking what its element leaves out from
// the gradients it refers to.
func (r *renderer) gradient(g *node, m Matrix, vp viewport, bbox func() (box, bool)) (Paint, error) {
	var chain []*node
	seen := map[*node]bool{}
	for n := g; n != nil && !seen[n] && len(chain) < maxNesting; n = r.d.ids[n.href] {
		if n.tag != "linearGradient" && n.tag != "radialGradient" {
			break
		}
		seen[n] = true
		chain = append(chain, n)
	}
	attr := func(name string, sameKind bool) (string, bool) {
		for _, n := range chain {
			if v, ok := n.attr[name]; ok && (!sameKind || n.tag == g.tag) {
				return v, true
			}
		}
		return "", false
	}
	var stops []Stop
	for _, n := range chain {
		for _, k := range n.kids {
			if k.tag != "stop" {
				continue
			}
			off, _ := parseFraction(k.attr["offset"])
			c := k.doc.stopColor.color
			if k.doc.stopColor.kind == paintCurrent {
				c = k.doc.color
			}
			c.A = unit16(mul(float64(c.A)/0xffff, k.doc.stopOpacity))
			stops = append(stops, Stop{Offset: off, Color: c})
		}
		if len(stops) > 0 {
			break
		}
	}
	if len(stops) == 0 {
		return nil, nil
	}
	gm, gvp := m, vp
	if units, _ := attr("gradientUnits", false); units != "userSpaceOnUse" {
		b, ok := bbox()
		if !ok || !(b[2] > 0) || !(b[3] > 0) {
			return nil, nil
		}
		gm, gvp = m.Multiply(b.matrix()), viewport{1, 1}
	}
	gt, _ := attr("gradientTransform", false)
	t, _ := ParseTransform(gt)
	gm = gm.Multiply(t)
	spread := Pad
	if v, _ := attr("spreadMethod", false); v == "reflect" {
		spread = Reflect
	} else if v == "repeat" {
		spread = Repeat
	}
	coord := func(name string, ref float64, def string) float64 {
		v, ok := attr(name, true)
		if l, valid := parseLength(v); ok && valid {
			return l.of(ref)
		}
		l, _ := parseLength(def)
		return l.of(ref)
	}
	var paint Paint
	if g.tag == "linearGradient" {
		paint = NewLinear(coord("x1", gvp.w, "0%"), coord("y1", gvp.h, "0%"), coord("x2", gvp.w, "100%"), coord("y2", gvp.h, "0%"), stops, spread, gm)
	} else {
		if fr := coord("fr", gvp.diag(), "0"); fr != 0 {
			return nil, &Unsupported{"radial gradients with a focal radius"}
		}
		cx, cy := coord("cx", gvp.w, "50%"), coord("cy", gvp.h, "50%")
		fx, fy := cx, cy
		if _, ok := attr("fx", true); ok {
			fx = coord("fx", gvp.w, "50%")
		}
		if _, ok := attr("fy", true); ok {
			fy = coord("fy", gvp.h, "50%")
		}
		paint = NewRadial(cx, cy, coord("r", gvp.diag(), "50%"), fx, fy, stops, spread, gm)
	}
	if paint == nil {
		return nil, nil
	}
	return paint, nil
}

// enter marks a clip path or mask as being drawn, refusing one that refers
// back to itself.
func (r *renderer) enter(n *node) error {
	if r.inUse[n] {
		return &Unsupported{"clip paths or masks that refer to themselves"}
	}
	if r.refs >= maxRefs {
		return ErrTooComplex
	}
	r.inUse[n] = true
	r.refs++
	return nil
}

func (r *renderer) leave(n *node) {
	delete(r.inUse, n)
	r.refs--
}

// clipMask draws the clip path id for an element with m from its user space
// to pixels. A clip path that is missing clips nothing; skip reports one
// that leaves nothing showing.
func (r *renderer) clipMask(id string, m Matrix, vp viewport, bbox func() (box, bool)) (*alphaMask, bool, error) {
	cp := r.d.ids[id]
	if cp == nil || cp.tag != "clipPath" {
		return nil, false, nil
	}
	if err := r.enter(cp); err != nil {
		return nil, true, err
	}
	defer r.leave(cp)
	cm, cvp := m.Multiply(cp.transform), vp
	if cp.attr["clipPathUnits"] == "objectBoundingBox" {
		b, ok := bbox()
		if !ok || !(b[2] > 0) || !(b[3] > 0) {
			return nil, true, nil
		}
		cm, cvp = cm.Multiply(b.matrix()), viewport{1, 1}
	}
	out := r.newMask()
	for _, k := range cp.kids {
		if err := r.clipShape(out, k, cp.doc, cm, cvp); err != nil {
			r.release(out)
			return nil, true, err
		}
	}
	if cp.doc.clipPath != "" {
		c, skip, err := r.clipMask(cp.doc.clipPath, m, vp, bbox)
		out = r.intersect(out, c)
		if err != nil || skip {
			r.release(out)
			return nil, true, err
		}
	}
	if out.rect.Empty() {
		r.release(out)
		return nil, true, nil
	}
	return out, false, nil
}

// clipShape adds one child of a clip path to its coverage: a shape, or a use
// element that refers to one.
func (r *renderer) clipShape(out *alphaMask, k *node, parent *style, m Matrix, vp viewport) error {
	if !conditionsHold(k) {
		return nil
	}
	st := computeStyle(k, parent)
	if !st.display {
		return nil
	}
	m = m.Multiply(k.transform)
	if k.tag == "use" {
		t := r.d.ids[k.href]
		if t == nil || !shapes[t.tag] && t.tag != "text" {
			return nil
		}
		m = m.Multiply(Matrix{1, 0, 0, 1, k.lengthAttr("x", vp.w, 0), k.lengthAttr("y", vp.h, 0)}).Multiply(t.transform)
		clip := st.clipPath
		if st = computeStyle(t, st); !st.display {
			return nil
		}
		if clip != "" && st.clipPath == "" {
			st.clipPath = clip
		}
		k = t
	}
	switch {
	case k.tag == "text":
		return &Unsupported{"text"}
	case !shapes[k.tag] || !st.visible:
		return nil
	}
	if st.unsupported != "" {
		return &Unsupported{st.unsupported}
	}
	p := k.outline(vp)
	if p == nil {
		return nil
	}
	rect, err := r.coverage(p, m, st.clipRule, r.cov)
	defer clearAlpha(r.cov, rect)
	if err != nil {
		return err
	}
	if st.clipPath != "" {
		c, skip, err := r.clipMask(st.clipPath, m, vp, func() (box, bool) {
			x0, y0, x1, y1, ok := p.Bounds()
			return box{x0, y0, x1 - x0, y1 - y0}, ok
		})
		if err != nil || skip {
			r.release(c)
			return err
		}
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				i := r.cov.PixOffset(x, y)
				put16(r.cov.Pix, i, scale(get16(r.cov.Pix, i), get16(c.img.Pix, i)))
			}
		}
		r.release(c)
	}
	// Union: what either covers, as one coverage laid over the other.
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			i := r.cov.PixOffset(x, y)
			a, b := get16(out.img.Pix, i), get16(r.cov.Pix, i)
			put16(out.img.Pix, i, min(a+scale(b, 0xffff-a), 0xffff))
		}
	}
	out.rect = out.rect.Union(rect)
	return r.spend(rectArea(rect))
}

// maskMask draws the mask id for an element into coverage: the luminance,
// or the alpha, of what the mask draws, within its region.
func (r *renderer) maskMask(id string, m Matrix, vp viewport, bbox func() (box, bool)) (*alphaMask, bool, error) {
	mk := r.d.ids[id]
	if mk == nil || mk.tag != "mask" {
		return nil, false, nil
	}
	if err := r.enter(mk); err != nil {
		return nil, true, err
	}
	defer r.leave(mk)
	var region box
	if mk.attr["maskUnits"] == "userSpaceOnUse" {
		region = box{mk.lengthAttr("x", vp.w, -0.1*vp.w), mk.lengthAttr("y", vp.h, -0.1*vp.h),
			mk.lengthAttr("width", vp.w, 1.2*vp.w), mk.lengthAttr("height", vp.h, 1.2*vp.h)}
	} else {
		b, ok := bbox()
		if !ok || !(b[2] > 0) || !(b[3] > 0) {
			return nil, true, nil
		}
		f := func(name string, def float64) float64 {
			if l, ok := parseLength(mk.attr[name]); ok {
				return l.of(1)
			}
			return def
		}
		region = box{b[0] + mul(f("x", -0.1), b[2]), b[1] + mul(f("y", -0.1), b[3]), mul(f("width", 1.2), b[2]), mul(f("height", 1.2), b[3])}
	}
	if !(region[2] > 0) || !(region[3] > 0) {
		return nil, true, nil
	}
	cm, cvp := m, vp
	if mk.attr["maskContentUnits"] == "objectBoundingBox" {
		b, ok := bbox()
		if !ok || !(b[2] > 0) || !(b[3] > 0) {
			return nil, true, nil
		}
		cm, cvp = m.Multiply(b.matrix()), viewport{1, 1}
	}
	if err := r.push(); err != nil {
		return nil, true, err
	}
	err := r.kids(mk.kids, mk.doc, cm, cvp)
	l := r.pop()
	defer r.recycle(l)
	if err != nil {
		return nil, true, err
	}
	out, err := r.boxMask(region, m)
	if err != nil {
		return nil, true, err
	}
	keep := out.rect.Intersect(l.dirty)
	for y := keep.Min.Y; y < keep.Max.Y; y++ {
		for x := keep.Min.X; x < keep.Max.X; x++ {
			pr, pg, pb, pa := pixel(l.img, l.img.PixOffset(x, y))
			v := pa
			if !mk.doc.alphaMask {
				v = (13926*pr + 46885*pg + 4725*pb + 32768) >> 16
			}
			i := out.img.PixOffset(x, y)
			put16(out.img.Pix, i, scale(get16(out.img.Pix, i), v))
		}
	}
	clearOutside(out.img, out.rect, keep)
	out.rect = keep
	if err := r.spend(rectArea(keep)); err != nil || keep.Empty() {
		r.release(out)
		return nil, true, err
	}
	return out, false, nil
}

// bbox is the box around n's geometry in its own user space.
func (r *renderer) bbox(n *node, st *style, vp viewport) (box, bool) {
	acc := [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	found := false
	r.bounds1(n, st, Identity, vp, &acc, &found, 0)
	if !found {
		return box{}, false
	}
	return box{acc[0], acc[1], acc[2] - acc[0], acc[3] - acc[1]}, true
}

func (r *renderer) bounds1(n *node, st *style, m Matrix, vp viewport, acc *[4]float64, found *bool, depth int) {
	if depth > maxNesting {
		return
	}
	add := func(p *Path, m Matrix) {
		if p == nil {
			return
		}
		if x0, y0, x1, y1, ok := p.Transform(m).Bounds(); ok {
			acc[0], acc[1], acc[2], acc[3] = min(acc[0], x0), min(acc[1], y0), max(acc[2], x1), max(acc[3], y1)
			*found = true
		}
	}
	child := func(k *node, m Matrix, vp viewport) {
		if !drawable[k.tag] || !conditionsHold(k) {
			return
		}
		ks := computeStyle(k, st)
		if ks.display {
			r.bounds1(k, ks, m.Multiply(k.transform), vp, acc, found, depth+1)
		}
	}
	switch {
	case shapes[n.tag]:
		add(n.outline(vp), m)
	case n.tag == "g" || n.tag == "svg" && n.parent == nil:
		for _, k := range n.kids {
			child(k, m, vp)
		}
	case n.tag == "switch":
		for _, k := range n.kids {
			if drawable[k.tag] && conditionsHold(k) {
				child(k, m, vp)
				break
			}
		}
	case n.tag == "use":
		t := r.d.ids[n.href]
		if t == nil {
			return
		}
		// The element's own box is in the space its x and y move it to,
		// which is where its clip path and mask are drawn.
		um := m
		if depth > 0 {
			um = m.Multiply(Matrix{1, 0, 0, 1, n.lengthAttr("x", vp.w, 0), n.lengthAttr("y", vp.h, 0)})
		}
		if t.tag == "symbol" || t.tag == "svg" {
			w, h := n.lengthAttr("width", vp.w, t.lengthAttr("width", vp.w, vp.w)), n.lengthAttr("height", vp.h, t.lengthAttr("height", vp.h, vp.h))
			inner, ivp := um.Multiply(t.transform), viewport{w, h}
			if vb, ok := viewBox(t.attr["viewBox"]); ok {
				inner, ivp = inner.Multiply(viewBoxTransform(vb, t.attr["preserveAspectRatio"], w, h)), viewport{vb[2], vb[3]}
			}
			ts := computeStyle(t, st)
			for _, k := range t.kids {
				if drawable[k.tag] && conditionsHold(k) {
					if ks := computeStyle(k, ts); ks.display {
						r.bounds1(k, ks, inner.Multiply(k.transform), ivp, acc, found, depth+1)
					}
				}
			}
			return
		}
		child(t, um, vp)
	case n.tag == "svg":
		x, y := n.lengthAttr("x", vp.w, 0), n.lengthAttr("y", vp.h, 0)
		w, h := n.lengthAttr("width", vp.w, vp.w), n.lengthAttr("height", vp.h, vp.h)
		inner, ivp := m.Multiply(Matrix{1, 0, 0, 1, x, y}), viewport{w, h}
		if vb, ok := viewBox(n.attr["viewBox"]); ok {
			inner, ivp = inner.Multiply(viewBoxTransform(vb, n.attr["preserveAspectRatio"], w, h)), viewport{vb[2], vb[3]}
		}
		for _, k := range n.kids {
			child(k, inner, ivp)
		}
	}
}
