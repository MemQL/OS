package render

import (
	"image"
	"math"
	"testing"
)

// withinUlps reports whether got is at most n steps of the float grid from want.
func withinUlps(got, want float64, n float64) bool {
	ulp := math.Nextafter(math.Abs(want), math.Inf(1)) - math.Abs(want)
	return math.Abs(got-want) <= n*ulp
}

// samples are angles across many turns, including every quadrant boundary.
func samples() []float64 {
	var xs []float64
	for i := -4000; i <= 4000; i++ {
		xs = append(xs, float64(i)*0.0031)
	}
	for k := -8; k <= 8; k++ {
		q := float64(k) * math.Pi / 4
		xs = append(xs, q, math.Nextafter(q, 10), math.Nextafter(q, -10))
	}
	return append(xs, 1e-300, -1e-300, 123.456, -987.654, 1e5+0.5)
}

func TestSinCosFollowTheLibrary(t *testing.T) {
	for _, x := range samples() {
		s, c := sinCos(x)
		if math.Abs(s-math.Sin(x)) > 4e-16 || math.Abs(c-math.Cos(x)) > 4e-16 {
			t.Fatalf("sinCos(%v) = %v, %v; want %v, %v", x, s, c, math.Sin(x), math.Cos(x))
		}
	}
	if s, c := sinCos(0); s != 0 || c != 1 {
		t.Errorf("sinCos(0) = %v, %v", s, c)
	}
}

func TestTanFollowsTheLibrary(t *testing.T) {
	for _, x := range []float64{0, 0.1, -0.5, 1, 1.2, -1.5, 3} {
		if got, want := tan(x), math.Tan(x); math.Abs(got-want) > 1e-15*max(1, math.Abs(want)) {
			t.Errorf("tan(%v) = %v, want %v", x, got, want)
		}
	}
}

func TestAtan2FollowsTheLibrary(t *testing.T) {
	vals := []float64{0, 1e-300, 1e-8, 0.1, 0.4142, 0.5, 1, 1.5, 2.414, 3, 10, 1e8, 1e300}
	for _, y := range vals {
		for _, x := range vals {
			for _, sy := range []float64{1, -1} {
				for _, sx := range []float64{1, -1} {
					yy, xx := sy*y, sx*x
					if yy == 0 || xx == 0 {
						continue
					}
					want := math.Atan2(yy, xx)
					if xx < 0 && yy/xx == 0 {
						// Just off the negative x axis, the side y is on decides; the
						// library looks at y/x instead, which has underflowed.
						want = math.Copysign(math.Pi, yy)
					}
					if got := atan2(yy, xx); !withinUlps(got, want, 4) {
						t.Fatalf("atan2(%v, %v) = %v, want %v", yy, xx, got, want)
					}
				}
			}
		}
	}
	for _, tc := range []struct{ y, x, want float64 }{
		{0, 1, 0}, {0, -1, math.Pi}, {1, 0, math.Pi / 2}, {-1, 0, -math.Pi / 2}, {0, 0, 0},
	} {
		if got := atan2(tc.y, tc.x); got != tc.want {
			t.Errorf("atan2(%v, %v) = %v, want %v", tc.y, tc.x, got, tc.want)
		}
	}
}

func TestAcosFollowsTheLibrary(t *testing.T) {
	for x := -1.0; x <= 1; x += 1.0 / 64 {
		if got, want := acos(x), math.Acos(x); !withinUlps(got, want, 4) {
			t.Errorf("acos(%v) = %v, want %v", x, got, want)
		}
	}
}

func TestOutOfRangeCoordinatesRasterizeAlike(t *testing.T) {
	// A coordinate that is not a number, or is beyond any canvas, lands
	// somewhere fixed rather than wherever a processor's conversion puts it.
	draw := func(x float64) image.Rectangle {
		r := NewRasterizer(8, 8)
		r.MoveTo(x, 0)
		r.LineTo(4, 4)
		r.LineTo(0, 8)
		m := image.NewAlpha16(image.Rect(0, 0, 8, 8))
		return r.Rasterize(NonZero, m)
	}
	if got, want := draw(math.NaN()), draw(0); got != want {
		t.Errorf("NaN drew %v, want %v as at 0", got, want)
	}
	if got := draw(math.Inf(1)); got.Max.X != 8 {
		t.Errorf("an infinite coordinate drew %v", got)
	}
	if pieces(math.NaN(), 0.1, 0.75) != 1 || pieces(math.Inf(1), 0.1, 0.75) != 4096 {
		t.Error("a curve that is not finite flattens into an unbounded number of lines")
	}
}
