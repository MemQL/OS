package skin

import (
	"fmt"
	"slices"
	"sort"
)

// Agree returns each way the looks and the skins disagree: a look whose
// skin is true with no skin's file, and a skin's file with no look or of a
// look whose skin is false. looks is each look's skin flag, by id; files are
// the ids of the skins' files.
func Agree(looks map[string]bool, files []string) []string {
	var out []string
	ids := make([]string, 0, len(looks))
	for id := range looks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if looks[id] && !slices.Contains(files, id) {
			out = append(out, fmt.Sprintf("the look %s has \"skin\": true and no skin's file skins/%s.css", id, id))
		}
	}
	for _, id := range files {
		skinned, ok := looks[id]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("the skin skins/%s.css is of no look", id))
		case !skinned:
			out = append(out, fmt.Sprintf("the skin skins/%s.css is of the look %s, whose \"skin\" is false", id, id))
		}
	}
	return out
}
