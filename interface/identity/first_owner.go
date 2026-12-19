package identity

import (
	_ "embed"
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

// OwnershipContents returns screen definitions only. Identity provides
// assignments, eligibility and available actions for the current person.
func OwnershipContents(accept bool) screen.Contents {
	data := ownershipContents
	if accept {
		data = acceptanceContents
	}
	c, err := screen.ParseContents(data)
	if err == nil {
		err = c.Check()
	}
	if err != nil {
		panic(err)
	}
	return c
}
