package branding

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func color(name, value string) map[string]any { return map[string]any{"name": name, "value": value} }

// A palette keeps the brand's named colors in the order given.
func TestPaletteKeepsNamedColorsInOrder(t *testing.T) {
	got, err := parsePalette([]any{color(" Evergreen ", "#1F6F4A"), color("Night", "#0b1d2a")})
	want := []swatch{{"Evergreen", "#1F6F4A"}, {"Night", "#0b1d2a"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := parsePalette([]any{}); err != nil || len(got) != 0 {
		t.Fatalf("an empty palette clears the colors: %v, %v", got, err)
	}
	full := make([]any, 32)
	for i := range full {
		full[i] = color(fmt.Sprintf("Color %d", i), "#000000")
	}
	if got, err := parsePalette(full); err != nil || len(got) != 32 {
		t.Fatalf("32 colors: %d, %v", len(got), err)
	}
}

func TestPaletteRefusals(t *testing.T) {
	over := make([]any, 33)
	for i := range over {
		over[i] = color(fmt.Sprintf("Color %d", i), "#000000")
	}
	for _, tc := range []struct {
		name string
		raw  any
	}{
		{"missing", nil},
		{"not a list", map[string]any{"Evergreen": "#1F6F4A"}},
		{"not an entry", []any{"#1F6F4A"}},
		{"extra key", []any{map[string]any{"name": "A", "value": "#000000", "role": "x"}}},
		{"missing name", []any{map[string]any{"value": "#000000"}}},
		{"blank name", []any{color("  ", "#000000")}},
		{"long name", []any{color(strings.Repeat("a", 65), "#000000")}},
		{"control character", []any{color("A\nB", "#000000")}},
		{"same name twice", []any{color("Evergreen", "#000000"), color("evergreen", "#FFFFFF")}},
		{"short value", []any{color("A", "#FFF")}},
		{"value without a mark", []any{color("A", "1F6F4A")}},
		{"value with a bad digit", []any{color("A", "#1F6F4G")}},
		{"value with alpha", []any{color("A", "#1F6F4A80")}},
		{"value not text", []any{map[string]any{"name": "A", "value": 0}}},
		{"too many", over},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := parsePalette(tc.raw); !errors.Is(err, memql.ErrInvalidArgument) {
				t.Fatalf("accepted %v, %v", got, err)
			}
		})
	}
}
