package branding

import (
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSwatches = 32

// swatch is one of a kit's named brand colors. The palette keeps them in the
// order the brand lists them, beside the light and dark mode colors.
type swatch struct{ Name, Value string }

// parsePalette reads a list of {name, value} colors: names unique without
// regard to case, values as #RRGGBB, kept as given.
func parsePalette(raw any) ([]swatch, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, invalid("expected a list of named colors")
	}
	if len(list) > maxSwatches {
		return nil, invalid("a palette holds at most 32 colors")
	}
	var out []swatch
	seen := map[string]bool{}
	for _, entry := range list {
		color, ok := entry.(map[string]any)
		name, named := color["name"].(string)
		value, valued := color["value"].(string)
		name = strings.TrimSpace(name)
		if !ok || len(color) != 2 || !named || !valued || !label(name, 64) {
			return nil, invalid("expected each color as a name of up to 64 characters and a value")
		}
		if !hexColor(value) {
			return nil, invalid("expected each color's value as #RRGGBB")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, invalid("each color needs a name of its own")
		}
		seen[key] = true
		out = append(out, swatch{name, value})
	}
	return out, nil
}

func hexColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	_, err := hex.DecodeString(value[1:])
	return err == nil
}

// label reports whether s is a non-empty line of at most limit characters.
func label(s string, limit int) bool {
	return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}

func paletteField(colors []swatch) map[string]any {
	list := make([]any, 0, len(colors))
	for _, c := range colors {
		list = append(list, map[string]any{"name": c.Name, "value": c.Value})
	}
	return map[string]any{"colors": list}
}

// decodePalette reads a stored palette. A kit saved before it had one has none.
func decodePalette(raw any) ([]swatch, error) {
	if raw == nil {
		return nil, nil
	}
	field, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("invalid stored palette")
	}
	return parsePalette(field["colors"])
}
