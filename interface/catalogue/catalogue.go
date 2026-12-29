// Package catalogue lists the screens the interface ships, each with the
// label a person calls it by: the sign-in screens, then the screens a person
// sees once signed in.
package catalogue

import (
	"embed"
	"fmt"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

//go:embed screens/*.json
var files embed.FS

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
	{"identity/email-sign-in", "Email sign-in"},
	{"os/home", "Home"},
	{"os/screens", "Screens"},
	{"os/sandbox", "Sandbox"},
	{"os/look", "Your look"},
}

// signedIn are the contents of the screens after sign-in, by screen name,
// read once from screens/<name>.json. A file that does not parse or check is
// a build mistake, so it stops the program at start.
var signedIn = func() map[string]screen.Contents {
	all := map[string]screen.Contents{}
	for _, name := range []string{"home", "screens", "sandbox", "look"} {
		data, err := files.ReadFile("screens/" + name + ".json")
		if err != nil {
			panic(err)
		}
		c, err := screen.ParseContents(data)
		if err == nil {
			err = c.Check()
		}
		if err == nil && c.Screen != "os/"+name {
			err = fmt.Errorf("names screen %q", c.Screen)
		}
		if err != nil {
			panic(fmt.Sprintf("catalogue: screens/%s.json: %v", name, err))
		}
		all[c.Screen] = c
	}
	return all
}()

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
		c, ok := signedIn[name]
		if ok {
			c = c.Clone()
			if name == "os/home" && discovery.ByPlace(func() bool { return false }, func() bool { return true }) {
				c.Words["role-both"] = c.Words["role-owner"] // one person has everything
			}
		} else if c, ok = identity.Screen(name); !ok {
			panic("catalogue: no contents for " + name)
		}
		return Entry{Label: l.label, Contents: c}, true
	}
	return Entry{}, false
}
