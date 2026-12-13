package branding

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// The format comes from the bytes. Dimensions are hand-checked: the WebP
// sizes from each file's RIFF chunks, the fonts' embedding from OS/2 fsType.
func TestOriginalsAreRecognizedAndMeasured(t *testing.T) {
	ttf := xImage(t, "font/testdata/glyfTest.ttf")
	for _, tc := range []struct {
		name, format, media string
		data                []byte
		width, height       float64
		embedding           string
	}{
		{"png", "png", "image/png", encodePNG(t, 3, 2), 3, 2, ""},
		{"jpeg", "jpeg", "image/jpeg", encodeJPEG(t, 4, 5), 4, 5, ""},
		{"lossless webp", "webp", "image/webp", xImage(t, "testdata/blue-purple-pink.lossless.webp"), 150, 100, ""},
		{"webp with alpha", "webp", "image/webp", xImage(t, "testdata/gopher-doc.with-alpha.lossless.webp"), 75, 100, ""},
		{"lossy webp", "webp", "image/webp", xImage(t, "testdata/blue-purple-pink.lossy.webp"), 150, 100, ""},
		{"svg", "svg", "image/svg+xml", svgDoc("0 0 30 20", `<path d="M0 0h1v1z"/>`), 30, 20, ""},
		{"truetype", "ttf", "font/ttf", ttf, 0, 0, "editable"},
		{"truetype for any use", "ttf", "font/ttf", withFSType(t, ttf, 0), 0, 0, "installable"},
		{"truetype never embedded", "ttf", "font/ttf", withFSType(t, ttf, 0x0002), 0, 0, "restricted"},
		{"truetype for viewing", "ttf", "font/ttf", withFSType(t, ttf, 0x0004), 0, 0, "preview"},
		{"opentype", "otf", "font/otf", xImage(t, "font/testdata/CFFTest.otf"), 0, 0, "editable"},
		{"woff2", "woff2", "font/woff2", validWOFF2().bytes(), 0, 0, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inspect(tc.data)
			want := original{Format: tc.format, MediaType: tc.media, Width: tc.width, Height: tc.height, Embedding: tc.embedding}
			if err != nil || got != want {
				t.Fatalf("got %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

// Each file is damaged, disguised or beyond what the kit keeps.
func TestDamagedOrDisguisedFilesAreRefused(t *testing.T) {
	pngData := encodePNG(t, 3, 2)
	jpegData := encodeJPEG(t, 4, 5)
	webpData := xImage(t, "testdata/blue-purple-pink.lossless.webp")
	ttf := xImage(t, "font/testdata/glyfTest.ttf")
	damagedPNG := bytes.Clone(pngData)
	damagedPNG[len(damagedPNG)-20] ^= 0xFF // inside IDAT: its CRC no longer matches
	animatedWebP := append([]byte("RIFF\x24\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00ANIM\x06\x00\x00\x00"), make([]byte, 6)...)
	wf := func(change func(*woffFile)) []byte {
		f := validWOFF2()
		change(&f)
		return f.bytes()
	}
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"gif", []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")},
		{"text", []byte("hello")},
		{"page", []byte("<!DOCTYPE html><html><script>alert(1)</script></html>")},
		{"png with bytes after its end", append(bytes.Clone(pngData), "<script>alert(1)</script>"...)},
		{"truncated png", pngData[:len(pngData)-20]},
		{"png with a damaged chunk", damagedPNG},
		{"animated png", afterHeader(pngData, pngChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0}))},
		{"jpeg with bytes after its end", append(bytes.Clone(jpegData), "<script>alert(1)</script>"...)},
		{"truncated jpeg", jpegData[:len(jpegData)/2]},
		{"webp with bytes after its end", append(bytes.Clone(webpData), 0, 0)},
		{"truncated webp", webpData[:len(webpData)-10]},
		{"animated webp", animatedWebP},
		{"truncated truetype", ttf[:len(ttf)/2]},
		{"truetype with bytes after its end", append(bytes.Clone(ttf), "<script>alert(1)</script>"...)},
		{"font collection", append([]byte("ttcf\x00\x01\x00\x00\x00\x00\x00\x01\x00\x00\x00\x10"), ttf...)},
		{"woff 1", append([]byte("wOFF"), ttf[4:]...)},
		{"woff2 longer than declared", wf(func(f *woffFile) { f.lengthFix = -4 })},
		{"woff2 shorter than declared", wf(func(f *woffFile) { f.lengthFix = 4 })},
		{"woff2 collection", wf(func(f *woffFile) { f.flavor = 0x74746366 })},
		{"woff2 unknown flavor", wf(func(f *woffFile) { f.flavor = 0x12345678 })},
		{"woff2 reserved field", wf(func(f *woffFile) { f.reserved = 1 })},
		{"woff2 without tables", wf(func(f *woffFile) { f.tables = nil })},
		{"woff2 duplicate table", wf(func(f *woffFile) { f.tables = append(f.tables, woffTable{flags: 5, orig: 10}) })},
		{"woff2 outlines without locations", wf(func(f *woffFile) { f.tables = f.tables[:len(f.tables)-1] })},
		{"woff2 without a character map", wf(func(f *woffFile) { f.tables = f.tables[1:] })},
		{"woff2 transformed table missing its length", wf(func(f *woffFile) { f.tables[8].transform = nil })},
		{"woff2 without compressed data", wf(func(f *woffFile) { f.compressed = 0 })},
		{"woff2 compressed data past the end", func() []byte {
			b := validWOFF2().bytes()
			binary.BigEndian.PutUint32(b[20:], 96+100)
			return b
		}()},
		{"woff2 metadata past the end", func() []byte {
			b := validWOFF2().bytes()
			binary.BigEndian.PutUint32(b[28:], uint32(len(b)-4))
			binary.BigEndian.PutUint32(b[32:], 64)
			return b
		}()},
		{"woff2 length with a leading zero group", func() []byte {
			b := validWOFF2().bytes()
			b[49] = 0x80 // the first table's original length now starts with an empty group
			return b
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := inspect(tc.data); !errors.Is(err, memql.ErrInvalidArgument) {
				t.Fatalf("accepted %+v, %v", got, err)
			}
		})
	}
}

// A valid image over the pixel limit is refused from its header, before its
// pixels are decoded.
func TestPixelLimitComesFirst(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 5001, 5000))); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(b.Bytes()); !errors.Is(err, errTooLarge) || !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("25,005,000 pixels: %v", err)
	}
}
