package branding

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	pixel "image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/image/webp"

	"github.com/MemQL/OS/branding/render"
)

// maker draws the outputs of one plan. It reads each original once, decodes
// or parses each source once, and makes each output once. It holds one of
// the node's decode slots until it is released.
type maker struct {
	c         *catalog
	specs     map[string]spec
	originals map[string][]byte
	arts      map[string]*art
	made      map[string]made
	release   func()
}

type made struct {
	o    output
	data []byte
}

func (c *catalog) newMaker(specs map[string]spec) (*maker, error) {
	select {
	case decodeSlots <- struct{}{}:
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
	var once sync.Once
	return &maker{c: c, specs: specs, originals: map[string][]byte{}, arts: map[string]*art{}, made: map[string]made{},
		release: func() { once.Do(func() { <-decodeSlots }) }}, nil
}

// output makes one output, or says why it cannot be made.
func (m *maker) output(name string) (output, []byte, error) {
	if done, ok := m.made[name]; ok {
		return done.o, done.data, nil
	}
	r, s := recipeNamed[name], m.specs[name]
	data, missing, err := m.file(r, s)
	if err != nil {
		return output{}, nil, err
	}
	o := output{Key: s.key(), Missing: missing}
	if missing == "" {
		sum := sha256.Sum256(data)
		o.MediaType, o.Width, o.Height, o.SHA256, o.Size = mediaTypes[path.Ext(name)], r.w, r.h, hex.EncodeToString(sum[:]), int64(len(data))
	}
	m.made[name] = made{o, data}
	return o, data, nil
}

func (m *maker) file(r recipe, s spec) ([]byte, string, error) {
	switch s.Layout {
	case "ico", "icns":
		frames := map[int][]byte{}
		for _, name := range r.frames {
			o, data, err := m.output(name)
			if err != nil || o.Missing != "" {
				return nil, o.Missing, err
			}
			frames[recipeNamed[name].w] = data
		}
		if s.Layout == "ico" {
			data, err := render.EncodeICO(frames)
			return data, "", err
		}
		data, err := render.EncodeICNS(frames)
		return data, "", err
	case "svg":
		return m.svg(s)
	}
	img, missing, err := m.image(r, s)
	if err != nil || missing != "" {
		return nil, missing, err
	}
	encode := render.EncodePNG
	if s.Alpha {
		encode = render.EncodePNGWithAlpha
	}
	data, err := encode(img)
	return data, "", err
}

// Android shows the middle 72 of an adaptive layer's 108 units, and keeps
// whole what lies within 33 units of its center: at 432 pixels, the middle
// 288, and a circle of 132.
var (
	adaptiveShown  = image.Rect(72, 72, 360, 360)
	adaptiveCenter = image.Pt(216, 216)
)

const adaptiveSafe = 132

// macPlate is the rounded square a macOS icon sits on, on a grid of 1024.
var macPlate = render.ParsePathData("M285 100H739A185 185 0 0 1 924 285V739A185 185 0 0 1 739 924H285A185 185 0 0 1 100 739V285A185 185 0 0 1 285 100Z")

func (m *maker) image(r recipe, s spec) (*image.RGBA64, string, error) {
	src := s.Art
	if s.Figure != nil {
		src = s.Figure
	}
	a, err := m.art(src)
	if err != nil {
		return nil, "", err
	}
	dst := image.NewRGBA64(image.Rect(0, 0, r.w, r.h))
	all := dst.Bounds()
	if s.Layout != "macos" {
		paint(dst, all, s.Back)
	}
	missing := ""
	switch s.Layout {
	case "plain", "opaque", "dark", "override":
		missing, err = m.place(dst, a, all)
	case "tinted":
		if missing, err = m.place(dst, a, all); missing == "" && err == nil {
			render.Grayscale(dst)
		}
	case "maskable":
		// A mask may cut anything outside a circle of 40% of the icon's size.
		missing, err = m.whole(dst, a, all, func() (string, error) {
			return m.fit(dst, a, image.Pt(r.w/2, r.h/2), int64(2*r.w), 5, r.w)
		})
	case "adaptive-background":
		// A monogram's square fills the layer; other art that fills its
		// square fills the part Android shows.
		shown := adaptiveShown
		if a.src.Monogram {
			shown = all
		}
		missing, err = m.whole(dst, a, shown, nil)
	case "adaptive-foreground":
		if a.src.Monogram {
			missing, err = m.place(dst, a, adaptiveShown)
			break
		}
		var p probe
		if p, err = m.probe(a); err == nil && !p.opaque {
			missing, err = m.fit(dst, a, adaptiveCenter, adaptiveSafe, 1, adaptiveShown.Dx())
		}
	case "monochrome":
		missing, err = m.monochrome(dst, a)
	case "macos":
		missing, err = m.mac(dst, a, s.Back)
	case "feature":
		box := image.Rect(362, 100, 662, 400)
		if s.Figure != nil {
			box = image.Rect(102, 100, 922, 400)
		}
		missing, err = m.place(dst, a, box)
	default:
		return nil, "", fmt.Errorf("brand output layout %q unknown", s.Layout)
	}
	if err != nil || missing != "" {
		return nil, missing, err
	}
	return dst, "", nil
}

// whole draws art that fills its square at full size in r, or else calls
// otherwise, if set.
func (m *maker) whole(dst *image.RGBA64, a *art, r image.Rectangle, otherwise func() (string, error)) (string, error) {
	if a.src.Monogram {
		return m.place(dst, a, r)
	}
	p, err := m.probe(a)
	switch {
	case err != nil || p.reason != "":
		return p.reason, err
	case p.opaque:
		return m.place(dst, a, r)
	case otherwise != nil:
		return otherwise()
	}
	return "", nil
}

const noOutline = "the artwork fills its square, so it has no outline of its own: a symbol with a transparent background makes this layer"

// monochrome draws the figure's shape alone, in white: Android tints it.
func (m *maker) monochrome(dst *image.RGBA64, a *art) (string, error) {
	missing, err := "", error(nil)
	if a.src.Monogram {
		if a.src.Letter == "" {
			return "the kit's name has no letter or digit for a monogram, and the kit has no symbol", nil
		}
		missing, err = m.place(dst, a, adaptiveShown)
	} else {
		p, perr := m.probe(a)
		switch {
		case perr != nil || p.reason != "":
			return p.reason, perr
		case p.opaque:
			return noOutline, nil
		case p.reach == 0:
			return "the artwork shows nothing", nil
		}
		missing, err = m.fit(dst, a, adaptiveCenter, adaptiveSafe, 1, adaptiveShown.Dx())
	}
	if err != nil || missing != "" {
		return missing, err
	}
	for i := 0; i < len(dst.Pix); i += 8 {
		for c := 0; c < 6; c += 2 {
			dst.Pix[i+c], dst.Pix[i+c+1] = dst.Pix[i+6], dst.Pix[i+7]
		}
	}
	return "", nil
}

// mac draws the icon on the macOS plate: art that fills its square covers
// the plate; other art sits at 80% of the plate, on the background.
func (m *maker) mac(dst *image.RGBA64, a *art, back string) (string, error) {
	n := dst.Bounds().Dx()
	k := float64(n) / 1024
	plate, shape, err := render.Mask(macPlate, render.Matrix{k, 0, 0, k, 0, 0}, n, n)
	if err != nil {
		return "", err
	}
	if back != "" {
		render.Fill(dst, plate, shape, render.Solid(parseHex(back)), 0xffff)
	}
	edge := n * 100 / 1024
	body := image.Rect(edge, edge, n-edge, n-edge)
	layer := image.NewRGBA64(dst.Bounds())
	missing, err := m.whole(layer, a, body, func() (string, error) {
		side := body.Dx() * 4 / 5
		side -= side % 2
		return m.place(layer, a, image.Rect((n-side)/2, (n-side)/2, (n+side)/2, (n+side)/2))
	})
	if err != nil || missing != "" {
		return missing, err
	}
	render.Composite(dst, layer, shape, 0xffff, plate)
	return "", nil
}

// art is a source ready to draw: a parsed drawing, a raster at most 1024
// pixels on its longer side, or a monogram; or why it cannot be drawn.
type art struct {
	src     source
	drawing *render.Drawing
	raster  *image.RGBA64
	reason  string
	probed  bool
	probe   probe
}

func (m *maker) art(src *source) (*art, error) {
	if src == nil {
		return nil, errors.New("brand output without a source")
	}
	id := src.id()
	if a, ok := m.arts[id]; ok {
		return a, nil
	}
	a := &art{src: *src}
	if !src.Monogram {
		data, err := m.original(src)
		if err != nil {
			return nil, err
		}
		switch src.Format {
		case "svg":
			a.drawing, err = render.ReadSVG(data, src.Dark)
			a.reason = drawingRefused(err)
		case "png", "webp":
			a.raster, err = decodeRaster(src.Format, data)
			if err != nil {
				return nil, err
			}
		default:
			a.reason = "the artwork is a " + src.Format + ", which no output draws"
		}
	}
	m.arts[id] = a
	return a, nil
}

// drawingRefused is why the renderer refused a drawing, as an output says it.
func drawingRefused(err error) string {
	var unsupported *render.Unsupported
	switch {
	case err == nil:
		return ""
	case errors.As(err, &unsupported), errors.Is(err, render.ErrTooComplex):
		return err.Error()
	}
	return "the drawing cannot be read"
}

func (m *maker) original(src *source) ([]byte, error) {
	if data, ok := m.originals[src.SHA256]; ok {
		return data, nil
	}
	data, err := m.c.stored(originalKey(m.c.starter.AccountID, src.SHA256), src.SHA256, src.Size)
	if err != nil {
		return nil, err
	}
	m.originals[src.SHA256] = data
	return data, nil
}

// decodeRaster decodes a raster original into the renderer's color, at most
// 1024 pixels on its longer side.
func decodeRaster(format string, data []byte) (*image.RGBA64, error) {
	decode := map[string]func(io.Reader) (image.Image, error){"png": png.Decode, "webp": webp.Decode}[format]
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	if long := max(b.Dx(), b.Dy()); long > 1024 {
		w, h := fitted(b.Dx(), b.Dy(), 1024, 1024)
		return render.Resize(img, w, h), nil
	}
	out := image.NewRGBA64(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out, nil
}

// fitted is the size of a w × h image made as large as fits in tw × th.
func fitted(w, h, tw, th int) (int, int) {
	if w*th >= h*tw {
		return tw, max(1, (2*h*tw+w)/(2*w))
	}
	return max(1, (2*w*th+h)/(2*h)), th
}

// place draws art into r on dst, as large as fits and centered, and says why
// it cannot, if it cannot.
func (m *maker) place(dst *image.RGBA64, a *art, r image.Rectangle) (string, error) {
	switch {
	case a.reason != "":
		return a.reason, nil
	case a.src.Monogram:
		paint(dst, r, a.src.Fill)
		if a.src.Letter == "" || a.src.Ink == "" {
			return "", nil
		}
		p, ok := letterPath(a.src.Letter)
		if !ok {
			return "", nil
		}
		mask, covered, err := render.Mask(p, letterMatrix(p, r), dst.Bounds().Dx(), dst.Bounds().Dy())
		if err != nil {
			return "", err
		}
		render.Fill(dst, mask, covered, render.Solid(parseHex(a.src.Ink)), 0xffff)
		return "", nil
	case a.drawing != nil:
		x, y, w, h := a.drawing.ViewBox()
		err := a.drawing.Render(dst, render.Fit(x, y, w, h, float64(r.Min.X), float64(r.Min.Y), float64(r.Dx()), float64(r.Dy())))
		var unsupported *render.Unsupported
		switch {
		case errors.As(err, &unsupported):
			a.reason = err.Error()
			return a.reason, nil
		case errors.Is(err, render.ErrTooComplex):
			return err.Error() + " at this size", nil
		}
		return "", err
	}
	w, h := fitted(a.raster.Rect.Dx(), a.raster.Rect.Dy(), r.Dx(), r.Dy())
	img := *a.raster
	if w != img.Rect.Dx() || h != img.Rect.Dy() {
		img = *render.Resize(a.raster, w, h)
	}
	img.Rect = img.Rect.Add(image.Pt(r.Min.X+(r.Dx()-w)/2, r.Min.Y+(r.Dy()-h)/2))
	render.Composite(dst, &img, img.Rect, 0xffff, nil)
	return "", nil
}

// probe is what art shows drawn in a square of probeSize pixels.
type probe struct {
	opaque bool   // it covers the whole square
	reach  int64  // the squared distance, in half pixels, from the center to the far corner of the farthest pixel it covers; 0 when it covers none
	reason string // why it cannot be drawn
}

const probeSize = 128

func (m *maker) probe(a *art) (probe, error) {
	if a.probed {
		return a.probe, nil
	}
	img := image.NewRGBA64(image.Rect(0, 0, probeSize, probeSize))
	reason, err := m.place(img, a, img.Bounds())
	if err != nil {
		return probe{}, err
	}
	p := probe{reason: reason, opaque: reason == ""}
	for y := 0; y < probeSize && reason == ""; y++ {
		for x := 0; x < probeSize; x++ {
			alpha := img.RGBA64At(x, y).A
			p.opaque = p.opaque && alpha >= 0xff00
			if alpha >= 0x2000 {
				dx, dy := int64(abs(2*x+1-probeSize)+1), int64(abs(2*y+1-probeSize)+1)
				p.reach = max(p.reach, dx*dx+dy*dy)
			}
		}
	}
	a.probed, a.probe = true, p
	return p, nil
}

// fit draws art centered on c, so what it shows lies within a circle of
// radius num/den pixels, and its square is at most limit pixels.
func (m *maker) fit(dst *image.RGBA64, a *art, c image.Point, num, den int64, limit int) (string, error) {
	p, err := m.probe(a)
	if err != nil || p.reason != "" {
		return p.reason, err
	}
	// What art shows at side s reaches s·√reach/(2·probeSize) pixels from
	// its center: within the circle while (s·den)²·reach ≤ (2·probeSize·num)².
	side, bound := limit, 2*probeSize*num
	for side > 0 && p.reach > 0 && int64(side)*den*int64(side)*den*p.reach > bound*bound {
		side--
	}
	side -= side % 2
	return m.place(dst, a, image.Rect(c.X-side/2, c.Y-side/2, c.X+side/2, c.Y+side/2))
}

func abs(n int) int { return max(n, -n) }

// paint fills r with an opaque color.
func paint(dst *image.RGBA64, r image.Rectangle, hex string) {
	r = r.Intersect(dst.Bounds())
	if hex == "" || r.Empty() {
		return
	}
	c := parseHex(hex)
	first := dst.PixOffset(r.Min.X, r.Min.Y)
	row := dst.Pix[first : first+8*r.Dx()]
	for i := 0; i < len(row); i += 8 {
		row[i], row[i+1], row[i+2], row[i+3] = uint8(c.R>>8), uint8(c.R), uint8(c.G>>8), uint8(c.G)
		row[i+4], row[i+5], row[i+6], row[i+7] = uint8(c.B>>8), uint8(c.B), 0xff, 0xff
	}
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		i := dst.PixOffset(r.Min.X, y)
		copy(dst.Pix[i:i+len(row)], row)
	}
}

func parseHex(s string) pixel.RGBA64 {
	c, _ := render.ParseColor(s)
	return pixel.RGBA64{R: c.R, G: c.G, B: c.B, A: 0xffff}
}

// letterPath is the outline of a monogram's letter.
func letterPath(letter string) (*render.Path, bool) {
	r, _ := utf8.DecodeRuneInString(letter)
	p, _, ok := render.Glyph(r)
	if !ok {
		return nil, false
	}
	x0, y0, x1, y1, ok := p.Bounds()
	return p, ok && x1 > x0 && y1 > y0
}

// letterMatrix sets a letter in the square r: half the square's height, or
// smaller when it is wide, so its corners stay within 36% of the side from
// the center, and centered by its outline.
func letterMatrix(p *render.Path, r image.Rectangle) render.Matrix {
	x0, y0, x1, y1, _ := p.Bounds()
	w, h, side := x1-x0, y1-y0, float64(r.Dx())
	k := min(side/2/h, product(0.72, side)/math.Sqrt(product(w, w)+product(h, h)))
	cx, cy := float64(r.Min.X)+side/2, float64(r.Min.Y)+float64(r.Dy())/2
	return render.Matrix{k, 0, 0, k, cx - product(k, (x0+x1)/2), cy - product(k, (y0+y1)/2)}
}

// product rounds a*b on its own, so no machine fuses it with an addition
// into a result that differs from another machine's.
func product(a, b float64) float64 { return float64(a * b) }

// svg is a kit's SVG icon: the icon as uploaded, or its monogram.
func (m *maker) svg(s spec) ([]byte, string, error) {
	if s.Art.Monogram {
		return monogramSVG(*s.Art, *s.Figure), "", nil
	}
	if s.Art.Format != "svg" {
		return nil, "the icon is not an SVG", nil
	}
	data, err := m.original(s.Art)
	return data, "", err
}

// monogramSVG draws a monogram in both modes, as the screen's color scheme
// asks.
func monogramSVG(light, dark source) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024"><style>.s{fill:%s}.l{fill:%s}@media (prefers-color-scheme:dark){.s{fill:%s}.l{fill:%s}}</style>`,
		light.Fill, light.Ink, dark.Fill, dark.Ink)
	b.WriteString(`<rect class="s" width="1024" height="1024"/>`)
	if p, ok := letterPath(light.Letter); ok {
		b.WriteString(`<path class="l" d="`)
		commands := map[render.Op]string{render.OpMove: "M", render.OpLine: "L", render.OpQuad: "Q", render.OpCube: "C", render.OpClose: "Z"}
		p.Transform(letterMatrix(p, image.Rect(0, 0, 1024, 1024))).Walk(func(op render.Op, pts []float64) {
			b.WriteString(commands[op])
			for i, v := range pts {
				if i > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(decimal(v))
			}
		})
		b.WriteString(`"/>`)
	}
	b.WriteString(`</svg>`)
	return []byte(b.String())
}

// decimal writes v with at most two decimals and no trailing zeros.
func decimal(v float64) string {
	s := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 2, 64), "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}
