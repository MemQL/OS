package render

import (
	"image"
	"image/color"
	"testing"
)

func TestParseColor(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Color
	}{
		{"#f00", Color{0xffff, 0, 0, 0xffff}},
		{"#FF000080", Color{0xffff, 0, 0, 0x8080}},
		{"#0f08", Color{0, 0xffff, 0, 0x8888}},
		{"#336699", Color{0x3333, 0x6666, 0x9999, 0xffff}},
		{"rgb(0, 128, 255)", Color{0, 0x8080, 0xffff, 0xffff}},
		{"rgba(255,0,0,0.5)", Color{0xffff, 0, 0, 0x8000}},
		{"rgb(100%, 0%, 100%)", Color{0xffff, 0, 0xffff, 0xffff}},
		{"rgb(255 0 0 / 50%)", Color{0xffff, 0, 0, 0x8000}},
		{"hsl(120, 100%, 50%)", Color{0, 0xffff, 0, 0xffff}},
		{"hsla(240deg 100% 50% / 0)", Color{0, 0, 0xffff, 0}},
		{"transparent", Color{}},
		{"RebeccaPurple", Color{0x6666, 0x3333, 0x9999, 0xffff}},
		{"  white ", Color{0xffff, 0xffff, 0xffff, 0xffff}},
	} {
		got, ok := ParseColor(tc.in)
		if !ok || got != tc.want {
			t.Errorf("ParseColor(%q) = %v, %v, want %v", tc.in, got, ok, tc.want)
		}
	}
	for _, bad := range []string{"#12", "#12345", "rgb(1,2)", "blah", "currentColor", "", "url(#a)", "rgb(1,2,3,4,5)"} {
		if _, ok := ParseColor(bad); ok {
			t.Errorf("ParseColor(%q) was accepted", bad)
		}
	}
}

// solidMask covers a whole canvas, or a share of each pixel.
func solidMask(w, h int, a uint16) *image.Alpha16 {
	m := image.NewAlpha16(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.SetAlpha16(x, y, color.Alpha16{A: a})
		}
	}
	return m
}

func close16(a, b uint16) bool { return int(a)-int(b) <= 1 && int(b)-int(a) <= 1 }

func samePixel(t *testing.T, label string, got color.RGBA64, want color.RGBA64) {
	t.Helper()
	if !close16(got.R, want.R) || !close16(got.G, want.G) || !close16(got.B, want.B) || !close16(got.A, want.A) {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func TestFillCompositesOver(t *testing.T) {
	dst := image.NewRGBA64(image.Rect(0, 0, 1, 1))
	Fill(dst, solidMask(1, 1, 0xffff), dst.Bounds(), Solid(Color{0xffff, 0, 0, 0xffff}), 0xffff)
	samePixel(t, "red on nothing", dst.RGBA64At(0, 0), color.RGBA64{0xffff, 0, 0, 0xffff})

	dst.SetRGBA64(0, 0, color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff})
	Fill(dst, solidMask(1, 1, 0x8000), dst.Bounds(), Solid(Color{0xffff, 0, 0, 0xffff}), 0xffff)
	samePixel(t, "half-covered red on white", dst.RGBA64At(0, 0), color.RGBA64{0xffff, 0x7fff, 0x7fff, 0xffff})

	dst = image.NewRGBA64(image.Rect(0, 0, 1, 1))
	Fill(dst, solidMask(1, 1, 0xffff), dst.Bounds(), Solid(Color{0, 0, 0xffff, 0x8000}), 0x8000)
	samePixel(t, "a quarter of blue", dst.RGBA64At(0, 0), color.RGBA64{0, 0, 0x4000, 0x4000})
}

func TestCompositeLayers(t *testing.T) {
	dst := image.NewRGBA64(image.Rect(0, 0, 2, 1))
	dst.SetRGBA64(0, 0, color.RGBA64{0, 0, 0xffff, 0xffff})
	layer := image.NewRGBA64(image.Rect(0, 0, 2, 1))
	layer.SetRGBA64(0, 0, color.RGBA64{0xffff, 0, 0, 0xffff})
	layer.SetRGBA64(1, 0, color.RGBA64{0xffff, 0, 0, 0xffff})
	mask := image.NewAlpha16(image.Rect(0, 0, 2, 1))
	mask.SetAlpha16(0, 0, color.Alpha16{A: 0xffff})
	Composite(dst, layer, dst.Bounds(), 0x8000, mask)
	samePixel(t, "half a red layer on blue", dst.RGBA64At(0, 0), color.RGBA64{0x8000, 0, 0x7fff, 0xffff})
	samePixel(t, "a masked-out pixel", dst.RGBA64At(1, 0), color.RGBA64{})
}

var red, blue = Color{0xffff, 0, 0, 0xffff}, Color{0, 0, 0xffff, 0xffff}

func row(p Paint, w int) []color.RGBA64 {
	dst := image.NewRGBA64(image.Rect(0, 0, w, 1))
	Fill(dst, solidMask(w, 1, 0xffff), dst.Bounds(), p, 0xffff)
	out := make([]color.RGBA64, w)
	for x := range out {
		out[x] = dst.RGBA64At(x, 0)
	}
	return out
}

func TestLinearGradient(t *testing.T) {
	stops := []Stop{{0, red}, {1, blue}}
	px := row(NewLinear(0, 0, 10, 0, stops, Pad, Identity), 12)
	samePixel(t, "the first pixel", px[0], color.RGBA64{0xf333, 0, 0x0ccc, 0xffff})
	samePixel(t, "the middle", px[5], color.RGBA64{0x7333, 0, 0x8ccc, 0xffff})
	samePixel(t, "past the end, padded", px[11], color.RGBA64{0, 0, 0xffff, 0xffff})

	px = row(NewLinear(0, 0, 2, 0, stops, Repeat, Identity), 4)
	samePixel(t, "repeat", px[2], px[0])
	px = row(NewLinear(0, 0, 2, 0, stops, Reflect, Identity), 4)
	samePixel(t, "reflect", px[2], px[1])

	// A gradient with no length paints its last stop.
	px = row(NewLinear(3, 0, 3, 0, stops, Pad, Identity), 1)
	samePixel(t, "a point", px[0], color.RGBA64{0, 0, 0xffff, 0xffff})
	if NewLinear(0, 0, 1, 0, nil, Pad, Identity) != nil {
		t.Error("a gradient without stops paints")
	}
}

func TestRadialGradient(t *testing.T) {
	stops := []Stop{{0, red}, {1, blue}}
	dst := image.NewRGBA64(image.Rect(0, 0, 21, 21))
	Fill(dst, solidMask(21, 21, 0xffff), dst.Bounds(), NewRadial(10.5, 10.5, 10, 10.5, 10.5, stops, Pad, Identity), 0xffff)
	samePixel(t, "the center", dst.RGBA64At(10, 10), color.RGBA64{0xffff, 0, 0, 0xffff})
	samePixel(t, "a corner", dst.RGBA64At(0, 0), color.RGBA64{0, 0, 0xffff, 0xffff})
	mid := dst.RGBA64At(15, 10) // half the radius out
	if mid.R < 0x7000 || mid.R > 0x9000 {
		t.Errorf("half the radius out = %v, want half way", mid)
	}

	// A focal point off center puts the first stop there.
	Fill(dst, solidMask(21, 21, 0xffff), dst.Bounds(), NewRadial(10.5, 10.5, 10, 5.5, 10.5, stops, Pad, Identity), 0xffff)
	samePixel(t, "the focal point", dst.RGBA64At(5, 10), color.RGBA64{0xffff, 0, 0, 0xffff})
}

func TestGradientStopsInterpolateStraightColour(t *testing.T) {
	// Half way from opaque red to transparent blue is half-transparent purple.
	px := row(NewLinear(0, 0, 2, 0, []Stop{{0, red}, {1, Color{0, 0, 0xffff, 0}}}, Pad, Identity), 2)
	got := px[1] // three quarters of the way along
	if got.A < 0x3c00 || got.A > 0x4400 || got.B < got.R {
		t.Errorf("three quarters of the way to transparent blue = %v", got)
	}
}
