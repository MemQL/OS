package render

import (
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"testing"
	"time"
)

// fill rasterizes a path at identity with the nonzero rule.
func fill(p *Path, w, h int) *image.Alpha16 {
	r := NewRasterizer(w, h)
	p.Flatten(0.01, func(pts []float64, _ bool) {
		r.MoveTo(pts[0], pts[1])
		for i := 2; i < len(pts); i += 2 {
			r.LineTo(pts[i], pts[i+1])
		}
	})
	m := image.NewAlpha16(image.Rect(0, 0, w, h))
	r.Rasterize(NonZero, m)
	return m
}

func area(m *image.Alpha16) float64 {
	var sum float64
	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			sum += coverage(m, x, y)
		}
	}
	return sum
}

func stroked(d string, s Stroke, w, h int) *image.Alpha16 {
	out, err := s.Outline(ParsePathData(d), 0.01)
	if err != nil {
		panic(err)
	}
	return fill(out, w, h)
}

func TestStroke_ButtAndSquareCaps(t *testing.T) {
	want(t, stroked("M1 2 L5 2", Stroke{Width: 2}, 7, 4), [][]float64{
		{0, 0, 0, 0, 0, 0, 0},
		{0, 1, 1, 1, 1, 0, 0},
		{0, 1, 1, 1, 1, 0, 0},
		{0, 0, 0, 0, 0, 0, 0},
	})
	want(t, stroked("M1 2 L5 2", Stroke{Width: 2, Cap: SquareCap}, 7, 4), [][]float64{
		{0, 0, 0, 0, 0, 0, 0},
		{1, 1, 1, 1, 1, 1, 0},
		{1, 1, 1, 1, 1, 1, 0},
		{0, 0, 0, 0, 0, 0, 0},
	})
}

func TestStroke_RoundCapsAddHalfDiscs(t *testing.T) {
	got := area(stroked("M3 3 L7 3", Stroke{Width: 2, Cap: RoundCap}, 10, 6))
	if want := 8 + math.Pi; math.Abs(got-want) > 0.02 {
		t.Errorf("a round-capped line covers %.4f, want %.4f", got, want)
	}
}

func TestStroke_Joins(t *testing.T) {
	corner := func(j Join) float64 {
		return coverage(stroked("M1 1 L5 1 L5 5", Stroke{Width: 2, Join: j}, 8, 8), 5, 0)
	}
	for _, tc := range []struct {
		join Join
		want float64
	}{{MiterJoin, 1}, {BevelJoin, 0.5}, {RoundJoin, math.Pi / 4}} {
		if got := corner(tc.join); math.Abs(got-tc.want) > 0.01 {
			t.Errorf("join %d covers the outer corner pixel %.4f, want %.4f", tc.join, got, tc.want)
		}
	}
	// The inner side of the turn is filled, and only once.
	want(t, stroked("M1 1 L5 1 L5 5", Stroke{Width: 2}, 7, 6), [][]float64{
		{0, 1, 1, 1, 1, 1, 0},
		{0, 1, 1, 1, 1, 1, 0},
		{0, 0, 0, 0, 1, 1, 0},
		{0, 0, 0, 0, 1, 1, 0},
		{0, 0, 0, 0, 1, 1, 0},
		{0, 0, 0, 0, 0, 0, 0},
	})
}

func TestStroke_MiterLimitBevelsSharpCorners(t *testing.T) {
	sharp := "M2 10 L30 12 L2 14"
	long := area(stroked(sharp, Stroke{Width: 2, Join: MiterJoin, MiterLimit: 100}, 64, 24))
	short := area(stroked(sharp, Stroke{Width: 2, Join: MiterJoin, MiterLimit: 4}, 64, 24))
	if long-short < 5 {
		t.Errorf("a miter limit of 4 left %.2f of a sharp corner's %.2f", short, long)
	}
	if def := area(stroked(sharp, Stroke{Width: 2, Join: MiterJoin}, 64, 24)); math.Abs(def-short) > 1e-9 {
		t.Errorf("the default miter limit gave %.2f, want SVG's 4 (%.2f)", def, short)
	}
}

func TestStroke_ClosedShapesAreRings(t *testing.T) {
	m := stroked("M2 2 H6 V6 H2 Z", Stroke{Width: 2}, 8, 8)
	if got := area(m); math.Abs(got-32) > 0.01 {
		t.Errorf("a square ring covers %.4f, want 32", got)
	}
	if coverage(m, 4, 4) != 0 || coverage(m, 1, 1) != 1 {
		t.Error("the ring's inside is filled or its mitred corner is missing")
	}
}

func TestStroke_Dashes(t *testing.T) {
	row := func(s Stroke) []float64 {
		m := stroked("M0 1 L10 1", s, 10, 2)
		out := make([]float64, 10)
		for x := range out {
			out[x] = coverage(m, x, 0)
		}
		return out
	}
	same := func(label string, got, want []float64) {
		t.Helper()
		for i := range got {
			if math.Abs(got[i]-want[i]) > 0.01 {
				t.Errorf("%s: row = %v, want %v", label, got, want)
				return
			}
		}
	}
	same("dashes", row(Stroke{Width: 2, Dashes: []float64{2, 2}}), []float64{1, 1, 0, 0, 1, 1, 0, 0, 1, 1})
	same("offset", row(Stroke{Width: 2, Dashes: []float64{2, 2}, DashOffset: 1}), []float64{1, 0, 0, 1, 1, 0, 0, 1, 1, 0})
	same("odd list", row(Stroke{Width: 2, Dashes: []float64{1}}), []float64{1, 0, 1, 0, 1, 0, 1, 0, 1, 0})
	same("all zero", row(Stroke{Width: 2, Dashes: []float64{0, 0}}), []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1})
}

func TestStroke_ZeroLengthSubpathsDrawCapsOnly(t *testing.T) {
	if got := area(stroked("M5 5 Z", Stroke{Width: 4, Cap: RoundCap}, 10, 10)); math.Abs(got-4*math.Pi) > 0.05 {
		t.Errorf("a round dot covers %.4f, want %.4f", got, 4*math.Pi)
	}
	if got := area(stroked("M5 5 L5 5", Stroke{Width: 4, Cap: SquareCap}, 10, 10)); math.Abs(got-16) > 0.01 {
		t.Errorf("a square dot covers %.4f, want 16", got)
	}
	if got := area(stroked("M5 5 Z", Stroke{Width: 4}, 10, 10)); got != 0 {
		t.Errorf("a butt-capped dot covers %.4f, want nothing", got)
	}
	if out, err := (Stroke{Width: 2}).Outline(new(Path), 0.01); err != nil || !out.Empty() {
		t.Errorf("an empty path has an outline (%v)", err)
	}
}

func TestStroke_RefusesDashesTooFineToCount(t *testing.T) {
	finished := make(chan error, 1)
	go func() {
		_, err := Stroke{Width: 1, Dashes: []float64{1e-9}}.Outline(ParsePathData("M0 0 L100 0"), 0.01)
		finished <- err
	}()
	select {
	case err := <-finished:
		if !errors.Is(err, ErrTooComplex) {
			t.Errorf("dashes a billionth long: %v, want ErrTooComplex", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dashing a billionth at a time did not finish")
	}
}

func TestStroke_KeepsHugeRoundEndsSmall(t *testing.T) {
	for _, width := range []float64{1e10, 1e30} {
		out, err := Stroke{Width: width, Cap: RoundCap, Join: RoundJoin}.Outline(ParsePathData("M0 0 L10 0 L10 10"), 0.01)
		if err != nil {
			t.Fatalf("width %g: %v", width, err)
		}
		if n := len(out.pts) / 2; n > 10_000 {
			t.Fatalf("width %g: the outline has %d points", width, n)
		}
	}
}

func TestStroke_RefusesOutlinesTooLargeToKeep(t *testing.T) {
	var b strings.Builder
	b.WriteString("M0 0")
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&b, " L%d %d", i, i%2*10)
	}
	if _, err := (Stroke{Width: 1e6, Join: RoundJoin}).Outline(ParsePathData(b.String()), 0.01); !errors.Is(err, ErrTooComplex) {
		t.Errorf("five thousand round corners a million wide: %v, want ErrTooComplex", err)
	}
}
