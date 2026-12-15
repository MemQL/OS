package store

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

// signInScreen is the screen a way of the sign-in example applies to.
const signInScreen = "identity/sign-in"

// wear is the look a browser asks screens before sign-in to wear: a look's
// id, a kit's id, a room and a way of the sign-in example. An empty value is
// not given.
type wear struct{ look, kit, density, way string }

// welcomeParts is the part of the welcome that depends on the code alone,
// made the first time it is asked for.
var welcomeParts = sync.OnceValue(func() view.WelcomeBase {
	return view.WelcomeParts(look.Looks(), examples.Kinds())
})

// document is a JSON document as it is answered: its bytes, and gzipped
// when made ahead (nil otherwise).
type document struct{ json, gz []byte }

// PublicWelcome is the welcome's document for the primary account: the kits
// it offers, every look and the examples, as JSON and gzipped. It needs no
// session. It is kept beside the list of kits it was made from, for as long
// as that list is kept and no longer: a list from a failed read is never
// kept, nor is a document made from it.
func (s *service) PublicWelcome(ctx context.Context) (document, error) {
	kits := s.kitsOf(ctx, primaryAccount)
	s.kits.mu.Lock()
	kept, ok := s.kits.byID[primaryAccount]
	s.kits.mu.Unlock()
	keeping := ok && sameList(kept.list, kits)
	if keeping && kept.welcome != nil {
		return *kept.welcome, nil
	}
	offered := make([]view.OfferedKit, len(kits))
	for i, k := range kits {
		offered[i] = view.OfferedKit{ID: k.id, Brand: k.brand, Kit: k.kit}
	}
	body, err := json.Marshal(welcomeParts().With(offered))
	if err != nil {
		return document{}, err
	}
	d := document{json: body}
	if len(body) >= smallest {
		d.gz = compress(body)
	}
	if keeping {
		s.kits.mu.Lock()
		if k, ok := s.kits.byID[primaryAccount]; ok && sameList(k.list, kits) {
			k.welcome = &d
			s.kits.byID[primaryAccount] = k
		}
		s.kits.mu.Unlock()
	}
	return d, nil
}

// sameList says whether two lists are one answer of kitsOf: the same kept
// list, not merely equal ones.
func sameList(a, b []wornKit) bool {
	return len(a) > 0 && len(a) == len(b) && &a[0] == &b[0]
}

// PublicViewIn is PublicView in the look a browser asks for. Each value is
// held to its list: a look of the instance, a kit the primary account
// offers, a room, a way of the sign-in example. A value not on its list is
// left out, as if not given, so an old entry in a browser never breaks sign-in.
// The way applies to the sign-in screen only, and only when it passes the
// screen's check. With nothing left, the view is PublicView's.
func (s *service) PublicViewIn(ctx context.Context, name string, w wear) (view.View, error) {
	entry, ok := s.screens(name)
	if !ok || !entry.Contents.BeforeSignIn {
		return view.View{}, ErrNotPublic
	}
	kits := s.kitsOf(ctx, primaryAccount)
	w = onTheirLists(kits, name, w)
	v, err := s.view(ctx, primaryAccount, entry, w.look, kits)
	if err != nil || (w.kit == "" && w.density == "" && w.way == "") {
		return v, err
	}
	l, ok := look.ByID(v.Look.ID)
	if !ok {
		return v, nil
	}
	a := v.Arrangement
	if way, ok := wayOfSignIn(w.way); ok && screen.Check(way, entry.Contents.Shape()) == nil {
		a = way
	}
	density := v.Density
	if w.density != "" {
		density = w.density
	}
	brand, kit := pick(kits, w.kit)
	return view.Assemble(v.Contents, a, l, density, brand, kit, v.Draw, "")
}

// onTheirLists keeps of w the values on their lists, for the screen name and the
// account's kits.
func onTheirLists(kits []wornKit, name string, w wear) wear {
	if _, ok := look.ByID(w.look); !ok {
		w.look = ""
	}
	if !slices.ContainsFunc(kits, func(k wornKit) bool { return k.id == w.kit }) {
		w.kit = ""
	}
	if !slices.Contains(view.Densities, w.density) {
		w.density = ""
	}
	if _, ok := wayOfSignIn(w.way); !ok || name != signInScreen {
		w.way = ""
	}
	return w
}

// wayOfSignIn is the arrangement of the sign-in example's way with the id.
func wayOfSignIn(id string) (screen.Arrangement, bool) {
	kind, ok := examples.ByID(signInKind)
	if !ok {
		return screen.Arrangement{}, false
	}
	for _, w := range kind.Ways {
		if w.ID == id {
			return w.Arrangement, true
		}
	}
	return screen.Arrangement{}, false
}
