package store

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

// ErrNotPublic is returned for a screen that is not shown before sign-in.
var ErrNotPublic = errors.New("not a screen shown before sign-in")

// PublicView returns the view of a screen shown before sign-in, for the
// primary account. It needs no session.
func (s *service) PublicView(ctx context.Context, name string) (view.View, error) {
	entry, ok := s.screens(name)
	if !ok || !entry.Contents.BeforeSignIn {
		return view.View{}, ErrNotPublic
	}
	return s.view(ctx, primaryAccount, entry, "")
}

// viewRead is the view of a screen for a member of the account, with the
// account's look or the one the call names, which is not saved.
func (s *service) viewRead(ctx context.Context, args map[string]any) (view.View, error) {
	account, err := fullAccount(text(args, "accountId"))
	if err != nil {
		return view.View{}, err
	}
	entry, ok := s.screens(text(args, "screen"))
	if !ok {
		return view.View{}, invalid("a screen of the catalogue, such as identity/sign-in")
	}
	// The membership read is the only read that can turn into an error: it
	// is about the person. The view is built on a fresh read without the
	// holder of read failures, and what it cannot read falls back, as a
	// visitor's does.
	if _, _, _, err := s.enter(ctx, account); err != nil {
		return view.View{}, err
	}
	lookID, isText := args["look"].(string)
	if args["look"] != nil && !isText {
		return view.View{}, invalid("a look of the instance, such as quiet")
	}
	if _, known := look.ByID(lookID); lookID != "" && !known {
		return view.View{}, invalid("a look of the instance, such as quiet")
	}
	return s.view(memql.ContextWithFreshRead(ctx), account, entry, lookID)
}

// view puts a screen together for an account: the version a visitor sees,
// the account's look or the one named, its room, its brand and its way to
// draw. What cannot be read falls back: the first starter, the first look,
// the room normal, plain, the neutral brand. account is in full form; who
// may see it is checked before.
func (s *service) view(ctx context.Context, account string, entry catalogue.Entry, lookID string) (view.View, error) {
	shape := entry.Contents.Shape()
	st, _ := s.readAppearance(ctx, account)
	if lookID == "" {
		lookID = st.look
	}
	l, ok := look.ByID(lookID)
	if !ok {
		return view.View{}, errors.New("interface store: no look " + lookID)
	}
	shown, err := s.shown(ctx, account, shape)
	if err != nil {
		return view.View{}, err
	}
	brand, kit := s.brandOf(ctx, account, "")
	return view.Assemble(entry.Contents, shown, l, st.density, brand, kit, st.draw)
}

// shown is the arrangement a visitor sees: the choice, when it is a starter
// of the shape or a stored version that passes its checks; else the first
// starter.
func (s *service) shown(ctx context.Context, account string, shape screen.Shape) (screen.Arrangement, error) {
	starters := generate.Starters(shape)
	if len(starters) == 0 {
		return screen.Arrangement{}, errors.New("interface store: the screen " + shape.Screen + " has no starter")
	}
	first := starters[0].Arrangement
	choice, err := s.readChoice(ctx, account, shape.Screen)
	chosen := text(choice, "versionId")
	if err != nil || !versionIDForm.MatchString(chosen) {
		return first, nil
	}
	for _, m := range starters {
		if m.ID == chosen {
			return m.Arrangement, nil
		}
	}
	id := versionRowID(account, shape.Screen, chosen)
	row, found, err := s.reader.Get(ctx, versionConcept, id)
	if err != nil || !found || row.ID != id || text(row.Fields, "accountId") != account ||
		text(row.Fields, "screen") != shape.Screen || text(row.Fields, "shape") != shape.Hash {
		return first, nil
	}
	if a, ok := storedArrangement(row.Fields, shape); ok && a.ID() == chosen {
		return a, nil
	}
	return first, nil
}
