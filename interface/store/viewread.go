package store

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/view"
)

// ErrNotPublic is returned for a screen that is not shown before sign-in.
var ErrNotPublic = errors.New("not a screen shown before sign-in")

// PublicView returns the view of a screen shown before sign-in, for the
// primary account. It needs no session.
func (s *service) PublicView(ctx context.Context, name string) (view.View, error) {
	entry, ok := s.screen(name)
	if !ok || !entry.Contents.BeforeSignIn {
		return view.View{}, ErrNotPublic
	}
	return s.view(ctx, primaryAccount, entry, "", s.kitsOf(ctx, primaryAccount))
}

// viewRead is the view of a screen for a member of the account, as their own
// look has it, with the look the call names, which is not saved.
func (s *service) viewRead(ctx context.Context, args map[string]any) (view.View, error) {
	account, err := fullAccount(text(args, "accountId"))
	if err != nil {
		return view.View{}, err
	}
	entry, ok := s.screen(text(args, "screen"))
	if !ok {
		return view.View{}, invalid("a screen of the catalogue, such as identity/sign-in")
	}
	// The membership read is the only read that can turn into an error: it
	// is about the person. The view is built on a fresh read without the
	// holder of read failures, and what it cannot read falls back, as a
	// visitor's does.
	_, _, c, err := s.enter(ctx, account)
	if err != nil {
		return view.View{}, err
	}
	lookID, isText := args["look"].(string)
	if args["look"] != nil && !isText {
		return view.View{}, invalid("a look of the instance, such as quiet")
	}
	if _, known := look.ByID(lookID); lookID != "" && !known {
		return view.View{}, invalid("a look of the instance, such as quiet")
	}
	return s.personView(memql.ContextWithFreshRead(ctx), c, entry, lookID)
}

// view puts a screen together for an account: the version a visitor sees,
// the account's look or the one named, its room, its brand and its way to
// draw. What cannot be read falls back: the first starter, the first look,
// the room normal, plain, the neutral brand. account is in full form; who
// may see it is checked before. kits are the account's, read by the caller.
func (s *service) view(ctx context.Context, account string, entry catalogue.Entry, lookID string, kits []wornKit) (view.View, error) {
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
	brand, kit := pick(kits, "")
	return view.Assemble(entry.Contents, shown, l, st.density, brand, kit, st.draw, "")
}

// shown is the arrangement a visitor sees: the choice, when it is a starter
// of the shape or a stored version that passes its checks; else the first
// starter.
func (s *service) shown(ctx context.Context, account string, shape screen.Shape) (screen.Arrangement, error) {
	starters := generate.Starters(shape)
	if len(starters) == 0 {
		return screen.Arrangement{}, errors.New("interface store: the screen " + shape.Screen + " has no starter")
	}
	choice, err := s.readChoice(ctx, account, shape.Screen)
	if err != nil {
		return starters[0].Arrangement, nil
	}
	if a, ok := s.versionOf(ctx, account, shape, text(choice, "versionId")); ok {
		return a, nil
	}
	return starters[0].Arrangement, nil
}

// screen is a screen of the catalogue in the words of this instance.
func (s *service) screen(name string) (catalogue.Entry, bool) {
	entry, ok := s.screens(name)
	entry.Contents = identity.AsHere(entry.Contents)
	return entry, ok
}
