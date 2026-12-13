package branding

import (
	"bytes"
	"fmt"
	"image/png"
	"maps"
	"slices"
)

// An override is an original that replaces one of a kit's outputs: a PNG of
// exactly the output's size, named by the output. Icon files are made from
// the frames they hold, so they follow their frames' overrides; SVG files are
// not drawn, and take none.

// opaqueLayouts are the layouts whose outputs are opaque, as the platforms
// that take them ask.
var opaqueLayouts = map[string]bool{"opaque": true, "maskable": true, "adaptive-background": true, "feature": true}

// overridable is the recipe of an output an override may replace.
func overridable(name string) (recipe, bool) {
	r, ok := recipeNamed[name]
	return r, ok && r.layout != "ico" && r.layout != "icns" && r.layout != "svg"
}

// checkOverride checks an override against the output it replaces: its size,
// and full alpha where the output is opaque.
func checkOverride(name string, o original, data []byte) error {
	r, _ := overridable(name)
	if o.Width != float64(r.w) || o.Height != float64(r.h) {
		return invalid(fmt.Sprintf("an override of %s is exactly %d × %d pixels", name, r.w, r.h))
	}
	if !opaqueLayouts[r.layout] {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return unrecognized
	}
	if o, ok := img.(interface{ Opaque() bool }); !ok || !o.Opaque() {
		return invalid("an override of " + name + " is opaque: every pixel at full alpha")
	}
	return nil
}

// overrides are the kit's overrides, by the output each replaces.
func (k kit) overrides() map[string]asset {
	out := map[string]asset{}
	for _, id := range slices.Sorted(maps.Keys(k.Assets)) {
		if a := k.Assets[id]; a.Kind == "override" {
			out[a.Name] = a
		}
	}
	return out
}

// withOverrides adds to each answer about an output the override it is made
// from, if any.
func withOverrides(k kit, answers map[string]any) {
	for name, a := range k.overrides() {
		if f, ok := answers[name].(map[string]any); ok {
			f["override"] = a.ID
		}
	}
}
