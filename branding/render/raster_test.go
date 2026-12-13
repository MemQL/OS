package render

import (
	"image"
	"math"
	"testing"
)

// coverage reads a mask's coverage at a pixel, from 0 to 1.
func coverage(m *image.Alpha16, x, y int) float64 {
	return float64(m.Alpha16At(x, y).A) / 0xffff
}

// rect adds a rectangle, clockwise unless reversed.
func rect(r *Rasterizer, x0, y0, x1, y1 float64, reversed bool) {
	pts := [][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	if reversed {
		pts = [][2]float64{{x0, y0}, {x0, y1}, {x1, y1}, {x1, y0}}
	}
	r.MoveTo(pts[0][0], pts[0][1])
	for _, p := range pts[1:] {
		r.LineTo(p[0], p[1])
	}
	r.Close()
}

// want compares every pixel of a mask with the coverage expected, row by row.
func want(t *testing.T, m *image.Alpha16, rows [][]float64) {
	t.Helper()
	for y, row := range rows {
		for x, c := range row {
			if got := coverage(m, x, y); math.Abs(got-c) > 1.0/512 {
				t.Errorf("coverage at (%d, %d) = %.4f, want %.4f", x, y, got, c)
			}
		}
	}
}

func rasterize(r *Rasterizer, rule FillRule) *image.Alpha16 {
	m := image.NewAlpha16(image.Rect(0, 0, r.w, r.h))
	r.Rasterize(rule, m)
	return m
}

func TestRasterizer_CoversWholePixels(t *testing.T) {
	r := NewRasterizer(4, 4)
	rect(r, 1, 1, 3, 3, false)
	want(t, rasterize(r, NonZero), [][]float64{
		{0, 0, 0, 0},
		{0, 1, 1, 0},
		{0, 1, 1, 0},
		{0, 0, 0, 0},
	})
}

func TestRasterizer_CoversPartsOfPixels(t *testing.T) {
	r := NewRasterizer(2, 2)
	rect(r, 0.5, 0.5, 1.5, 1.5, false)
	want(t, rasterize(r, NonZero), [][]float64{{0.25, 0.25}, {0.25, 0.25}})

	r = NewRasterizer(1, 1)
	rect(r, 0, 0, 1, 0.25, false)
	want(t, rasterize(r, NonZero), [][]float64{{0.25}})
}

func TestRasterizer_SlopedEdgesCoverTheirArea(t *testing.T) {
	r := NewRasterizer(4, 4)
	r.MoveTo(0, 0)
	r.LineTo(4, 0)
	r.LineTo(0, 4)
	r.Close()
	m := rasterize(r, NonZero)
	var sum float64
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			sum += coverage(m, x, y)
		}
	}
	if math.Abs(sum-8) > 0.01 {
		t.Errorf("the triangle covers %.4f pixels, want 8", sum)
	}
	want(t, m, [][]float64{{1, 1, 1, 0.5}, {1, 1, 0.5, 0}, {1, 0.5, 0, 0}, {0.5, 0, 0, 0}})
}

func TestRasterizer_DirectionDoesNotMatterToCoverage(t *testing.T) {
	r := NewRasterizer(4, 4)
	rect(r, 1, 1, 3, 3, true)
	want(t, rasterize(r, NonZero), [][]float64{{0, 0, 0, 0}, {0, 1, 1, 0}, {0, 1, 1, 0}, {0, 0, 0, 0}})
}

func TestRasterizer_FillRules(t *testing.T) {
	overlap := func() *Rasterizer {
		r := NewRasterizer(3, 3)
		rect(r, 0, 0, 2, 2, false)
		rect(r, 1, 1, 3, 3, false)
		return r
	}
	want(t, rasterize(overlap(), NonZero), [][]float64{{1, 1, 0}, {1, 1, 1}, {0, 1, 1}})
	want(t, rasterize(overlap(), EvenOdd), [][]float64{{1, 1, 0}, {1, 0, 1}, {0, 1, 1}})

	// A hole drawn the other way round is a hole under both rules.
	for _, rule := range []FillRule{NonZero, EvenOdd} {
		r := NewRasterizer(3, 3)
		rect(r, 0, 0, 3, 3, false)
		rect(r, 1, 1, 2, 2, true)
		want(t, rasterize(r, rule), [][]float64{{1, 1, 1}, {1, 0, 1}, {1, 1, 1}})
	}
}

func TestRasterizer_ClipsToTheCanvas(t *testing.T) {
	r := NewRasterizer(4, 1)
	rect(r, -10, 0, 2, 1, false)
	want(t, rasterize(r, NonZero), [][]float64{{1, 1, 0, 0}})

	r = NewRasterizer(4, 4)
	rect(r, 2, -5, 10, 10, false)
	want(t, rasterize(r, NonZero), [][]float64{{0, 0, 1, 1}, {0, 0, 1, 1}, {0, 0, 1, 1}, {0, 0, 1, 1}})

	// A slope that leaves the canvas on the left still covers what it encloses.
	r = NewRasterizer(2, 2)
	r.MoveTo(-2, 0)
	r.LineTo(2, 0)
	r.LineTo(2, 2)
	r.LineTo(0, 2)
	r.Close()
	want(t, rasterize(r, NonZero), [][]float64{{1, 1}, {1, 1}})

	r = NewRasterizer(4, 4)
	rect(r, 5, 5, 6, 6, false)
	m := image.NewAlpha16(image.Rect(0, 0, 4, 4))
	if got := r.Rasterize(NonZero, m); !got.Empty() {
		t.Errorf("a shape outside the canvas touched %v", got)
	}
}

func TestRasterizer_ClosesOpenShapesAndStartsAfresh(t *testing.T) {
	r := NewRasterizer(2, 2)
	r.MoveTo(0, 0)
	r.LineTo(2, 0)
	r.LineTo(2, 2)
	r.LineTo(0, 2)
	want(t, rasterize(r, NonZero), [][]float64{{1, 1}, {1, 1}})

	rect(r, 0, 0, 1, 1, false)
	want(t, rasterize(r, NonZero), [][]float64{{1, 0}, {0, 0}})
}

func TestRasterizer_ReportsTheRectangleItWrote(t *testing.T) {
	r := NewRasterizer(8, 8)
	rect(r, 2.5, 1, 4, 3.5, false)
	m := image.NewAlpha16(image.Rect(0, 0, 8, 8))
	if got, want := r.Rasterize(NonZero, m), image.Rect(2, 1, 4, 4); got != want {
		t.Errorf("touched %v, want %v", got, want)
	}
}
