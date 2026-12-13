package branding

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	pixel "image/color"
	"image/png"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/branding/render"
)

// wantOutputs are the files every kit has, by platform.
var wantOutputs = []string{
	"android/adaptive-background.png", "android/adaptive-foreground.png", "android/adaptive-monochrome.png",
	"android/legacy-144.png", "android/legacy-192.png", "android/legacy-48.png", "android/legacy-72.png", "android/legacy-96.png",
	"android/play-feature-1024x500.png", "android/play-icon-512.png",
	"ios/icon-1024-dark.png", "ios/icon-1024-tinted.png", "ios/icon-1024.png",
	"linux/icon-128.png", "linux/icon-16.png", "linux/icon-24.png", "linux/icon-256.png", "linux/icon-32.png",
	"linux/icon-48.png", "linux/icon-512.png", "linux/icon-64.png", "linux/icon.svg",
	"macos/app.icns", "macos/icon-1024.png", "macos/icon-128.png", "macos/icon-16.png", "macos/icon-256.png",
	"macos/icon-32.png", "macos/icon-512.png", "macos/icon-64.png",
	"web/favicon-16.png", "web/favicon-32.png", "web/favicon-48.png", "web/favicon.ico", "web/favicon.svg",
	"web/pwa-192.png", "web/pwa-512.png", "web/pwa-maskable-192.png", "web/pwa-maskable-512.png", "web/touch-icon-180.png",
	"windows/app.ico", "windows/icon-128.png", "windows/icon-16.png", "windows/icon-24.png", "windows/icon-256.png",
	"windows/icon-32.png", "windows/icon-48.png", "windows/icon-64.png",
}

func (c *catalog) mustListOutputs(t *testing.T, args map[string]any) (map[string]any, map[string]map[string]any) {
	t.Helper()
	full := map[string]any{"accountId": c.starter.AccountID}
	maps.Copy(full, args)
	row, err := c.listOutputs(full)
	if err != nil {
		t.Fatalf("list outputs: %v", err)
	}
	raw, _ := row["outputs"].(map[string]any)
	out := map[string]map[string]any{}
	for name, v := range raw {
		out[name], _ = v.(map[string]any)
	}
	return row, out
}

func (c *catalog) readOutputAt(kitID, name, revision string, offset any) (map[string]any, error) {
	args := map[string]any{"accountId": c.starter.AccountID, "kitId": kitID, "name": name}
	if revision != "" {
		args["revision"] = revision
	}
	if offset != nil {
		args["offset"] = offset
	}
	return c.readOutput(args)
}

func (c *catalog) mustReadOutput(t *testing.T, kitID, name, revision string) []byte {
	t.Helper()
	var data []byte
	for {
		var at any
		if len(data) > 0 {
			at = float64(len(data))
		}
		row, err := c.readOutputAt(kitID, name, revision, at)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		part, err := base64.StdEncoding.DecodeString(row["content"].(string))
		if err != nil || len(part) == 0 || len(part) > maxReadBytes {
			t.Fatalf("read %s: a part of %d bytes, %v", name, len(part), err)
		}
		data = append(data, part...)
		if size, _ := row["size"].(int64); int64(len(data)) >= size {
			return data
		}
	}
}

func (c *catalog) mustUploadKind(t *testing.T, kind string, k kit, data []byte, extra map[string]any) kit {
	t.Helper()
	args := uploadArgs(kind, data, map[string]any{"accountId": c.starter.AccountID, "kitId": k.ID, "expectedRevision": k.Revision})
	if kinds[kind].described {
		args["description"] = "Mark"
	}
	maps.Copy(args, extra)
	up, err := parseUpload(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := c.uploadAsset(args, up)
	if err != nil {
		t.Fatalf("upload %s: %v", kind, err)
	}
	return saved
}

func decodePNG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func at(img image.Image, x, y int) pixel.NRGBA {
	return pixel.NRGBAModel.Convert(img.At(x, y)).(pixel.NRGBA)
}

func rgb(hex string) pixel.NRGBA {
	c, _ := render.ParseColor(hex)
	return pixel.NRGBA{uint8(c.R >> 8), uint8(c.G >> 8), uint8(c.B >> 8), 0xff}
}

func (c *catalog) image(t *testing.T, kitID, name string) image.Image {
	t.Helper()
	return decodePNG(t, c.mustReadOutput(t, kitID, name, ""))
}

// Every kit has the same outputs. The starter's are computed until its first
// change, like the starter itself; each file reads back as listed.
func TestTheStarterHasEveryOutput(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	row, list := c.mustListOutputs(t, nil)
	if row["kitId"] != c.starter.ID || row["revision"] != c.starter.Revision || row["accountId"] != testAccount {
		t.Fatalf("listed %v", row)
	}
	if got := slices.Sorted(maps.Keys(list)); !slices.Equal(got, wantOutputs) {
		t.Fatalf("outputs %v", got)
	}
	types := map[string]string{".png": "image/png", ".ico": "image/x-icon", ".icns": "image/icns", ".svg": "image/svg+xml"}
	for _, name := range wantOutputs {
		o := list[name]
		if o["missing"] != nil || o["mediaType"] != types[path.Ext(name)] || !digest(text(o, "sha256")) {
			t.Fatalf("%s: %v", name, o)
		}
		data := c.mustReadOutput(t, c.starter.ID, name, "")
		if sum(data) != o["sha256"] || int64(len(data)) != o["size"] {
			t.Fatalf("%s reads back as something else", name)
		}
	}
	for name, size := range map[string][2]int{
		"web/favicon-16.png": {16, 16}, "web/touch-icon-180.png": {180, 180}, "ios/icon-1024.png": {1024, 1024},
		"android/adaptive-foreground.png": {432, 432}, "android/play-feature-1024x500.png": {1024, 500}, "macos/icon-64.png": {64, 64},
	} {
		if img := c.image(t, c.starter.ID, name); img.Bounds() != image.Rect(0, 0, size[0], size[1]) || list[name]["width"] != size[0] || list[name]["height"] != size[1] {
			t.Errorf("%s is %v, listed %v×%v", name, img.Bounds(), list[name]["width"], list[name]["height"])
		}
	}
	if len(files.keys()) != 0 || len(rows.written()) != 0 {
		t.Fatalf("listing the starter's outputs wrote %v and %v", files.keys(), rows.written())
	}
	if _, again := c.mustListOutputs(t, nil); !reflect.DeepEqual(again, list) {
		t.Fatal("the same kit made different outputs")
	}
}

// The containers hold the frames each platform asks for, and the opaque
// outputs have no alpha channel.
func TestTheOutputsAreWhatEachPlatformTakes(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	frames := func(name string, data []byte) []int {
		var sizes []int
		switch path.Ext(name) {
		case ".ico":
			if binary.LittleEndian.Uint16(data[2:]) != 1 {
				t.Fatalf("%s is not an icon file", name)
			}
			for i := range int(binary.LittleEndian.Uint16(data[4:])) {
				size := int(data[6+16*i])
				if size == 0 {
					size = 256
				}
				sizes = append(sizes, size)
			}
		case ".icns":
			if string(data[:4]) != "icns" || int(binary.BigEndian.Uint32(data[4:])) != len(data) {
				t.Fatalf("%s is not an ICNS file", name)
			}
			for rest := data[8:]; len(rest) >= 8; rest = rest[binary.BigEndian.Uint32(rest[4:]):] {
				img := decodePNG(t, rest[8:binary.BigEndian.Uint32(rest[4:])])
				sizes = append(sizes, img.Bounds().Dx())
			}
		}
		return sizes
	}
	for name, want := range map[string][]int{
		"web/favicon.ico": {16, 32, 48},
		"windows/app.ico": {16, 24, 32, 48, 64, 128, 256},
		"macos/app.icns":  {16, 32, 64, 128, 256, 512, 1024, 32, 64, 256, 512},
	} {
		if got := frames(name, c.mustReadOutput(t, c.starter.ID, name, "")); !slices.Equal(got, want) {
			t.Errorf("%s holds %v, want %v", name, got, want)
		}
	}
	for _, name := range []string{"ios/icon-1024.png", "web/touch-icon-180.png", "android/play-feature-1024x500.png", "android/adaptive-background.png"} {
		if data := c.mustReadOutput(t, c.starter.ID, name, ""); data[25] != 2 {
			t.Errorf("%s has color type %d, want 2: opaque, with no alpha channel", name, data[25])
		}
	}
	// Android's app store takes its icon as a 32-bit PNG.
	if data := c.mustReadOutput(t, c.starter.ID, "android/play-icon-512.png", ""); data[25] != 6 || at(decodePNG(t, data), 0, 0).A != 0xff {
		t.Errorf("the store icon has color type %d", data[25])
	}
	// The SVG icon follows the screen's color scheme.
	svg := c.mustReadOutput(t, c.starter.ID, "web/favicon.svg", "")
	if !bytes.Equal(svg, c.mustReadOutput(t, c.starter.ID, "linux/icon.svg", "")) {
		t.Fatal("the SVG icons differ")
	}
	light, dark := starterModes()
	for scheme, colors := range map[bool]map[string]any{false: light, true: dark} {
		d, err := render.ReadSVG(svg, scheme)
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA64(image.Rect(0, 0, 64, 64))
		if err := d.Render(img, render.Fit(0, 0, 1024, 1024, 0, 0, 64, 64)); err != nil {
			t.Fatal(err)
		}
		if at(img, 0, 0) != rgb(colors["accent"].(string)) || at(img, 32, 6) != rgb(colors["accent"].(string)) {
			t.Errorf("dark %t: the square is %v", scheme, at(img, 0, 0))
		}
	}
}

// Without an icon, the icon is the first letter of the kit's name, on its
// accent color.
func TestTheMonogramShowsTheKitsFirstLetter(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	light, dark := starterModes()
	accent, ink := rgb(light["accent"].(string)), rgb(light["onAccent"].(string))
	inked := func(img image.Image, color pixel.NRGBA) (n int, box image.Rectangle) {
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
				if at(img, x, y) == color {
					n++
					box = box.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		return n, box
	}
	img := c.image(t, c.starter.ID, "ios/icon-1024.png")
	if at(img, 0, 0) != accent || at(img, 1023, 1023) != accent {
		t.Fatalf("the square is %v, want the accent %v", at(img, 0, 0), accent)
	}
	n, box := inked(img, ink)
	if n < 30_000 || box.Dy() < 400 || box.Dy() > 560 || abs(box.Min.X+box.Max.X-1024) > 4 || abs(box.Min.Y+box.Max.Y-1024) > 4 {
		t.Fatalf("the letter covers %d pixels in %v: want about half the height, centered", n, box)
	}
	// iOS draws its own dark background: the dark icon is the letter alone,
	// in the dark accent.
	darkIcon := c.image(t, c.starter.ID, "ios/icon-1024-dark.png")
	if n, darkBox := inked(darkIcon, rgb(dark["accent"].(string))); at(darkIcon, 0, 0).A != 0 || n < 30_000 || darkBox != box {
		t.Fatalf("the dark icon is not the letter alone: %d pixels in %v", n, darkBox)
	}
	names := map[string]string{"123 Studio": "1", "東京 Café": "C", "東京": ""}
	for name, letter := range names {
		created, err := c.create(map[string]any{"accountId": testAccount, "name": name, "light": light, "dark": dark})
		if err != nil {
			t.Fatal(err)
		}
		n, _ := inked(c.image(t, created[0].ID, "web/favicon-48.png"), ink)
		if (letter == "") != (n == 0) {
			t.Errorf("%q shows %d pixels of letter, want letter %q", name, n, letter)
		}
	}
}

// A change makes only the outputs whose inputs changed, and stores them with
// the kit and its revision. Named colors show in no icon.
func TestAChangeKeepsItsOutputsAndRemakesOnlyWhatChanged(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	starter := c.starter
	_, computed := c.mustListOutputs(t, nil)
	shas := map[string]bool{}
	for _, o := range computed {
		shas[text(o, "sha256")] = true
	}
	changed, err := c.setPalette(map[string]any{"accountId": testAccount, "kitId": starter.ID, "expectedRevision": starter.Revision, "colors": []any{color("Evergreen", "#1F6F4A")}})
	if err != nil {
		t.Fatal(err)
	}
	k := changed[0]
	if puts := files.putCount(); puts != len(shas) {
		t.Fatalf("the first change put %d files, want the starter's %d once each", puts, len(shas))
	}
	if _, listed := c.mustListOutputs(t, map[string]any{"kitId": k.ID}); !reflect.DeepEqual(listed, computed) {
		t.Fatal("named colors changed the outputs")
	}
	again, err := c.setPalette(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision, "colors": []any{color("Night", "#0B1D2A")}})
	if err != nil || files.putCount() != len(shas) {
		t.Fatalf("an unrelated change put %d files again (%v)", files.putCount()-len(shas), err)
	}
	prefix := outputKey(testAccount, "")
	for _, key := range files.keys() {
		if !strings.HasPrefix(key, prefix) || !shas[strings.TrimPrefix(key, prefix)] {
			t.Fatalf("stored %s", key)
		}
	}
	if len(files.keys()) != len(shas) {
		t.Fatalf("stored %d files for %d distinct outputs", len(files.keys()), len(shas))
	}
	for _, rev := range []kit{starter, k, again[0]} {
		got, err := c.readRevision(rev.ID, rev.Revision)
		if err != nil || len(got.Outputs) != len(wantOutputs) || !reflect.DeepEqual(got.Outputs, again[0].Outputs) {
			t.Fatalf("revision %s keeps %d outputs, %v", rev.Revision, len(got.Outputs), err)
		}
	}
	if written := rows.written(); len(written) != 5 {
		t.Fatalf("wrote %v", written)
	}
}

// An icon of the kit's own makes its outputs. Outputs that show the light
// background follow it; the others stay as they were.
func TestOutputsFollowWhatTheyAreMadeFrom(t *testing.T) {
	c, _, files := newTestCatalog(t, testAccount)
	icon := svgDoc("0 0 64 64", `<circle cx="32" cy="32" r="28" fill="#1F6F4A"/>`)
	k := c.mustUploadKind(t, "icon", c.starter, icon, nil)
	before := k.Outputs
	light, dark := starterModes()
	light["background"] = "#FAF7F0"
	updated, err := c.update(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": k.Revision, "name": "Example", "light": light, "dark": dark})
	if err != nil {
		t.Fatal(err)
	}
	after := updated[0].Outputs
	for _, name := range []string{"web/touch-icon-180.png", "ios/icon-1024.png", "web/pwa-maskable-512.png", "android/adaptive-background.png",
		"android/play-icon-512.png", "android/play-feature-1024x500.png", "macos/icon-512.png", "macos/app.icns"} {
		if after[name].Key == before[name].Key || after[name].SHA256 == before[name].SHA256 {
			t.Errorf("%s did not follow the background", name)
		}
	}
	for _, name := range []string{"web/favicon-32.png", "web/favicon.ico", "windows/icon-256.png", "linux/icon-512.png", "android/legacy-96.png",
		"web/pwa-192.png", "ios/icon-1024-dark.png", "android/adaptive-foreground.png", "android/adaptive-monochrome.png", "web/favicon.svg"} {
		if after[name] != before[name] {
			t.Errorf("%s changed with the background", name)
		}
	}
	puts := files.putCount()
	renamed, err := c.update(map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": updated[0].Revision, "name": "Another name", "light": light, "dark": dark})
	if err != nil || !reflect.DeepEqual(renamed[0].Outputs, after) || files.putCount() != puts {
		t.Fatalf("a new name changed an icon of the kit's own (%v)", err)
	}
	if old := c.mustReadOutput(t, k.ID, "web/touch-icon-180.png", k.Revision); sum(old) != before["web/touch-icon-180.png"].SHA256 {
		t.Fatal("an earlier revision lost its output")
	}
}

// An icon's outputs put it where each platform wants it: whole in plain
// outputs, on the background in opaque ones, inside the safe zone where a
// platform masks it, and on a rounded plate for macOS.
func TestAnIconIsPlacedForEachPlatform(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	green, white := rgb("#1F6F4A"), rgb("#FFFFFF")
	k := c.mustUploadKind(t, "icon", c.starter, svgDoc("0 0 64 64", `<circle cx="32" cy="32" r="28" fill="#1F6F4A"/>`), nil)
	if svg := c.mustReadOutput(t, k.ID, "web/favicon.svg", ""); !bytes.Contains(svg, []byte(`r="28"`)) {
		t.Fatal("the SVG favicon is not the icon as uploaded")
	}
	plain := c.image(t, k.ID, "web/favicon-32.png")
	if at(plain, 0, 0).A != 0 || at(plain, 16, 16) != green {
		t.Errorf("plain: corner %v, center %v", at(plain, 0, 0), at(plain, 16, 16))
	}
	if touch := c.image(t, k.ID, "web/touch-icon-180.png"); at(touch, 0, 0) != white || at(touch, 90, 90) != green {
		t.Errorf("opaque: corner %v, center %v", at(touch, 0, 0), at(touch, 90, 90))
	}
	// Masks may cut anything outside a circle of 40% of the icon's size.
	mask := c.image(t, k.ID, "web/pwa-maskable-512.png")
	if at(mask, 256+210, 256) != white || at(mask, 256+150, 256) != green || at(mask, 256, 256-150) != green {
		t.Errorf("maskable: %v at the safe zone's edge, %v inside it", at(mask, 256+210, 256), at(mask, 256+150, 256))
	}
	back, front, mono := c.image(t, k.ID, "android/adaptive-background.png"), c.image(t, k.ID, "android/adaptive-foreground.png"), c.image(t, k.ID, "android/adaptive-monochrome.png")
	if at(back, 0, 0) != white || at(back, 216, 216) != white {
		t.Error("the adaptive background is not the light background")
	}
	// Android's safe zone is a circle 66 of the layer's 108 units across.
	if at(front, 216, 216) != green || at(front, 216+140, 216).A != 0 || at(front, 216+120, 216) != green {
		t.Errorf("adaptive foreground: %v inside, %v outside the safe zone", at(front, 216+120, 216), at(front, 216+140, 216))
	}
	for y := 0; y < 432; y += 3 {
		for x := 0; x < 432; x += 3 {
			if p := at(mono, x, y); p.A != 0 && (p.R != 255 || p.G != 255 || p.B != 255) {
				t.Fatalf("the monochrome layer has color %v at (%d, %d)", p, x, y)
			}
		}
	}
	if at(mono, 216, 216).A != 255 {
		t.Error("the monochrome layer is empty")
	}
	tinted := c.image(t, k.ID, "ios/icon-1024-tinted.png")
	if p := at(tinted, 512, 512); p.R != p.G || p.G != p.B || p.A != 255 || at(tinted, 0, 0).A != 0 {
		t.Errorf("tinted: %v at the center, %v at the corner", p, at(tinted, 0, 0))
	}
	// macOS: a plate 824 of 1024 units wide with rounded corners, the icon on it.
	mac := c.image(t, k.ID, "macos/icon-1024.png")
	if at(mac, 50, 512).A != 0 || at(mac, 105, 105).A != 0 || at(mac, 110, 512) != white || at(mac, 512, 512) != green {
		t.Errorf("macOS: %v off the plate, %v at its corner, %v on its edge, %v at its center", at(mac, 50, 512), at(mac, 105, 105), at(mac, 110, 512), at(mac, 512, 512))
	}
	feature := c.image(t, k.ID, "android/play-feature-1024x500.png")
	if at(feature, 5, 5) != white || at(feature, 512, 250) != green {
		t.Error("the feature graphic does not show the icon on the background")
	}
	// A dark icon makes the dark outputs only.
	dark := c.mustUploadKind(t, "icon", k, svgDoc("0 0 64 64", `<circle cx="32" cy="32" r="28" fill="#9AE6B4"/>`), map[string]any{"mode": "dark"})
	for name, o := range dark.Outputs {
		if changed := o != k.Outputs[name]; changed != strings.HasPrefix(name, "ios/icon-1024-") {
			t.Errorf("%s changed: %t", name, changed)
		}
	}
}

// An icon that fills its square is drawn whole where a platform masks it, and
// cannot make a monochrome layer without a symbol.
func TestAFullBleedIconFillsTheMaskedShapes(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	green, white := rgb("#1F6F4A"), rgb("#FFFFFF")
	k := c.mustUploadKind(t, "icon", c.starter, svgDoc("0 0 64 64", `<rect width="64" height="64" fill="#1F6F4A"/><circle cx="32" cy="32" r="16" fill="#FFFFFF"/>`), nil)
	if mask := c.image(t, k.ID, "web/pwa-maskable-512.png"); at(mask, 0, 0) != green || at(mask, 256, 256) != white {
		t.Error("the maskable icon is not the icon whole")
	}
	// Android shows the middle 72 of the layer's 108 units.
	if back := c.image(t, k.ID, "android/adaptive-background.png"); at(back, 76, 76) != green || at(back, 30, 30) != white {
		t.Errorf("adaptive background: %v in the visible square, %v outside it", at(back, 76, 76), at(back, 30, 30))
	}
	front := c.image(t, k.ID, "android/adaptive-foreground.png")
	for y := 0; y < 432; y += 4 {
		for x := 0; x < 432; x += 4 {
			if at(front, x, y).A != 0 {
				t.Fatal("the adaptive foreground of a full-bleed icon is not empty")
			}
		}
	}
	// The plate's rounded corners cut the icon.
	if mac := c.image(t, k.ID, "macos/icon-1024.png"); at(mac, 110, 512) != green || at(mac, 512, 512) != white || at(mac, 105, 105).A != 0 {
		t.Error("the macOS plate is not the icon, cut to its shape")
	}
	_, list := c.mustListOutputs(t, map[string]any{"kitId": k.ID})
	if reason, _ := list["android/adaptive-monochrome.png"]["missing"].(string); reason == "" || list["android/adaptive-monochrome.png"]["sha256"] != nil {
		t.Fatalf("the monochrome layer: %v", list["android/adaptive-monochrome.png"])
	}
	if _, err := c.readOutputAt(k.ID, "android/adaptive-monochrome.png", "", nil); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("read a missing output: %v", err)
	}
	withSymbol := c.mustUploadKind(t, "symbol", k, svgDoc("0 0 40 20", `<rect width="40" height="20" rx="10"/>`), nil)
	if o := withSymbol.Outputs["android/adaptive-monochrome.png"]; o.Missing != "" || o.SHA256 == "" {
		t.Fatalf("a symbol did not make the monochrome layer: %+v", o)
	}
}

// A drawing the renderer refuses is still the kit's icon: the outputs it would
// make say why they are missing, and the SVG outputs serve it as uploaded.
func TestAnIconThatCannotBeDrawnLeavesItsOutputsMissing(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	icon := svgDoc("0 0 64 64", `<text x="4" y="40">A</text>`)
	k := c.mustUploadKind(t, "icon", c.starter, icon, nil)
	_, list := c.mustListOutputs(t, map[string]any{"kitId": k.ID})
	for _, name := range []string{"web/favicon-32.png", "ios/icon-1024.png", "web/favicon.ico", "macos/app.icns"} {
		if reason, _ := list[name]["missing"].(string); !strings.Contains(reason, "text") {
			t.Errorf("%s: %v", name, list[name])
		}
	}
	if got := c.mustReadOutput(t, k.ID, "web/favicon.svg", ""); !bytes.Equal(got, icon) {
		t.Fatal("the SVG favicon is not the icon as uploaded")
	}
	if _, err := c.readOutputAt(k.ID, "web/favicon-32.png", "", nil); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("read a missing output: %v", err)
	}
}

// A raster icon is resized; one at 1024 pixels is its own 1024 output. There
// is no SVG to serve.
func TestARasterIconMakesTheOutputs(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	k := c.mustUploadKind(t, "icon", c.starter, encodePNG(t, 1024, 1024), nil)
	img := c.image(t, k.ID, "ios/icon-1024.png")
	for _, p := range []image.Point{{0, 0}, {5, 7}, {300, 700}, {1023, 1023}} {
		if got, want := at(img, p.X, p.Y), (pixel.NRGBA{uint8(p.X), uint8(p.Y), 0x80, 0xff}); got != want {
			t.Fatalf("pixel %v is %v, want %v", p, got, want)
		}
	}
	if small := c.image(t, k.ID, "web/favicon-16.png"); small.Bounds().Dx() != 16 || at(small, 8, 8).A != 0xff {
		t.Fatal("the raster icon was not resized")
	}
	_, list := c.mustListOutputs(t, map[string]any{"kitId": k.ID})
	for _, name := range []string{"web/favicon.svg", "linux/icon.svg"} {
		if reason, _ := list[name]["missing"].(string); reason == "" {
			t.Errorf("%s: %v", name, list[name])
		}
	}
}

// An output is read in parts of at most 2 MiB, from the kit's current
// revision or the one named, and checked against its record on every read.
func TestOutputsAreReadInPartsAndChecked(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	changed, err := c.setPalette(map[string]any{"accountId": testAccount, "kitId": c.starter.ID, "expectedRevision": c.starter.Revision, "colors": []any{color("Evergreen", "#1F6F4A")}})
	if err != nil {
		t.Fatal(err)
	}
	k := changed[0]
	large := bytes.Repeat([]byte("output"), 5<<20/6)
	if err := files.PutImmutable(context.Background(), outputKey(testAccount, sum(large)), large); err != nil {
		t.Fatal(err)
	}
	stored := mustCurrent(t, c, k.ID)
	stored.Outputs = maps.Clone(stored.Outputs)
	swapped := stored.Outputs["web/favicon-16.png"]
	swapped.SHA256, swapped.Size = sum(large), int64(len(large))
	stored.Outputs["web/favicon-16.png"] = swapped
	rows.put(kitConcept, k.ID, stored.fields())
	if got := c.mustReadOutput(t, k.ID, "web/favicon-16.png", ""); !bytes.Equal(got, large) {
		t.Fatal("the parts do not join into the output")
	}
	for _, offset := range []any{float64(len(large)), float64(-1), 1.5, "0"} {
		if _, err := c.readOutputAt(k.ID, "web/favicon-16.png", "", offset); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Fatalf("offset %v: %v", offset, err)
		}
	}
	if old := c.mustReadOutput(t, k.ID, "web/favicon-16.png", k.Revision); bytes.Equal(old, large) {
		t.Fatal("the revision read the current output")
	}
	files.files[outputKey(testAccount, sum(large))] = append([]byte("x"), large[1:]...)
	if _, err := c.readOutputAt(k.ID, "web/favicon-16.png", "", nil); err == nil {
		t.Fatal("a changed file was returned")
	}
	for name, args := range map[string]map[string]any{
		"an unknown output":         {"accountId": testAccount, "kitId": k.ID, "name": "web/nothing.png"},
		"an output without its kit": {"accountId": testAccount, "name": "web/favicon-32.png"},
		"a revision without a kit":  {"accountId": testAccount, "revision": k.Revision},
	} {
		var err error
		if _, ok := args["name"]; ok {
			_, err = c.readOutput(args)
		} else {
			_, err = c.listOutputs(args)
		}
		if !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// outputsGolden digests the outputs of two kits, by the renderer's version and
// the recipes'. Outputs that change are a new version of one or the other.
var outputsGolden = map[string]string{
	"1/1": "f87e9c935136ff3925227401311867eb32855a84c3539c05a5b44ac7b832e0c1",
}

// The same kit makes the same files on every machine.
func TestOutputsAreTheSameOnEveryMachine(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	h := sha256.New()
	add := func(kitID string) {
		_, list := c.mustListOutputs(t, map[string]any{"kitId": kitID})
		for _, name := range wantOutputs {
			h.Write([]byte(name + "\x00" + text(list[name], "sha256") + text(list[name], "missing") + "\x00"))
		}
	}
	add(c.starter.ID)
	icon := svgDoc("0 0 64 64", `<defs><linearGradient id="g" x2="1" y2="1"><stop stop-color="#1F6F4A"/><stop offset="1" stop-color="#9AE6B4"/></linearGradient></defs>`+
		`<rect x="4" y="4" width="56" height="56" rx="14" fill="url(#g)"/><path d="M20 44 32 16 44 44" fill="none" stroke="#fff" stroke-width="5" stroke-linejoin="round"/>`)
	add(c.mustUploadKind(t, "icon", c.starter, icon, nil).ID)
	version := render.Version + "/" + outputsVersion
	if got := hex.EncodeToString(h.Sum(nil)); got != outputsGolden[version] {
		t.Errorf("version %s makes %s, want %s: outputs that change are a new version", version, got, outputsGolden[version])
	}
}

// A drawing too complex to draw leaves the outputs that draw it missing, each
// saying why; the SVG icon is still the icon as uploaded.
func TestAnIconTooComplexToDrawLeavesItsOutputsMissing(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	icon := svgDoc("0 0 64 64", `<path d="M0 0`+strings.Repeat("c0 0 1e9 1e9 0 0", 500)+`z"/>`)
	k := c.mustUploadKind(t, "icon", c.starter, icon, nil)
	_, list := c.mustListOutputs(t, map[string]any{"kitId": k.ID})
	for _, name := range []string{"web/favicon-16.png", "ios/icon-1024.png", "web/pwa-maskable-512.png", "android/adaptive-foreground.png", "macos/app.icns", "web/favicon.ico"} {
		if reason, _ := list[name]["missing"].(string); !strings.Contains(reason, "too complex") {
			t.Errorf("%s: %v", name, list[name])
		}
	}
	if got := c.mustReadOutput(t, k.ID, "web/favicon.svg", ""); !bytes.Equal(got, icon) {
		t.Fatal("the SVG favicon is not the icon as uploaded")
	}
}

// The outputs made for kits that do not store theirs are remembered a few at
// a time, the oldest forgotten first.
func TestComputedOutputsAreRememberedAFewAtATime(t *testing.T) {
	sets := maxComputed + 4
	for i := range sets {
		remember(fmt.Sprintf("set %d", i), map[string]output{"web/favicon.svg": {Key: fmt.Sprint(i)}})
	}
	for i := range sets {
		set, ok := recall(fmt.Sprintf("set %d", i))
		if ok != (i >= sets-maxComputed) || ok && set["web/favicon.svg"].Key != fmt.Sprint(i) {
			t.Errorf("set %d: remembered %t", i, ok)
		}
	}
}
