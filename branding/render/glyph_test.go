package render

import (
	"image"
	"testing"
)

func TestGlyph_OutlinesLetters(t *testing.T) {
	for _, r := range []rune{'A', 'M', 'é', 'Ж', 'Ω', '7'} {
		p, advance, ok := Glyph(r)
		if !ok {
			t.Fatalf("Glyph(%q) is missing", r)
		}
		x0, y0, x1, y1, ok := p.Bounds()
		if !ok || !(advance > 0.3 && advance < 1.2) {
			t.Fatalf("Glyph(%q): bounds ok %v, advance %v", r, ok, advance)
		}
		// Em units, y growing down from the baseline: capitals stand above it.
		if !(x0 >= -0.05 && x1 <= advance+0.05 && y0 > -1 && y0 < -0.5 && y1 > -0.05 && y1 < 0.3) {
			t.Errorf("Glyph(%q) spans (%.3f, %.3f)–(%.3f, %.3f), advance %.3f", r, x0, y0, x1, y1, advance)
		}
		// Drawn at 64 pixels to the em, it covers some of its box and not all.
		m := image.NewAlpha16(image.Rect(0, 0, 80, 80))
		rz := NewRasterizer(80, 80)
		p.Transform(Matrix{64, 0, 0, 64, 8, 72}).Flatten(0.02, func(pts []float64, _ bool) {
			rz.MoveTo(pts[0], pts[1])
			for i := 2; i < len(pts); i += 2 {
				rz.LineTo(pts[i], pts[i+1])
			}
		})
		rz.Rasterize(NonZero, m)
		box := (x1 - x0) * (y1 - y0) * 64 * 64
		if got := area(m); got < 0.15*box || got > 0.8*box {
			t.Errorf("Glyph(%q) covers %.0f of its %.0f pixel box", r, got, box)
		}
	}
}

func TestGlyph_ReportsWhatTheTypefaceLacks(t *testing.T) {
	for _, r := range []rune{'中', '😀', 0x10FFFF} {
		if _, _, ok := Glyph(r); ok {
			t.Errorf("Glyph(%q) was found", r)
		}
	}
}
