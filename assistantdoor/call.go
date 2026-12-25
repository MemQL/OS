package assistantdoor

// call.go: the operations the door may have run. They are listed once, when it
// is mounted: its own reads and what the apps marked. The Engine runs those and
// no other, and writes each call from an operation's name and its arguments. An
// assistant's words choose among the names and are never one of them.

import (
	"slices"

	"github.com/MemQL/OS/discovery"
)

// catalogueReads are the door's own reads: what a person has, and what one app
// offers them.
var catalogueReads = []string{"myApps", "appForMe"}

// operations is every name the door may call, each once: the Engine takes no
// name twice.
func operations(marks []discovery.Mark) []string {
	names := slices.Clone(catalogueReads)
	for _, m := range marks {
		names = append(names, m.Operation)
		if touch := touchOf(m); touch != "" {
			names = append(names, touch)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
