package render

import (
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestMask_CoversWhatFillingThePathWould(t *testing.T) {
	m, rect, err := Mask(ParsePathData("M1 1h4v4h-4z"), Matrix{2, 0, 0, 2, 0, 0}, 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	if rect != image.Rect(2, 2, 10, 10) || m.Bounds() != image.Rect(0, 0, 16, 16) {
		t.Fatalf("covers %v on %v", rect, m.Bounds())
	}
	if got := area(m); got != 64 {
		t.Errorf("covers %.2f pixels, want 64", got)
	}
	if _, _, err := Mask(ParsePathData("M0 0h1v1z"), Identity, maxCanvas+1, 1); !errors.Is(err, ErrTooComplex) {
		t.Errorf("a canvas too wide: %v", err)
	}
	curly := ParsePathData("M0 0" + strings.Repeat(" c0 0 1e9 1e9 0 0", 500))
	if _, _, err := Mask(curly, Identity, 16, 16); !errors.Is(err, ErrTooComplex) {
		t.Errorf("a path of two million points: %v", err)
	}
}

func TestGrayscale_KeepsLightnessAndCoverage(t *testing.T) {
	img := image.NewRGBA64(image.Rect(0, 0, 3, 1))
	img.SetRGBA64(0, 0, color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff})
	img.SetRGBA64(1, 0, color.RGBA64{0, 0x8000, 0, 0x8000}) // half-covered green
	img.SetRGBA64(2, 0, color.RGBA64{0x1000, 0x2000, 0x3000, 0x4000})
	Grayscale(img)
	if c := img.RGBA64At(0, 0); c != (color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff}) {
		t.Errorf("white became %v", c)
	}
	if c := img.RGBA64At(1, 0); c.A != 0x8000 || c.R != c.G || c.G != c.B || c.R < 0x5b00 || c.R > 0x5c00 {
		t.Errorf("half-covered green became %v, want a gray of 0.715 × 0x8000", c)
	}
	if c := img.RGBA64At(2, 0); c.A != 0x4000 || c.R != c.G || c.G != c.B || c.R > c.A {
		t.Errorf("a dim pixel became %v", c)
	}
}
