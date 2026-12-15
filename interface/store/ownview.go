package store

import (
	"context"
	"errors"
	"slices"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
	"github.com/MemQL/OS/interface/view"
)

// personView puts a screen together for a member of the account, as their
// own look has it: the look named, which is not saved, else theirs; their
// kit, room and mode; and the arrangement arrangementFor gives. What cannot
// be read falls back, as a visitor's view does. It writes nothing.
func (s *service) personView(ctx context.Context, c caller, entry catalogue.Entry, lookID string) (view.View, error) {
	st, _ := s.readAppearance(ctx, c.account)
	p, _ := s.readPreference(ctx, c.account, c.user)
	e := effectiveOf(st, s.kitsOf(ctx, c.account), p)
	if lookID == "" {
		lookID = e.Look
	}
	l, ok := look.ByID(lookID)
	if !ok {
		return view.View{}, errors.New("interface store: no look " + lookID)
	}
	a, err := s.arrangementFor(ctx, c, entry.Contents.Shape(), p.taste)
	if err != nil {
		return view.View{}, err
	}
	brand, kit := s.brandOf(ctx, c.account, e.Kit)
	return view.Assemble(entry.Contents, a, l, e.Density, brand, kit, st.draw, e.Mode)
}

// arrangementFor is the arrangement a person sees, the first that applies:
//  1. their own choice, when it is a starter or a stored version that passes
//     its checks;
//  2. with a taste that says something about layout: the best scored of the
//     starters and the account's choice, leaving out what the person
//     disliked; a tie goes to the account's choice when it is among the best,
//     else to the starter listed first;
//  3. the account's choice;
//  4. the first starter.
//
// The starters are made once and the account's choice read once. A dislike
// is read only for the version about to be shown: when it is disliked, it
// is left out and the next best taken.
func (s *service) arrangementFor(ctx context.Context, c caller, shape screen.Shape, t taste.Taste) (screen.Arrangement, error) {
	made := generate.Starters(shape)
	if len(made) == 0 {
		return screen.Arrangement{}, errors.New("interface store: the screen " + shape.Screen + " has no starter")
	}
	if own, err := s.readOwnChoice(ctx, c, shape.Screen); err == nil && text(own, "shape") == shape.Hash {
		if a, ok := s.versionAmong(ctx, c.account, shape, made, text(own, "versionId")); ok {
			return a, nil
		}
	}
	var chosen screen.Arrangement
	hasChoice := false
	if choice, err := s.readChoice(ctx, c.account, shape.Screen); err == nil {
		chosen, hasChoice = s.versionAmong(ctx, c.account, shape, made, text(choice, "versionId"))
	}
	if !t.Empty() {
		candidates := make([]screen.Arrangement, 0, len(made)+1)
		for _, m := range made {
			candidates = append(candidates, m.Arrangement)
		}
		prefer := ""
		if hasChoice {
			prefer = chosen.ID()
			if !slices.ContainsFunc(made, func(m generate.Made) bool { return m.ID == prefer }) {
				candidates = append(candidates, chosen)
			}
		}
		avoid := map[string]bool{}
		for {
			best, ok := taste.Best(t, candidates, avoid, prefer)
			if !ok {
				break
			}
			if !s.disliked(ctx, c, shape.Screen, best.ID()) {
				return best, nil
			}
			avoid[best.ID()] = true
		}
	}
	if hasChoice {
		return chosen, nil
	}
	return made[0].Arrangement, nil
}

// versionOf is the version of the screen with the id: a starter of the
// shape, or a stored version of the account that passes its checks.
func (s *service) versionOf(ctx context.Context, account string, shape screen.Shape, versionID string) (screen.Arrangement, bool) {
	return s.versionAmong(ctx, account, shape, generate.Starters(shape), versionID)
}

// versionAmong is versionOf with the shape's starters already made.
func (s *service) versionAmong(ctx context.Context, account string, shape screen.Shape, starters []generate.Made, versionID string) (screen.Arrangement, bool) {
	if !versionIDForm.MatchString(versionID) {
		return screen.Arrangement{}, false
	}
	for _, m := range starters {
		if m.ID == versionID {
			return m.Arrangement, true
		}
	}
	if s.reader == nil {
		return screen.Arrangement{}, false
	}
	id := versionRowID(account, shape.Screen, versionID)
	row, found, err := s.reader.Get(ctx, versionConcept, id)
	if err != nil || !found || row.ID != id || text(row.Fields, "accountId") != account ||
		text(row.Fields, "screen") != shape.Screen || text(row.Fields, "shape") != shape.Hash {
		return screen.Arrangement{}, false
	}
	if a, ok := storedArrangement(row.Fields, shape); ok && a.ID() == versionID {
		return a, true
	}
	return screen.Arrangement{}, false
}

// readOwnChoice reads the person's own choice of the screen by its id, as
// the instance. A row of another account, person or screen is none.
func (s *service) readOwnChoice(ctx context.Context, c caller, name string) (map[string]any, error) {
	if s.reader == nil {
		return nil, errors.New("interface store: no reader on this node")
	}
	id := ownChoiceRowID(c.account, c.user, name)
	row, found, err := s.reader.Get(ctx, ownChoiceConcept, id)
	if err != nil || !found || row.ID != id {
		return nil, err
	}
	if text(row.Fields, "accountId") != c.account || text(row.Fields, "personId") != c.user || text(row.Fields, "screen") != name {
		return nil, nil
	}
	return row.Fields, nil
}

// disliked reports whether the person's own vote on the version is a
// dislike.
func (s *service) disliked(ctx context.Context, c caller, name, versionID string) bool {
	if s.reader == nil {
		return false
	}
	id := voteRowID(c.account, name, versionID, c.user)
	row, found, err := s.reader.Get(ctx, voteConcept, id)
	return err == nil && found && row.ID == id && text(row.Fields, "accountId") == c.account &&
		text(row.Fields, "screen") == name && text(row.Fields, "versionId") == versionID && text(row.Fields, "value") == "dislike"
}

// chooseOwn keeps the caller's own choice of a version of the screen.
func (s *service) chooseOwn(ctx context.Context, c caller, st *state, versionID string) error {
	if !st.has(versionID) {
		return invalid("a version of this screen")
	}
	if err := s.writeOwnChoice(ctx, c, st, versionID); err != nil {
		return err
	}
	st.mine = versionID
	return nil
}

// clearOwn empties the caller's own choice of the screen, when there is one.
func (s *service) clearOwn(ctx context.Context, c caller, st *state) error {
	if st.ownErr != nil {
		return st.ownErr
	}
	if text(st.own, "versionId") == "" {
		return nil
	}
	if err := s.writeOwnChoice(ctx, c, st, ""); err != nil {
		return err
	}
	st.own, st.mine = nil, ""
	return nil
}

// writeOwnChoice writes the caller's own choice of the screen. A set and a
// clear of one screen at once are last write wins: one value replaces the
// other whole, so nothing is half kept.
func (s *service) writeOwnChoice(ctx context.Context, c caller, st *state, versionID string) error {
	return write(ctx, s.rows, saveOwnChoice, map[string]any{
		"recordId": ownChoiceRowID(c.account, c.user, st.shape.Screen), "accountId": c.account, "personId": c.user,
		"screen": st.shape.Screen, "shape": st.shape.Hash, "versionId": versionID, "chosenAt": s.stamp(),
	})
}
