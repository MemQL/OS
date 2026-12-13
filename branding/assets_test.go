package branding

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func uploadArgs(kind string, content []byte, extra map[string]any) map[string]any {
	args := map[string]any{"accountId": "self", "kitId": "k", "expectedRevision": "r", "kind": kind, "content": b64(content)}
	maps.Copy(args, extra)
	return args
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// What each kind accepts, and what it records about the file.
func TestUploadsAreCheckedForTheirKind(t *testing.T) {
	wide := svgDoc("0 0 120 40", `<path d="M0 0h1v1z"/>`)
	square := svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)
	icon := encodePNG(t, 1024, 1024)
	photo := encodeJPEG(t, 40, 30)
	ttf := xImage(t, "font/testdata/glyfTest.ttf")
	describe := map[string]any{"description": "Primary logo"}
	for _, tc := range []struct {
		name string
		args map[string]any
		want asset
		data []byte
	}{
		{"logo in light mode", uploadArgs("logo", wide, map[string]any{"mode": "light", "description": "Primary logo"}),
			asset{Kind: "logo", Mode: "light", Format: "svg", MediaType: "image/svg+xml", Width: 120, Height: 40, Description: "Primary logo"}, wide},
		{"mode defaults to any", uploadArgs("wordmark", wide, describe),
			asset{Kind: "wordmark", Mode: "any", Format: "svg", MediaType: "image/svg+xml", Width: 120, Height: 40, Description: "Primary logo"}, wide},
		{"raster icon", uploadArgs("icon", icon, map[string]any{"mode": "dark"}),
			asset{Kind: "icon", Mode: "dark", Format: "png", MediaType: "image/png", Width: 1024, Height: 1024}, icon},
		{"vector icon", uploadArgs("icon", square, nil),
			asset{Kind: "icon", Mode: "any", Format: "svg", MediaType: "image/svg+xml", Width: 64, Height: 64}, square},
		{"photo", uploadArgs("image", photo, map[string]any{"name": "Team", "description": "The team at work"}),
			asset{Kind: "image", Mode: "any", Format: "jpeg", MediaType: "image/jpeg", Width: 40, Height: 30, Name: "Team", Description: "The team at work"}, photo},
		{"font", uploadArgs("font", ttf, map[string]any{"family": " Example Sans ", "weight": 400, "style": "normal"}),
			asset{Kind: "font", Mode: "any", Format: "ttf", MediaType: "font/ttf", Family: "Example Sans", Weight: 400, Style: "normal", Embedding: "editable"}, ttf},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUpload(t.Context(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			tc.want.SHA256, tc.want.Size = sum(tc.data), int64(len(tc.data))
			if got.asset != tc.want || string(got.data) != string(tc.data) {
				t.Fatalf("got %+v, want %+v", got.asset, tc.want)
			}
		})
	}
}

func TestUploadRefusals(t *testing.T) {
	wide := svgDoc("0 0 120 40", `<path d="M0 0h1v1z"/>`)
	square := svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)
	unsafe := svgDoc("0 0 64 64", `<script>alert(1)</script>`)
	photo := encodeJPEG(t, 40, 30)
	ttf := xImage(t, "font/testdata/glyfTest.ttf")
	describe := map[string]any{"description": "Mark"}
	font := func(extra map[string]any) map[string]any {
		args := map[string]any{"family": "Example Sans", "weight": 400, "style": "normal"}
		maps.Copy(args, extra)
		for k, v := range args {
			if v == nil {
				delete(args, k)
			}
		}
		return uploadArgs("font", ttf, args)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"unknown kind", uploadArgs("banner", wide, describe)},
		{"unknown mode", uploadArgs("logo", wide, map[string]any{"mode": "sepia", "description": "Mark"})},
		{"logo without a description", uploadArgs("logo", wide, nil)},
		{"blank description", uploadArgs("symbol", wide, map[string]any{"description": "  "})},
		{"long description", uploadArgs("logo", wide, map[string]any{"description": strings.Repeat("a", 301)})},
		{"description with a control character", uploadArgs("logo", wide, map[string]any{"description": "a\x00b"})},
		{"logo as a photo", uploadArgs("logo", photo, describe)},
		{"unsafe logo", uploadArgs("logo", unsafe, describe)},
		{"small icon", uploadArgs("icon", encodePNG(t, 1023, 1023), nil)},
		{"tall icon", uploadArgs("icon", encodePNG(t, 1024, 1100), nil)},
		{"wide vector icon", uploadArgs("icon", wide, nil)},
		{"image without a name", uploadArgs("image", photo, describe)},
		{"image without a description", uploadArgs("image", photo, map[string]any{"name": "Team"})},
		{"long image name", uploadArgs("image", photo, map[string]any{"name": strings.Repeat("a", 101), "description": "x"})},
		{"name on a logo", uploadArgs("logo", wide, map[string]any{"name": "Main", "description": "Mark"})},
		{"image in a mode", uploadArgs("image", photo, map[string]any{"name": "Team", "description": "x", "mode": "dark"})},
		{"font as a logo", uploadArgs("logo", ttf, describe)},
		{"image as a font", uploadArgs("font", square, map[string]any{"family": "Example Sans", "weight": 400, "style": "normal"})},
		{"font in a mode", font(map[string]any{"mode": "dark"})},
		{"font without a family", font(map[string]any{"family": nil})},
		{"font weight zero", font(map[string]any{"weight": 0})},
		{"font weight over 1000", font(map[string]any{"weight": 1001})},
		{"font weight as text", font(map[string]any{"weight": "400"})},
		{"font without a weight", font(map[string]any{"weight": nil})},
		{"oblique font", font(map[string]any{"style": "oblique"})},
		{"family on a logo", uploadArgs("logo", wide, map[string]any{"family": "Example Sans", "description": "Mark"})},
		{"weight on an image", uploadArgs("image", photo, map[string]any{"name": "Team", "description": "x", "weight": 400})},
		{"content not base64", map[string]any{"kind": "logo", "description": "Mark", "content": "@@@@"}},
		{"content with a line break", map[string]any{"kind": "logo", "description": "Mark", "content": b64(wide)[:8] + "\n" + b64(wide)[8:]}},
		{"content in the URL alphabet", map[string]any{"kind": "logo", "description": "Mark", "content": base64.URLEncoding.EncodeToString([]byte{0xFB, 0xFF, 0xBF})}},
		{"empty content", uploadArgs("logo", nil, describe)},
		{"content over the limit", map[string]any{"kind": "image", "name": "Big", "description": "x", "content": strings.Repeat("A", base64.StdEncoding.EncodedLen(maxOriginalBytes)+4)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := parseUpload(t.Context(), tc.args); !errors.Is(err, memql.ErrInvalidArgument) {
				t.Fatalf("accepted %+v, %v", got.asset, err)
			}
		})
	}
}

func ids(k kit) []string { return slices.Sorted(maps.Keys(k.Assets)) }

// A logo, symbol, wordmark or icon holds one asset per mode; an image one per
// name; a font one per family, weight and style. A new upload to a held slot
// replaces it, and the kit it came from is left as it was.
func TestEachSlotHoldsOneAsset(t *testing.T) {
	k := kit{Assets: map[string]asset{}}
	add := func(a asset) {
		t.Helper()
		before := ids(k)
		next, err := k.withAsset(a)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(k), before) {
			t.Fatal("adding an asset changed the kit it was added to")
		}
		k = next
	}
	add(asset{ID: "1", Kind: "logo", Mode: "light"})
	add(asset{ID: "2", Kind: "logo", Mode: "dark"})
	add(asset{ID: "3", Kind: "logo", Mode: "any"})
	add(asset{ID: "4", Kind: "logo", Mode: "light"})
	add(asset{ID: "5", Kind: "symbol", Mode: "light"})
	add(asset{ID: "6", Kind: "icon", Mode: "light"})
	add(asset{ID: "7", Kind: "image", Mode: "any", Name: "Hero"})
	add(asset{ID: "8", Kind: "image", Mode: "any", Name: "hero"})
	add(asset{ID: "9", Kind: "image", Mode: "any", Name: "Team"})
	add(asset{ID: "a", Kind: "font", Mode: "any", Family: "Example Sans", Weight: 400, Style: "normal"})
	add(asset{ID: "b", Kind: "font", Mode: "any", Family: "example sans", Weight: 400, Style: "normal"})
	add(asset{ID: "c", Kind: "font", Mode: "any", Family: "Example Sans", Weight: 700, Style: "normal"})
	add(asset{ID: "d", Kind: "font", Mode: "any", Family: "Example Sans", Weight: 400, Style: "italic"})
	if got, want := ids(k), []string{"2", "3", "4", "5", "6", "8", "9", "b", "c", "d"}; !slices.Equal(got, want) {
		t.Fatalf("kept %v, want %v", got, want)
	}
}

func TestKitHoldsAtMostAHundredAssets(t *testing.T) {
	k := kit{Assets: map[string]asset{}}
	for i := range 100 {
		next, err := k.withAsset(asset{ID: fmt.Sprint(i), Kind: "image", Mode: "any", Name: fmt.Sprint("Image ", i)})
		if err != nil {
			t.Fatalf("asset %d: %v", i, err)
		}
		k = next
	}
	if _, err := k.withAsset(asset{ID: "new", Kind: "image", Mode: "any", Name: "One more"}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("a 101st asset: %v", err)
	}
	if next, err := k.withAsset(asset{ID: "new", Kind: "image", Mode: "any", Name: "image 7"}); err != nil || len(next.Assets) != 100 {
		t.Fatalf("replacing an image in a full kit: %v", err)
	}
}

func TestRemovingAnAsset(t *testing.T) {
	k := kit{Assets: map[string]asset{"1": {ID: "1", Kind: "logo", Mode: "light"}, "2": {ID: "2", Kind: "logo", Mode: "dark"}}}
	next, err := k.withoutAsset("1")
	if err != nil || !slices.Equal(ids(next), []string{"2"}) || !slices.Equal(ids(k), []string{"1", "2"}) {
		t.Fatalf("removed into %v from %v: %v", ids(next), ids(k), err)
	}
	if _, err := k.withoutAsset("3"); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("removed an asset the kit does not hold: %v", err)
	}
}
