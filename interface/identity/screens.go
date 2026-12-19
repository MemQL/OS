// Package identity holds the contents of the sign-in screens: signing in with
// a passkey, adding a passkey, and being signed out.
package identity

import (
	"embed"
	"fmt"
	"maps"
	"slices"

	"github.com/MemQL/OS/interface/screen"
)

//go:embed screens/*.json
var files embed.FS

// order is the order Screens returns them in, by file name.
var order = []string{"sign-in", "add-passkey", "signed-out", "email-sign-in"}

// screens is read once. A file that does not parse or check is a build
// mistake, so it stops the program at start.
var screens = func() []screen.Contents {
	var all []screen.Contents
	for _, name := range order {
		data, err := files.ReadFile("screens/" + name + ".json")
		if err != nil {
			panic(err)
		}
		c, err := screen.ParseContents(data)
		if err == nil {
			err = c.Check()
		}
		if err == nil && c.Screen != "identity/"+name {
			err = fmt.Errorf("names screen %q", c.Screen)
		}
		if err != nil {
			panic(fmt.Sprintf("identity: screens/%s.json: %v", name, err))
		}
		all = append(all, c)
	}
	return all
}()

// Screens returns the contents of sign-in, add-passkey and signed-out, in
// that order. Each call returns its own copy.
func Screens() []screen.Contents {
	all := make([]screen.Contents, len(screens))
	for i, c := range screens {
		all[i] = clone(c)
	}
	return all
}

// Screen returns a copy of the contents of the named screen, such as
// "identity/sign-in".
func Screen(name string) (screen.Contents, bool) {
	for _, c := range screens {
		if c.Screen == name {
			return clone(c), true
		}
	}
	return screen.Contents{}, false
}

func clone(c screen.Contents) screen.Contents {
	c.Words = maps.Clone(c.Words)
	c.Steps = slices.Clone(c.Steps)
	for i := range c.Steps {
		s := &c.Steps[i]
		s.Notices = slices.Clone(s.Notices)
		s.Fields = slices.Clone(s.Fields)
		s.Actions = slices.Clone(s.Actions)
	}
	return c
}
