package view

import (
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
)

// OfferedKit is a kit people of an account may wear, as the welcome offers
// it: its id, the brand a screen shows in it and its colours.
type OfferedKit struct {
	ID    string
	Brand Brand
	Kit   look.Kit
}

// Welcome is what a first visit picks a look from, before sign-in: the
// brand's kits, every look, the colours of every kit in every look, and the
// example screens. It holds nothing of an account but the brand's public
// part and, when given, the look, kit and room a person with none of their
// own gets, which the sign-in screen is drawn in already. Its form is
// WelcomeDoc in the page's src/welcome/types.ts.
type Welcome struct {
	Format  int                           `json:"format"` // 1
	Brand   string                        `json:"brand"`  // the name of the first kit
	Kits    []WelcomeKit                  `json:"kits"`   // the default first
	Looks   []WelcomeLook                 `json:"looks"`  // in order
	Colours map[string]map[string]Colours `json:"colours"`
	Kinds   []WelcomeKind                 `json:"kinds"` // in order
	Draw    string                        `json:"draw"`  // "plain"
	// Account is the account's look, kit and room: what a visit draws a
	// part it did not ask in. Left out when they cannot be read.
	Account *WelcomeAccount `json:"account,omitempty"`
}

// WelcomeAccount is the look, kit and room of an account, as a person with
// none of their own wears them.
type WelcomeAccount struct {
	Look    string `json:"look"`
	Kit     string `json:"kit"`
	Density string `json:"density"`
}

// WelcomeKit is one kit the welcome offers, with its marks as a view's
// brand has them.
type WelcomeKit struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Label    string `json:"label"`
	Mark     string `json:"mark,omitempty"`
	MarkDark string `json:"markDark,omitempty"`
}

// WelcomeLook is one look the welcome offers.
type WelcomeLook struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Label  string     `json:"label"`
	Family string     `json:"family"`
	Values LookValues `json:"values"`
}

// WelcomeKind is one kind of example screen, each way with its traits.
type WelcomeKind struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Group    string          `json:"group"`
	Contents screen.Contents `json:"contents"`
	State    examples.State  `json:"state"`
	Ways     []WelcomeWay    `json:"ways"`
	Room     string          `json:"room,omitempty"`
}

// WelcomeWay is one way of a kind, with its traits (taste.Traits).
type WelcomeWay struct {
	ID          string             `json:"id"`
	Label       string             `json:"label"`
	Arrangement screen.Arrangement `json:"arrangement"`
	Traits      []string           `json:"traits"`
}

// WelcomeBase is the part of the welcome that depends on the code alone: the
// looks and the kinds. It is made once and worn with an account's kits.
type WelcomeBase struct {
	looks  []look.Look
	values []WelcomeLook
	kinds  []WelcomeKind
}

// NewWelcome is the welcome's document for the kits, the default first, the
// looks and the kinds, in their orders. A kit whose id came before is left
// out.
func NewWelcome(kits []OfferedKit, looks []look.Look, kinds []examples.Kind) Welcome {
	return WelcomeParts(looks, kinds).With(kits)
}

// WelcomeParts makes the part of the welcome that depends on the looks and
// the kinds alone.
func WelcomeParts(looks []look.Look, kinds []examples.Kind) WelcomeBase {
	b := WelcomeBase{looks: looks, values: make([]WelcomeLook, len(looks)), kinds: make([]WelcomeKind, len(kinds))}
	for i, l := range looks {
		b.values[i] = WelcomeLook{ID: l.ID, Name: l.Name, Label: l.Label, Family: l.Family, Values: Values(l)}
	}
	for i, k := range kinds {
		ways := make([]WelcomeWay, len(k.Ways))
		for j, w := range k.Ways {
			ways[j] = WelcomeWay{ID: w.ID, Label: w.Label, Arrangement: w.Arrangement, Traits: taste.Traits(w.Arrangement)}
		}
		b.kinds[i] = WelcomeKind{ID: k.ID, Name: k.Name, Group: k.Group, Contents: k.Contents, State: k.State, Ways: ways, Room: k.Room}
	}
	return b
}

// With is the welcome's document for the kits, the default first: the kits
// and every look's colours in each, worked out as a view's are (look.Derive).
// The document shares the base's looks and kinds: it is to be written, not
// changed.
func (b WelcomeBase) With(kits []OfferedKit) Welcome {
	w := Welcome{Format: Format, Looks: b.values, Kinds: b.kinds, Draw: "plain", Colours: make(map[string]map[string]Colours, len(b.looks))}
	var offered []OfferedKit
	seen := map[string]bool{}
	for _, k := range kits {
		if seen[k.ID] {
			continue
		}
		seen[k.ID] = true
		offered = append(offered, k)
		w.Kits = append(w.Kits, WelcomeKit{ID: k.ID, Name: k.Brand.Name, Label: k.Brand.Label, Mark: k.Brand.Mark, MarkDark: k.Brand.MarkDark})
	}
	if len(offered) > 0 {
		w.Brand = offered[0].Brand.Name
	}
	for _, l := range b.looks {
		byKit := make(map[string]Colours, len(offered))
		for _, k := range offered {
			byKit[k.ID] = Colours{Light: look.Derive(l, k.Kit.Light, false), Dark: look.Derive(l, k.Kit.Dark, true)}
		}
		w.Colours[l.ID] = byKit
	}
	return w
}
