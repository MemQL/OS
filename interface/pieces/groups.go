package pieces

import "fmt"

// Groups is people and the groups they are in. A person is in one group at
// most; one in none is drawn under the contents' word none. The only piece a
// person changes: a move is reported to the flow as an action, with the
// person's id as the item and the group's id (or "" for none) under the
// piece's id, and the flow hands back the new data.
type Groups struct {
	People []Person `json:"people"` // 1 to 60
	Groups []Group  `json:"groups"` // 1 to 8
}

// Person is one person, as the flow names them.
type Person struct {
	ID     string `json:"id"`
	Name   string `json:"name"`             // 1 to 40 characters
	Detail string `json:"detail,omitempty"` // at most 60 characters, such as "Joined in March"
}

// Group is one group and the ids of its members.
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`    // 1 to 40 characters
	Members []string `json:"members"` // ids of people
}

// The limits on groups.
const (
	maxPeople     = 60
	maxGroups     = 8
	maxGroupsName = 40 // a person's or a group's name
	maxDetail     = 60
)

// checkGroups reads a groups piece's data strictly and holds it to its
// limits.
func checkGroups(data []byte) error {
	var g Groups
	if err := decode(data, &g); err != nil {
		return err
	}
	return g.check()
}

// check holds the groups to their limits: one to sixty people and one to
// eight groups, every id in the contents' form and used once, people's and
// groups' alike (a move names either), every member one of the people, and
// no person in two groups or twice in one.
func (g Groups) check() error {
	if n := len(g.People); n < 1 || n > maxPeople {
		return fmt.Errorf("%d people, want 1 to %d", n, maxPeople)
	}
	if n := len(g.Groups); n < 1 || n > maxGroups {
		return fmt.Errorf("%d groups, want 1 to %d", n, maxGroups)
	}
	kinds := map[string]string{} // "person" or "group", by id
	use := func(kind, id string) error {
		if !isID(id) {
			return fmt.Errorf("a %s's id %q is not an id", kind, id)
		}
		if other := kinds[id]; other != "" {
			return fmt.Errorf("a %s's id %q is a %s's id too: people and groups share their ids", kind, id, other)
		}
		kinds[id] = kind
		return nil
	}
	for _, p := range g.People {
		if err := firstError(
			use("person", p.ID),
			chars(fmt.Sprintf("the name of %s", p.ID), p.Name, 1, maxGroupsName),
			chars(fmt.Sprintf("the detail of %s", p.ID), p.Detail, 0, maxDetail),
		); err != nil {
			return err
		}
	}
	in := map[string]string{} // each person's group, by id
	for _, gr := range g.Groups {
		if err := firstError(
			use("group", gr.ID),
			chars(fmt.Sprintf("the name of %s", gr.ID), gr.Name, 1, maxGroupsName),
		); err != nil {
			return err
		}
		for _, m := range gr.Members {
			other, placed := in[m]
			switch {
			case kinds[m] != "person":
				return fmt.Errorf("group %s: the member %q is none of the people", gr.ID, m)
			case placed && other == gr.ID:
				return fmt.Errorf("group %s: %s is a member twice", gr.ID, m)
			case placed:
				return fmt.Errorf("%s is in two groups, %s and %s", m, other, gr.ID)
			}
			in[m] = gr.ID
		}
	}
	return nil
}
