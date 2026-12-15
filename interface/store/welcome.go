package store

import (
	"context"
	"slices"
	"sync"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

// signInScreen is the screen a way of the sign-in example applies to.
const signInScreen = "identity/sign-in"

// signInKind is the kind of example whose ways the sign-in screen may wear.
const signInKind = "signin"

// wear is the look a browser asks screens before sign-in to wear: a look's
// id, a kit's id, a room and a way of the sign-in example. An empty value is
// not given.
type wear struct{ look, kit, density, way string }

// welcomeParts is the part of the welcome that depends on the code alone,
// made the first time it is asked for.
var welcomeParts = sync.OnceValue(func() view.WelcomeBase {
	return view.WelcomeParts(look.Looks(), examples.Kinds())
})

// PublicWelcome is the welcome's document for the primary account: the kits
// it offers, every look and the examples. It needs no session.
func (s *service) PublicWelcome(ctx context.Context) view.Welcome {
	kits := s.kitsOf(ctx, primaryAccount)
	offered := make([]view.OfferedKit, len(kits))
	for i, k := range kits {
		offered[i] = view.OfferedKit{ID: k.id, Brand: k.brand, Kit: k.kit}
	}
	return welcomeParts().With(offered)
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
	w = s.known(ctx, name, w)
	v, err := s.view(ctx, primaryAccount, entry, w.look)
	if err != nil || (w.kit == "" && w.density == "" && w.way == "") {
		return v, err
	}
	l, ok := look.ByID(v.Look.ID)
	if !ok {
		return v, nil
	}
	a := v.Arrangement
	if way, ok := signInWay(w.way); ok && screen.Check(way, entry.Contents.Shape()) == nil {
		a = way
	}
	density := v.Density
	if w.density != "" {
		density = w.density
	}
	brand, kit := s.brandOf(ctx, primaryAccount, w.kit)
	return view.Assemble(v.Contents, a, l, density, brand, kit, v.Draw)
}

// known keeps of w the values on their lists, for the screen name.
func (s *service) known(ctx context.Context, name string, w wear) wear {
	if _, ok := look.ByID(w.look); !ok {
		w.look = ""
	}
	if !slices.ContainsFunc(s.kitsOf(ctx, primaryAccount), func(k wornKit) bool { return k.id == w.kit }) {
		w.kit = ""
	}
	if !slices.Contains(view.Densities, w.density) {
		w.density = ""
	}
	if _, ok := signInWay(w.way); !ok || name != signInScreen {
		w.way = ""
	}
	return w
}

// signInWay is the arrangement of the sign-in example's way with the id.
func signInWay(id string) (screen.Arrangement, bool) {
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
