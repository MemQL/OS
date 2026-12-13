package render

import "math"

// Cap is how an open stroke ends.
type Cap int

const (
	ButtCap Cap = iota
	RoundCap
	SquareCap
)

// Join is how a stroke turns a corner.
type Join int

const (
	MiterJoin Join = iota
	RoundJoin
	BevelJoin
)

// Stroke is how a path's outline is drawn, in the path's own units.
type Stroke struct {
	Width      float64
	Cap        Cap
	Join       Join
	MiterLimit float64 // 0 is SVG's 4
	Dashes     []float64
	DashOffset float64
}

type pt struct{ x, y float64 }

func (a pt) add(b pt) pt        { return pt{a.x + b.x, a.y + b.y} }
func (a pt) sub(b pt) pt        { return pt{a.x - b.x, a.y - b.y} }
func (a pt) scale(s float64) pt { return pt{mul(a.x, s), mul(a.y, s)} }
func (a pt) dot(b pt) float64   { return mul(a.x, b.x) + mul(a.y, b.y) }
func (a pt) cross(b pt) float64 { return mul(a.x, b.y) - mul(a.y, b.x) }
func (a pt) normal() pt         { return pt{-a.y, a.x} }
func unit(a, b pt) (pt, float64) {
	d := b.sub(a)
	n := hypot(d.x, d.y)
	return pt{d.x / n, d.y / n}, n
}
func along(p, d pt, s float64) pt { return p.add(d.scale(s)) }
func lerp(a, b pt, t float64) pt  { return pt{a.x + mul(b.x-a.x, t), a.y + mul(b.y-a.y, t)} }
func (a pt) rotate(r float64) pt {
	s, c := sinCos(r)
	return pt{mul(a.x, c) - mul(a.y, s), mul(a.x, s) + mul(a.y, c)}
}
func (a pt) angleTo(b pt) float64 { return atan2(a.cross(b), a.dot(b)) }

// Outline returns the area p covers when stroked, as a path to fill with the
// nonzero rule. tol is how far a flattened curve may stray, in p's units. An
// outline of more than maxPoints points, or dashes that would cut p more
// often than that, is ErrTooComplex.
func (s Stroke) Outline(p *Path, tol float64) (*Path, error) {
	out := &Path{}
	if !(s.Width > 0) {
		return out, nil
	}
	hw := s.Width / 2
	pattern := s.pattern()
	cuts, ok := maxPoints, true
	p.Flatten(tol, func(flat []float64, closed bool) {
		if !ok {
			return
		}
		var poly []pt
		for i := 0; i < len(flat); i += 2 {
			q := pt{flat[i], flat[i+1]}
			if len(poly) == 0 || q != poly[len(poly)-1] {
				poly = append(poly, q)
			}
		}
		if closed && len(poly) > 1 && poly[0] == poly[len(poly)-1] {
			poly = poly[:len(poly)-1]
		}
		var pieces [][]pt
		pieces, ok = s.dash(poly, closed, pattern, &cuts)
		for _, piece := range pieces {
			if ok = s.outline(out, piece, closed && len(pattern) == 0, hw, tol) && len(out.ops) <= maxPoints; !ok {
				return
			}
		}
	})
	if !ok {
		return nil, ErrTooComplex
	}
	return out, nil
}

// pattern is the dash list SVG would use: doubled when odd, none at all when
// a length is negative or they add up to nothing, or to more than a float
// holds.
func (s Stroke) pattern() []float64 {
	var sum float64
	for _, d := range s.Dashes {
		if d < 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			return nil
		}
		sum += d
	}
	if !(sum > 0) || math.IsInf(sum, 0) {
		return nil
	}
	if len(s.Dashes)%2 == 1 {
		return append(append([]float64(nil), s.Dashes...), s.Dashes...)
	}
	return s.Dashes
}

// dash cuts a polyline into the dashes pattern leaves on. Each cut spends
// one of *cuts, and it reports false once they run out.
func (s Stroke) dash(poly []pt, closed bool, pattern []float64, cuts *int) ([][]pt, bool) {
	if len(pattern) == 0 {
		return [][]pt{poly}, true
	}
	var total float64
	for _, d := range pattern {
		total += d
	}
	// Start part of the way into the pattern, as the offset says.
	offset := math.Mod(s.DashOffset, total)
	if offset < 0 {
		offset += total
	}
	i, left := 0, pattern[0]
	for offset > 0 {
		if offset < left {
			left -= offset
			break
		}
		offset -= left
		i = (i + 1) % len(pattern)
		left = pattern[i]
	}
	points := poly
	if closed && len(poly) > 1 {
		points = append(append([]pt(nil), poly...), poly[0])
	}
	var out [][]pt
	var cur []pt
	on := i%2 == 0
	if on {
		cur = []pt{points[0]}
	}
	for k := 1; k < len(points); k++ {
		a, b := points[k-1], points[k]
		_, seg := unit(a, b)
		var pos float64
		for seg-pos > left {
			if *cuts--; *cuts < 0 {
				return nil, false
			}
			pos += left
			at := lerp(a, b, pos/seg)
			if on {
				out = append(out, append(cur, at))
				cur = nil
			} else {
				cur = []pt{at}
			}
			on = !on
			i = (i + 1) % len(pattern)
			left = pattern[i]
		}
		left -= seg - pos
		if on {
			cur = append(cur, b)
		}
	}
	if on && len(cur) > 0 {
		out = append(out, cur)
	}
	return out, true
}

// outline adds the outline of one polyline: around it and back for an open
// one, or one contour each side for a closed one. It reports false for a
// contour of more than maxPoints points.
func (s Stroke) outline(out *Path, poly []pt, closed bool, hw, tol float64) bool {
	if len(poly) == 0 {
		return true
	}
	if len(poly) == 1 {
		s.dot(out, poly[0], hw, tol)
		return true
	}
	if closed && len(poly) > 2 {
		ring := append(append([]pt(nil), poly...), poly[0], poly[1])
		outer, ok := s.side(ring, true, hw, tol)
		if !ok {
			return false
		}
		emit(out, outer)
		reversed := make([]pt, len(poly))
		for i, q := range poly {
			reversed[len(poly)-1-i] = q
		}
		ring = append(append([]pt(nil), reversed...), reversed[0], reversed[1])
		inner, ok := s.side(ring, true, hw, tol)
		if !ok {
			return false
		}
		emit(out, inner)
		return true
	}
	if closed {
		poly = append(poly, poly[0])
	}
	reversed := make([]pt, len(poly))
	for i, q := range poly {
		reversed[len(poly)-1-i] = q
	}
	contour, ok := s.side(poly, false, hw, tol)
	if !ok {
		return false
	}
	end, _ := unit(poly[len(poly)-2], poly[len(poly)-1])
	contour = s.cap(contour, poly[len(poly)-1], end, hw, tol)
	back, ok := s.side(reversed, false, hw, tol)
	if !ok {
		return false
	}
	contour = append(contour, back...)
	start, _ := unit(poly[1], poly[0])
	contour = s.cap(contour, poly[0], start, hw, tol)
	emit(out, contour)
	return true
}

func emit(out *Path, contour []pt) {
	if len(contour) < 3 {
		return
	}
	out.MoveTo(contour[0].x, contour[0].y)
	for _, q := range contour[1:] {
		out.LineTo(q.x, q.y)
	}
	out.Close()
}

// side walks a polyline and returns its offset on the normal's side, with
// the joins between its segments. A closed polyline comes with its first two
// points repeated at the end, so every corner has a segment on each side. It
// reports false once the offset passes maxPoints points.
func (s Stroke) side(poly []pt, closed bool, hw, tol float64) ([]pt, bool) {
	var out []pt
	first := 1
	if !closed {
		d, _ := unit(poly[0], poly[1])
		out = append(out, along(poly[0], d.normal(), hw))
	}
	for k := first; k < len(poly)-1; k++ {
		d0, _ := unit(poly[k-1], poly[k])
		d1, _ := unit(poly[k], poly[k+1])
		if out = s.join(out, poly[k], d0, d1, hw, tol); len(out) > maxPoints {
			return nil, false
		}
	}
	if !closed {
		n := len(poly)
		d, _ := unit(poly[n-2], poly[n-1])
		out = append(out, along(poly[n-1], d.normal(), hw))
	}
	return out, true
}

// join adds the corner at p from direction d0 to d1. On the inside of the
// turn the outline goes through p itself, so the two segments overlap rather
// than leave a gap the nonzero rule would see.
func (s Stroke) join(out []pt, p, d0, d1 pt, hw, tol float64) []pt {
	n0, n1 := d0.normal(), d1.normal()
	a, b := along(p, n0, hw), along(p, n1, hw)
	cross, dot := d0.cross(d1), d0.dot(d1)
	if cross > 0 {
		return append(out, a, p, b)
	}
	if cross == 0 && dot > 0 {
		return append(out, a)
	}
	switch s.Join {
	case MiterJoin:
		limit := s.MiterLimit
		if limit == 0 {
			limit = 4
		}
		if dot > -1 && mul(mul(limit, limit), 1+dot) >= 2 {
			tip := p.add(n0.add(n1).scale(hw / (1 + dot)))
			return append(out, a, tip, b)
		}
	case RoundJoin:
		return s.arc(append(out, a), p, n0, n0.angleTo(n1), hw, tol, b)
	}
	return append(out, a, b)
}

// cap ends a stroke at p, heading in d, from the normal's side to the other.
func (s Stroke) cap(out []pt, p, d pt, hw, tol float64) []pt {
	n := d.normal()
	switch s.Cap {
	case SquareCap:
		return append(out, along(along(p, n, hw), d, hw), along(along(p, n, -hw), d, hw))
	case RoundCap:
		return s.arc(out, p, n, -math.Pi, hw, tol, along(p, n, -hw))
	}
	return out
}

// arcSteps is the most pieces half a turn of an arc takes. It keeps an arc
// within tol of its circle up to a radius of about 50,000 tol; a larger one
// shows only its gentle edge on the canvas, if any of it.
const arcSteps = 1024

// arc adds points on the circle of radius hw around p, from direction from,
// turning by sweep, and ends exactly at end.
func (s Stroke) arc(out []pt, p, from pt, sweep, hw, tol float64, end pt) []pt {
	if sweep == math.Pi {
		sweep = -math.Pi
	}
	step := math.Pi / 2
	if tol < hw {
		step = min(step, 2*acos(1-tol/hw))
	}
	step = max(step, math.Pi/arcSteps)
	n := 1
	if pieces := math.Ceil(math.Abs(sweep) / step); pieces > 1 {
		n = int(min(pieces, 2*arcSteps))
	}
	// Chords cut inside the circle, so the points between them sit just
	// outside it, by as much as keeps the arc's area.
	a := math.Abs(sweep) / float64(n)
	sin, _ := sinCos(a)
	r := mul(hw, math.Sqrt(a/sin))
	for k := 1; k < n; k++ {
		out = append(out, along(p, from.rotate(mul(sweep, float64(k)/float64(n))), r))
	}
	return append(out, end)
}

// dot draws a zero-length subpath: nothing, a disc or a square.
func (s Stroke) dot(out *Path, p pt, hw, tol float64) {
	switch s.Cap {
	case RoundCap:
		start := along(p, pt{1, 0}, hw)
		emit(out, s.arc([]pt{start}, p, pt{1, 0}, 2*math.Pi-1e-12, hw, tol, start))
	case SquareCap:
		emit(out, []pt{{p.x - hw, p.y - hw}, {p.x + hw, p.y - hw}, {p.x + hw, p.y + hw}, {p.x - hw, p.y + hw}})
	}
}
