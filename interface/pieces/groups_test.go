package pieces

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// goodGroups is data every check takes: four people, two groups, a person
// in no group and a group with no one in it.
func goodGroups() Groups {
	return Groups{
		People: []Person{
			{ID: "writer", Name: "Writer", Detail: "Joined in March"},
			{ID: "designer", Name: "Designer"},
			{ID: "copy-editor", Name: "Copy editor", Detail: "Joined last year"},
			{ID: "accounts", Name: "Accounts"},
		},
		Groups: []Group{
			{ID: "editors", Name: "Editors", Members: []string{"writer", "copy-editor"}},
			{ID: "owners", Name: "Owners", Members: []string{"accounts"}},
			{ID: "viewers", Name: "Viewers"},
		},
	}
}

func groupsJSON(t *testing.T, g Groups) []byte {
	t.Helper()
	data, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoodGroupsPass(t *testing.T) {
	if err := Check("groups", groupsJSON(t, goodGroups())); err != nil {
		t.Fatalf("good groups refused: %v", err)
	}
	// At every limit: sixty people, eight groups, the longest name and detail.
	full := Groups{}
	for i := range 60 {
		full.People = append(full.People, Person{ID: fmt.Sprintf("p%d", i), Name: strings.Repeat("é", 40), Detail: strings.Repeat("d", 60)})
	}
	for i := range 8 {
		full.Groups = append(full.Groups, Group{ID: fmt.Sprintf("g%d", i), Name: strings.Repeat("n", 40), Members: []string{fmt.Sprintf("p%d", i)}})
	}
	if err := Check("groups", groupsJSON(t, full)); err != nil {
		t.Fatalf("groups at their limits refused: %v", err)
	}
	// One person in one group, members written as null.
	one := `{"people":[{"id":"a","name":"A"}],"groups":[{"id":"b","name":"B","members":null}]}`
	if err := Check("groups", []byte(one)); err != nil {
		t.Fatalf("one person and one empty group refused: %v", err)
	}
}

// Every refusal the groups' check makes, one case each, with what its error
// names.
func TestGroupsRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(g *Groups)
		raw    string // data as written, when change cannot say it
		says   string
	}{
		"an unknown field":                   {raw: `{"people":[{"id":"a","name":"A","email":"a@example.com"}],"groups":[{"id":"b","name":"B","members":[]}]}`, says: "email"},
		"no data":                            {raw: `null`, says: "0 people"},
		"no person":                          {change: func(g *Groups) { g.People = nil; g.Groups = []Group{{ID: "viewers", Name: "Viewers"}} }, says: "0 people"},
		"sixty-one people":                   {change: func(g *Groups) { g.People = append(g.People, morePeople(57)...) }, says: "61 people"},
		"no group":                           {change: func(g *Groups) { g.Groups = nil }, says: "0 groups"},
		"nine groups":                        {change: func(g *Groups) { g.Groups = append(g.Groups, moreGroups(6)...) }, says: "9 groups"},
		"a person's bad id":                  {change: func(g *Groups) { g.People[1].ID = "Designer" }, says: `"Designer"`},
		"a group's bad id":                   {change: func(g *Groups) { g.Groups[2].ID = "the viewers" }, says: `"the viewers"`},
		"a person's id twice":                {change: func(g *Groups) { g.People[3].ID = "writer"; g.Groups[1].Members = nil }, says: "writer"},
		"a group's id twice":                 {change: func(g *Groups) { g.Groups[2].ID = "owners" }, says: "owners"},
		"a group's id a person's":            {change: func(g *Groups) { g.Groups[2].ID = "designer" }, says: "designer"},
		"a person with no name":              {change: func(g *Groups) { g.People[0].Name = "" }, says: "0 characters"},
		"a name too long":                    {change: func(g *Groups) { g.People[0].Name = strings.Repeat("n", 41) }, says: "41 characters"},
		"a detail too long":                  {change: func(g *Groups) { g.People[2].Detail = strings.Repeat("d", 61) }, says: "61 characters"},
		"a group with no name":               {change: func(g *Groups) { g.Groups[0].Name = "" }, says: "0 characters"},
		"a group's name too long":            {change: func(g *Groups) { g.Groups[0].Name = strings.Repeat("n", 41) }, says: "41 characters"},
		"a member who is none of the people": {change: func(g *Groups) { g.Groups[2].Members = []string{"printer"} }, says: "printer"},
		"a member who is a group":            {change: func(g *Groups) { g.Groups[2].Members = []string{"owners"} }, says: "owners"},
		"a person in two groups":             {change: func(g *Groups) { g.Groups[2].Members = []string{"writer"} }, says: "two groups"},
		"a member twice in one group":        {change: func(g *Groups) { g.Groups[1].Members = []string{"accounts", "accounts"} }, says: "twice"},
		"members that are not a list":        {raw: `{"people":[{"id":"a","name":"A"}],"groups":[{"id":"b","name":"B","members":"a"}]}`, says: "members"},
	} {
		t.Run(name, func(t *testing.T) {
			data := []byte(c.raw)
			if c.change != nil {
				g := goodGroups()
				c.change(&g)
				data = groupsJSON(t, g)
			}
			err := Check("groups", data)
			if err == nil {
				t.Fatalf("taken: %s", data)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Fatalf("refused with %q, which does not say %q", err, c.says)
			}
		})
	}
}

// morePeople returns n people more, in no group.
func morePeople(n int) []Person {
	out := make([]Person, n)
	for i := range out {
		out[i] = Person{ID: fmt.Sprintf("more-%d", i), Name: "More"}
	}
	return out
}

// moreGroups returns n groups more, with no one in them.
func moreGroups(n int) []Group {
	out := make([]Group, n)
	for i := range out {
		out[i] = Group{ID: fmt.Sprintf("group-%d", i), Name: "Group"}
	}
	return out
}

// The example's sample data, as the examples hand it to the drawing, passes.
func TestTheGroupsSamplePasses(t *testing.T) {
	data, err := os.ReadFile("../examples/samples/groups.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := Check("groups", data); err != nil {
		t.Fatalf("the sample: %v", err)
	}
}
