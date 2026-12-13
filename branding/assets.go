package branding

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	maxOriginalBytes = 16 << 20
	maxAssets        = 100
	minIconPixels    = 1024
)

// asset is one original a kit holds: what its bytes are, and the slot it
// fills. The bytes themselves live in the instance's file store.
type asset struct {
	ID, Kind, Mode, Format, MediaType string
	Width, Height                     float64
	Description, Name, Family         string
	Weight                            int
	Style, Embedding, SHA256          string
	Size                              int64
	AddedAt                           string
}

// upload is a checked original and its record, before it joins a kit.
type upload struct {
	asset asset
	data  []byte
}

// The formats each kind takes, and whether it needs a description for the
// people who cannot see it.
var kinds = map[string]struct {
	formats   []string
	described bool
}{
	"logo":     {[]string{"svg", "png", "webp"}, true},
	"symbol":   {[]string{"svg", "png", "webp"}, true},
	"wordmark": {[]string{"svg", "png", "webp"}, true},
	"icon":     {[]string{"svg", "png", "webp"}, false},
	"image":    {[]string{"svg", "png", "jpeg", "webp"}, true},
	"font":     {[]string{"ttf", "otf", "woff2"}, false},
	"override": {[]string{"png"}, false},
}

// Decoding a large image takes memory, so a node decodes two at a time.
var decodeSlots = make(chan struct{}, 2)

// parseUpload checks an upload before the kit is touched: its record first,
// then the file itself.
func parseUpload(ctx context.Context, args map[string]any) (upload, error) {
	kind := text(args, "kind")
	rule, ok := kinds[kind]
	if !ok {
		return upload{}, invalid("expected a logo, symbol, wordmark, icon, image, font or override")
	}
	for _, key := range []string{"family", "weight", "style"} {
		if _, set := args[key]; set && kind != "font" {
			return upload{}, invalid("only a font has a family, weight and style")
		}
	}
	if _, set := args["name"]; set && kind != "image" && kind != "override" {
		return upload{}, invalid("only an image or an override has a name")
	}
	a := asset{Kind: kind, Mode: "any"}
	if raw, set := args["mode"]; set {
		a.Mode, _ = raw.(string)
		if a.Mode != "light" && a.Mode != "dark" && a.Mode != "any" {
			return upload{}, invalid("expected light, dark or any as the mode")
		}
		if (kind == "image" || kind == "font" || kind == "override") && a.Mode != "any" {
			return upload{}, invalid("an image, a font or an override serves every mode")
		}
	}
	var err error
	if a.Description, err = line(args, "description", 300, rule.described); err != nil {
		return upload{}, err
	}
	if kind == "image" || kind == "override" {
		if a.Name, err = line(args, "name", 100, true); err != nil {
			return upload{}, err
		}
	}
	if _, ok := overridable(a.Name); kind == "override" && !ok {
		return upload{}, invalid("an override is named by the PNG output it replaces, as brandOutputList lists it")
	}
	if kind == "font" {
		if a.Family, err = line(args, "family", 100, true); err != nil {
			return upload{}, err
		}
		if a.Weight, ok = weight(args["weight"]); !ok {
			return upload{}, invalid("expected a font weight from 1 to 1000")
		}
		if a.Style = text(args, "style"); a.Style != "normal" && a.Style != "italic" {
			return upload{}, invalid("expected normal or italic as the font style")
		}
	}
	data, err := decodeContent(args["content"])
	if err != nil {
		return upload{}, err
	}
	select {
	case decodeSlots <- struct{}{}:
	case <-ctx.Done():
		return upload{}, ctx.Err()
	}
	o, err := inspect(data)
	if err == nil && kind == "override" && o.Format == "png" {
		err = checkOverride(a.Name, o, data)
	}
	<-decodeSlots
	if err != nil {
		return upload{}, err
	}
	if !slices.Contains(rule.formats, o.Format) {
		return upload{}, invalid(article(kind) + " " + kind + " may be " + strings.Join(rule.formats, ", "))
	}
	if kind == "icon" && (o.Width != o.Height || o.Format != "svg" && o.Width < minIconPixels) {
		return upload{}, invalid("an icon is square, and at least 1024 pixels unless it is an SVG")
	}
	sum := sha256.Sum256(data)
	a.Format, a.MediaType, a.Width, a.Height, a.Embedding = o.Format, o.MediaType, o.Width, o.Height, o.Embedding
	a.SHA256, a.Size = hex.EncodeToString(sum[:]), int64(len(data))
	return upload{asset: a, data: data}, nil
}

// article is the indefinite article before a kind.
func article(kind string) string {
	if strings.ContainsRune("aeiou", rune(kind[0])) {
		return "an"
	}
	return "a"
}

// line reads an optional or required one-line text, trimmed.
func line(args map[string]any, key string, limit int, required bool) (string, error) {
	raw, set := args[key]
	if !set {
		if required {
			return "", invalid("expected a " + key)
		}
		return "", nil
	}
	s, _ := raw.(string)
	if s = strings.TrimSpace(s); !label(s, limit) {
		return "", invalid("expected a " + key + " of up to " + strconv.Itoa(limit) + " characters on one line")
	}
	return s, nil
}

func weight(raw any) (int, bool) {
	n, ok := number(raw)
	if !ok || n != math.Trunc(n) || n < 1 || n > 1000 {
		return 0, false
	}
	return int(n), true
}

// number reads a number as a call or a stored row carries it.
func number(raw any) (float64, bool) {
	switch n := raw.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// decodeContent reads standard base64 with no line breaks or other alphabet.
func decodeContent(raw any) ([]byte, error) {
	refused := invalid("expected the file as standard base64, of at most 16 MiB")
	s, _ := raw.(string)
	if s == "" || len(s) > base64.StdEncoding.EncodedLen(maxOriginalBytes) || strings.IndexFunc(s, notBase64) >= 0 {
		return nil, refused
	}
	data, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(data) == 0 || len(data) > maxOriginalBytes {
		return nil, refused
	}
	return data, nil
}

func notBase64(r rune) bool {
	return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '=')
}

// slot is what an asset replaces when it joins a kit: a logo, symbol,
// wordmark or icon in the same mode, an image of the same name, or a font of
// the same family, weight and style.
func (a asset) slot() string {
	switch a.Kind {
	case "image":
		return "image\x00" + strings.ToLower(a.Name)
	case "font":
		return "font\x00" + strings.ToLower(a.Family) + "\x00" + strconv.Itoa(a.Weight) + "\x00" + a.Style
	case "override":
		return "override\x00" + a.Name
	}
	return a.Kind + "\x00" + a.Mode
}

// withAsset returns the kit with a added in its slot. The kit it came from
// keeps what it held, as its revision recorded it.
func (k kit) withAsset(a asset) (kit, error) {
	held := maps.Clone(k.Assets)
	if held == nil {
		held = map[string]asset{}
	}
	maps.DeleteFunc(held, func(_ string, h asset) bool { return h.slot() == a.slot() })
	if len(held) >= maxAssets {
		return k, invalid("a brand kit holds at most 100 assets")
	}
	held[a.ID] = a
	k.Assets = held
	return k, nil
}

func (k kit) withoutAsset(id string) (kit, error) {
	if _, ok := k.Assets[id]; !ok {
		return k, invalid("brand asset unavailable in this kit")
	}
	held := maps.Clone(k.Assets)
	delete(held, id)
	k.Assets = held
	return k, nil
}

func (a asset) fields() map[string]any {
	f := map[string]any{"id": a.ID, "kind": a.Kind, "mode": a.Mode, "format": a.Format, "mediaType": a.MediaType,
		"sha256": a.SHA256, "size": a.Size, "addedAt": a.AddedAt}
	if a.Width > 0 {
		f["width"], f["height"] = a.Width, a.Height
	}
	if a.Weight > 0 {
		f["weight"] = a.Weight
	}
	for key, value := range map[string]string{"description": a.Description, "name": a.Name, "family": a.Family, "style": a.Style, "embedding": a.Embedding} {
		if value != "" {
			f[key] = value
		}
	}
	return f
}

func assetsField(assets map[string]asset) map[string]any {
	out := make(map[string]any, len(assets))
	for id, a := range assets {
		out[id] = a.fields()
	}
	return out
}

var corruptAssets = errors.New("invalid stored brand assets")

// decodeAssets reads the assets a stored kit holds.
func decodeAssets(raw any) (map[string]asset, error) {
	out := map[string]asset{}
	if raw == nil {
		return out, nil
	}
	stored, ok := raw.(map[string]any)
	if !ok {
		return nil, corruptAssets
	}
	for id, value := range stored {
		f, _ := value.(map[string]any)
		width, _ := number(f["width"])
		height, _ := number(f["height"])
		size, _ := number(f["size"])
		w, _ := number(f["weight"])
		a := asset{ID: text(f, "id"), Kind: text(f, "kind"), Mode: text(f, "mode"), Format: text(f, "format"), MediaType: text(f, "mediaType"),
			Width: width, Height: height, Description: text(f, "description"), Name: text(f, "name"), Family: text(f, "family"),
			Weight: int(w), Style: text(f, "style"), Embedding: text(f, "embedding"), SHA256: text(f, "sha256"), Size: int64(size), AddedAt: text(f, "addedAt")}
		if _, known := kinds[a.Kind]; !known || a.ID != id || !digest(a.SHA256) || a.Size <= 0 || a.Size > maxOriginalBytes {
			return nil, corruptAssets
		}
		out[id] = a
	}
	return out, nil
}

// digest reports whether s is a SHA-256 in lower-case hex, as originals are
// stored under.
func digest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && strings.ToLower(s) == s
}
