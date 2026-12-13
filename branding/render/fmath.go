package render

import "math"

// Go's math package may fuse a multiply and an add on one processor and not
// on another, so its trigonometry can differ in the last bit between them.
// These functions round every product (through mul) and use Taylor series on
// a reduced range, so every processor computes the same bits.

// π/2 in three parts; the first two have short mantissas, so k × part is
// exact for |k| < 2^20 and the reduction loses almost nothing.
const (
	halfPi1   = 0x1.921fb54400000p+0
	halfPi2   = 0x1.0b4611a600000p-34
	halfPi3   = 0x1.3198a2e037073p-69
	twoOverPi = 0.6366197723675814
)

// sinCos is the sine and cosine of x radians.
func sinCos(x float64) (sin, cos float64) {
	if x != x || math.IsInf(x, 0) {
		return math.NaN(), math.NaN()
	}
	if math.Abs(x) > 1<<19 {
		x = math.Mod(x, 2*math.Pi)
	}
	k := math.Round(mul(x, twoOverPi))
	r := x - mul(k, halfPi1) - mul(k, halfPi2) - mul(k, halfPi3)
	z := mul(r, r)
	ps := 1.0 / 355687428096000
	for _, c := range [...]float64{-1.0 / 1307674368000, 1.0 / 6227020800, -1.0 / 39916800, 1.0 / 362880, -1.0 / 5040, 1.0 / 120, -1.0 / 6} {
		ps = mul(ps, z) + c
	}
	pc := -1.0 / 6402373705728000
	for _, c := range [...]float64{1.0 / 20922789888000, -1.0 / 87178291200, 1.0 / 479001600, -1.0 / 3628800, 1.0 / 40320, -1.0 / 720, 1.0 / 24, -1.0 / 2} {
		pc = mul(pc, z) + c
	}
	s := r + mul(mul(r, z), ps)
	c := 1 + mul(z, pc)
	switch int64(k) & 3 {
	case 0:
		return s, c
	case 1:
		return c, -s
	case 2:
		return -s, -c
	}
	return -c, s
}

func tan(x float64) float64 {
	s, c := sinCos(x)
	return s / c
}

// atanEighths[i] is atan(i/8).
var atanEighths = [9]float64{
	0.0,
	0.12435499454676144,
	0.24497866312686414,
	0.35877067027057225,
	0.4636476090008061,
	0.5585993153435624,
	0.6435011087932844,
	0.7188299996216245,
	0.7853981633974483,
}

// atan is the arctangent of x: from the nearest eighth whose arctangent is
// known, plus the series of what is left, which is at most 1/16.
func atan(x float64) float64 {
	if x != x {
		return x
	}
	neg := x < 0
	if neg {
		x = -x
	}
	inv := x > 1
	if inv {
		x = 1 / x
	}
	i := int(math.Round(x * 8))
	c := float64(i) / 8
	t := (x - c) / (1 + mul(x, c))
	z := mul(t, t)
	p := -1.0 / 15
	for _, k := range [...]float64{1.0 / 13, -1.0 / 11, 1.0 / 9, -1.0 / 7, 1.0 / 5, -1.0 / 3} {
		p = mul(p, z) + k
	}
	a := atanEighths[i] + (t + mul(mul(t, z), p))
	if inv {
		a = math.Pi/2 - a
	}
	if neg {
		a = -a
	}
	return a
}

// atan2 is the angle of (x, y) from the x axis, in (-π, π].
func atan2(y, x float64) float64 {
	switch {
	case y != y || x != x:
		return math.NaN()
	case x > 0:
		return atan(y / x)
	case x < 0 && y >= 0:
		return atan(y/x) + math.Pi
	case x < 0:
		return atan(y/x) - math.Pi
	case y > 0:
		return math.Pi / 2
	case y < 0:
		return -math.Pi / 2
	}
	return 0
}

func acos(x float64) float64 { return atan2(math.Sqrt(mul(1-x, 1+x)), x) }
