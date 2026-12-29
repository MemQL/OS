package store

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func self(extra map[string]any) map[string]any {
	args := map[string]any{"accountId": "self"}
	for k, v := range extra {
		args[k] = v
	}
	return args
}

func (f *fixture) appearance(user, op string, args map[string]any) (appearance, error) {
	f.t.Helper()
	return f.s.appearance(as(user), op, args)
}

func (f *fixture) mustAppearance(user, op string, args map[string]any) appearance {
	f.t.Helper()
	a, err := f.appearance(user, op, args)
	if err != nil {
		f.t.Fatalf("%s as %s: %v", op, user, err)
	}
	return a
}

func TestAppearanceDefaults(t *testing.T) { discoverytest.BothWays(t, testAppearanceDefaults) }

func testAppearanceDefaults(t *testing.T) {
	f := newFixture(t)
	for _, who := range []string{owner, developer, admin, plainUser, viewer} {
		a := f.mustAppearance(who, opAppearanceRead, self(nil))
		if a.AccountID != primaryAccount || a.Look != "quiet" || a.Draw != "plain" || a.Density != "normal" {
			t.Errorf("%s: %+v", who, a)
		}
		if !slices.Equal(a.Looks, []string{"quiet", "tidy", "square", "grouped", "paper", "tonal", "soft", "glass", "bold", "playful", "raised", "swiss", "terminal", "editorial", "blueprint", "sketch", "classic"}) || !slices.Equal(a.Draws, []string{"plain"}) {
			t.Errorf("%s: looks %v draws %v", who, a.Looks, a.Draws)
		}
		if want := who == owner || who == developer; a.MayManage != want {
			t.Errorf("%s: mayManage %t", who, a.MayManage)
		}
	}
	if f.rows.count(appearanceConcept) != 0 {
		t.Error("a read wrote a row")
	}
}

func TestAppearanceSet(t *testing.T) {
	discoverytest.BothWays(t, testAppearanceSet)
}

func testAppearanceSet(t *testing.T) {
	f := newFixture(t)
	a := f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
	if a.Look != "paper" || a.Draw != "plain" || !a.MayManage {
		t.Errorf("the owner's set answers %+v", a)
	}
	if got := f.mustAppearance(viewer, opAppearanceRead, self(nil)); got.Look != "paper" || got.Draw != "plain" {
		t.Errorf("read back: %+v", got)
	}
	a = f.mustAppearance(developer, opAppearanceSet, self(map[string]any{"accountId": "v1:accounts:account:self", "look": "quiet", "draw": "plain"}))
	if a.Look != "quiet" {
		t.Errorf("the developer's set answers %+v", a)
	}
	row := f.rows.get(appearanceConcept, appearanceRowID(primaryAccount))
	if text(row, "look") != "quiet" || text(row, "draw") != "plain" || text(row, "firstSetBy") != owner || text(row, "setBy") != developer ||
		text(row, "setAt") != "2026-12-14T12:00:00Z" || text(row, "accountId") != primaryAccount {
		t.Errorf("the row: %v", row)
	}
	if f.rows.count(appearanceConcept) != 1 {
		t.Errorf("%d appearance rows, want 1", f.rows.count(appearanceConcept))
	}
	for _, w := range f.rows.seen() {
		if w.actor != "system:app:interface" || !w.internal || w.mutation != saveAppearance {
			t.Errorf("written by %q, internal %t, through %s", w.actor, w.internal, w.mutation)
		}
	}

	before := len(f.rows.seen())
	refused, says := []string{admin, plainUser, viewer}, "only an owner or a developer"
	if auth.PlacesDecide() { // where an Admin is a Manager, and may
		refused, says = refused[1:], "this takes the permission"
	}
	for _, who := range refused {
		// A person who may not manage is told so before any complaint about a look.
		for _, look := range []string{"paper", "loud"} {
			_, err := f.appearance(who, opAppearanceSet, self(map[string]any{"look": look, "draw": "plain"}))
			if !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), says) {
				t.Errorf("%s sets %s: %v", who, look, err)
			}
		}
	}
	if _, err := f.appearance(stranger, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger: %v", err)
	}
	for name, args := range map[string]map[string]any{
		"look loud":       {"look": "loud", "draw": "plain"},
		"draw canvas":     {"look": "paper", "draw": "canvas"},
		"no look":         {"draw": "plain"},
		"no draw":         {"look": "paper"},
		"a look in caps":  {"look": "Paper", "draw": "plain"},
		"a look not text": {"look": 7, "draw": "plain"},
	} {
		if _, err := f.appearance(owner, opAppearanceSet, self(args)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.rows.seen()) != before {
		t.Error("a refused set wrote")
	}
	if got := f.mustAppearance(owner, opAppearanceRead, self(nil)); got.Look != "quiet" {
		t.Errorf("after the refusals: %+v", got)
	}
}

func TestAppearanceRoom(t *testing.T) { discoverytest.BothWays(t, testAppearanceRoom) }

func testAppearanceRoom(t *testing.T) {
	f := newFixture(t)
	a := f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain", "density": "roomy"}))
	if a.Density != "roomy" || a.Look != "paper" {
		t.Errorf("the owner's set answers %+v", a)
	}
	if got := f.mustAppearance(viewer, opAppearanceRead, self(nil)); got.Density != "roomy" {
		t.Errorf("read back: %+v", got)
	}
	if row := f.rows.get(appearanceConcept, appearanceRowID(primaryAccount)); text(row, "density") != "roomy" {
		t.Errorf("the row: %v", row)
	}
	// A set that leaves density out keeps the stored one.
	if a := f.mustAppearance(developer, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain"})); a.Density != "roomy" || a.Look != "quiet" {
		t.Errorf("a set without density answers %+v", a)
	}
	if row := f.rows.get(appearanceConcept, appearanceRowID(primaryAccount)); text(row, "density") != "roomy" {
		t.Errorf("the row after a set without density: %v", row)
	}
	if a := f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain", "density": nil})); a.Density != "roomy" {
		t.Errorf("a set with density null answers %+v", a)
	}
	a = f.mustAppearance(developer, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain", "density": "compact"}))
	if a.Density != "compact" {
		t.Errorf("the developer's set answers %+v", a)
	}

	before := len(f.rows.seen())
	for _, who := range []string{admin, plainUser, viewer} {
		_, err := f.appearance(who, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain", "density": "roomy"}))
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s sets roomy: %v", who, err)
		}
	}
	for _, bad := range []any{"huge", "Roomy", "", 7} {
		if _, err := f.appearance(owner, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain", "density": bad})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("density %v: %v", bad, err)
		}
	}
	if len(f.rows.seen()) != before {
		t.Error("a refused set wrote")
	}
	if got := f.mustAppearance(owner, opAppearanceRead, self(nil)); got.Density != "compact" {
		t.Errorf("after the refusals: %+v", got)
	}
}

func TestAppearanceRefusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.appearance(stranger, opAppearanceRead, self(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger: %v", err)
	}
	if _, err := f.appearance(developer, opAppearanceRead, self(map[string]any{"accountId": "client-b"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a developer of another account: %v", err)
	}
	for _, bad := range []any{"", nil, 7, "v1:identity:user:owner-one"} {
		if _, err := f.appearance(owner, opAppearanceRead, self(map[string]any{"accountId": bad})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("account %v: %v", bad, err)
		}
	}
}

func TestAStoredAppearanceThatCannotBeUsed(t *testing.T) {
	f := newFixture(t)
	// A look no longer shipped and a way to draw not known: the defaults.
	f.rows.put(appearanceConcept, appearanceRowID(primaryAccount), map[string]any{
		"accountId": primaryAccount, "look": "gone", "draw": "canvas", "firstSetBy": owner, "setBy": owner, "setAt": "2026-12-01T00:00:00Z",
	})
	if a := f.mustAppearance(viewer, opAppearanceRead, self(nil)); a.Look != "quiet" || a.Draw != "plain" || a.Density != "normal" {
		t.Errorf("an unknown look: %+v", a)
	}
	// A room not known, or none, as a row from before room was stored has.
	f.rows.put(appearanceConcept, appearanceRowID(primaryAccount), map[string]any{
		"accountId": primaryAccount, "look": "paper", "draw": "plain", "density": "huge", "firstSetBy": owner, "setBy": owner,
	})
	if a := f.mustAppearance(viewer, opAppearanceRead, self(nil)); a.Look != "paper" || a.Density != "normal" {
		t.Errorf("an unknown room: %+v", a)
	}
	// A row under this account's id that names another account.
	f.rows.put(appearanceConcept, appearanceRowID(primaryAccount), map[string]any{
		"accountId": otherAccount, "look": "paper", "draw": "plain", "firstSetBy": owner, "setBy": owner,
	})
	if a := f.mustAppearance(viewer, opAppearanceRead, self(nil)); a.Look != "quiet" {
		t.Errorf("another account's row: %+v", a)
	}
	// A reader that fails: a read falls back, a set refuses.
	f.s.reader = brokenReader{}
	if a := f.mustAppearance(viewer, opAppearanceRead, self(nil)); a.Look != "quiet" || a.Draw != "plain" {
		t.Errorf("an unreadable row: %+v", a)
	}
	before := len(f.rows.seen())
	if _, err := f.appearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"})); err == nil {
		t.Error("a set with the row unreadable succeeded")
	}
	if len(f.rows.seen()) != before {
		t.Error("a set with the row unreadable wrote")
	}
}

func TestAppearancesDoNotMix(t *testing.T) { discoverytest.BothWays(t, testAppearancesDoNotMix) }

func testAppearancesDoNotMix(t *testing.T) {
	f := newFixture(t)
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"accountId": "client-b", "look": "paper", "draw": "plain"}))
	if a := f.mustAppearance(owner, opAppearanceRead, self(nil)); a.Look != "quiet" {
		t.Errorf("account self took account B's look: %+v", a)
	}
	if a := f.mustAppearance(owner, opAppearanceRead, self(map[string]any{"accountId": "client-b"})); a.Look != "paper" || a.AccountID != otherAccount {
		t.Errorf("account B: %+v", a)
	}
}
