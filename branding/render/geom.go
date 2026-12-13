package render

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// mul rounds a product before anything is added to it. Go may fuse a
// multiply and an add into one instruction on some processors and not on
// others, unless a conversion rounds the product first; this keeps every
// machine's result bit for bit the same.
func mul(a, b float64) float64 { return float64(a * b) }

// hypot is the length of (x, y), from a sqrt that every machine rounds alike.
func hypot(x, y float64) float64 { return math.Sqrt(mul(x, x) + mul(y, y)) }

// Matrix is an affine transform [a b c d e f]: x' = a·x + c·y + e and
// y' = b·x + d·y + f, as SVG writes it.
type Matrix [6]float64

// Identity leaves every point where it is.
var Identity = Matrix{1, 0, 0, 1, 0, 0}

// Multiply returns m × n, which applies n first.
func (m Matrix) Multiply(n Matrix) Matrix {
	return Matrix{
		mul(m[0], n[0]) + mul(m[2], n[1]),
		mul(m[1], n[0]) + mul(m[3], n[1]),
		mul(m[0], n[2]) + mul(m[2], n[3]),
		mul(m[1], n[2]) + mul(m[3], n[3]),
		mul(m[0], n[4]) + mul(m[2], n[5]) + m[4],
		mul(m[1], n[4]) + mul(m[3], n[5]) + m[5],
	}
}

// Apply maps a point.
func (m Matrix) Apply(x, y float64) (float64, float64) {
	return mul(m[0], x) + mul(m[2], y) + m[4], mul(m[1], x) + mul(m[3], y) + m[5]
}

// Inverse undoes m, unless m flattens the plane.
func (m Matrix) Inverse() (Matrix, bool) {
	det := mul(m[0], m[3]) - mul(m[1], m[2])
	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return Matrix{}, false
	}
	return Matrix{
		m[3] / det, -m[1] / det, -m[2] / det, m[0] / det,
		(mul(m[2], m[5]) - mul(m[3], m[4])) / det,
		(mul(m[1], m[4]) - mul(m[0], m[5])) / det,
	}, true
}

// Scale is the most m stretches any direction: its largest singular value.
func (m Matrix) Scale() float64 {
	a, b, c, d := m[0], m[1], m[2], m[3]
	s := mul(a, a) + mul(b, b) + mul(c, c) + mul(d, d)
	e := mul(a, a) + mul(b, b) - mul(c, c) - mul(d, d)
	f := mul(a, c) + mul(b, d)
	return math.Sqrt((s + math.Sqrt(mul(e, e)+mul(4*f, f))) / 2)
}

// sinCosDeg is the sine and cosine of an angle in degrees, exact at right
// angles. Whole turns come off exactly before the angle becomes radians.
func sinCosDeg(deg float64) (float64, float64) {
	deg = math.Mod(deg, 360)
	if math.Mod(deg, 90) == 0 {
		switch (int(deg/90) + 4) % 4 {
		case 0:
			return 0, 1
		case 1:
			return 1, 0
		case 2:
			return 0, -1
		default:
			return -1, 0
		}
	}
	return sinCos(mul(deg, math.Pi/180))
}

// tanDeg is the tangent of an angle in degrees.
func tanDeg(deg float64) float64 {
	s, c := sinCosDeg(deg)
	return s / c
}

// scanner reads the numbers of SVG's attribute grammars.
type scanner struct {
	s string
	i int
}

func (sc *scanner) done() bool { return sc.i >= len(sc.s) }

func (sc *scanner) space() {
	for sc.i < len(sc.s) && strings.IndexByte(" \t\n\r\f", sc.s[sc.i]) >= 0 {
		sc.i++
	}
}

// separator skips white space with at most one comma in it.
func (sc *scanner) separator() {
	sc.space()
	if sc.i < len(sc.s) && sc.s[sc.i] == ',' {
		sc.i++
		sc.space()
	}
}

func digit(b byte) bool { return b >= '0' && b <= '9' }

// number reads a number: digits, a point, digits, and an exponent.
func (sc *scanner) number() (float64, bool) {
	start, i := sc.i, sc.i
	if i < len(sc.s) && (sc.s[i] == '+' || sc.s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(sc.s) && digit(sc.s[i]) {
		i++
		digits++
	}
	if i < len(sc.s) && sc.s[i] == '.' {
		i++
		for i < len(sc.s) && digit(sc.s[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return 0, false
	}
	if i < len(sc.s) && (sc.s[i] == 'e' || sc.s[i] == 'E') {
		j := i + 1
		if j < len(sc.s) && (sc.s[j] == '+' || sc.s[j] == '-') {
			j++
		}
		if j < len(sc.s) && digit(sc.s[j]) {
			for j < len(sc.s) && digit(sc.s[j]) {
				j++
			}
			i = j
		}
	}
	v, err := strconv.ParseFloat(sc.s[start:i], 64)
	if err != nil || math.IsInf(v, 0) {
		return 0, false
	}
	sc.i = i
	return v, true
}

// numbers reads n numbers, separated as SVG allows.
func (sc *scanner) numbers(n int) ([]float64, bool) {
	out := make([]float64, n)
	for k := range out {
		if k > 0 {
			sc.separator()
		}
		v, ok := sc.number()
		if !ok {
			return nil, false
		}
		out[k] = v
	}
	return out, true
}

// flag reads an arc flag: a single 0 or 1, which may touch what follows.
func (sc *scanner) flag() (bool, bool) {
	if sc.i < len(sc.s) && (sc.s[sc.i] == '0' || sc.s[sc.i] == '1') {
		sc.i++
		return sc.s[sc.i-1] == '1', true
	}
	return false, false
}

var errTransform = errors.New("unreadable transform")

// ParseTransform reads a transform attribute: a list of matrix, translate,
// scale, rotate, skewX and skewY, applied right to left.
func ParseTransform(s string) (Matrix, error) {
	sc := scanner{s: s}
	out := Identity
	for {
		sc.separator()
		if sc.done() {
			return out, nil
		}
		start := sc.i
		for sc.i < len(sc.s) && (sc.s[sc.i] >= 'a' && sc.s[sc.i] <= 'z' || sc.s[sc.i] >= 'A' && sc.s[sc.i] <= 'Z') {
			sc.i++
		}
		name := sc.s[start:sc.i]
		sc.space()
		if sc.done() || sc.s[sc.i] != '(' {
			return Identity, errTransform
		}
		sc.i++
		var args []float64
		for {
			sc.separator()
			if sc.done() {
				return Identity, errTransform
			}
			if sc.s[sc.i] == ')' {
				sc.i++
				break
			}
			v, ok := sc.number()
			if !ok {
				return Identity, errTransform
			}
			args = append(args, v)
		}
		var t Matrix
		switch n := len(args); {
		case name == "matrix" && n == 6:
			copy(t[:], args)
		case name == "translate" && (n == 1 || n == 2):
			t = Matrix{1, 0, 0, 1, args[0], 0}
			if n == 2 {
				t[5] = args[1]
			}
		case name == "scale" && (n == 1 || n == 2):
			t = Matrix{args[0], 0, 0, args[0], 0, 0}
			if n == 2 {
				t[3] = args[1]
			}
		case name == "rotate" && (n == 1 || n == 3):
			sin, cos := sinCosDeg(args[0])
			t = Matrix{cos, sin, -sin, cos, 0, 0}
			if n == 3 {
				t = Matrix{1, 0, 0, 1, args[1], args[2]}.Multiply(t).Multiply(Matrix{1, 0, 0, 1, -args[1], -args[2]})
			}
		case name == "skewX" && n == 1:
			t = Matrix{1, 0, tanDeg(args[0]), 1, 0, 0}
		case name == "skewY" && n == 1:
			t = Matrix{1, tanDeg(args[0]), 0, 1, 0, 0}
		default:
			return Identity, errTransform
		}
		out = out.Multiply(t)
	}
}

// Op is a path command.
type Op uint8

const (
	OpMove Op = iota
	OpLine
	OpQuad
	OpCube
	OpClose
)

// pointsOf is how many coordinates each command carries.
var pointsOf = [...]int{OpMove: 2, OpLine: 2, OpQuad: 4, OpCube: 6, OpClose: 0}

// Path is a list of drawing commands with absolute coordinates.
type Path struct {
	ops []Op
	pts []float64
}

func (p *Path) MoveTo(x, y float64) { p.ops = append(p.ops, OpMove); p.pts = append(p.pts, x, y) }
func (p *Path) LineTo(x, y float64) { p.ops = append(p.ops, OpLine); p.pts = append(p.pts, x, y) }
func (p *Path) QuadTo(x1, y1, x, y float64) {
	p.ops = append(p.ops, OpQuad)
	p.pts = append(p.pts, x1, y1, x, y)
}
func (p *Path) CubeTo(x1, y1, x2, y2, x, y float64) {
	p.ops = append(p.ops, OpCube)
	p.pts = append(p.pts, x1, y1, x2, y2, x, y)
}
func (p *Path) Close() { p.ops = append(p.ops, OpClose) }

// Empty reports whether the path draws nothing at all.
func (p *Path) Empty() bool { return len(p.ops) == 0 }

// Walk calls fn with each command and its points.
func (p *Path) Walk(fn func(op Op, pts []float64)) {
	i := 0
	for _, op := range p.ops {
		n := pointsOf[op]
		fn(op, p.pts[i:i+n])
		i += n
	}
}

// Transform returns the path with every point mapped by m.
func (p *Path) Transform(m Matrix) *Path {
	out := &Path{ops: append([]Op(nil), p.ops...), pts: make([]float64, len(p.pts))}
	for i := 0; i < len(p.pts); i += 2 {
		out.pts[i], out.pts[i+1] = m.Apply(p.pts[i], p.pts[i+1])
	}
	return out
}

// Append adds q's commands after p's.
func (p *Path) Append(q *Path) {
	p.ops = append(p.ops, q.ops...)
	p.pts = append(p.pts, q.pts...)
}

func command(b byte) bool { return strings.IndexByte("MmZzLlHhVvCcSsQqTtAa", b) >= 0 }

// argsOf is how many numbers each path command takes.
var argsOf = map[byte]int{'M': 2, 'L': 2, 'H': 1, 'V': 1, 'C': 6, 'S': 4, 'Q': 4, 'T': 2, 'A': 7, 'Z': 0}

// ParsePathData reads SVG path data. Like a browser, it draws everything
// before the first error and nothing after it.
func ParsePathData(d string) *Path {
	p := &Path{}
	sc := scanner{s: d}
	var cmd, prev byte
	var cx, cy, sx, sy, kx, ky float64 // current point, subpath start, last control point
	for {
		sc.separator()
		if sc.done() {
			return p
		}
		if command(sc.s[sc.i]) {
			cmd = sc.s[sc.i]
			sc.i++
			sc.space()
		} else if cmd == 0 || cmd == 'Z' || cmd == 'z' {
			return p
		}
		if p.Empty() && cmd != 'M' && cmd != 'm' {
			return p
		}
		upper := cmd &^ 0x20
		rel := cmd != upper
		var a []float64
		if upper == 'A' {
			v, ok := sc.numbers(3)
			if !ok {
				return p
			}
			sc.separator()
			large, ok1 := sc.flag()
			sc.separator()
			sweep, ok2 := sc.flag()
			sc.separator()
			end, ok3 := sc.numbers(2)
			if !ok1 || !ok2 || !ok3 {
				return p
			}
			a = append(v, b2f(large), b2f(sweep), end[0], end[1])
		} else if n := argsOf[upper]; n > 0 {
			var ok bool
			if a, ok = sc.numbers(n); !ok {
				return p
			}
		}
		if rel {
			switch upper {
			case 'H':
				a[0] += cx
			case 'V':
				a[0] += cy
			case 'A':
				a[5], a[6] = a[5]+cx, a[6]+cy
			default:
				for i := 0; i+1 < len(a); i += 2 {
					a[i], a[i+1] = a[i]+cx, a[i+1]+cy
				}
			}
		}
		switch upper {
		case 'M':
			p.MoveTo(a[0], a[1])
			cx, cy, sx, sy = a[0], a[1], a[0], a[1]
			cmd = 'L' | cmd&0x20 // further pairs are lines
		case 'L':
			p.LineTo(a[0], a[1])
			cx, cy = a[0], a[1]
		case 'H':
			p.LineTo(a[0], cy)
			cx = a[0]
		case 'V':
			p.LineTo(cx, a[0])
			cy = a[0]
		case 'C':
			p.CubeTo(a[0], a[1], a[2], a[3], a[4], a[5])
			kx, ky, cx, cy = a[2], a[3], a[4], a[5]
		case 'S':
			x1, y1 := cx, cy
			if prev == 'C' || prev == 'S' {
				x1, y1 = 2*cx-kx, 2*cy-ky
			}
			p.CubeTo(x1, y1, a[0], a[1], a[2], a[3])
			kx, ky, cx, cy = a[0], a[1], a[2], a[3]
		case 'Q':
			p.QuadTo(a[0], a[1], a[2], a[3])
			kx, ky, cx, cy = a[0], a[1], a[2], a[3]
		case 'T':
			x1, y1 := cx, cy
			if prev == 'Q' || prev == 'T' {
				x1, y1 = 2*cx-kx, 2*cy-ky
			}
			p.QuadTo(x1, y1, a[0], a[1])
			kx, ky, cx, cy = x1, y1, a[0], a[1]
		case 'A':
			p.arcTo(cx, cy, a[0], a[1], a[2], a[3] == 1, a[4] == 1, a[5], a[6])
			cx, cy = a[5], a[6]
		case 'Z':
			p.Close()
			cx, cy = sx, sy
		}
		prev = upper
	}
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// arcTo adds an elliptical arc as cubic curves of at most a quarter turn
// each, from SVG's endpoint form through its center form.
func (p *Path) arcTo(x1, y1, rx, ry, rotation float64, large, sweep bool, x2, y2 float64) {
	if x1 == x2 && y1 == y2 {
		return
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	if rx == 0 || ry == 0 {
		p.LineTo(x2, y2)
		return
	}
	sin, cos := sinCosDeg(rotation)
	dx, dy := (x1-x2)/2, (y1-y2)/2
	x1p := mul(cos, dx) + mul(sin, dy)
	y1p := mul(cos, dy) - mul(sin, dx)
	if lambda := mul(x1p, x1p)/mul(rx, rx) + mul(y1p, y1p)/mul(ry, ry); lambda > 1 {
		s := math.Sqrt(lambda)
		rx, ry = mul(rx, s), mul(ry, s)
	}
	rx2, ry2 := mul(rx, rx), mul(ry, ry)
	num := mul(rx2, ry2) - mul(rx2, mul(y1p, y1p)) - mul(ry2, mul(x1p, x1p))
	den := mul(rx2, mul(y1p, y1p)) + mul(ry2, mul(x1p, x1p))
	coef := 0.0
	if num > 0 && den > 0 {
		coef = math.Sqrt(num / den)
	}
	if large == sweep {
		coef = -coef
	}
	cxp, cyp := mul(coef, mul(rx, y1p)/ry), -mul(coef, mul(ry, x1p)/rx)
	cx := mul(cos, cxp) - mul(sin, cyp) + (x1+x2)/2
	cy := mul(sin, cxp) + mul(cos, cyp) + (y1+y2)/2
	angle := func(ux, uy, vx, vy float64) float64 {
		return atan2(mul(ux, vy)-mul(uy, vx), mul(ux, vx)+mul(uy, vy))
	}
	ux, uy := (x1p-cxp)/rx, (y1p-cyp)/ry
	vx, vy := (-x1p-cxp)/rx, (-y1p-cyp)/ry
	theta := angle(1, 0, ux, uy)
	delta := angle(ux, uy, vx, vy)
	if !sweep && delta > 0 {
		delta -= 2 * math.Pi
	} else if sweep && delta < 0 {
		delta += 2 * math.Pi
	}
	n := max(1, int(math.Ceil(math.Abs(delta)/(math.Pi/2)-1e-9)))
	step := delta / float64(n)
	k := 4.0 / 3 * tan(step/4)
	at := func(ux, uy float64) (float64, float64) {
		x, y := mul(rx, ux), mul(ry, uy)
		return mul(cos, x) - mul(sin, y) + cx, mul(sin, x) + mul(cos, y) + cy
	}
	for i := 0; i < n; i++ {
		t1 := theta + mul(step, float64(i))
		t2 := t1 + step
		s1, c1 := sinCos(t1)
		s2, c2 := sinCos(t2)
		ax, ay := at(c1-mul(k, s1), s1+mul(k, c1))
		bx, by := at(c2+mul(k, s2), s2-mul(k, c2))
		ex, ey := at(c2, s2)
		if i == n-1 {
			ex, ey = x2, y2
		}
		p.CubeTo(ax, ay, bx, by, ex, ey)
	}
}

// pieces is how many straight lines keep a curve within tol, from how far
// its control points bend (its second differences).
func pieces(bend, tol, factor float64) int {
	if !(bend > 0) || !(tol > 0) {
		return 1
	}
	n := math.Ceil(math.Sqrt(mul(factor, bend) / tol))
	return int(min(max(n, 1), 4096))
}

// Flatten turns the path into straight lines no further than tol from its
// curves, one subpath at a time: fn gets the points as x, y pairs and whether
// the subpath was closed. A subpath that only moves draws nothing and is
// skipped. The slice is reused between calls.
func (p *Path) Flatten(tol float64, fn func(pts []float64, closed bool)) {
	var pts []float64
	var sx, sy, cx, cy float64
	drawn, open := false, false
	flush := func(closed bool) {
		if drawn && len(pts) >= 2 {
			fn(pts, closed)
		}
		pts, drawn, open = pts[:0], false, false
	}
	begin := func() {
		if !open {
			pts = append(pts[:0], cx, cy)
			sx, sy, open = cx, cy, true
		}
	}
	p.Walk(func(op Op, a []float64) {
		switch op {
		case OpMove:
			flush(false)
			cx, cy = a[0], a[1]
			begin()
		case OpLine:
			begin()
			pts = append(pts, a[0], a[1])
			cx, cy, drawn = a[0], a[1], true
		case OpQuad:
			begin()
			n := pieces(hypot(cx-2*a[0]+a[2], cy-2*a[1]+a[3]), tol, 0.25)
			for k := 1; k <= n; k++ {
				t := float64(k) / float64(n)
				mt := 1 - t
				b0, b1, b2 := mul(mt, mt), 2*mul(mt, t), mul(t, t)
				pts = append(pts, mul(b0, cx)+mul(b1, a[0])+mul(b2, a[2]), mul(b0, cy)+mul(b1, a[1])+mul(b2, a[3]))
			}
			pts[len(pts)-2], pts[len(pts)-1] = a[2], a[3]
			cx, cy, drawn = a[2], a[3], true
		case OpCube:
			begin()
			bend := max(hypot(cx-2*a[0]+a[2], cy-2*a[1]+a[3]), hypot(a[0]-2*a[2]+a[4], a[1]-2*a[3]+a[5]))
			n := pieces(bend, tol, 0.75)
			for k := 1; k <= n; k++ {
				t := float64(k) / float64(n)
				mt := 1 - t
				mt2, t2 := mul(mt, mt), mul(t, t)
				b0, b1, b2, b3 := mul(mt2, mt), 3*mul(mt2, t), 3*mul(mt, t2), mul(t2, t)
				pts = append(pts,
					mul(b0, cx)+mul(b1, a[0])+mul(b2, a[2])+mul(b3, a[4]),
					mul(b0, cy)+mul(b1, a[1])+mul(b2, a[3])+mul(b3, a[5]))
			}
			pts[len(pts)-2], pts[len(pts)-1] = a[4], a[5]
			cx, cy, drawn = a[4], a[5], true
		case OpClose:
			if open {
				drawn = true
				flush(true)
			}
			cx, cy = sx, sy
		}
	})
	flush(false)
}

// segments is how many points Flatten makes of the path at tol, worked out
// without making them.
func (p *Path) segments(tol float64) int {
	n := 0
	var sx, sy, cx, cy float64
	p.Walk(func(op Op, a []float64) {
		switch op {
		case OpMove:
			n++
			sx, sy, cx, cy = a[0], a[1], a[0], a[1]
		case OpLine:
			n++
			cx, cy = a[0], a[1]
		case OpQuad:
			n += pieces(hypot(cx-2*a[0]+a[2], cy-2*a[1]+a[3]), tol, 0.25)
			cx, cy = a[2], a[3]
		case OpCube:
			bend := max(hypot(cx-2*a[0]+a[2], cy-2*a[1]+a[3]), hypot(a[0]-2*a[2]+a[4], a[1]-2*a[3]+a[5]))
			n += pieces(bend, tol, 0.75)
			cx, cy = a[4], a[5]
		case OpClose:
			cx, cy = sx, sy
		}
	})
	return n
}

// Bounds is the box around the path's geometry: its curves' extremes, not
// their control points.
func (p *Path) Bounds() (x0, y0, x1, y1 float64, ok bool) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	add := func(x, y float64) {
		x0, y0, x1, y1, ok = min(x0, x), min(y0, y), max(x1, x), max(y1, y), true
	}
	var cx, cy float64
	p.Walk(func(op Op, a []float64) {
		switch op {
		case OpMove, OpLine:
			add(a[0], a[1])
			cx, cy = a[0], a[1]
		case OpQuad:
			for _, t := range []float64{quadExtreme(cx, a[0], a[2]), quadExtreme(cy, a[1], a[3])} {
				if t > 0 && t < 1 {
					mt := 1 - t
					b0, b1, b2 := mul(mt, mt), 2*mul(mt, t), mul(t, t)
					add(mul(b0, cx)+mul(b1, a[0])+mul(b2, a[2]), mul(b0, cy)+mul(b1, a[1])+mul(b2, a[3]))
				}
			}
			add(a[2], a[3])
			cx, cy = a[2], a[3]
		case OpCube:
			for _, t := range append(cubeExtremes(cx, a[0], a[2], a[4]), cubeExtremes(cy, a[1], a[3], a[5])...) {
				mt := 1 - t
				mt2, t2 := mul(mt, mt), mul(t, t)
				b0, b1, b2, b3 := mul(mt2, mt), 3*mul(mt2, t), 3*mul(mt, t2), mul(t2, t)
				add(mul(b0, cx)+mul(b1, a[0])+mul(b2, a[2])+mul(b3, a[4]), mul(b0, cy)+mul(b1, a[1])+mul(b2, a[3])+mul(b3, a[5]))
			}
			add(a[4], a[5])
			cx, cy = a[4], a[5]
		}
	})
	if !ok {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1, y1, true
}

// quadExtreme is where a quadratic's coordinate turns, if it does.
func quadExtreme(p0, p1, p2 float64) float64 {
	d := p0 - 2*p1 + p2
	if d == 0 {
		return -1
	}
	return (p0 - p1) / d
}

// cubeExtremes are where a cubic's coordinate turns, inside (0, 1).
func cubeExtremes(p0, p1, p2, p3 float64) []float64 {
	a := -p0 + 3*p1 - 3*p2 + p3
	b := 2 * (p0 - 2*p1 + p2)
	c := p1 - p0
	var roots []float64
	if a == 0 {
		if b != 0 {
			roots = append(roots, -c/b)
		}
	} else if disc := mul(b, b) - mul(4*a, c); disc >= 0 {
		s := math.Sqrt(disc)
		roots = append(roots, (-b+s)/(2*a), (-b-s)/(2*a))
	}
	out := roots[:0]
	for _, t := range roots {
		if t > 0 && t < 1 {
			out = append(out, t)
		}
	}
	return out
}
