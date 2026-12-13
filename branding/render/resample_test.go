package render

import (
	"image"
	"image/color"
	"testing"
)

func uniform(w, h int, c color.RGBA64) *image.RGBA64 {
	img := image.NewRGBA64(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA64(x, y, c)
		}
	}
	return img
}

func TestResize_KeepsAFlatColourExactly(t *testing.T) {
	c := color.RGBA64{0x1234, 0x5678, 0x2345, 0x8000}
	for _, size := range [][2]int{{16, 16}, {100, 80}, {1, 1}, {37, 23}, {5, 200}} {
		out := Resize(uniform(37, 23, c), size[0], size[1])
		if b := out.Bounds(); b.Dx() != size[0] || b.Dy() != size[1] {
			t.Fatalf("Resize to %v gave %v", size, b)
		}
		for y := 0; y < size[1]; y++ {
			for x := 0; x < size[0]; x++ {
				if got := out.RGBA64At(x, y); got != c {
					t.Fatalf("Resize to %v: pixel (%d, %d) = %v, want %v", size, x, y, got, c)
				}
			}
		}
	}
}

func TestResize_AveragesWhatItShrinks(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if (x+y)%2 == 0 {
				src.SetGray(x, y, color.Gray{255})
			}
		}
	}
	for _, size := range []int{8, 16, 21, 32} {
		out := Resize(src, size, size)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if c := out.RGBA64At(x, y); c.A != 0xffff || c.R < 0x7000 || c.R > 0x9000 {
					t.Fatalf("a checkerboard shrunk to %d: pixel (%d, %d) = %v, want mid gray", size, x, y, c)
				}
			}
		}
	}
}

func TestResize_KeepsTransparentColourOut(t *testing.T) {
	// The transparent half holds green that no one can see; none of it may
	// bleed into the red edge.
	src := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			if x < 20 {
				src.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{0, 255, 0, 0})
			}
		}
	}
	for _, size := range []int{7, 16, 64} {
		out := Resize(src, size, size)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				c := out.RGBA64At(x, y)
				if c.G != 0 || c.B != 0 || c.R > c.A {
					t.Fatalf("size %d: pixel (%d, %d) = %v", size, x, y, c)
				}
			}
		}
		if c := out.RGBA64At(0, 0); c != (color.RGBA64{0xffff, 0, 0, 0xffff}) {
			t.Errorf("size %d: the red corner became %v", size, c)
		}
		if c := out.RGBA64At(size-1, 0); c.A != 0 {
			t.Errorf("size %d: the transparent corner became %v", size, c)
		}
	}
}

func TestResize_ReadsEveryKindOfImage(t *testing.T) {
	want := color.RGBA64{0x8080, 0x4040, 0x2020, 0xffff}
	nrgba := image.NewNRGBA(image.Rect(3, 5, 13, 15)) // bounds that do not start at the origin
	paletted := image.NewPaletted(image.Rect(0, 0, 10, 10), color.Palette{color.RGBA{0x80, 0x40, 0x20, 0xff}})
	for y := 5; y < 15; y++ {
		for x := 3; x < 13; x++ {
			nrgba.SetNRGBA(x, y, color.NRGBA{0x80, 0x40, 0x20, 0xff})
		}
	}
	for name, src := range map[string]image.Image{"nrgba": nrgba, "paletted": paletted} {
		out := Resize(src, 4, 4)
		if got := out.RGBA64At(2, 2); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

func TestResize_Enlarges(t *testing.T) {
	src := image.NewRGBA64(image.Rect(0, 0, 2, 1))
	src.SetRGBA64(0, 0, color.RGBA64{0, 0, 0, 0xffff})
	src.SetRGBA64(1, 0, color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff})
	out := Resize(src, 8, 1)
	last := -1
	for x := 0; x < 8; x++ {
		c := out.RGBA64At(x, 0)
		if int(c.R) < last {
			t.Errorf("enlarging a black-to-white step went back down at %d: %v", x, c)
		}
		last = int(c.R)
	}
	if out.RGBA64At(0, 0).R != 0 || out.RGBA64At(7, 0).R != 0xffff {
		t.Errorf("the ends of an enlarged step are %v and %v", out.RGBA64At(0, 0), out.RGBA64At(7, 0))
	}
}
