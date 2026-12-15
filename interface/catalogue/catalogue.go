// Package catalogue lists the screens the interface ships, each with the
// label a person calls it by.
package catalogue

import (
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

// Entry is one screen of the catalogue.
type Entry struct {
	Label    string // what a person calls the screen, for example "Sign in"
	Contents screen.Contents
}

// labels are the screens' labels, by the contents' screen name, in the
// order All returns them.
var labels = []struct{ screen, label string }{
	{"identity/sign-in", "Sign in"},
	{"identity/add-passkey", "Add a passkey"},
	{"identity/signed-out", "Signed out"},
}

// All returns the screens, in order. Each call returns copies.
func All() []Entry {
	all := make([]Entry, 0, len(labels))
	for _, l := range labels {
		e, _ := Screen(l.screen)
		all = append(all, e)
	}
	return all
}

// Screen returns a copy of the entry of the screen of that name.
func Screen(name string) (Entry, bool) {
	for _, l := range labels {
		if l.screen != name {
			continue
		}
		c, ok := identity.Screen(name)
		if !ok {
			panic("catalogue: no contents for " + name)
		}
		return Entry{Label: l.label, Contents: c}, true
	}
	return Entry{}, false
}
