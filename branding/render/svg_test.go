package render

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
)

func svgDoc(viewBox, body string) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="` + viewBox + `">` + body + `</svg>`
}

func renderSVG(src string, w, h int, dark bool) (*image.RGBA64, error) {
	d, err := ReadSVG([]byte(src), dark)
	if err != nil {
		return nil, err
	}
	dst := image.NewRGBA64(image.Rect(0, 0, w, h))
	x, y, vw, vh := d.ViewBox()
	return dst, d.Render(dst, Fit(x, y, vw, vh, 0, 0, float64(w), float64(h)))
}

func drawSVG(t *testing.T, src string, w, h int) *image.RGBA64 {
	t.Helper()
	img, err := renderSVG(src, w, h, false)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

var (
	opaqueRed   = color.RGBA64{0xffff, 0, 0, 0xffff}
	opaqueGreen = color.RGBA64{0, 0xffff, 0, 0xffff}
	opaqueBlue  = color.RGBA64{0, 0, 0xffff, 0xffff}
	opaqueBlack = color.RGBA64{0, 0, 0, 0xffff}
	opaqueWhite = color.RGBA64{0xffff, 0xffff, 0xffff, 0xffff}
	clear64     = color.RGBA64{}
)

// is checks a pixel within tol on each channel.
func is(t *testing.T, img *image.RGBA64, x, y int, want color.RGBA64, tol int) {
	t.Helper()
	got := img.RGBA64At(x, y)
	d := func(a, b uint16) bool { return int(a)-int(b) > tol || int(b)-int(a) > tol }
	if d(got.R, want.R) || d(got.G, want.G) || d(got.B, want.B) || d(got.A, want.A) {
		t.Errorf("pixel (%d, %d) = %v, want %v", x, y, got, want)
	}
}

func coveredArea(img *image.RGBA64) float64 {
	var sum float64
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			sum += float64(img.RGBA64At(x, y).A) / 0xffff
		}
	}
	return sum
}

func TestSVG_DrawsEachShape(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<rect x="2" y="2" width="4" height="4" fill="#f00"/>`), 8, 8)
	is(t, img, 3, 3, opaqueRed, 0)
	is(t, img, 1, 1, clear64, 0)
	is(t, img, 6, 6, clear64, 0)

	for _, tc := range []struct {
		body string
		area float64
	}{
		{`<circle cx="8" cy="8" r="6"/>`, math.Pi * 36},
		{`<ellipse cx="8" cy="8" rx="6" ry="3"/>`, math.Pi * 18},
		{`<ellipse cx="8" cy="8" rx="4" ry="auto"/>`, math.Pi * 16},
		{`<rect x="3" y="3" width="10" height="10" rx="2"/>`, 100 - 4*(4-math.Pi)},
		{`<rect x="3" y="3" width="10" height="10" ry="9"/>`, math.Pi * 25},
		{`<polygon points="2,2 14,2 14,14"/>`, 72},
		{`<polyline points="2 2 14 2 14 14 2"/>`, 72},
		{`<path d="M2 2 h12 v12 z"/>`, 72},
		{`<line x1="2" y1="8" x2="14" y2="8" stroke="#000" stroke-width="2"/>`, 24},
		{`<rect width="0" height="5"/><circle r="-1"/><path d=""/>`, 0},
	} {
		// Curves become lines within 1/50 of a pixel, which takes about
		// 1/75 of a pixel off every curved edge.
		got := coveredArea(drawSVG(t, svgDoc("0 0 16 16", tc.body), 16, 16))
		if math.Abs(got-tc.area) > 0.05+0.005*tc.area {
			t.Errorf("%s covers %.4f, want %.4f", tc.body, got, tc.area)
		}
	}
}

func TestSVG_FitsTheViewBoxAndClipsToIt(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 2 2", `<rect width="1" height="1"/>`), 8, 8)
	is(t, img, 3, 3, opaqueBlack, 0)
	is(t, img, 4, 4, clear64, 0)

	// A wide drawing is centered; what lies outside its view box is cut off.
	img = drawSVG(t, svgDoc("0 0 4 2", `<rect x="-10" y="-10" width="30" height="30" fill="#00f"/>`), 8, 8)
	is(t, img, 0, 1, clear64, 0)
	is(t, img, 0, 2, opaqueBlue, 0)
	is(t, img, 7, 5, opaqueBlue, 0)
	is(t, img, 7, 6, clear64, 0)

	// Without a view box, the width and height in pixels are the box.
	img = drawSVG(t, `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><rect x="2" width="2" height="2"/></svg>`, 8, 8)
	is(t, img, 5, 1, opaqueBlack, 0)
	is(t, img, 3, 1, clear64, 0)

	if m := Fit(10, 10, 4, 2, 0, 0, 8, 8); m != (Matrix{2, 0, 0, 2, -20, -18}) {
		t.Errorf("Fit = %v", m)
	}
}

func TestSVG_AppliesTransforms(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<g transform="translate(4 0)"><rect width="2" height="2" transform="scale(2)"/></g>`), 8, 8)
	is(t, img, 4, 0, opaqueBlack, 0)
	is(t, img, 7, 3, opaqueBlack, 0)
	is(t, img, 3, 0, clear64, 0)
	is(t, img, 4, 4, clear64, 0)
}

func TestSVG_CascadesStyles(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 9 1", `<style>rect { fill: #00f } .a { fill: #0f0 } #c { fill: #f00 } .b { fill: #ff0 !important }</style>
		<rect width="1" height="1" fill="#000"/>
		<rect x="1" width="1" height="1" class="a"/>
		<rect x="2" width="1" height="1" class="a" id="c"/>
		<rect x="3" width="1" height="1" class="a" style="fill: #fff"/>
		<rect x="4" width="1" height="1" class="b" style="fill: #fff"/>
		<g fill="#f00"><circle cx="5.5" cy="0.5" r="0.5"/></g>
		<g style="color: #f00"><path d="M6 0 h1 v1 h-1 z" fill="currentColor"/></g>
		<g fill="currentColor" color="#f00"><path d="M7 0 h1 v1 h-1 z" color="#00f"/></g>
		<path d="M8 0 h1 v1 h-1 z" style="fill:inherit" fill="#f00"/>`), 9, 1)
	is(t, img, 0, 0, opaqueBlue, 0)
	is(t, img, 1, 0, opaqueGreen, 0)
	is(t, img, 2, 0, opaqueRed, 0)
	is(t, img, 3, 0, opaqueWhite, 0)
	is(t, img, 4, 0, color.RGBA64{0xffff, 0xffff, 0, 0xffff}, 0)
	if c := img.RGBA64At(5, 0); c.R == 0 || c.G != 0 {
		t.Errorf("a group's fill did not reach its circle: %v", c)
	}
	is(t, img, 6, 0, opaqueRed, 0)
	is(t, img, 7, 0, opaqueBlue, 0)  // currentColor inherits as a keyword
	is(t, img, 8, 0, opaqueBlack, 0) // the root passes down the initial black
}

func TestSVG_SelectorsAndMediaRules(t *testing.T) {
	src := svgDoc("0 0 4 1", `<style>/* a comment */
		g .a, #x > rect { fill: #f00 }
		g > .b { fill: #0f0 }
		rect:hover { fill: #fff }
		@media(prefers-color-scheme:dark){.d{fill:#fff}}
		@media print { .d { fill: #f00 } }
	</style>
	<g><g><rect class="a" width="1" height="1"/><rect class="b" x="1" width="1" height="1"/></g></g>
	<g id="x"><rect x="2" width="1" height="1"/></g>
	<rect class="d" x="3" width="1" height="1"/>`)
	light := drawSVG(t, src, 4, 1)
	is(t, light, 0, 0, opaqueRed, 0)
	is(t, light, 1, 0, opaqueGreen, 0)
	is(t, light, 2, 0, opaqueRed, 0)
	is(t, light, 3, 0, opaqueBlack, 0)
	dark, err := renderSVG(src, 4, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	is(t, dark, 3, 0, opaqueWhite, 0)

	for _, sheet := range []string{"rect + rect { fill: red }", "[x] { fill: red }", "rect:first-child { fill: red }", "@media (min-width: 10px) { rect { fill: red } }"} {
		_, err := ReadSVG([]byte(svgDoc("0 0 1 1", "<style>"+sheet+"</style><rect width=\"1\" height=\"1\"/>")), false)
		var u *Unsupported
		if !errors.As(err, &u) {
			t.Errorf("%q was read without complaint: %v", sheet, err)
		}
	}
}

func TestSVG_GroupOpacityCompositesOnce(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 3 1", `<g opacity="0.5"><rect width="2" height="1" fill="#f00"/><rect x="1" width="2" height="1" fill="#f00"/></g>`), 3, 1)
	is(t, img, 1, 0, color.RGBA64{0x8000, 0, 0, 0x8000}, 1)
	img = drawSVG(t, svgDoc("0 0 3 1", `<rect width="2" height="1" fill="#f00" fill-opacity=".5"/><rect x="1" width="2" height="1" fill="#f00" fill-opacity="50%"/>`), 3, 1)
	is(t, img, 1, 0, color.RGBA64{0xc000, 0, 0, 0xc000}, 1)
	img = drawSVG(t, svgDoc("0 0 3 1", `<rect width="3" height="1" fill="#f00" stroke="#00f" opacity="0.5"/>`), 3, 1)
	if c := img.RGBA64At(0, 0); c.A > 0x8001 {
		t.Errorf("a half-opaque shape's fill and stroke add up to %v", c)
	}
}

func TestSVG_Strokes(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<path d="M1 4 H7" stroke="#000" stroke-width="2"/>`), 8, 8)
	is(t, img, 3, 3, opaqueBlack, 0)
	is(t, img, 3, 4, opaqueBlack, 0)
	is(t, img, 3, 2, clear64, 0)
	is(t, img, 0, 3, clear64, 0)
	is(t, img, 7, 3, clear64, 0)

	// A percentage is of the viewport's normalized diagonal, here 8.
	img = drawSVG(t, svgDoc("0 0 8 8", `<path d="M0 4 H8" stroke="#000" stroke-width="25%" stroke-dasharray="2 2"/>`), 8, 8)
	is(t, img, 0, 3, opaqueBlack, 0)
	is(t, img, 2, 3, clear64, 0)
	is(t, img, 4, 4, opaqueBlack, 0)

	// The paint order can put the stroke under the fill.
	img = drawSVG(t, svgDoc("0 0 8 8", `<rect x="2" y="2" width="4" height="4" fill="#f00" stroke="#00f" stroke-width="2" paint-order="stroke"/>`), 8, 8)
	is(t, img, 2, 2, opaqueRed, 0)
	is(t, img, 1, 1, opaqueBlue, 0)

	// A stroke that does not scale keeps its width in pixels.
	img = drawSVG(t, svgDoc("0 0 1 1", `<path d="M0 0.5 H1" stroke="#000" stroke-width="2" vector-effect="non-scaling-stroke"/>`), 8, 8)
	is(t, img, 0, 3, opaqueBlack, 0)
	is(t, img, 0, 2, clear64, 0)
}

func TestSVG_Gradients(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<defs>
		<linearGradient id="g"><stop offset="0" stop-color="#f00"/><stop offset="1" stop-color="#00f"/></linearGradient>
		<linearGradient id="v" href="#g" x1="0" y1="0" x2="0" y2="1"/>
		<radialGradient id="r" xlink:href="#g" gradientUnits="userSpaceOnUse" cx="6" cy="6" r="2"/>
		<linearGradient id="one"><stop offset="50%" style="stop-color: #0f0; stop-opacity: 1"/></linearGradient>
		<linearGradient id="none"/>
	</defs>
	<rect width="8" height="4" fill="url(#g)"/>
	<rect y="4" width="4" height="4" fill="url(#v)"/>
	<rect x="4" y="4" width="4" height="3" fill="url(#r)"/>
	<rect x="4" y="7" width="1" height="1" fill="url(#one)"/>
	<rect x="5" y="7" width="1" height="1" fill="url(#none)"/>`), 8, 8)
	is(t, img, 0, 0, color.RGBA64{0xf000, 0, 0x1000, 0xffff}, 0x100)
	is(t, img, 7, 0, color.RGBA64{0x1000, 0, 0xf000, 0xffff}, 0x100)
	is(t, img, 0, 4, color.RGBA64{0xe000, 0, 0x2000, 0xffff}, 0x100)
	is(t, img, 0, 7, color.RGBA64{0x2000, 0, 0xe000, 0xffff}, 0x100)
	is(t, img, 6, 6, color.RGBA64{0xa57d, 0, 0x5a82, 0xffff}, 0x100) // √½ of a pixel from the center, of 2
	is(t, img, 4, 4, opaqueBlue, 0)                                  // beyond the radius, padded
	is(t, img, 4, 7, opaqueGreen, 0)
	is(t, img, 5, 7, clear64, 0)
}

func TestSVG_ClipPaths(t *testing.T) {
	area := coveredArea(drawSVG(t, svgDoc("0 0 16 16", `<clipPath id="c"><circle cx="8" cy="8" r="6"/></clipPath>
		<rect width="16" height="16" clip-path="url(#c)"/>`), 16, 16))
	if math.Abs(area-math.Pi*36) > 0.05+0.005*math.Pi*36 {
		t.Errorf("a circle's clip covers %.4f, want %.4f", area, math.Pi*36)
	}
	img := drawSVG(t, svgDoc("0 0 16 16", `<clipPath id="d" clipPathUnits="objectBoundingBox"><rect width="0.5" height="1"/></clipPath>
		<g clip-path="url(#d)"><rect x="4" width="4" height="16"/><rect x="8" width="4" height="16" fill="#f00"/></g>`), 16, 16)
	is(t, img, 7, 5, opaqueBlack, 0)
	is(t, img, 8, 5, clear64, 0)
	is(t, img, 3, 5, clear64, 0)
	// A clip path that draws nothing hides everything; one that is missing hides nothing.
	img = drawSVG(t, svgDoc("0 0 2 1", `<clipPath id="e"/><rect width="1" height="1" clip-path="url(#e)"/><rect x="1" width="1" height="1" clip-path="url(#missing)"/>`), 2, 1)
	is(t, img, 0, 0, clear64, 0)
	is(t, img, 1, 0, opaqueBlack, 0)
}

func TestSVG_Masks(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<mask id="m"><rect width="4" height="8" fill="#fff"/><rect x="4" width="2" height="8" fill="#808080"/></mask>
		<mask id="a" style="mask-type: alpha"><rect width="8" height="8" fill="#000" fill-opacity="0.5"/></mask>
		<rect width="8" height="4" fill="#f00" mask="url(#m)"/>
		<rect y="4" width="8" height="4" fill="#f00" mask="url(#a)"/>`), 8, 8)
	is(t, img, 1, 1, opaqueRed, 0)
	is(t, img, 4, 1, color.RGBA64{0x8080, 0, 0, 0x8080}, 2)
	is(t, img, 7, 1, clear64, 0)
	is(t, img, 1, 6, color.RGBA64{0x8000, 0, 0, 0x8000}, 1)
}

func TestSVG_UseAndSymbols(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<defs>
		<symbol id="s" viewBox="0 0 2 2"><rect width="1" height="1"/><rect x="-1" y="-1" width="1" height="1" fill="#f00"/></symbol>
		<rect id="g" width="1" height="1" fill="#0f0"/>
		<rect id="plain" width="1" height="1"/>
	</defs>
	<use href="#s" x="4" width="4" height="4"/>
	<use xlink:href="#g" y="6" fill="#f00"/>
	<use href="#plain" x="2" y="6" fill="#f00"/>`), 8, 8)
	is(t, img, 5, 1, opaqueBlack, 0)
	is(t, img, 6, 2, clear64, 0)
	is(t, img, 3, 0, clear64, 0) // the symbol's viewport cuts off what lies outside it
	is(t, img, 0, 6, opaqueGreen, 0)
	is(t, img, 2, 6, opaqueRed, 0)
}

func TestSVG_NestedViewports(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 8 8", `<svg x="2" y="2" width="4" height="4" viewBox="0 0 1 1"><rect x="-1" y="-1" width="3" height="3"/></svg>
		<svg x="6" width="2" height="2" overflow="visible"><rect x="-1" width="1" height="1" fill="#f00"/></svg>`), 8, 8)
	is(t, img, 2, 2, opaqueBlack, 0)
	is(t, img, 5, 5, opaqueBlack, 0)
	is(t, img, 1, 1, clear64, 0)
	is(t, img, 6, 6, clear64, 0)
	is(t, img, 5, 0, opaqueRed, 0)
}

func TestSVG_DisplayVisibilityAndSwitch(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 6 1", `<rect width="1" height="1" display="none"/>
		<g visibility="hidden"><rect x="1" width="1" height="1"/><rect x="2" width="1" height="1" visibility="visible"/></g>
		<switch><rect x="3" width="1" height="1" requiredExtensions="urn:x-unknown"/><rect x="4" width="1" height="1" systemLanguage="fr, en-US"/><rect x="5" width="1" height="1"/></switch>`), 6, 1)
	for x, want := range []color.RGBA64{clear64, clear64, opaqueBlack, clear64, opaqueBlack, clear64} {
		is(t, img, x, 0, want, 0)
	}
}

func TestSVG_FillRuleAndPaintFallback(t *testing.T) {
	img := drawSVG(t, svgDoc("0 0 6 4", `<path d="M0 0 H4 V4 H0 Z M1 1 H3 V3 H1 Z" fill-rule="evenodd"/>
		<rect x="4" width="1" height="1" fill="url(#missing) #f00"/>
		<rect x="5" width="1" height="1" fill="url(#missing)"/>`), 6, 4)
	is(t, img, 0, 0, opaqueBlack, 0)
	is(t, img, 1, 1, clear64, 0)
	is(t, img, 4, 0, opaqueRed, 0)
	is(t, img, 5, 0, clear64, 0)
}

func TestSVG_RefusesWhatItCannotDraw(t *testing.T) {
	for feature, body := range map[string]string{
		"text":        `<text x="1" y="1">A</text>`,
		"filters":     `<filter id="f"><feGaussianBlur stdDeviation="1"/></filter><rect width="1" height="1" filter="url(#f)"/>`,
		"patterns":    `<pattern id="p" width="1" height="1"/><rect width="1" height="1" fill="url(#p)"/>`,
		"markers":     `<marker id="m"/><path d="M0 0 L1 1" stroke="#000" marker-end="url(#m)"/>`,
		"blend modes": `<rect width="1" height="1" style="mix-blend-mode: multiply"/>`,
	} {
		_, err := renderSVG(svgDoc("0 0 1 1", body), 4, 4, false)
		var u *Unsupported
		if !errors.As(err, &u) || !strings.Contains(u.Feature, feature) {
			t.Errorf("%s: got %v, want it refused as %s", body, err, feature)
		}
	}
	// What is never drawn is no obstacle.
	for _, body := range []string{`<defs><text>A</text></defs>`, `<text display="none">A</text>`, `<filter id="f"/><rect width="1" height="1" filter="none"/>`} {
		if _, err := renderSVG(svgDoc("0 0 1 1", body), 4, 4, false); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestSVG_RefusesWhatIsTooMuch(t *testing.T) {
	many := strings.Repeat(`<rect width="64" height="64" fill-opacity="0.01"/>`, 2000)
	if _, err := renderSVG(svgDoc("0 0 64 64", many), 64, 64, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("2000 rectangles over the whole canvas: %v, want ErrTooComplex", err)
	}
	deep := strings.Repeat(`<g opacity="0.9">`, 12) + `<rect width="1" height="1"/>` + strings.Repeat(`</g>`, 12)
	if _, err := renderSVG(svgDoc("0 0 1 1", deep), 4, 4, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("twelve nested transparent groups: %v, want ErrTooComplex", err)
	}
	dashed := `<path d="M0 50h100" stroke="#000" stroke-dasharray="0.000000001"/>`
	if _, err := renderSVG(svgDoc("0 0 100 100", dashed), 16, 16, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("dashes a billionth long: %v, want ErrTooComplex", err)
	}
	curly := `<path d="M50 50` + strings.Repeat(` c0 0 1e9 1e9 0 0`, 500) + `"/>`
	if _, err := renderSVG(svgDoc("0 0 100 100", curly), 16, 16, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("curves flattened to two million points: %v, want ErrTooComplex", err)
	}
	if _, err := renderSVG(svgDoc("0 0 1 1", `<rect width="1" height="1"/>`), 1025, 4, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("a canvas 1025 wide: %v, want ErrTooComplex", err)
	}
	chain := `<clipPath id="c0"><rect width="1" height="1"/></clipPath>`
	for i := 1; i < 12; i++ {
		chain += fmt.Sprintf(`<clipPath id="c%d" clip-path="url(#c%d)"><rect width="1" height="1"/></clipPath>`, i, i-1)
	}
	if _, err := renderSVG(svgDoc("0 0 1 1", chain+`<rect width="1" height="1" clip-path="url(#c11)"/>`), 4, 4, false); !errors.Is(err, ErrTooComplex) {
		t.Errorf("twelve clip paths inside one another: %v, want ErrTooComplex", err)
	}
	self := `<clipPath id="s" clip-path="url(#s)"><rect width="1" height="1"/></clipPath><rect width="1" height="1" clip-path="url(#s)"/>`
	var u *Unsupported
	if _, err := renderSVG(svgDoc("0 0 1 1", self), 4, 4, false); !errors.As(err, &u) {
		t.Errorf("a clip path that clips itself: %v", err)
	}
}

func TestReadSVG_RefusesWhatIsNotADrawing(t *testing.T) {
	for _, src := range []string{
		"not xml",
		`<svg viewBox="0 0 1 1"/>`,
		`<html xmlns="http://www.w3.org/2000/svg"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg"/>`,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1">`,
		svgDoc("0 0 1 1", strings.Repeat("<g>", 70)+strings.Repeat("</g>", 70)),
	} {
		if _, err := ReadSVG([]byte(src), false); err == nil {
			t.Errorf("ReadSVG(%.40q) was accepted", src)
		}
	}
}
