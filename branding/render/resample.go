package render

import (
	"image"
	"math"
)

// catmullRom is the Catmull-Rom cubic: sharp, with a small negative lobe.
func catmullRom(x float64) float64 {
	x = math.Abs(x)
	switch {
	case x < 1:
		return mul(mul(1.5, x)-2.5, mul(x, x)) + 1
	case x < 2:
		return mul(mul(mul(-0.5, x)+2.5, x)-4, x) + 2
	}
	return 0
}

const weightBits = 14

// taps are the source pixels one output pixel draws on and their weights,
// which add up to exactly 1 << weightBits.
type taps struct {
	start int
	w     []int32
}

// filterTaps works out the taps that take n pixels to size. Shrinking
// widens the filter so every source pixel counts; pixels past the edge
// repeat the edge.
func filterTaps(n, size int) []taps {
	scale := float64(n) / float64(size)
	support, widen := 2.0, 1.0
	if scale > 1 {
		support, widen = 2*scale, scale
	}
	out := make([]taps, size)
	for i := range out {
		center := mul(float64(i)+0.5, scale)
		lo, hi := int(math.Floor(center-support)), int(math.Ceil(center+support))
		first, last := min(max(lo, 0), n-1), min(max(hi, 0), n-1)
		ws := make([]float64, last-first+1)
		var sum float64
		for j := lo; j <= hi; j++ {
			w := catmullRom((float64(j) + 0.5 - center) / widen)
			ws[min(max(j, 0), n-1)-first] += w
			sum += w
		}
		q := make([]int32, len(ws))
		var total int32
		biggest := 0
		for k, w := range ws {
			q[k] = int32(math.Round(w / sum * (1 << weightBits)))
			total += q[k]
			if math.Abs(w) > math.Abs(ws[biggest]) {
				biggest = k
			}
		}
		q[biggest] += 1<<weightBits - total
		out[i] = taps{start: first, w: q}
	}
	return out
}

// rowReader reads a row of src as premultiplied 16-bit RGBA.
func rowReader(src image.Image) func(y int, row []uint32) {
	b := src.Bounds()
	if s, ok := src.(*image.RGBA64); ok {
		return func(y int, row []uint32) {
			i := s.PixOffset(b.Min.X, b.Min.Y+y)
			for x := 0; x < b.Dx(); x++ {
				r, g, bl, a := pixel(s, i+8*x)
				row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = r, g, bl, a
			}
		}
	}
	if s, ok := src.(image.RGBA64Image); ok {
		return func(y int, row []uint32) {
			for x := 0; x < b.Dx(); x++ {
				c := s.RGBA64At(b.Min.X+x, b.Min.Y+y)
				row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = uint32(c.R), uint32(c.G), uint32(c.B), uint32(c.A)
			}
		}
	}
	return func(y int, row []uint32) {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = r, g, bl, a
		}
	}
}

// Resize scales src to w × h with a Catmull-Rom filter, in premultiplied
// 16-bit color, in integer arithmetic: the same bits on every machine. It
// keeps only a few filtered rows in memory, however large src is.
func Resize(src image.Image, w, h int) *image.RGBA64 {
	out := image.NewRGBA64(image.Rect(0, 0, w, h))
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || sw <= 0 || sh <= 0 {
		return out
	}
	xt, yt := filterTaps(sw, w), filterTaps(sh, h)
	window := 0
	for _, t := range yt {
		window = max(window, len(t.w))
	}
	read := rowReader(src)
	srow := make([]uint32, 4*sw)
	ring := make([][]int64, window)
	held := make([]int, window)
	for i := range ring {
		ring[i], held[i] = make([]int64, 4*w), -1
	}
	// filtered returns source row j filtered across, keeping it while the
	// rows below still need it.
	filtered := func(j int) []int64 {
		slot := j % window
		if held[slot] == j {
			return ring[slot]
		}
		read(j, srow)
		dst := ring[slot]
		for x, t := range xt {
			var r, g, bl, a int64
			for k, wt := range t.w {
				i := 4 * (t.start + k)
				r += int64(wt) * int64(srow[i])
				g += int64(wt) * int64(srow[i+1])
				bl += int64(wt) * int64(srow[i+2])
				a += int64(wt) * int64(srow[i+3])
			}
			dst[4*x], dst[4*x+1], dst[4*x+2], dst[4*x+3] = r, g, bl, a
		}
		held[slot] = j
		return dst
	}
	rows := make([][]int64, window)
	const half = 1 << (2*weightBits - 1)
	clamp := func(v, hi int64) uint32 { return uint32(min(max(v, 0), hi)) }
	for y, t := range yt {
		for k := range t.w {
			rows[k] = filtered(t.start + k)
		}
		for x := 0; x < w; x++ {
			var acc [4]int64
			for k, wt := range t.w {
				row := rows[k][4*x : 4*x+4]
				acc[0] += int64(wt) * row[0]
				acc[1] += int64(wt) * row[1]
				acc[2] += int64(wt) * row[2]
				acc[3] += int64(wt) * row[3]
			}
			a := clamp((acc[3]+half)>>(2*weightBits), 0xffff)
			setPixel(out, out.PixOffset(x, y),
				clamp((acc[0]+half)>>(2*weightBits), int64(a)),
				clamp((acc[1]+half)>>(2*weightBits), int64(a)),
				clamp((acc[2]+half)>>(2*weightBits), int64(a)), a)
		}
	}
	return out
}
