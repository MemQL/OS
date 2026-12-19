// Package examples is the catalogue of example screens: each kind of screen,
// kept as data, with its contents, the sample values it is drawn with and the
// ways (layouts) it can be shown in. Every kind is drawn in the gallery and
// measured; the kinds a first visit shows a person to pick a look from are
// those of the welcome's list. An example is never served as a screen.
package examples

import (
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/pieces"
	"github.com/MemQL/OS/interface/screen"
)

//go:embed screens/*.json samples/*.json
var files embed.FS

// Kind is one kind of example screen.
type Kind struct {
	ID       string          `json:"id"`    // "signin", "form", "detail", "list", "figures"
	Name     string          `json:"name"`  // "A sign-in", "A form", "One thing", "A list", "Counters and charts"
	Group    string          `json:"group"` // kinds of one group look alike
	Contents screen.Contents `json:"contents"`
	State    State           `json:"state"` // sample data to draw it with
	Ways     []Way           `json:"ways"`
	Room     string          `json:"room,omitempty"` // the way the room step is drawn in; empty: not used for it
}

// Way is one layout of a kind.
type Way struct {
	ID          string             `json:"id"`
	Label       string             `json:"label"`
	Arrangement screen.Arrangement `json:"arrangement"`
}

// State is the part of a flow's state an example is drawn with. Its JSON
// names are the page's own, so a page builds a flow's state from it directly.
type State struct {
	Step    string                     `json:"step"`
	Values  map[string]string          `json:"values,omitempty"`
	Facts   map[string]string          `json:"facts,omitempty"`
	Options map[string][]Option        `json:"options,omitempty"`
	Items   []Item                     `json:"items,omitempty"`
	Pieces  map[string]json.RawMessage `json:"pieces,omitempty"` // each piece's data, by role, as pieces.Check takes it
}

// Option is one option of a choice that has none of its own.
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Item is one item of a list.
type Item struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Note  string   `json:"note,omitempty"`
	Marks []string `json:"marks,omitempty"`
}

// draft is a kind before its ways are made: the kind with no ways, and how
// to make each.
type draft struct {
	kind Kind
	ways []way
}

// way says how to make one way: the starter of interface/generate it begins
// from, and the options it then takes.
type way struct {
	id, label, starter string
	options            map[string]string
}

// welcome lists the ids of the kinds the welcome offers, in the order it
// offers them. A kind joins it in a task of its own, once the kind is drawn
// and measured; until then it is in All alone.
var welcome = []string{"signin", "form", "detail", "list", "figures"}

// kinds is built once, and the welcome's list checked against it. A mistake
// in the data stops the program at start.
var kinds = offered(build(drafts()), welcome)

// offered returns the kinds, after checking that each id of the list is one
// of theirs, once. It panics otherwise.
func offered(kinds []Kind, list []string) []Kind {
	seen := map[string]bool{}
	for _, id := range list {
		if seen[id] || !slices.ContainsFunc(kinds, func(k Kind) bool { return k.ID == id }) {
			panic(fmt.Sprintf("examples: the welcome's list names %q twice or as no kind", id))
		}
		seen[id] = true
	}
	return kinds
}

// build makes each draft's ways and checks the kinds. It panics on contents
// that fail their check, a state at a step the contents lack, data for a
// role that is no piece of the contents, a piece the contents use with no
// data (so nothing draws empty), a piece's data that fails pieces.Check, a
// starter the shape cannot take, an option that is not one, a way that fails
// its check, two ways of one kind that are the same arrangement, a room that
// is not one of the kind's ways, and a repeated kind or way id.
func build(drafts []draft) []Kind {
	var all []Kind
	kindIDs := map[string]bool{}
	for _, d := range drafts {
		k := d.kind
		fail := func(format string, args ...any) {
			panic(fmt.Sprintf("examples: kind %q: %s", k.ID, fmt.Sprintf(format, args...)))
		}
		if kindIDs[k.ID] {
			fail("the id is used twice")
		}
		kindIDs[k.ID] = true
		if err := k.Contents.Check(); err != nil {
			fail("contents: %v", err)
		}
		if !slices.ContainsFunc(k.Contents.Steps, func(s screen.Step) bool { return s.ID == k.State.Step }) {
			fail("the state's step %q is not a step of %s", k.State.Step, k.Contents.Screen)
		}
		shape := k.Contents.Shape()
		for _, role := range slices.Sorted(maps.Keys(k.State.Pieces)) {
			if !slices.Contains(screen.PieceRoles, screen.Role(role)) || !shape.Has(screen.Role(role)) {
				fail("the state has data for %s, which is no piece of the contents", role)
			}
		}
		for _, role := range screen.PieceRoles {
			if !shape.Has(role) {
				continue
			}
			data, ok := k.State.Pieces[string(role)]
			if !ok {
				fail("the contents use %s and the state has no data for it, so it would draw empty", role)
			}
			if err := pieces.Check(string(role), data); err != nil {
				fail("the data for %s: %v", role, err)
			}
		}
		wayIDs := map[string]bool{}
		arrangements := map[string]string{}
		for _, w := range d.ways {
			if wayIDs[w.id] {
				fail("way id %q is used twice", w.id)
			}
			wayIDs[w.id] = true
			a, err := w.arrangement(shape)
			if err != nil {
				fail("way %q: %v", w.id, err)
			}
			if other, ok := arrangements[a.ID()]; ok {
				fail("ways %q and %q are the same arrangement", other, w.id)
			}
			arrangements[a.ID()] = w.id
			k.Ways = append(k.Ways, Way{ID: w.id, Label: w.label, Arrangement: a})
		}
		if k.Room != "" && !wayIDs[k.Room] {
			fail("room %q is not one of its ways", k.Room)
		}
		all = append(all, k)
	}
	return all
}

// arrangement makes the way for the shape: its starter, with its options set,
// in normal form and checked.
func (w way) arrangement(shape screen.Shape) (screen.Arrangement, error) {
	starters := generate.Starters(shape)
	i := slices.IndexFunc(starters, func(m generate.Made) bool {
		return m.Origin.Choices["name"] == w.starter
	})
	if i < 0 {
		return screen.Arrangement{}, fmt.Errorf("no starter %q for this shape", w.starter)
	}
	a := starters[i].Arrangement
	for _, name := range slices.Sorted(maps.Keys(w.options)) {
		if !a.Options.Set(name, w.options[name]) {
			return screen.Arrangement{}, fmt.Errorf("option %q is not an option", name)
		}
	}
	a = screen.Normalize(a, shape)
	if err := screen.Check(a, shape); err != nil {
		return screen.Arrangement{}, err
	}
	return a, nil
}

// contents reads the example's contents from screens/<name>.json, or, for
// the sign-in, takes the instance's own. A file that does not parse or names
// another screen stops the program at start.
func contents(name string) screen.Contents {
	if name == "signin" {
		c, ok := identity.Screen("identity/sign-in")
		if !ok {
			panic("examples: no identity/sign-in")
		}
		return c
	}
	data, err := files.ReadFile("screens/" + name + ".json")
	if err != nil {
		panic(err)
	}
	c, err := screen.ParseContents(data)
	if err == nil && c.Screen != "example/"+name {
		err = fmt.Errorf("names screen %q", c.Screen)
	}
	if err != nil {
		panic(fmt.Sprintf("examples: screens/%s.json: %v", name, err))
	}
	return c
}

// sample reads a piece's sample data from samples/<name>.json, as the
// example's state hands it to the drawing; build checks it. A file that is
// missing stops the program at start.
func sample(name string) json.RawMessage {
	data, err := files.ReadFile("samples/" + name + ".json")
	if err != nil {
		panic(fmt.Sprintf("examples: samples/%s.json: %v", name, err))
	}
	return data
}

// All returns every kind, in order, each call a fresh copy. The gallery,
// the measurement and the browser tests' sample data take these.
func All() []Kind {
	all := make([]Kind, len(kinds))
	for i, k := range kinds {
		all[i] = k.clone()
	}
	return all
}

// Kinds returns the kinds the welcome offers: those of All whose id is in
// the welcome's list, in that list's order, each call a fresh copy. The
// welcome's document, the taste and the check-in take these.
func Kinds() []Kind {
	offered := inWelcome()
	for i, k := range offered {
		offered[i] = k.clone()
	}
	return offered
}

// inWelcome returns the kinds of the welcome's list, in its order, not
// copied.
func inWelcome() []Kind {
	var offered []Kind
	for _, id := range welcome {
		if i := slices.IndexFunc(kinds, func(k Kind) bool { return k.ID == id }); i >= 0 {
			offered = append(offered, kinds[i])
		}
	}
	return offered
}

// ByID returns the kind with the id, among all of them.
func ByID(id string) (Kind, bool) {
	for _, k := range kinds {
		if k.ID == id {
			return k.clone(), true
		}
	}
	return Kind{}, false
}

// Known returns the way ids of each kind the welcome offers, by kind id: the
// ways a taste may name.
func Known() map[string][]string {
	offered := inWelcome()
	known := make(map[string][]string, len(offered))
	for _, k := range offered {
		ids := make([]string, len(k.Ways))
		for i, w := range k.Ways {
			ids[i] = w.ID
		}
		known[k.ID] = ids
	}
	return known
}

// clone returns a copy of the kind that shares no map, slice or pointer with
// it.
func (k Kind) clone() Kind {
	k.Contents = k.Contents.Clone()
	s := &k.State
	s.Values = maps.Clone(s.Values)
	s.Facts = maps.Clone(s.Facts)
	if s.Options != nil {
		options := make(map[string][]Option, len(s.Options))
		for id, o := range s.Options {
			options[id] = slices.Clone(o)
		}
		s.Options = options
	}
	s.Items = slices.Clone(s.Items)
	for i := range s.Items {
		s.Items[i].Marks = slices.Clone(s.Items[i].Marks)
	}
	if s.Pieces != nil {
		data := make(map[string]json.RawMessage, len(s.Pieces))
		for role, raw := range s.Pieces {
			data[role] = slices.Clone(raw)
		}
		s.Pieces = data
	}
	k.Ways = slices.Clone(k.Ways)
	for i := range k.Ways {
		a := &k.Ways[i].Arrangement
		regions := make(map[screen.Region][]screen.Role, len(a.Regions))
		for r, roles := range a.Regions {
			regions[r] = slices.Clone(roles)
		}
		a.Regions = regions
	}
	return k
}

// EmailSignInWay generates the selected layout against the email form's
// own shape. Reusing the passkey arrangement would drop the email field.
func EmailSignInWay(id string, shape screen.Shape) (screen.Arrangement, bool) {
	if shape.Screen == "identity/email-sign-in" && shape.Has(screen.RoleFields) {
		for _, w := range signInWays() {
			if w.id == id {
				a, err := w.arrangement(shape)
				return a, err == nil
			}
		}
	}
	return screen.Arrangement{}, false
}
