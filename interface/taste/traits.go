package taste

import (
	"slices"
	"strings"

	"github.com/MemQL/OS/interface/screen"
)

// Traits lists what an arrangement is, as traits: "frame=<frame>", then
// "<option>=<value>" for each option in the option table's order.
func Traits(a screen.Arrangement) []string {
	traits := make([]string, 0, 1+len(screen.AllOptions))
	traits = append(traits, "frame="+string(a.Frame))
	for _, o := range screen.AllOptions {
		v, _ := a.Options.Get(o.Name)
		traits = append(traits, o.Name+"="+v)
	}
	return traits
}

// KnownTrait reports whether the text is a trait some arrangement can have:
// "frame=" with a known frame, or a known option with one of its values.
func KnownTrait(trait string) bool {
	name, value, ok := strings.Cut(trait, "=")
	if !ok {
		return false
	}
	if name == "frame" {
		return slices.Contains(screen.AllFrames, screen.Frame(value))
	}
	for _, o := range screen.AllOptions {
		if o.Name == name {
			return slices.Contains(o.Values, value)
		}
	}
	return false
}
