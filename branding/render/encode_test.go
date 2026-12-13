package render

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// chunks lists a PNG's chunk types.
func chunks(t *testing.T, data []byte) []string {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("not a PNG")
	}
	var out []string
	for rest := data[8:]; len(rest) >= 12; {
		n := binary.BigEndian.Uint32(rest)
		out = append(out, string(rest[4:8]))
		rest = rest[12+n:]
	}
	return out
}

func TestEncodePNG_WritesStraightColourAndNothingElse(t *testing.T) {
	img := image.NewRGBA64(image.Rect(0, 0, 3, 1))
	img.SetRGBA64(0, 0, color.RGBA64{0x8000, 0, 0, 0x8000}) // half-transparent red
	img.SetRGBA64(1, 0, color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff})
	data, err := EncodePNG(img)
	if err != nil {
		t.Fatal(err)
	}
	if got := chunks(t, data); len(got) < 3 || got[0] != "IHDR" || got[len(got)-1] != "IEND" {
		t.Errorf("chunks %v", got)
	} else {
		for _, c := range got[1 : len(got)-1] {
			if c != "IDAT" {
				t.Errorf("chunks %v carry more than pixels", got)
			}
		}
	}
	if data[24] != 8 || data[25] != 6 {
		t.Errorf("bit depth %d and color type %d, want 8-bit RGBA", data[24], data[25])
	}
	back, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range []color.NRGBA{{255, 0, 0, 128}, {255, 255, 255, 255}, {0, 0, 0, 0}} {
		if got := color.NRGBAModel.Convert(back.At(x, 0)).(color.NRGBA); got != want {
			t.Errorf("pixel %d = %v, want %v", x, got, want)
		}
	}
	again, _ := EncodePNG(img)
	if !bytes.Equal(data, again) {
		t.Error("the same pixels encoded to different bytes")
	}
}

func TestEncodePNG_OpaqueImagesHaveNoAlphaChannel(t *testing.T) {
	data, err := EncodePNG(uniform(4, 4, color.RGBA64{0x1111, 0x2222, 0x3333, 0xffff}))
	if err != nil {
		t.Fatal(err)
	}
	if data[25] != 2 {
		t.Errorf("color type %d, want 2 (RGB)", data[25])
	}
}

// Some stores take only PNGs with an alpha channel, even for an opaque icon.
func TestEncodePNGWithAlpha_KeepsTheAlphaChannelOfOpaqueImages(t *testing.T) {
	img := uniform(4, 4, color.RGBA64{0x1111, 0x2222, 0x3333, 0xffff})
	data, err := EncodePNGWithAlpha(img)
	if err != nil {
		t.Fatal(err)
	}
	if data[25] != 6 {
		t.Fatalf("color type %d, want 6 (RGBA)", data[25])
	}
	back, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(back.At(3, 3)); got != (color.NRGBA{0x11, 0x22, 0x33, 0xff}) {
		t.Errorf("pixel %v", got)
	}
	plain, _ := EncodePNG(img)
	if again, _ := EncodePNGWithAlpha(img); !bytes.Equal(again, data) || bytes.Equal(plain, data) {
		t.Error("the encodings are not fixed, or not different")
	}
}

func pngOf(t *testing.T, size int) []byte {
	t.Helper()
	data, err := EncodePNG(uniform(size, size, color.RGBA64{0, 0, 0xffff, 0xffff}))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestEncodeICO_PacksPNGFrames(t *testing.T) {
	frames := map[int][]byte{16: pngOf(t, 16), 48: pngOf(t, 48), 256: pngOf(t, 256), 32: pngOf(t, 32)}
	data, err := EncodeICO(frames)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(data[0:]) != 0 || binary.LittleEndian.Uint16(data[2:]) != 1 || binary.LittleEndian.Uint16(data[4:]) != 4 {
		t.Fatalf("header % x", data[:6])
	}
	for i, size := range []int{16, 32, 48, 256} {
		e := data[6+16*i:]
		if w, h := int(e[0]), int(e[1]); w != size%256 || h != size%256 {
			t.Errorf("entry %d is %d×%d, want %d (0 for 256)", i, w, h, size)
		}
		if bpp := binary.LittleEndian.Uint16(e[6:]); bpp != 32 {
			t.Errorf("entry %d has %d bits per pixel", i, bpp)
		}
		n, off := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
		if !bytes.Equal(data[off:off+n], frames[size]) {
			t.Errorf("entry %d does not hold its frame", i)
		}
	}
	if _, err := EncodeICO(map[int][]byte{512: pngOf(t, 4)}); err == nil {
		t.Error("an icon file took a frame larger than 256")
	}
}

func TestEncodeICNS_PacksPNGFrames(t *testing.T) {
	frames := map[int][]byte{16: pngOf(t, 16), 32: pngOf(t, 32), 64: pngOf(t, 64), 1024: pngOf(t, 1024)}
	data, err := EncodeICNS(frames)
	if err != nil {
		t.Fatal(err)
	}
	if string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:])) != len(data) {
		t.Fatalf("header % x, length %d", data[:8], len(data))
	}
	var types []string
	for rest := data[8:]; len(rest) >= 8; {
		n := binary.BigEndian.Uint32(rest[4:])
		types = append(types, string(rest[:4]))
		rest = rest[n:]
	}
	want := []string{"icp4", "icp5", "icp6", "ic10", "ic11", "ic12"}
	if len(types) != len(want) {
		t.Fatalf("types %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("types %v, want %v", types, want)
		}
	}
}
