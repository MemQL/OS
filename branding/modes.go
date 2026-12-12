package branding

import (
	"encoding/hex"
	"fmt"
	"math"

	"github.com/MemQL/Engine/component/memql"
)

// Allocate both palettes per kit so a change stays in its own account.
func starterModes() (light, dark map[string]any) {
	return map[string]any{
			"background": "#FFFFFF", "text": "#171717", "accent": "#404040", "onAccent": "#FFFFFF",
		}, map[string]any{
			"background": "#171717", "text": "#F5F5F5", "accent": "#D4D4D4", "onAccent": "#171717",
		}
}

func validateModes(light, dark map[string]any) error {
	if err := validatePalette(light, "light"); err != nil {
		return err
	}
	return validatePalette(dark, "dark")
}

func validatePalette(colors map[string]any, mode string) error {
	keys := [...]string{"background", "text", "accent", "onAccent"}
	if len(colors) != len(keys) {
		return fmt.Errorf("%w: expected four colors in %s mode", memql.ErrInvalidArgument, mode)
	}
	luminance := make(map[string]float64, len(keys))
	for _, key := range keys {
		color, _ := colors[key].(string)
		if len(color) != 7 || color[0] != '#' {
			return fmt.Errorf("%w: expected #RRGGBB for %s %s", memql.ErrInvalidArgument, mode, key)
		}
		rgb, err := hex.DecodeString(color[1:])
		if err != nil {
			return fmt.Errorf("%w: expected #RRGGBB for %s %s", memql.ErrInvalidArgument, mode, key)
		}
		luminance[key] = 0.2126*linear(rgb[0]) + 0.7152*linear(rgb[1]) + 0.0722*linear(rgb[2])
	}
	bg, text := luminance["background"], luminance["text"]
	if (bg > text) != (mode == "light") || contrast(bg, text) < 4.5 || contrast(luminance["accent"], luminance["onAccent"]) < 4.5 {
		return fmt.Errorf("%w: invalid %s mode contrast", memql.ErrInvalidArgument, mode)
	}
	return nil
}

// Convert an sRGB channel to linear light before computing relative luminance.
func linear(channel byte) float64 {
	c := float64(channel) / 255
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func contrast(a, b float64) float64 {
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}
