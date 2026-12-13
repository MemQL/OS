package branding

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	pixel "image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const svgNS = `xmlns="http://www.w3.org/2000/svg"`

func svgDoc(viewBox, body string) []byte {
	return []byte(`<svg ` + svgNS + ` viewBox="` + viewBox + `">` + body + `</svg>`)
}

func b64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// A gradient, so the encoders write real image data.
func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, pixel.NRGBA{R: uint8(x), G: uint8(y), B: 0x80, A: 0xFF})
		}
	}
	return img
}

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, testImage(w, h)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// encodeRawPNG writes a PNG without compression, three bytes a pixel.
func encodeRawPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, testImage(w, h)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encodeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testImage(w, h), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pngChunk frames one chunk with its CRC, as the PNG specification does.
func pngChunk(kind string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	out = append(out, kind...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(append([]byte(kind), data...)))
}

// afterHeader inserts a chunk right after IHDR (8 signature bytes and a
// 25-byte chunk).
func afterHeader(data, chunk []byte) []byte {
	out := append([]byte(nil), data[:33]...)
	out = append(out, chunk...)
	return append(out, data[33:]...)
}

var xImageDir = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "golang.org/x/image").Output()
	return strings.TrimSpace(string(out)), err
})

// xImage reads a test file shipped with golang.org/x/image, which this
// package depends on: real WebP images and real fonts.
func xImage(t *testing.T, rel string) []byte {
	t.Helper()
	dir, err := xImageDir()
	if err != nil || dir == "" {
		t.Fatalf("locate golang.org/x/image: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// withFSType sets the embedding permission an sfnt font declares in its OS/2
// table, found through the table directory.
func withFSType(t *testing.T, font []byte, fsType uint16) []byte {
	t.Helper()
	out := append([]byte(nil), font...)
	tables := int(binary.BigEndian.Uint16(out[4:6]))
	for i := 0; i < tables; i++ {
		record := out[12+16*i:]
		if string(record[:4]) == "OS/2" {
			offset := binary.BigEndian.Uint32(record[8:12])
			binary.BigEndian.PutUint16(out[offset+8:], fsType)
			return out
		}
	}
	t.Fatal("font has no OS/2 table")
	return nil
}

// A WOFF2 table directory entry. Tag indexes follow the specification's
// known-tag table; 63 means the tag follows.
type woffTable struct {
	flags     byte
	tag       string
	orig      uint32
	transform *uint32
}

func base128(v uint32) []byte {
	var out []byte
	for i := 4; i >= 0; i-- {
		group := byte(v>>(7*uint(i))) & 0x7F
		if len(out) == 0 && group == 0 && i > 0 {
			continue
		}
		if i > 0 {
			group |= 0x80
		}
		out = append(out, group)
	}
	return out
}

type woffFile struct {
	flavor     uint32
	tables     []woffTable
	compressed int
	reserved   uint16
	lengthFix  int // added to the declared length
	tail       []byte
}

func (f woffFile) bytes() []byte {
	var dir []byte
	sfnt := 12 + 16*len(f.tables)
	for _, tb := range f.tables {
		dir = append(dir, tb.flags)
		if tb.flags&0x3F == 63 {
			dir = append(dir, tb.tag...)
		}
		dir = append(dir, base128(tb.orig)...)
		if tb.transform != nil {
			dir = append(dir, base128(*tb.transform)...)
		}
		sfnt += int(tb.orig+3) &^ 3
	}
	body := append(dir, bytes.Repeat([]byte{0x5A}, f.compressed)...)
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	body = append(body, f.tail...)
	header := make([]byte, 48)
	copy(header, "wOF2")
	binary.BigEndian.PutUint32(header[4:], f.flavor)
	binary.BigEndian.PutUint32(header[8:], uint32(48+len(body)+f.lengthFix))
	binary.BigEndian.PutUint16(header[12:], uint16(len(f.tables)))
	binary.BigEndian.PutUint16(header[14:], f.reserved)
	binary.BigEndian.PutUint32(header[16:], uint32(sfnt))
	binary.BigEndian.PutUint32(header[20:], uint32(f.compressed))
	binary.BigEndian.PutUint16(header[24:], 1)
	return append(header, body...)
}

func u32(v uint32) *uint32 { return &v }

// validWOFF2 is a font's directory with TrueType outlines, transformed as
// the specification's default.
func validWOFF2() woffFile {
	return woffFile{flavor: 0x00010000, compressed: 96, tables: []woffTable{
		{flags: 0, orig: 100}, {flags: 1, orig: 54}, {flags: 2, orig: 36}, {flags: 3, orig: 40},
		{flags: 4, orig: 32}, {flags: 5, orig: 300}, {flags: 6, orig: 96}, {flags: 7, orig: 32},
		{flags: 10, orig: 400, transform: u32(220)}, {flags: 11, orig: 42, transform: u32(0)},
	}}
}
