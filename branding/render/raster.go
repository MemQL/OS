// Package render makes the pixels of a brand kit's icons the same way on
// every machine. It draws SVG artwork, resizes raster originals, outlines
// letters for monograms and writes PNG, ICO and ICNS files. Coverage,
// compositing and resizing are integer arithmetic; float products are rounded
// before they are summed, so no processor's fused multiply-add changes a bit;
// and the trigonometry is its own, not the platform's.
package render

import (
	"image"
	"math"
	"math/bits"
)

// FillRule decides which regions a shape's edges enclose.
type FillRule int

const (
	NonZero FillRule = iota
	EvenOdd
)

// Coordinates are fixed point, 1/256 of a pixel.
const (
	subShift = 8
	subScale = 1 << subShift
	subMask  = subScale - 1
	// full is the accumulated area of one whole pixel: 256 × 256 × 2.
	full = 1 << (2*subShift + 1)
)

// Rasterizer accumulates the edges of closed shapes in pixel space and
// resolves them into coverage. Each cell keeps the height its edges cross it
// by (cover) and twice the area they leave to their left (area), as in the
// classic cell rasterizers; the sweep then sums them along each row.
type Rasterizer struct {
	w, h                   int
	cover, area            []int32
	stride                 int
	minX, minY, maxX, maxY int
	startX, startY         int64
	x, y                   int64
	open                   bool
}

// NewRasterizer makes a rasterizer for a canvas of w × h pixels.
func NewRasterizer(w, h int) *Rasterizer {
	stride := w + 2
	r := &Rasterizer{w: w, h: h, stride: stride, cover: make([]int32, stride*(h+1)), area: make([]int32, stride*(h+1))}
	r.reset()
	return r
}

func (r *Rasterizer) reset() {
	r.minX, r.minY, r.maxX, r.maxY = math.MaxInt, math.MaxInt, -1, -1
	r.open = false
}

func fix(v float64) int64 {
	// v × 256 is exact in binary, so rounding it is the only rounding. What
	// is not a number lands on 0, and what is far off on a fixed edge: a
	// processor's own conversion of either would differ.
	f := math.Round(v * subScale)
	if f != f {
		return 0
	}
	return int64(max(min(f, 1<<40), -(1 << 40)))
}

// MoveTo starts a new shape, closing the one before.
func (r *Rasterizer) MoveTo(x, y float64) {
	r.Close()
	r.startX, r.startY = fix(x), fix(y)
	r.x, r.y = r.startX, r.startY
	r.open = true
}

// LineTo adds an edge from the current point.
func (r *Rasterizer) LineTo(x, y float64) {
	if !r.open {
		r.MoveTo(x, y)
		return
	}
	nx, ny := fix(x), fix(y)
	r.edge(r.x, r.y, nx, ny)
	r.x, r.y = nx, ny
}

// Close joins the current shape back to its start. A shape is closed anyway
// when the next begins or when it is rasterized.
func (r *Rasterizer) Close() {
	if r.open && (r.x != r.startX || r.y != r.startY) {
		r.edge(r.x, r.y, r.startX, r.startY)
	}
	r.x, r.y = r.startX, r.startY
}

// mulDiv is a × b / c truncated toward zero, through a 128-bit product. The
// callers clip, so |b| ≤ |c| and the quotient fits.
func mulDiv(a, b, c int64) int64 {
	abs := func(v int64) uint64 {
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	}
	hi, lo := bits.Mul64(abs(a), abs(b))
	if hi >= abs(c) {
		return 0
	}
	q, _ := bits.Div64(hi, lo, abs(c))
	if (a < 0) != (b < 0) != (c < 0) {
		return -int64(q)
	}
	return int64(q)
}

// edge clips an edge to the canvas and adds it. What lies above or below the
// canvas does nothing; what lies to its right cannot reach a pixel; what lies
// to its left still encloses the pixels to its right, so it is moved onto the
// left side.
func (r *Rasterizer) edge(x1, y1, x2, y2 int64) {
	if y1 == y2 {
		return
	}
	bottom := int64(r.h) << subShift
	if y1 <= 0 && y2 <= 0 || y1 >= bottom && y2 >= bottom {
		return
	}
	clipY := func(xa, ya, xb, yb, at int64) (int64, int64) {
		return xa + mulDiv(xb-xa, at-ya, yb-ya), at
	}
	if y1 < 0 {
		x1, y1 = clipY(x1, y1, x2, y2, 0)
	} else if y1 > bottom {
		x1, y1 = clipY(x1, y1, x2, y2, bottom)
	}
	if y2 < 0 {
		x2, y2 = clipY(x2, y2, x1, y1, 0)
	} else if y2 > bottom {
		x2, y2 = clipY(x2, y2, x1, y1, bottom)
	}
	right := int64(r.w) << subShift
	if x1 >= right && x2 >= right {
		r.maxX = max(r.maxX, r.w)
		return
	}
	if x1 < 0 || x2 < 0 {
		if x1 <= 0 && x2 <= 0 {
			r.line(0, y1, 0, y2)
			return
		}
		ym := y1 + mulDiv(y2-y1, -x1, x2-x1)
		if x1 < 0 {
			r.line(0, y1, 0, ym)
			x1, y1 = 0, ym
		} else {
			r.edge(x1, y1, 0, ym)
			r.line(0, ym, 0, y2)
			return
		}
	}
	if x1 > right || x2 > right {
		ym := y1 + mulDiv(y2-y1, right-x1, x2-x1)
		r.maxX = max(r.maxX, r.w)
		if x1 > right {
			x1, y1 = right, ym
		} else {
			x2, y2 = right, ym
		}
	}
	r.line(x1, y1, x2, y2)
}

// cell adds to the cell at (ex, ey).
func (r *Rasterizer) cell(ex, ey, cover, area int64) {
	if cover == 0 && area == 0 {
		return
	}
	i := int(ey)*r.stride + int(ex)
	r.cover[i] += int32(cover)
	r.area[i] += int32(area)
	r.minX, r.maxX = min(r.minX, int(ex)), max(r.maxX, int(ex))
	r.minY, r.maxY = min(r.minY, int(ey)), max(r.maxY, int(ey))
}

// floorDiv is a / b rounded down, with its remainder, for b > 0.
func floorDiv(a, b int64) (int64, int64) {
	q, m := a/b, a%b
	if m < 0 {
		q--
		m += b
	}
	return q, m
}

// line adds an edge already inside the canvas, one row of cells at a time.
func (r *Rasterizer) line(x1, y1, x2, y2 int64) {
	dx, dy := x2-x1, y2-y1
	if dy == 0 {
		return
	}
	ey1, ey2 := y1>>subShift, y2>>subShift
	fy1, fy2 := y1&subMask, y2&subMask
	if ey1 == ey2 {
		r.hline(ey1, x1, fy1, x2, fy2)
		return
	}
	incr, first := int64(1), int64(subScale)
	if dy < 0 {
		incr, first = -1, 0
	}
	if dx == 0 {
		ex := x1 >> subShift
		twoFx := (x1 - ex<<subShift) << 1
		delta := first - fy1
		r.cell(ex, ey1, delta, twoFx*delta)
		ey1 += incr
		delta = first + first - subScale
		for ey1 != ey2 {
			r.cell(ex, ey1, delta, twoFx*delta)
			ey1 += incr
		}
		delta = fy2 - subScale + first
		r.cell(ex, ey1, delta, twoFx*delta)
		return
	}
	p := (subScale - fy1) * dx
	if dy < 0 {
		p = fy1 * dx
		dy = -dy
	}
	delta, mod := floorDiv(p, dy)
	xFrom := x1 + delta
	r.hline(ey1, x1, fy1, xFrom, first)
	ey1 += incr
	if ey1 != ey2 {
		lift, rem := floorDiv(subScale*dx, dy)
		mod -= dy
		for ey1 != ey2 {
			delta = lift
			mod += rem
			if mod >= 0 {
				mod -= dy
				delta++
			}
			xTo := xFrom + delta
			r.hline(ey1, xFrom, subScale-first, xTo, first)
			xFrom = xTo
			ey1 += incr
		}
	}
	r.hline(ey1, xFrom, subScale-first, x2, fy2)
}

// hline adds the part of an edge inside one row of cells, from (x1, y1) to
// (x2, y2), where y is the height within the row.
func (r *Rasterizer) hline(ey, x1, y1, x2, y2 int64) {
	if y1 == y2 {
		return
	}
	ex1, ex2 := x1>>subShift, x2>>subShift
	fx1, fx2 := x1&subMask, x2&subMask
	if ex1 == ex2 {
		delta := y2 - y1
		r.cell(ex1, ey, delta, (fx1+fx2)*delta)
		return
	}
	p := (subScale - fx1) * (y2 - y1)
	first, incr := int64(subScale), int64(1)
	dx := x2 - x1
	if dx < 0 {
		p = fx1 * (y2 - y1)
		first, incr = 0, -1
		dx = -dx
	}
	delta, mod := floorDiv(p, dx)
	r.cell(ex1, ey, delta, (fx1+first)*delta)
	ex1 += incr
	y1 += delta
	if ex1 != ex2 {
		lift, rem := floorDiv(subScale*(y2-y1+delta), dx)
		mod -= dx
		for ex1 != ex2 {
			delta = lift
			mod += rem
			if mod >= 0 {
				mod -= dx
				delta++
			}
			r.cell(ex1, ey, delta, subScale*delta)
			y1 += delta
			ex1 += incr
		}
	}
	delta = y2 - y1
	r.cell(ex1, ey, delta, (fx2+subScale-first)*delta)
}

// alpha turns an accumulated area into coverage under a fill rule.
func alpha(acc int64, rule FillRule) uint16 {
	if acc < 0 {
		acc = -acc
	}
	if rule == EvenOdd {
		acc &= 2*full - 1
		if acc > full {
			acc = 2*full - acc
		}
	}
	return uint16(min(acc>>1, 0xffff))
}

// Rasterize closes the current shape and writes the coverage of everything
// added since the last call into dst, which must be clear, then starts
// afresh. It returns the bounds of the coverage it wrote; dst is untouched
// outside them, so clearing them makes dst ready again.
func (r *Rasterizer) Rasterize(rule FillRule, dst *image.Alpha16) image.Rectangle {
	r.Close()
	x0, y0, x1, y1 := r.w, r.h, -1, -1
	for y := r.minY; y <= min(r.maxY, r.h); y++ {
		row := y * r.stride
		var cover int64
		for x := r.minX; x <= r.maxX; x++ {
			cover += int64(r.cover[row+x])
			acc := cover<<(subShift+1) - int64(r.area[row+x])
			r.cover[row+x], r.area[row+x] = 0, 0
			if x >= r.w || y >= r.h {
				continue
			}
			if a := alpha(acc, rule); a != 0 {
				i := dst.PixOffset(x, y)
				dst.Pix[i], dst.Pix[i+1] = uint8(a>>8), uint8(a)
				x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x), max(y1, y)
			}
		}
	}
	r.reset()
	if x1 < 0 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1+1, y1+1)
}
