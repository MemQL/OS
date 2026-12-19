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
