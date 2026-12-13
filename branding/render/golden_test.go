package render

import (
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"testing"
)

// goldenSVG uses most of what the renderer draws: gradients, rotation,
// arcs, round joins and dashes, a clip path, a mask, a group's opacity and
// a symbol.
const goldenSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
<defs>
  <linearGradient id="sky" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#3a7bd5"/><stop offset="1" stop-color="#00d2ff" stop-opacity="0.8"/></linearGradient>
  <radialGradient id="sun" cx="0.4" cy="0.4" r="0.6" fx="0.3" fy="0.3" spreadMethod="reflect"><stop offset="0" stop-color="#fff"/><stop offset="0.6" stop-color="#ffb347"/><stop offset="1" stop-color="#ff5e62"/></radialGradient>
  <clipPath id="round"><rect x="4" y="4" width="92" height="92" rx="22"/></clipPath>
  <mask id="fade"><rect width="100" height="100" fill="#fff"/><circle cx="72" cy="72" r="20" fill="#333"/></mask>
  <symbol id="spark" viewBox="-1 -1 2 2"><path d="M0-1 L.25-.25 1 0 .25.25 0 1-.25.25-1 0-.25-.25z"/></symbol>
</defs>
<style>.ring { fill: none; stroke: #fff; stroke-width: 3; stroke-linejoin: round; stroke-linecap: round }</style>
<g clip-path="url(#round)">
  <rect width="100" height="100" fill="url(#sky)"/>
  <circle cx="50" cy="50" r="28" fill="url(#sun)" mask="url(#fade)"/>
  <path class="ring" d="M20 70 A30 18 -20 1 1 80 40" stroke-dasharray="6 4" transform="rotate(17 50 50)"/>
  <g opacity="0.7"><use href="#spark" x="12" y="12" width="16" height="16" fill="#fff"/><rect x="60" y="14" width="24" height="10" rx="5" fill="#fff" stroke="#123" stroke-width="1.5"/></g>
</g>
</svg>`

func goldenRaster() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 255 / 299), uint8(y * 255 / 199), uint8((x ^ y) & 0xff), uint8(255 - (x+y)%256)})
		}
	}
	return img
}

// goldenHashes are the bytes TestGolden makes, by Version. Bytes that change
// are a new Version, so icons made before the change are told apart from
// those made after it.
var goldenHashes = map[string]string{
	"1": "5785f2948eeb6386ba761b10ef6ba7a11ef67b7a700a0d6d1b36b3074576b54b",
}

// TestGolden pins the bytes the renderer makes, which must be the same on
// arm64 and amd64.
func TestGolden(t *testing.T) {
	h := sha256.New()
	add := func(label string, data []byte) {
		h.Write([]byte(label))
		h.Write(data)
	}
	png := func(img *image.RGBA64) []byte {
		data, err := EncodePNG(img)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	frames := map[int][]byte{}
	for _, dark := range []bool{false, true} {
		d, err := ReadSVG([]byte(goldenSVG), dark)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{16, 32, 48, 180, 512} {
			img := image.NewRGBA64(image.Rect(0, 0, size, size))
			x, y, w, hh := d.ViewBox()
			if err := d.Render(img, Fit(x, y, w, hh, 0, 0, float64(size), float64(size))); err != nil {
				t.Fatal(err)
			}
			data := png(img)
			add("svg", data)
			if !dark {
				frames[size] = data
			}
		}
	}
	for _, size := range [][2]int{{48, 48}, {512, 512}, {1024, 500}} {
		add("resize", png(Resize(goldenRaster(), size[0], size[1])))
	}
	if g, _, ok := Glyph('B'); ok {
		img := image.NewRGBA64(image.Rect(0, 0, 128, 128))
		r := NewRasterizer(128, 128)
		g.Transform(Matrix{100, 0, 0, 100, 20, 100}).Flatten(flatTol, func(pts []float64, _ bool) {
			r.MoveTo(pts[0], pts[1])
			for i := 2; i < len(pts); i += 2 {
				r.LineTo(pts[i], pts[i+1])
			}
		})
		m := image.NewAlpha16(img.Bounds())
		Fill(img, m, r.Rasterize(NonZero, m), Solid(Color{0x2222, 0x4444, 0x8888, 0xffff}), 0xffff)
		add("glyph", png(img))
	}
	ico, err := EncodeICO(map[int][]byte{16: frames[16], 32: frames[32], 48: frames[48]})
	if err != nil {
		t.Fatal(err)
	}
	icns, err := EncodeICNS(map[int][]byte{16: frames[16], 32: frames[32], 512: frames[512]})
	if err != nil {
		t.Fatal(err)
	}
	add("ico", ico)
	add("icns", icns)
	if got, want := hex.EncodeToString(h.Sum(nil)), goldenHashes[Version]; got != want {
		t.Errorf("version %s makes hash %s, want %s: bytes that change are a new Version", Version, got, want)
	}
}
