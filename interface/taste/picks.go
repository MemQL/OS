package taste

import (
	"fmt"
	"slices"
)

// The limits of saved picks.
const (
	maxPicks    = 22
	maxKindLen  = 40
	maxShown    = 8
	maxShownLen = 80
)

// steps are the steps a pick can be of.
var steps = []string{"colour", "style", "layout", "room"}

// Pick is one step of picking, as it is saved.
type Pick struct {
	Kind   string   `json:"kind"`
	Step   string   `json:"step"`   // "colour", "style", "layout" or "room"
	Shown  []string `json:"shown"`  // 1 to 8 ids
	Chosen *string  `json:"chosen"` // one of Shown, or null for "no preference" and "none of these"
}

// ParsePicks reads saved picks and checks their form.
func ParsePicks(raw []byte) ([]Pick, error) {
	if len(raw) > maxBytes {
		return nil, fmt.Errorf("picks: %d bytes, more than %d", len(raw), maxBytes)
	}
	var picks []Pick
	if err := decodeStrict(raw, '[', "an array", &picks); err != nil {
		return nil, fmt.Errorf("picks: %w", err)
	}
	if len(picks) > maxPicks {
		return nil, fmt.Errorf("picks: %d picks, more than %d", len(picks), maxPicks)
	}
	for i, p := range picks {
		if !isID(p.Kind, maxKindLen) {
			return nil, fmt.Errorf("picks: pick %d: kind %q is not an id of 1 to %d characters", i, p.Kind, maxKindLen)
		}
		if !slices.Contains(steps, p.Step) {
			return nil, fmt.Errorf("picks: pick %d: step %q is not one of %v", i, p.Step, steps)
		}
		if len(p.Shown) < 1 || len(p.Shown) > maxShown {
			return nil, fmt.Errorf("picks: pick %d: %d shown, not 1 to %d", i, len(p.Shown), maxShown)
		}
		for _, id := range p.Shown {
			if !isID(id, maxShownLen) {
				return nil, fmt.Errorf("picks: pick %d: shown %q is not an id of 1 to %d characters", i, id, maxShownLen)
			}
		}
		if p.Chosen != nil && !slices.Contains(p.Shown, *p.Chosen) {
			return nil, fmt.Errorf("picks: pick %d: chosen %q is not one of those shown", i, *p.Chosen)
		}
	}
	if picks == nil {
		picks = []Pick{}
	}
	return picks, nil
}

// isID reports whether the text is an id of 1 to max characters: ASCII
// letters, digits and "-", "_", ".", ":" or "/". An id written out as JSON
// takes exactly its own length, so picks marshalled again keep to the limit.
func isID(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == ':', c == '/':
		default:
			return false
		}
	}
	return true
}
