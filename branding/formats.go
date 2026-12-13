package branding

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/webp"
)

// maxPixels bounds a raster original. Its pixels are decoded once to prove
// the file is whole, so the limit is checked from the header first.
const maxPixels = 25_000_000

var errTooLarge = invalid("an image may have at most 25 million pixels")

// original is what a file is, read from its bytes rather than from its name
// or a type the caller claims.
type original struct {
	Format, MediaType string
	Width, Height     float64
	Embedding         string // a font's embedding permission
}

var unrecognized = invalid("expected an SVG, PNG, JPEG or WebP image, or a TrueType, OpenType or WOFF2 font")

// inspect recognizes an original by its signature and checks the whole file.
// A file must end where its format says it ends, so nothing else can ride
// along inside it.
func inspect(data []byte) (original, error) {
	switch {
	case bytes.HasPrefix(data, pngSignature):
		return inspectRaster(data, raster{"png", "image/png", checkPNG, png.DecodeConfig, png.Decode})
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return inspectRaster(data, raster{"jpeg", "image/jpeg", checkJPEG, jpeg.DecodeConfig, jpeg.Decode})
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return inspectRaster(data, raster{"webp", "image/webp", checkWebP, webp.DecodeConfig, webp.Decode})
	case bytes.HasPrefix(data, []byte("wOF2")):
		return inspectWOFF2(data)
	case bytes.HasPrefix(data, []byte{0, 1, 0, 0}), bytes.HasPrefix(data, []byte("OTTO")):
		return inspectSFNT(data)
	case markup(data):
		w, h, err := inspectSVG(data)
		return original{Format: "svg", MediaType: "image/svg+xml", Width: w, Height: h}, err
	}
	return original{}, unrecognized
}

// markup reports whether data starts like an XML document.
func markup(data []byte) bool {
	data = bytes.TrimLeft(bytes.TrimPrefix(data, utf8BOM), " \t\r\n")
	return len(data) > 0 && data[0] == '<'
}

var utf8BOM = []byte("\xef\xbb\xbf")

type raster struct {
	format, media string
	check         func([]byte) error
	config        func(io.Reader) (image.Config, error)
	decode        func(io.Reader) (image.Image, error)
}

func inspectRaster(data []byte, r raster) (original, error) {
	damaged := invalid("damaged or unsupported " + r.format + " image")
	if err := r.check(data); err != nil {
		return original{}, err
	}
	cfg, err := r.config(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return original{}, damaged
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return original{}, errTooLarge
	}
	if _, err := r.decode(bytes.NewReader(data)); err != nil {
		return original{}, damaged
	}
	return original{Format: r.format, MediaType: r.media, Width: float64(cfg.Width), Height: float64(cfg.Height)}, nil
}

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// checkPNG walks every chunk and its CRC up to IEND, which must end the file.
// An animated PNG is refused: a kit's images hold still.
func checkPNG(data []byte) error {
	damaged := invalid("damaged png image")
	rest := data[len(pngSignature):]
	for first := true; ; first = false {
		if len(rest) < 12 {
			return damaged
		}
		n := uint64(binary.BigEndian.Uint32(rest))
		if n > 1<<31-1 || 12+n > uint64(len(rest)) {
			return damaged
		}
		kind := string(rest[4:8])
		if crc32.ChecksumIEEE(rest[4:8+n]) != binary.BigEndian.Uint32(rest[8+n:]) || first && (kind != "IHDR" || n != 13) {
			return damaged
		}
		switch kind {
		case "acTL", "fcTL", "fdAT":
			return invalid("animated images are not brand assets")
		case "IEND":
			if n != 0 || uint64(len(rest)) != 12 {
				return damaged
			}
			return nil
		}
		rest = rest[12+n:]
	}
}

// checkJPEG walks the markers, and the entropy-coded data after each scan, up
// to the end-of-image marker, which must end the file.
func checkJPEG(data []byte) error {
	damaged := invalid("damaged jpeg image")
	i := 2
	for {
		if i >= len(data) || data[i] != 0xFF {
			return damaged
		}
		for i < len(data) && data[i] == 0xFF {
			i++ // fill bytes
		}
		if i >= len(data) {
			return damaged
		}
		marker := data[i]
		i++
		switch {
		case marker == 0xD9:
			if i != len(data) {
				return damaged
			}
			return nil
		case marker == 0xD8 || marker == 0x00:
			return damaged
		case marker >= 0xD0 && marker <= 0xD7 || marker == 0x01:
			continue
		}
		if i+2 > len(data) {
			return damaged
		}
		n := int(binary.BigEndian.Uint16(data[i:]))
		if n < 2 || i+n > len(data) {
			return damaged
		}
		i += n
		if marker != 0xDA {
			continue
		}
		// A scan's data runs to the next marker. A 0xFF inside it is
		// followed by a stuffed zero or a restart marker.
		for {
			j := bytes.IndexByte(data[i:], 0xFF)
			if j < 0 || i+j+1 >= len(data) {
				return damaged
			}
			i += j
			if next := data[i+1]; next == 0x00 || next >= 0xD0 && next <= 0xD7 {
				i += 2
				continue
			}
			break
		}
	}
}

// checkWebP walks the RIFF chunks, which must fill the declared size exactly.
// An animated WebP is refused.
func checkWebP(data []byte) error {
	damaged := invalid("damaged webp image")
	if uint64(binary.LittleEndian.Uint32(data[4:]))+8 != uint64(len(data)) {
		return damaged
	}
	rest := data[12:]
	for first := true; len(rest) > 0; first = false {
		if len(rest) < 8 {
			return damaged
		}
		kind := string(rest[:4])
		n := uint64(binary.LittleEndian.Uint32(rest[4:]))
		padded := n + n&1
		if 8+padded > uint64(len(rest)) {
			return damaged
		}
		if first && kind != "VP8 " && kind != "VP8L" && kind != "VP8X" {
			return damaged
		}
		switch {
		case kind == "ANIM" || kind == "ANMF":
			return invalid("animated images are not brand assets")
		case kind == "VP8X" && (n < 10 || rest[8]&0x02 != 0):
			return invalid("animated images are not brand assets")
		}
		rest = rest[8+padded:]
	}
	return nil
}

// inspectSFNT checks a TrueType or OpenType font. Nothing but padding may
// follow its last table, and its embedding permission comes from OS/2.
func inspectSFNT(data []byte) (original, error) {
	damaged := invalid("damaged or unsupported font")
	o := original{Format: "ttf", MediaType: "font/ttf"}
	if string(data[:4]) == "OTTO" {
		o.Format, o.MediaType = "otf", "font/otf"
	}
	if len(data) < 12 {
		return original{}, damaged
	}
	n := int(binary.BigEndian.Uint16(data[4:]))
	if n == 0 || 12+16*n > len(data) {
		return original{}, damaged
	}
	end := uint64(12 + 16*n)
	fsType := -1
	tables := map[string]bool{}
	for i := range n {
		record := data[12+16*i:]
		tag := string(record[:4])
		offset, length := uint64(binary.BigEndian.Uint32(record[8:])), uint64(binary.BigEndian.Uint32(record[12:]))
		if tables[tag] || offset+length > uint64(len(data)) {
			return original{}, damaged
		}
		tables[tag] = true
		end = max(end, offset+length)
		if tag == "OS/2" && length >= 10 {
			fsType = int(binary.BigEndian.Uint16(data[offset+8:]))
		}
	}
	outlines := tables["glyf"] && tables["loca"]
	if o.Format == "otf" {
		outlines = (tables["CFF "] || tables["CFF2"]) && !tables["glyf"]
	}
	if !outlines || !paddedTo(data, end) {
		return original{}, damaged
	}
	f, err := sfnt.Parse(data)
	if err != nil || f.NumGlyphs() == 0 {
		return original{}, damaged
	}
	o.Embedding = embedding(fsType)
	return o, nil
}

// embedding names the least restrictive permission an OS/2 fsType grants.
func embedding(fsType int) string {
	switch {
	case fsType < 0:
		return "unknown"
	case fsType&0x000E == 0:
		return "installable"
	case fsType&0x0008 != 0:
		return "editable"
	case fsType&0x0004 != 0:
		return "preview"
	}
	return "restricted"
}

// paddedTo reports whether data ends at end, or at the next four-byte
// boundary after it with zero bytes in between.
func paddedTo(data []byte, end uint64) bool {
	size := uint64(len(data))
	if size < end || size > (end+3)&^3 {
		return false
	}
	for _, b := range data[end:] {
		if b != 0 {
			return false
		}
	}
	return true
}

// The tags the WOFF2 table directory names by index.
var woff2Tags = [63]string{"cmap", "head", "hhea", "hmtx", "maxp", "name", "OS/2", "post", "cvt ", "fpgm",
	"glyf", "loca", "prep", "CFF ", "VORG", "EBDT", "EBLC", "gasp", "hdmx", "kern", "LTSH", "PCLT", "VDMX",
	"vhea", "vmtx", "BASE", "GDEF", "GPOS", "GSUB", "EBSC", "JSTF", "MATH", "CBDT", "CBLC", "COLR", "CPAL",
	"SVG ", "sbix", "acnt", "avar", "bdat", "bloc", "bsln", "cvar", "fdsc", "feat", "fmtx", "fvar", "gvar",
	"hsty", "just", "lcar", "mort", "morx", "opbd", "prop", "trak", "Zapf", "Silf", "Glat", "Gloc", "Feat", "Sill"}

// maxFontBytes bounds the font a WOFF2 file expands to.
const maxFontBytes = 64 << 20

// inspectWOFF2 checks the structure of a WOFF2 font: its header, its table
// directory and where its blocks lie. Its tables stay compressed, so its
// embedding permission is unknown here.
func inspectWOFF2(data []byte) (original, error) {
	damaged := invalid("damaged or unsupported woff2 font")
	if len(data) < 48 {
		return original{}, damaged
	}
	be := binary.BigEndian
	flavor, length, numTables, reserved := be.Uint32(data[4:]), be.Uint32(data[8:]), int(be.Uint16(data[12:])), be.Uint16(data[14:])
	totalSfnt, compressed := be.Uint32(data[16:]), be.Uint32(data[20:])
	metaOffset, metaLength, metaOrig := be.Uint32(data[28:]), be.Uint32(data[32:]), be.Uint32(data[36:])
	privOffset, privLength := be.Uint32(data[40:]), be.Uint32(data[44:])
	trueType := flavor == 0x00010000
	if !trueType && flavor != 0x4F54544F || uint64(length) != uint64(len(data)) || reserved != 0 || numTables == 0 || compressed == 0 ||
		uint64(totalSfnt) < uint64(12+16*numTables) || totalSfnt > maxFontBytes {
		return original{}, damaged
	}
	pos := 48
	tables, transformed := map[string]bool{}, map[string]bool{}
	for range numTables {
		if pos >= len(data) {
			return original{}, damaged
		}
		flags := data[pos]
		pos++
		tag := ""
		if index := flags & 0x3F; index == 63 {
			if pos+4 > len(data) {
				return original{}, damaged
			}
			tag = string(data[pos : pos+4])
			pos += 4
		} else {
			tag = woff2Tags[index]
		}
		if tables[tag] {
			return original{}, damaged
		}
		tables[tag] = true
		_, n, ok := uintBase128(data[pos:])
		if !ok {
			return original{}, damaged
		}
		pos += n
		// glyf and loca are transformed at version 0 and plain at 3; hmtx
		// is transformed at 1; every other table is plain at 0.
		version, withLength := flags>>6, false
		switch tag {
		case "glyf", "loca":
			withLength = version == 0
			if version != 0 && version != 3 {
				return original{}, damaged
			}
		case "hmtx":
			withLength = version == 1
			if version > 1 {
				return original{}, damaged
			}
		default:
			if version != 0 {
				return original{}, damaged
			}
		}
		if withLength {
			size, n, ok := uintBase128(data[pos:])
			if !ok || tag == "loca" && size != 0 {
				return original{}, damaged
			}
			pos += n
			transformed[tag] = true
		}
	}
	for _, tag := range []string{"cmap", "head", "hhea", "hmtx", "maxp"} {
		if !tables[tag] {
			return original{}, damaged
		}
	}
	outlines := tables["glyf"] && tables["loca"] && transformed["glyf"] == transformed["loca"]
	if !trueType {
		outlines = (tables["CFF "] || tables["CFF2"]) && !tables["glyf"] && !tables["loca"]
	}
	end := uint64(pos) + uint64(compressed)
	if !outlines || end > uint64(len(data)) {
		return original{}, damaged
	}
	// The metadata and private blocks follow, each from a four-byte boundary.
	for _, block := range [][2]uint32{{metaOffset, metaLength}, {privOffset, privLength}} {
		offset, size := uint64(block[0]), uint64(block[1])
		if offset == 0 && size == 0 {
			continue
		}
		if size == 0 || offset%4 != 0 || offset < (end+3)&^3 || offset+size > uint64(len(data)) {
			return original{}, damaged
		}
		end = offset + size
	}
	if metaOrig != 0 && metaLength == 0 || !paddedTo(data, end) {
		return original{}, damaged
	}
	return original{Format: "woff2", MediaType: "font/woff2", Embedding: "unknown"}, nil
}

// uintBase128 reads a WOFF2 variable-length number: at most five bytes, no
// leading zero group, no overflow.
func uintBase128(b []byte) (uint32, int, bool) {
	var v uint32
	for i := 0; i < 5 && i < len(b); i++ {
		c := b[i]
		if i == 0 && c == 0x80 || v&0xFE000000 != 0 {
			return 0, 0, false
		}
		v = v<<7 | uint32(c&0x7F)
		if c&0x80 == 0 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}
