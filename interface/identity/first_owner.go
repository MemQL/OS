package identity

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/screen"
)

//go:embed first_owner.json
var firstOwnerContents []byte

func FirstOwnerContents() screen.Contents {
	c, err := screen.ParseContents(firstOwnerContents)
	if err != nil {
		panic(err)
	}
	if err = c.Check(); err != nil {
		panic(err)
	}
	return c
}

//go:embed ownership.json
var ownershipContents []byte

//go:embed accept_owner.json
var acceptanceContents []byte

// oneOwner are the steps that say something else where places decide: an instance has one Owner
// then, who hands on all of it at once. They stand in the place of the steps of the same name, and
// of the page of the Owner the others go, but for the wait for a passkey.
//
//go:embed one_owner.json
var oneOwner []byte

// OwnershipContents returns screen definitions only. Identity provides
// assignments, eligibility and available actions for the current person.
func OwnershipContents(accept bool) screen.Contents {
	data := ownershipContents
	if accept {
		data = acceptanceContents
	}
	c, err := screen.ParseContents(data)
	if err == nil && discovery.ByPlace(func() bool { return false }, func() bool { return true }) {
		err = withOneOwner(&c, accept)
	}
	if err == nil {
		err = c.Check()
	}
	if err != nil {
		panic(err)
	}
	return c
}

func withOneOwner(c *screen.Contents, accept bool) error {
	var steps struct{ Ownership, Accept []screen.Step }
	if err := json.Unmarshal(oneOwner, &steps); err != nil {
		return err
	}
	said := steps.Ownership
	if accept {
		said = steps.Accept
	}
	for _, s := range said {
		at := slices.IndexFunc(c.Steps, func(old screen.Step) bool { return old.ID == s.ID })
		if at < 0 {
			return fmt.Errorf("one_owner.json: %s has no step %q", c.Screen, s.ID)
		}
		c.Steps[at] = s
	}
	if !accept {
		c.Steps = slices.DeleteFunc(c.Steps, func(s screen.Step) bool {
			return s.ID != "waiting" && !slices.ContainsFunc(said, func(one screen.Step) bool { return one.ID == s.ID })
		})
	}
	return nil
}
