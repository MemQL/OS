package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"sort"
)

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// EncodePNG writes img as an 8-bit PNG with straight alpha: RGB when every
// pixel is opaque, RGBA otherwise. It writes the pixels and nothing else, at
// a fixed compression level, so the same pixels make the same bytes.
func EncodePNG(img *image.RGBA64) ([]byte, error) {
	return encodePNG(straightColor(img))
}

// EncodePNGWithAlpha writes img as EncodePNG does, but always as RGBA: some
// stores take only PNGs with an alpha channel, even for an opaque icon.
func EncodePNGWithAlpha(img *image.RGBA64) ([]byte, error) {
	return encodePNG(withAlpha{straightColor(img)})
}

// withAlpha is an image the PNG encoder takes as not opaque, so it keeps the
// alpha channel.
type withAlpha struct{ *image.NRGBA }

func (withAlpha) Opaque() bool { return false }

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// straightColor converts premultiplied 16-bit color to straight 8-bit color,
// rounded.
func straightColor(img *image.RGBA64) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, bl, a := pixel(img, img.PixOffset(b.Min.X+x, b.Min.Y+y))
			i := out.PixOffset(x, y)
			a8 := (a*255 + 32767) / 65535
			if a8 == 0 {
				continue
			}
			straight := func(c uint32) uint8 { return uint8(min((c*255+a/2)/a, 255)) }
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = straight(r), straight(g), straight(bl), uint8(a8)
		}
	}
	return out
}

// EncodeICO packs square PNG frames, keyed by their size, into an icon file,
// smallest first. Every frame is at most 256 pixels square.
func EncodeICO(frames map[int][]byte) ([]byte, error) {
	sizes := make([]int, 0, len(frames))
	for size, data := range frames {
		if size < 1 || size > 256 || !bytes.HasPrefix(data, pngSignature) {
			return nil, errors.New("an icon file holds PNG frames of 1 to 256 pixels")
		}
		sizes = append(sizes, size)
	}
	if len(sizes) == 0 {
		return nil, errors.New("an icon file needs a frame")
	}
	sort.Ints(sizes)
	var head, body bytes.Buffer
	le := binary.LittleEndian
	head.Write(le.AppendUint16(le.AppendUint16(le.AppendUint16(nil, 0), 1), uint16(len(sizes))))
	offset := 6 + 16*len(sizes)
	for _, size := range sizes {
		data := frames[size]
		head.Write([]byte{byte(size % 256), byte(size % 256), 0, 0})
		head.Write(le.AppendUint16(le.AppendUint16(nil, 1), 32))
		head.Write(le.AppendUint32(le.AppendUint32(nil, uint32(len(data))), uint32(offset+body.Len())))
		body.Write(data)
	}
	return append(head.Bytes(), body.Bytes()...), nil
}

// icnsTypes are the PNG icon types of an ICNS file and the size each
// holds; the @2x types hold twice their point size.
var icnsTypes = []struct {
	typ  string
	size int
}{
	{"icp4", 16}, {"icp5", 32}, {"icp6", 64}, {"ic07", 128}, {"ic08", 256}, {"ic09", 512},
	{"ic10", 1024}, {"ic11", 32}, {"ic12", 64}, {"ic13", 256}, {"ic14", 512},
}

// EncodeICNS packs square PNG frames, keyed by their size, into an ICNS
// icon file, each under every type that holds its size.
func EncodeICNS(frames map[int][]byte) ([]byte, error) {
	for _, data := range frames {
		if !bytes.HasPrefix(data, pngSignature) {
			return nil, errors.New("an ICNS file holds PNG frames")
		}
	}
	be := binary.BigEndian
	body := []byte{}
	for _, t := range icnsTypes {
		if data, ok := frames[t.size]; ok {
			body = append(be.AppendUint32(append(body, t.typ...), uint32(8+len(data))), data...)
		}
	}
	if len(body) == 0 {
		return nil, errors.New("an ICNS file needs a frame of a size it holds")
	}
	return append(be.AppendUint32([]byte("icns"), uint32(8+len(body))), body...), nil
}
