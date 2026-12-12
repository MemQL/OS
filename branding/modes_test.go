package branding

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestStarterModesAreIndependent(t *testing.T) {
	light, dark := starterModes()
	if err := validateModes(light, dark); err != nil {
		t.Fatal(err)
	}
	firstLight, firstDark := maps.Clone(light), maps.Clone(dark)
	light["accent"] = "changed"
	dark["text"] = "changed"
	otherLight, otherDark := starterModes()
	if !maps.Equal(firstLight, otherLight) || !maps.Equal(firstDark, otherDark) {
		t.Fatal("a customized kit changed another account's starter")
	}
}

func TestModeColorsAndContrast(t *testing.T) {
	// Against white, #767676 clears 4.5 and #777777 falls just short.
	// Against black the boundary falls between #747474 and #757575.
	light := map[string]any{"background": "#FfFfFf", "text": "#767676", "accent": "#0000ff", "onAccent": "#FFFFFF"}
	dark := map[string]any{"background": "#000000", "text": "#757575", "accent": "#00ff00", "onAccent": "#000000"}
	if err := validateModes(light, dark); err != nil {
		t.Fatal(err)
	}
	refuse := func(name string, l, d map[string]any) {
		t.Helper()
		err := validateModes(l, d)
		if !errors.Is(err, memql.ErrInvalidArgument) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: expected safe validation refusal, got %v", name, err)
		}
	}
	refuse("missing light", nil, dark)
	refuse("missing dark", light, nil)
	refuse("light reversed", dark, dark)
	refuse("dark reversed", light, light)
	for key := range light {
		incomplete := maps.Clone(light)
		delete(incomplete, key)
		refuse("missing "+key, incomplete, dark)
		incomplete["private"] = "#000000"
		refuse("substituted "+key, incomplete, dark)
	}
	extra := maps.Clone(dark)
	extra["private"] = "#000000"
	refuse("unknown key", light, extra)
	for _, bad := range []any{nil, 0, []string{"#000000"}, "#fff", "FFFFFF", "#00000000", "#00000g", "#+00000", "#000000 ", " #000000", "private"} {
		broken := maps.Clone(light)
		broken["text"] = bad
		refuse("invalid color", broken, dark)
	}
	weakLight, weakDark := maps.Clone(light), maps.Clone(dark)
	weakLight["text"] = "#777777"
	weakDark["text"] = "#747474"
	refuse("light text", weakLight, dark)
	refuse("dark text", light, weakDark)
	weakLight, weakDark = maps.Clone(light), maps.Clone(dark)
	weakLight["accent"] = "#00ff00"
	weakDark["accent"] = "#0000ff"
	refuse("light accent", weakLight, dark)
	refuse("dark accent", light, weakDark)
}
