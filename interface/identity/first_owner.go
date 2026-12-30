package identity

import (
	"embed"
	"encoding/json"
	"os"
	"slices"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/screen"
)

//go:embed first_owner.json
var firstOwnerContents []byte

func FirstOwnerContents() screen.Contents {
	return contents(firstOwnerContents, func(s oneOwnersSteps) []screen.Step { return s.Setup })
}

//go:embed ownership.json
var ownershipContents []byte

//go:embed accept_owner.json
var acceptanceContents []byte

// oneOwner are the steps that say something else where places decide: an instance has one Owner
// then, who has all of it and hands it on at once, and whoever accepts says what becomes of the
// others. They stand in the place of the steps of the same name or come after them. Of handing on
// only these stay, and the wait for a passkey.
//
//go:embed one_owner.json
var oneOwner []byte

// OwnershipContents returns screen definitions only. Identity provides
// assignments, eligibility and available actions for the current person.
func OwnershipContents(accept bool) screen.Contents {
	if accept {
		return contents(acceptanceContents, func(s oneOwnersSteps) []screen.Step { return s.Accept })
	}
	return contents(ownershipContents, func(s oneOwnersSteps) []screen.Step { return s.Ownership })
}

//go:embed manager.json accept_manager.json leave.json way_back.json
var teamContents embed.FS

// TeamContents are the screens that there are only where places decide: naming a Manager and
// becoming it. Of these too Identity says what is there and what can be done.
func TeamContents() []screen.Contents {
	var all []screen.Contents
	for _, name := range []string{"manager.json", "accept_manager.json", "leave.json", "way_back.json"} {
		data, err := teamContents.ReadFile(name)
		if err != nil {
			panic(err)
		}
		c, err := screen.ParseContents(data)
		if err != nil {
			panic(err)
		}
		all = append(all, c)
	}
	return all
}

type oneOwnersSteps struct {
	Setup, Ownership, Accept []screen.Step
	Says                     map[string]map[string]string // by screen: a notice's text or a word, by its id
}

// Says is what the screens of the catalogue say in other words where places decide, by the screen
// and the id of the notice or the word. Elsewhere it is empty.
func Says() map[string]map[string]string {
	if !discovery.ByPlace(func() bool { return false }, func() bool { return true }) {
		return nil
	}
	var said oneOwnersSteps
	if err := json.Unmarshal(oneOwner, &said); err != nil {
		panic(err)
	}
	return said.Says
}

// AsHere is the contents of a screen of the catalogue in the words of this instance: where places
// decide, whoever is refused reads that the Owner or the Manager helps, and Home leads to the page
// about the people where MemQL OS has one.
func AsHere(c screen.Contents) screen.Contents {
	says := Says()[c.Screen]
	if len(says) == 0 {
		return c
	}
	c = clone(c)
	for id, text := range says {
		if _, ok := c.Words[id]; ok {
			c.Words[id] = text
		}
		for _, step := range c.Steps {
			for i := range step.Notices {
				if step.Notices[i].ID == id {
					step.Notices[i].Text = text
				}
			}
		}
	}
	if c.Screen == "os/home" && os.Getenv("MEMQL_OS_PAGE") == "on" {
		// A step has room for five, and MemQL OS has the deployables too.
		for _, step := range c.Steps {
			for i := range step.Actions {
				if step.Actions[i].Does == "openApp" {
					step.Actions[i] = screen.Action{ID: "people", Label: "People", Weight: "secondary", Does: "openPeople"}
				}
			}
		}
	}
	return c
}

// contents is a screen, where places decide with the steps that oneOwner has for it.
func contents(data []byte, of func(oneOwnersSteps) []screen.Step) screen.Contents {
	c, err := screen.ParseContents(data)
	if err == nil && discovery.ByPlace(func() bool { return false }, func() bool { return true }) {
		err = withOneOwner(&c, of)
	}
	if err == nil {
		err = c.Check()
	}
	if err != nil {
		panic(err)
	}
	return c
}

func withOneOwner(c *screen.Contents, of func(oneOwnersSteps) []screen.Step) error {
	var steps oneOwnersSteps
	if err := json.Unmarshal(oneOwner, &steps); err != nil {
		return err
	}
	said := of(steps)
	for _, s := range said {
		at := slices.IndexFunc(c.Steps, func(old screen.Step) bool { return old.ID == s.ID })
		if at < 0 {
			c.Steps = append(c.Steps, s)
		} else {
			c.Steps[at] = s
		}
	}
	if c.Screen != "identity/first-owner" {
		c.Steps = slices.DeleteFunc(c.Steps, func(s screen.Step) bool {
			return s.ID != "waiting" && !slices.ContainsFunc(said, func(one screen.Step) bool { return one.ID == s.ID })
		})
	}
	return nil
}
