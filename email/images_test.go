package email

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math/rand"
	"strings"
	"testing"
)

func inlinePNG(t *testing.T) ([]byte, string) {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	data := out.Bytes()
	return data, "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// shadePNG is a distinct small picture for each shade.
func shadePNG(t *testing.T, shade uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: shade, A: 255})
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

// noisePNG is a picture that does not compress: about 600 KiB.
func noisePNG(t *testing.T, seed int64) string {
	t.Helper()
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, 450, 450))
	rnd.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	if n := out.Len(); n < 550<<10 || n > 700<<10 {
		t.Fatalf("noise picture is %d bytes, want about 600 KiB", n)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

func imgTag(src string) string { return `<img src="` + src + `">` }

func TestInlineImageRefusesUnresolvedOrActiveAssetBeforeSending(t *testing.T) {
	for _, src := range []string{"memql-asset:missing", "cid:missing", "data:image/svg+xml;base64,PHN2Zy8+", "data:image/png;base64,bm90YW5pbWFnZQ==", "data:text/html;base64,PHNjcmlwdD4="} {
		msg := Message{To: "reader@example.test", Subject: "Test", TextBody: "Test", HTMLBody: `<img src="` + src + `">`}
		if err := msg.Validate(); err == nil {
			t.Fatal("invalid image accepted", src)
		}
	}
}

func TestExtractImagesHoldsItsLimits(t *testing.T) {
	_, pngURI := inlinePNG(t)

	// A GIF whose header declares 6000 by 5000 pixels: 30 million, over the
	// 24 million the picture may hold. Bytes 6 to 9 are the logical screen size.
	var small bytes.Buffer
	if err := gif.Encode(&small, image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black}), nil); err != nil {
		t.Fatal(err)
	}
	huge := small.Bytes()
	huge[6], huge[7] = 6000&0xff, 6000>>8
	huge[8], huge[9] = 5000&0xff, 5000>>8
	hugeURI := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(huge)

	var nine strings.Builder
	for n := 0; n < 9; n++ {
		nine.WriteString(imgTag(shadePNG(t, uint8(n+1))))
	}

	_, encoded, _ := strings.Cut(pngURI, ",")

	refused := map[string]string{
		"nine different pictures":            nine.String(),
		"two pictures over 1 MiB together":   imgTag(noisePNG(t, 1)) + imgTag(noisePNG(t, 2)),
		"a GIF over 24 million pixels":       imgTag(hugeURI),
		"PNG bytes under a JPEG type":        imgTag("data:image/jpeg;base64," + encoded),
		"an SVG":                             imgTag("data:image/svg+xml;base64,PHN2Zy8+"),
		"a line break inside the base64":     imgTag("data:image/png;base64," + encoded[:8] + "\r\n" + encoded[8:]),
		"base64 with non-zero padding bits":  imgTag("data:image/png;base64,QR=="),
		"HTML over 2 MiB":                    "<p>" + strings.Repeat("a", 2<<20+1),
		"an unresolved asset":                imgTag("memql-asset:logo"),
		"a content id the message never has": imgTag("cid:image-1@memql"),
	}
	for name, source := range refused {
		t.Run("refuses "+name, func(t *testing.T) {
			body, images, err := ExtractImages(source)
			if err == nil {
				t.Fatalf("accepted; body %d bytes, %d images", len(body), len(images))
			}
			if len(images) != 0 {
				t.Errorf("refused, but %d images came back", len(images))
			}
		})
	}

	t.Run("leaves an external URL as it is", func(t *testing.T) {
		source := `<p>Hi</p><img src="https://example.test/a.png" alt="a">`
		body, images, err := ExtractImages(source)
		if err != nil || len(images) != 0 || body != source {
			t.Fatalf("body %q, %d images, err %v", body, len(images), err)
		}
	})

	t.Run("carries one picture used twice once", func(t *testing.T) {
		data, uri := inlinePNG(t)
		body, images, err := ExtractImages(imgTag(uri) + imgTag(uri))
		if err != nil {
			t.Fatal(err)
		}
		if len(images) != 1 || images[0].ContentID != "image-1@memql" || images[0].MIMEType != "image/png" || !bytes.Equal(images[0].Data, data) {
			t.Fatalf("images: %+v", images)
		}
		if strings.Contains(body, "data:") || strings.Count(body, "cid:image-1@memql") != 2 {
			t.Fatalf("body: %s", body)
		}
	})

	t.Run("numbers eight different pictures", func(t *testing.T) {
		var eight strings.Builder
		for n := 0; n < 8; n++ {
			eight.WriteString(imgTag(shadePNG(t, uint8(n+1))))
		}
		_, images, err := ExtractImages(eight.String())
		if err != nil || len(images) != 8 {
			t.Fatalf("%d images, err %v", len(images), err)
		}
		for n, image := range images {
			if want := fmt.Sprintf("image-%d@memql", n+1); image.ContentID != want {
				t.Errorf("image %d has content id %q, want %q", n, image.ContentID, want)
			}
		}
	})
}
