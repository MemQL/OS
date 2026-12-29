package store

// ticks_test.go -- the shared look of the screens where places decide: whoever is ticked to
// change the look chooses it, and no title does.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/branding" // declares the permission for the look
	"github.com/MemQL/OS/interface/look"
)

// onTheTeam answers about each person's rights by their place and ticks, as the Engine does.
type onTheTeam struct {
	*memoryPeople
	stands map[string]auth.Standing
	unread error
}

func (p onTheTeam) OrganizationCapable(ctx context.Context, account, verb, resource string) bool {
	if p.unread != nil && strings.HasPrefix(resource, "app:branding") {
		auth.NoteReadFailure(ctx, p.unread)
		return false
	}
	return p.in(ctx, account) && p.stands[actorOf(ctx)].Holds(verb, resource)
}

func TestTheSharedLookGoesByThePermissionToChangeIt(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	stands := map[string]auth.Standing{
		owner:     {Place: auth.PlaceOwner},
		admin:     {Place: auth.PlaceManager},
		viewer:    {Place: auth.PlaceMember, Ticks: []string{"branding/see", "branding/change"}},
		plainUser: {Place: auth.PlaceMember, Ticks: []string{"branding/see"}},
		developer: {Place: auth.PlaceMember}, // holds no tick
	}
	for who, may := range map[string]bool{owner: true, admin: true, viewer: true, plainUser: false, developer: false} {
		f := newFixture(t)
		f.s.people = onTheTeam{memoryPeople: f.people, stands: stands}
		if got := f.must(who, opList, signIn(nil)).MayManage; got != may {
			t.Errorf("%s is told that they may change the screens: %v", who, got)
		}
		version := f.must(who, opList, signIn(nil)).Versions[1].ID
		calls := map[string]func() error{
			"makes versions": func() error { _, err := f.call(who, opGenerate, signIn(map[string]any{"count": 1})); return err },
			"chooses the version that everybody sees": func() error {
				_, err := f.call(who, opSelect, signIn(map[string]any{"versionId": version}))
				return err
			},
			"sets the look": func() error {
				_, err := f.appearance(who, opAppearanceSet, self(map[string]any{"look": look.Looks()[1].ID, "draw": "plain"}))
				return err
			},
		}
		for what, call := range calls {
			before := len(f.rows.seen())
			err := call()
			if may && (err != nil || len(f.rows.seen()) == before) {
				t.Errorf("%s %s: %v", who, what, err)
			}
			if !may && (!errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), `"Change the look"`) || len(f.rows.seen()) != before) {
				t.Errorf("%s %s: %v", who, what, err)
			}
		}
		for _, w := range f.rows.seen() {
			if by := w.args["madeBy"]; w.mutation == saveVersion && by != who {
				t.Errorf("the version that %s made is on record for %v", who, by)
			}
		}
		// One's own look takes no permission.
		if _, err := f.call(who, opOwnChoiceSet, signIn(map[string]any{"versionId": version})); err != nil {
			t.Errorf("%s chooses for themselves: %v", who, err)
		}
		// A read that failed is no refusal, and nothing is written.
		before, broken := len(f.rows.seen()), errors.New("the ticks cannot be read")
		f.s.people = onTheTeam{memoryPeople: f.people, stands: stands, unread: broken}
		for what, call := range calls {
			if err := call(); !errors.Is(err, broken) || errors.Is(err, memql.ErrCapabilityNotHeld) || len(f.rows.seen()) != before {
				t.Errorf("%s %s with the ticks unread: %v", who, what, err)
			}
		}
	}
}

// ownVotes answers with votes as the Engine does where places decide: each person gets their own.
type ownVotes struct{ *memoryRows }

func (r ownVotes) read(ctx context.Context, query string, args map[string]any, cursor string) ([]map[string]any, string, error) {
	rows, next, err := r.memoryRows.read(ctx, query, args, cursor)
	if by := actorOf(ctx); query == votesQuery && by != instanceActor {
		rows = slices.DeleteFunc(rows, func(row map[string]any) bool { return text(row, "voterId") != by })
	}
	return rows, next, err
}

func TestTheVotesOfEverybodyAreCounted(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	f := newFixture(t)
	f.s.rows = ownVotes{f.rows}
	version := f.must(viewer, opList, signIn(nil)).Versions[1].ID
	f.must(viewer, opVote, signIn(map[string]any{"versionId": version, "value": "like"}))
	f.must(plainUser, opVote, signIn(map[string]any{"versionId": version, "value": "dislike"}))
	for _, v := range f.must(plainUser, opList, signIn(nil)).Versions {
		if v.ID == version && (v.Likes != 1 || v.Dislikes != 1 || v.Mine != "dislike") {
			t.Errorf("somebody is told of %d likes and %d dislikes, their own %q", v.Likes, v.Dislikes, v.Mine)
		}
	}
}
