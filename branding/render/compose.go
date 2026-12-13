package render

import "image"

// Version names the bytes this package makes. It changes whenever they do, so
// an icon made by an earlier version is never taken for one made by this one.
const Version = "1"

// Mask is what filling p, transformed by m, covers on a w × h canvas with the
// nonzero rule, and the rectangle it covers: the coverage of a fill, or a
// clip. A canvas over 1024 pixels wide or high, or a path of more than a
// million points, is ErrTooComplex.
func Mask(p *Path, m Matrix, w, h int) (*image.Alpha16, image.Rectangle, error) {
	if w > maxCanvas || h > maxCanvas {
		return nil, image.Rectangle{}, ErrTooComplex
	}
	mask := image.NewAlpha16(image.Rect(0, 0, max(w, 0), max(h, 0)))
	if w <= 0 || h <= 0 {
		return mask, image.Rectangle{}, nil
	}
	dev := p.Transform(m)
	if dev.segments(flatTol) > maxPoints {
		return nil, image.Rectangle{}, ErrTooComplex
	}
	r := NewRasterizer(w, h)
	dev.Flatten(flatTol, func(pts []float64, _ bool) {
		r.MoveTo(pts[0], pts[1])
		for i := 2; i < len(pts); i += 2 {
			r.LineTo(pts[i], pts[i+1])
		}
	})
	return mask, r.Rasterize(NonZero, mask), nil
}

// Grayscale turns img's colors into their lightness, in place, with the
// weights SVG's luminance masks use. Coverage is unchanged.
func Grayscale(img *image.RGBA64) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			r, g, bl, a := pixel(img, i)
			l := (13926*r + 46885*g + 4725*bl) >> 16
			setPixel(img, i, l, l, l, a)
		}
	}
}
