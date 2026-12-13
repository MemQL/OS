package branding

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	pixel "image/color"
	"image/png"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

var (
	red  = pixel.NRGBA{0xC0, 0x20, 0x20, 0xff}
	blue = pixel.NRGBA{0x20, 0x40, 0xC0, 0xff}
)

func flat(w, h int, c pixel.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

// keepsAlpha is an opaque image the PNG encoder writes with an alpha channel.
type keepsAlpha struct{ *image.NRGBA }

func (keepsAlpha) Opaque() bool { return false }

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withText adds a text chunk to a PNG, before its image data.
func withText(t *testing.T, data []byte) []byte {
	t.Helper()
	at := bytes.Index(data, []byte("IDAT")) - 4
	return append(append(append([]byte{}, data[:at]...), pngChunk("tEXt", []byte("Comment\x00made by hand"))...), data[at:]...)
}

func overrideOf(t *testing.T, k kit, output string) asset {
	t.Helper()
	var found []asset
	for _, a := range k.Assets {
		if a.Kind == "override" && a.Name == output {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d overrides of %s", len(found), output)
	}
	return found[0]
}

// icoFrame is the PNG an icon file holds at a size.
func icoFrame(t *testing.T, ico []byte, size int) []byte {
	t.Helper()
	for i := range int(binary.LittleEndian.Uint16(ico[4:])) {
		entry := ico[6+16*i:]
		if int(entry[0]) == size%256 {
			n, at := binary.LittleEndian.Uint32(entry[8:]), binary.LittleEndian.Uint32(entry[12:])
			return ico[at : at+n]
		}
	}
	t.Fatalf("no %d frame", size)
	return nil
}

// An override replaces one output with a PNG of exactly its size. The
// original is kept as uploaded; the output is its pixels, written as the
// kit's own files are, and the files that hold it follow.
func TestAnOverrideReplacesItsOutput(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	img := flat(16, 16, red)
	img.SetNRGBA(0, 0, pixel.NRGBA{})
	data := withText(t, pngOf(t, img))
	k := c.mustUploadKind(t, "override", c.starter, data, map[string]any{"name": "web/favicon-16.png"})
	a := overrideOf(t, k, "web/favicon-16.png")
	if a.Mode != "any" || a.Format != "png" || a.Width != 16 || a.Height != 16 {
		t.Fatalf("recorded %+v", a)
	}
	if got := c.mustReadAsset(t, k.ID, a.ID, ""); !bytes.Equal(got, data) {
		t.Fatal("the override's original changed")
	}
	out := c.mustReadOutput(t, k.ID, "web/favicon-16.png", "")
	if got := decodePNG(t, out); at(got, 5, 5) != red || at(got, 0, 0).A != 0 || bytes.Contains(out, []byte("tEXt")) {
		t.Fatal("the output is not the override's pixels alone")
	}
	if frame := icoFrame(t, c.mustReadOutput(t, k.ID, "web/favicon.ico", ""), 16); !bytes.Equal(frame, out) {
		t.Fatal("the icon file does not hold the override")
	}
	_, list := c.mustListOutputs(t, map[string]any{"kitId": k.ID})
	if list["web/favicon-16.png"]["override"] != a.ID || list["web/favicon-32.png"]["override"] != nil {
		t.Fatalf("listed %v", list["web/favicon-16.png"])
	}
	if row, err := c.readOutputAt(k.ID, "web/favicon-16.png", "", nil); err != nil || row["override"] != a.ID {
		t.Fatalf("read %v, %v", row["override"], err)
	}
	starter, err := c.readRevision(c.starter.ID, c.starter.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for name, o := range k.Outputs {
		if changed := o != starter.Outputs[name]; changed != (name == "web/favicon-16.png" || name == "web/favicon.ico") {
			t.Errorf("%s changed: %t", name, changed)
		}
	}
	// A second override of the same output replaces the first.
	again := c.mustUploadKind(t, "override", k, pngOf(t, flat(16, 16, blue)), map[string]any{"name": "web/favicon-16.png"})
	if second := overrideOf(t, again, "web/favicon-16.png"); second.ID == a.ID || at(c.image(t, k.ID, "web/favicon-16.png"), 5, 5) != blue {
		t.Fatal("the second override did not replace the first")
	}
}

// An output takes an override of its own size, and an opaque output an
// opaque one. Icon files are made from the frames they hold, and SVG files
// are not drawn: neither takes one.
func TestOverridesAreCheckedForTheirOutput(t *testing.T) {
	holed := flat(1024, 1024, red)
	holed.SetNRGBA(3, 3, pixel.NRGBA{0xC0, 0x20, 0x20, 0x80})
	square16 := pngOf(t, flat(16, 16, red))
	named := func(name string) map[string]any { return map[string]any{"name": name} }
	for name, args := range map[string]map[string]any{
		"another size":               uploadArgs("override", pngOf(t, flat(32, 32, red)), named("web/favicon-16.png")),
		"a hole in an opaque output": uploadArgs("override", pngOf(t, holed), named("ios/icon-1024.png")),
		"an icon file":               uploadArgs("override", pngOf(t, flat(48, 48, red)), named("web/favicon.ico")),
		"an SVG file":                uploadArgs("override", square16, named("web/favicon.svg")),
		"an unknown output":          uploadArgs("override", square16, named("web/favicon-17.png")),
		"no output named":            uploadArgs("override", square16, nil),
		"a mode":                     uploadArgs("override", square16, map[string]any{"name": "web/favicon-16.png", "mode": "dark"}),
		"a drawing":                  uploadArgs("override", svgDoc("0 0 16 16", `<path d="M0 0h16v16H0z"/>`), named("web/favicon-16.png")),
		"a photo":                    uploadArgs("override", encodeJPEG(t, 16, 16), named("web/favicon-16.png")),
		"a name on a logo":           uploadArgs("logo", svgDoc("0 0 16 16", `<path d="M0 0h1v1z"/>`), map[string]any{"name": "web/favicon-16.png", "description": "Mark"}),
	} {
		if _, err := parseUpload(t.Context(), args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, args := range map[string]map[string]any{
		"an opaque output":                    uploadArgs("override", pngOf(t, flat(1024, 1024, red)), named("ios/icon-1024.png")),
		"a layer with transparency":           uploadArgs("override", pngOf(t, holed), named("ios/icon-1024-dark.png")),
		"any mode":                            uploadArgs("override", square16, map[string]any{"name": "web/favicon-16.png", "mode": "any"}),
		"the feature graphic":                 uploadArgs("override", pngOf(t, flat(1024, 500, red)), named("android/play-feature-1024x500.png")),
		"an opaque PNG with an alpha channel": uploadArgs("override", pngOf(t, keepsAlpha{flat(180, 180, red)}), named("web/touch-icon-180.png")),
	} {
		if _, err := parseUpload(t.Context(), args); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An override is written as its output is: opaque files without an alpha
// channel, and the store icon with one, whatever PNG it came as.
func TestAnOverrideIsWrittenAsItsOutputIs(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	k := c.mustUploadKind(t, "override", c.starter, pngOf(t, keepsAlpha{flat(1024, 1024, red)}), map[string]any{"name": "ios/icon-1024.png"})
	k = c.mustUploadKind(t, "override", k, pngOf(t, flat(512, 512, blue)), map[string]any{"name": "android/play-icon-512.png"})
	if ios := c.mustReadOutput(t, k.ID, "ios/icon-1024.png", ""); ios[25] != 2 || at(decodePNG(t, ios), 9, 9) != red {
		t.Errorf("the iOS icon has color type %d", ios[25])
	}
	if play := c.mustReadOutput(t, k.ID, "android/play-icon-512.png", ""); play[25] != 6 || at(decodePNG(t, play), 9, 9) != blue {
		t.Errorf("the store icon has color type %d", play[25])
	}
}

// Removing an override brings back the output the kit makes. The revision
// that held the override keeps it.
func TestRemovingAnOverrideBringsBackTheMadeOutput(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	_, made := c.mustListOutputs(t, nil)
	k := c.mustUploadKind(t, "override", c.starter, pngOf(t, flat(16, 16, red)), map[string]any{"name": "web/favicon-16.png"})
	removed, err := c.deleteAsset(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision, "assetId": overrideOf(t, k, "web/favicon-16.png").ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, list := c.mustListOutputs(t, map[string]any{"kitId": removed[0].ID}); !reflect.DeepEqual(list, made) {
		t.Fatal("the made outputs did not come back")
	}
	if old := decodePNG(t, c.mustReadOutput(t, k.ID, "web/favicon-16.png", k.Revision)); at(old, 5, 5) != red {
		t.Fatal("the revision that held the override lost it")
	}
}
