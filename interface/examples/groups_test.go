package examples

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/pieces"
	"github.com/MemQL/OS/interface/screen"
)

// The groups kind: its name, group and screen, its ways in order with their
// labels, the last kind of All and not in the welcome's kinds.
func TestGroupsIsAKindOfAllButNotTheWelcomes(t *testing.T) {
	k, ok := ByID("groups")
	if !ok {
		t.Fatal("no kind groups")
	}
	if k.Name != "People in groups" || k.Group != "people" || k.Contents.Screen != "example/groups" || k.Room != "" {
		t.Errorf("groups is %q, group %q, screen %q, room %q", k.Name, k.Group, k.Contents.Screen, k.Room)
	}
	var ways [][2]string
	for _, w := range k.Ways {
		ways = append(ways, [2]string{w.ID, w.Label})
	}
	want := [][2]string{{"board", "A board"}, {"panes", "Panes"}, {"table", "A table"}}
	if !slices.Equal(ways, want) {
		t.Errorf("ways %v, want %v", ways, want)
	}
	all := All()
	if all[len(all)-1].ID != "groups" {
		t.Errorf("groups, the last of the kinds in order, is not the last kind of All: %s", all[len(all)-1].ID)
	}
	for _, k := range Kinds() {
		if k.ID == "groups" {
			t.Error("the welcome offers groups before its own task joins it")
		}
	}
	if _, ok := Known()["groups"]; ok {
		t.Error("the taste knows groups")
	}
}

// Each way is the starter top-bar with only groups changed: it passes the
// checks, and the ways differ from each other and from the starter in that
// option alone.
func TestGroupsWaysAreTheTopBarWithOnlyGroupsChanged(t *testing.T) {
	k, _ := ByID("groups")
	shape := k.Contents.Shape()
	i := slices.IndexFunc(generate.Starters(shape), func(m generate.Made) bool { return m.Origin.Choices["name"] == "top-bar" })
	if i < 0 {
		t.Fatal("no starter top-bar for groups")
	}
	starter := generate.Starters(shape)[i].Arrangement
	ids := map[string]string{}
	for _, w := range k.Ways {
		if err := screen.Check(w.Arrangement, shape); err != nil {
			t.Errorf("%s: %v", w.ID, err)
		}
		if other, ok := ids[w.Arrangement.ID()]; ok {
			t.Errorf("ways %s and %s are one arrangement", other, w.ID)
		}
		ids[w.Arrangement.ID()] = w.ID
		if got, _ := w.Arrangement.Options.Get("groups"); got != w.ID {
			t.Errorf("way %s draws groups as %q", w.ID, got)
		}
		if w.Arrangement.Frame != starter.Frame {
			t.Errorf("way %s: frame %s, want the starter's %s", w.ID, w.Arrangement.Frame, starter.Frame)
		}
		for _, o := range screen.AllOptions {
			if o.Name == "groups" {
				continue
			}
			got, _ := w.Arrangement.Options.Get(o.Name)
			was, _ := starter.Options.Get(o.Name)
			if got != was {
				t.Errorf("way %s: option %s is %q, the starter's %q", w.ID, o.Name, got, was)
			}
		}
	}
}

// The example's data is checked as the catalogue is built: data the check
// refuses (here a person in two groups) stops the start.
func TestGroupsDataIsCheckedAtStart(t *testing.T) {
	d := drafts()
	i := slices.IndexFunc(d, func(d draft) bool { return d.kind.ID == "groups" })
	if i < 0 {
		t.Fatal("no draft groups")
	}
	if got := build(d); len(got) != len(d) {
		t.Fatalf("the drafts build %d kinds", len(got))
	}
	d[i].kind.State.Pieces = map[string]json.RawMessage{"groups": json.RawMessage(`{"people":[{"id":"a","name":"A"}],"groups":[{"id":"b","name":"B","members":["a"]},{"id":"c","name":"C","members":["a"]}]}`)}
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, `kind "groups": the data for groups`) {
			t.Fatalf("build panicked with %q", msg)
		}
	}()
	build(d)
}

// The example, as the page is handed it, is at most 16 KiB of JSON.
func TestGroupsExampleIsAtMost16KiB(t *testing.T) {
	k, _ := ByID("groups")
	raw, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16*1024 {
		t.Fatalf("the groups example is %d bytes as JSON, over 16 KiB", len(raw))
	}
	t.Logf("the groups example is %d bytes as JSON", len(raw))
}

// The contents hold the words the kind needs, in the contents' own file, the
// step's piece with what a move does, and an invitation as the step's one
// primary action; the sample is eight people named by their role, each with
// a detail, in three groups, two of them in none.
func TestGroupsSampleAgrees(t *testing.T) {
	k, _ := ByID("groups")
	for _, w := range screen.PieceWords[screen.RoleGroups] {
		if k.Contents.Words[w] == "" {
			t.Errorf("the contents lack the word %s", w)
		}
	}
	step := k.Contents.Steps[0]
	if step.Groups == nil || step.Title != "Who is in which group" || step.Lead == "" || k.State.Step != step.ID {
		t.Fatalf("the step %+v, the state at %q", step, k.State.Step)
	}
	if step.Groups.Does == "" || step.Groups.Label == "" || step.Groups.Empty == "" {
		t.Errorf("the piece %+v lacks what a move does, its label or its empty text", *step.Groups)
	}
	var primary []string
	for _, a := range step.Actions {
		if a.Weight == "primary" {
			primary = append(primary, a.Label)
		}
	}
	if !slices.Equal(primary, []string{"Invite"}) {
		t.Errorf("primary actions %v, want Invite alone", primary)
	}
	if err := pieces.Check("groups", k.State.Pieces["groups"]); err != nil {
		t.Fatal(err)
	}
	var g pieces.Groups
	if err := json.Unmarshal(k.State.Pieces["groups"], &g); err != nil {
		t.Fatal(err)
	}
	var names, groups []string
	for _, p := range g.People {
		names = append(names, p.Name)
		if p.Detail == "" {
			t.Errorf("%s has no detail", p.Name)
		}
	}
	roles := []string{"Photographer", "Copy editor", "Designer", "Print buyer", "Project lead", "Writer", "Proofreader", "Accounts"}
	if !slices.Equal(slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(roles))) {
		t.Errorf("people %v, want the eight roles %v", names, roles)
	}
	placed := 0
	for _, gr := range g.Groups {
		groups = append(groups, gr.Name)
		placed += len(gr.Members)
	}
	if !slices.Equal(groups, []string{"Owners", "Editors", "Viewers"}) {
		t.Errorf("groups %v, want Owners, Editors and Viewers", groups)
	}
	if none := len(g.People) - placed; none != 2 {
		t.Errorf("%d people in no group, want two", none)
	}
}
