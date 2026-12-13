package render

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9 }

func sameMatrix(t *testing.T, label string, got, want Matrix) {
	t.Helper()
	for i := range got {
		if !near(got[i], want[i]) {
			t.Errorf("%s = %v, want %v", label, got, want)
			return
		}
	}
}

func TestParseTransform(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Matrix
	}{
		{"translate(10,20)", Matrix{1, 0, 0, 1, 10, 20}},
		{"translate(10)", Matrix{1, 0, 0, 1, 10, 0}},
		{"scale(2)", Matrix{2, 0, 0, 2, 0, 0}},
		{"scale(2 3)", Matrix{2, 0, 0, 3, 0, 0}},
		{"rotate(90)", Matrix{0, 1, -1, 0, 0, 0}},
		{"rotate(-90)", Matrix{0, -1, 1, 0, 0, 0}},
		{"rotate(180)", Matrix{-1, 0, 0, -1, 0, 0}},
		{"rotate(90 10 10)", Matrix{0, 1, -1, 0, 20, 0}},
		{"skewX(45)", Matrix{1, 0, 1, 1, 0, 0}},
		{"skewY(45)", Matrix{1, 1, 0, 1, 0, 0}},
		{"matrix(1 2 3 4 5 6)", Matrix{1, 2, 3, 4, 5, 6}},
		{"translate(10) scale(2)", Matrix{2, 0, 0, 2, 10, 0}},
		{" translate( 1 , 2 ) , scale(3)", Matrix{3, 0, 0, 3, 1, 2}},
		{"matrix(1,0,0,1,-1e1,.5)", Matrix{1, 0, 0, 1, -10, 0.5}},
		{"", Identity},
	} {
		got, err := ParseTransform(tc.in)
		if err != nil {
			t.Errorf("ParseTransform(%q): %v", tc.in, err)
			continue
		}
		sameMatrix(t, "ParseTransform("+tc.in+")", got, tc.want)
	}
	for _, bad := range []string{"translate(", "spin(3)", "scale()", "matrix(1 2 3)", "translate(1 2 3)", "rotate(1 2)"} {
		if _, err := ParseTransform(bad); err == nil {
			t.Errorf("ParseTransform(%q) was accepted", bad)
		}
	}
}

func TestMatrixComposesAndInverts(t *testing.T) {
	m, _ := ParseTransform("translate(5 7) rotate(30) scale(2 3) skewX(10)")
	x, y := m.Apply(1, 1)
	inv, ok := m.Inverse()
	if !ok {
		t.Fatal("an invertible matrix was not inverted")
	}
	bx, by := inv.Apply(x, y)
	if math.Abs(bx-1) > 1e-9 || math.Abs(by-1) > 1e-9 {
		t.Errorf("inverse(m)(m(1,1)) = (%v, %v)", bx, by)
	}
	if _, ok := (Matrix{1, 2, 2, 4, 0, 0}).Inverse(); ok {
		t.Error("a singular matrix was inverted")
	}
}

// segments lists a path's commands with their points, for comparison.
func segments(p *Path) [][]float64 {
	var out [][]float64
	p.Walk(func(op Op, pts []float64) {
		out = append(out, append([]float64{float64(op)}, pts...))
	})
	return out
}

func samePath(t *testing.T, d string, want [][]float64) {
	t.Helper()
	got := segments(ParsePathData(d))
	if len(got) != len(want) {
		t.Errorf("ParsePathData(%q) = %v, want %v", d, got, want)
		return
	}
	for i := range got {
		if len(got[i]) != len(want[i]) {
			t.Errorf("ParsePathData(%q) = %v, want %v", d, got, want)
			return
		}
		for j := range got[i] {
			if !near(got[i][j], want[i][j]) {
				t.Errorf("ParsePathData(%q) = %v, want %v", d, got, want)
				return
			}
		}
	}
}

const (
	m = float64(OpMove)
	l = float64(OpLine)
	q = float64(OpQuad)
	c = float64(OpCube)
	z = float64(OpClose)
)

func TestParsePathData(t *testing.T) {
	samePath(t, "M10 20 L30 40 Z", [][]float64{{m, 10, 20}, {l, 30, 40}, {z}})
	samePath(t, "m10 20 l5 5 h10 v-5 z l1 1", [][]float64{{m, 10, 20}, {l, 15, 25}, {l, 25, 25}, {l, 25, 20}, {z}, {l, 11, 21}})
	samePath(t, "M0 0 10 10 20 0", [][]float64{{m, 0, 0}, {l, 10, 10}, {l, 20, 0}})
	samePath(t, "m1 1 2 2", [][]float64{{m, 1, 1}, {l, 3, 3}})
	samePath(t, "M0.5.5L-1e1-2", [][]float64{{m, 0.5, 0.5}, {l, -10, -2}})
	samePath(t, "M0,0C1,1,2,1,3,0S5-1,6,0", [][]float64{{m, 0, 0}, {c, 1, 1, 2, 1, 3, 0}, {c, 4, -1, 5, -1, 6, 0}})
	samePath(t, "M0 0Q1 1 2 0T4 0", [][]float64{{m, 0, 0}, {q, 1, 1, 2, 0}, {q, 3, -1, 4, 0}})
	samePath(t, "M0 0S1 1 2 0", [][]float64{{m, 0, 0}, {c, 0, 0, 1, 1, 2, 0}})
	samePath(t, "M0 0 A0 5 0 0 1 10 0", [][]float64{{m, 0, 0}, {l, 10, 0}})
	// Parsing stops at an error, and what came before it still draws.
	samePath(t, "M0 0 L10 10 L20", [][]float64{{m, 0, 0}, {l, 10, 10}})
	samePath(t, "L10 10", nil)
}

func TestArcsFollowTheirEllipse(t *testing.T) {
	for _, d := range []string{"M0 0 A10 10 0 0 1 20 0", "M0 0a10 10 0 0120 0", "M0 0 A5 5 0 0 1 20 0"} {
		p := ParsePathData(d)
		var cubes int
		p.Walk(func(op Op, pts []float64) {
			if op != OpCube {
				return
			}
			cubes++
			x, y := pts[4], pts[5]
			if r := math.Hypot(x-10, y); math.Abs(r-10) > 1e-6 {
				t.Errorf("%s: an arc ends at (%v, %v), %v from the center, want 10", d, x, y, r)
			}
		})
		if cubes < 2 {
			t.Errorf("%s: a half circle became %d curves, want at least 2", d, cubes)
		}
		// Sweep 1 runs clockwise on screen: through the top, where y < 0.
		var top float64
		p.Flatten(0.01, func(pts []float64, _ bool) {
			for i := 1; i < len(pts); i += 2 {
				top = min(top, pts[i])
			}
		})
		if math.Abs(top+10) > 0.02 {
			t.Errorf("%s: the arc reaches y = %v, want -10", d, top)
		}
	}
}

func TestFlattenStaysWithinTolerance(t *testing.T) {
	p := ParsePathData("M100 0 A100 100 0 0 1 0 100")
	var points int
	p.Flatten(0.05, func(pts []float64, closed bool) {
		for i := 0; i < len(pts); i += 2 {
			points++
			if r := math.Hypot(pts[i], pts[i+1]); math.Abs(r-100) > 0.1 {
				t.Errorf("a point at radius %v, want 100", r)
			}
		}
		if closed {
			t.Error("an open arc came out closed")
		}
	})
	if points < 10 || points > 200 {
		t.Errorf("a quarter circle of radius 100 became %d points", points)
	}
}

func TestPathBounds(t *testing.T) {
	x0, y0, x1, y1, ok := ParsePathData("M0 0 C0 -10 10 -10 10 0").Bounds()
	if !ok || !near(x0, 0) || math.Abs(y0+7.5) > 1e-3 || !near(x1, 10) || !near(y1, 0) {
		t.Errorf("bounds = (%v %v %v %v %v), want the curve's (0 -7.5 10 0)", x0, y0, x1, y1, ok)
	}
	if _, _, _, _, ok := new(Path).Bounds(); ok {
		t.Error("an empty path has bounds")
	}
}
