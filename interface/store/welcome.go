package store

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

const signInScreen = "identity/sign-in"
const emailSignInScreen = "identity/email-sign-in"

// wear is the look a browser asks screens before sign-in to wear: a look's
// id, a kit's id, a room and a way of the sign-in example. An empty value is
// not given.
type wear struct{ look, kit, density, way string }

// welcomeParts is the part of the welcome that depends on the code alone,
// made the first time it is asked for.
var welcomeParts = sync.OnceValue(func() view.WelcomeBase {
	return view.WelcomeParts(look.Looks(), examples.Kinds())
})

// document is a JSON document as it is answered: its bytes, and, when it
// is the welcome kept with its kits, where its gzipped form is kept.
type document struct {
	json []byte
	kept *keptWelcome
}

// zipped is the document gzipped: made once and kept when the document is
// kept, made for this answer otherwise.
func (d document) zipped() []byte {
	if d.kept == nil {
		return compress(d.json)
	}
	d.kept.gzOnce.Do(func() {
		gz := compress(d.kept.json)
		d.kept.gz.Store(&gz)
	})
	return *d.kept.gz.Load()
}

// zippedLength is the length of the gzipped form, when it was made already.
func (d document) zippedLength() (int, bool) {
	if d.kept == nil {
		return 0, false
	}
	gz := d.kept.gz.Load()
	if gz == nil {
		return 0, false
	}
	return len(*gz), true
}

// keptWelcome is the welcome's document kept beside the list of kits it is
// made from: made once, by the first ask, while the others wait; gzipped
// once, by the first answer that sends it gzipped.
type keptWelcome struct {
	once   sync.Once
	json   []byte
	err    error
	gzOnce sync.Once
	gz     atomic.Pointer[[]byte]
}

// welcomeBuilds counts the welcome's documents made, for the tests.
var welcomeBuilds atomic.Int64

// PublicWelcome is the welcome's document for the primary account: the kits
// it offers, every look, the examples, and its own look, kit and room. It
// needs no session. It is kept
// beside the list of kits it was made from, for as long as that list is kept
// and no longer: the answer of a failed read is never kept with a document.
func (s *service) PublicWelcome(ctx context.Context) (document, error) {
	kits := s.kitsOf(ctx, primaryAccount)
	s.kits.mu.Lock()
	entry, ok := s.kits.byID[primaryAccount]
	s.kits.mu.Unlock()
	if !ok || entry.welcome == nil || !sameList(entry.list, kits) {
		body, err := s.welcomeOf(ctx, kits)
		return document{json: body}, err
	}
	k := entry.welcome
	k.once.Do(func() { k.json, k.err = s.welcomeOf(ctx, kits) })
	if k.err != nil {
		return document{}, k.err
	}
	return document{json: k.json, kept: k}, nil
}

// welcomeOf is the welcome's document for the kits, as JSON, with the
// primary account's look, kit and room: its look and room as they stand,
// and its default kit. When its look cannot be read they are left out, and
// the welcome draws as it did before it was given them. The document is
// kept with the list of kits, so a change of the account's look reaches it
// when the list is read again.
func (s *service) welcomeOf(ctx context.Context, kits []wornKit) ([]byte, error) {
	welcomeBuilds.Add(1)
	offered := make([]view.OfferedKit, len(kits))
	for i, k := range kits {
		offered[i] = view.OfferedKit{ID: k.id, Brand: k.brand, Kit: k.kit}
	}
	w := welcomeParts().With(offered)
	if st, err := s.readAppearance(ctx, primaryAccount); err == nil && len(w.Kits) > 0 {
		w.Account = &view.WelcomeAccount{Look: st.look, Kit: w.Kits[0].ID, Density: st.density}
	}
	return json.Marshal(w)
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
// The way applies to either sign-in screen, and only when it passes the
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
	if name == emailSignInScreen && w.way != "" {
		if way, ok := examples.EmailSignInWay(w.way, entry.Contents.Shape()); ok {
			a = way
		}
	} else if way, ok := wayOfSignIn(w.way); ok && screen.Check(way, entry.Contents.Shape()) == nil {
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
	if _, ok := wayOfSignIn(w.way); !ok || (name != signInScreen && name != emailSignInScreen) {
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
