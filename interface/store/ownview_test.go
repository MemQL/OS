package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
)

// viewAs is the view of the sign-in screen a person of the primary account
// reads.
func (f *fixture) viewAs(user string) string {
	f.t.Helper()
	v, err := f.s.viewRead(as(user), signIn(nil))
	if err != nil {
		f.t.Fatalf("the view as %s: %v", user, err)
	}
	return v.Version
}

func signInStarters(t *testing.T) []screen.Arrangement {
	t.Helper()
	var all []screen.Arrangement
	for _, m := range generate.Starters(signInShape(t)) {
		all = append(all, m.Arrangement)
	}
	return all
}

// saveTaste saves a welcome's result with the taste for the person.
func (f *fixture) saveTaste(user, tasteJSON string) {
	f.t.Helper()
	f.mustLook(user, opLookSaveWelcome, welcome(tasteJSON, `[]`))
}

func TestTheViewsArrangementRules(t *testing.T) {
	discoverytest.BothWays(t, testTheViewsArrangementRules)
}

func testTheViewsArrangementRules(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)

	// 4. Nothing chosen, no taste: the first starter.
	if got := f.viewAs(viewer); got != starters[0].ID() {
		t.Errorf("rule 4: %s, want the first starter", got)
	}
	// 3. The account's choice.
	f.must(owner, opSelect, signIn(map[string]any{"versionId": starters[3].ID()}))
	if got := f.viewAs(viewer); got != starters[3].ID() {
		t.Errorf("rule 3: %s, want the account's choice", got)
	}
	// 2. The person's taste, over the account's choice.
	f.saveTaste(viewer, tasteFor(t, starters[5], starters))
	if got := f.viewAs(viewer); got != starters[5].ID() {
		t.Errorf("rule 2: %s, want the starter the taste scores best", got)
	}
	if got := f.viewAs(plainUser); got != starters[3].ID() {
		t.Errorf("another person's taste reached the user: %s", got)
	}
	// 1. The person's own choice, over their taste.
	l := f.must(viewer, opOwnChoiceSet, signIn(map[string]any{"versionId": starters[6].ID()}))
	if l.Mine != starters[6].ID() {
		t.Errorf("the list's mine is %q", l.Mine)
	}
	if got := f.viewAs(viewer); got != starters[6].ID() {
		t.Errorf("rule 1: %s, want the person's own choice", got)
	}
	if got := f.viewAs(plainUser); got != starters[3].ID() {
		t.Errorf("another person's own choice reached the user: %s", got)
	}
	if l := f.must(plainUser, opList, signIn(nil)); l.Mine != "" || l.Chosen != starters[3].ID() {
		t.Errorf("the user's list: mine %q chosen %q", l.Mine, l.Chosen)
	}
	if l := f.must(viewer, opList, signIn(nil)); l.Mine != starters[6].ID() {
		t.Errorf("the viewer's list: mine %q", l.Mine)
	}
	// Clear: back to rule 2, then, with no taste, rule 3.
	l = f.must(viewer, opOwnChoiceClear, signIn(nil))
	if l.Mine != "" {
		t.Errorf("after clear, mine %q", l.Mine)
	}
	if got := f.viewAs(viewer); got != starters[5].ID() {
		t.Errorf("after clear with a taste: %s, want rule 2", got)
	}
	f.must(plainUser, opOwnChoiceSet, signIn(map[string]any{"versionId": starters[7].ID()}))
	f.must(plainUser, opOwnChoiceClear, signIn(nil))
	if got := f.viewAs(plainUser); got != starters[3].ID() {
		t.Errorf("after clear with no taste: %s, want rule 3", got)
	}
}

func TestADislikedStarterIsAvoided(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	f.saveTaste(viewer, tasteFor(t, starters[5], starters))
	f.must(plainUser, opVote, signIn(map[string]any{"versionId": starters[5].ID(), "value": "dislike"}))
	if got := f.viewAs(viewer); got != starters[5].ID() {
		t.Errorf("another person's dislike moved the viewer: %s", got)
	}
	f.must(viewer, opVote, signIn(map[string]any{"versionId": starters[5].ID(), "value": "dislike"}))
	parsed, _ := taste.Parse([]byte(tasteFor(t, starters[5], starters)), taste.Known{Looks: lookIDs()})
	want, _ := taste.Best(parsed, starters, map[string]bool{starters[5].ID(): true}, "")
	if got := f.viewAs(viewer); got == starters[5].ID() || got != want.ID() {
		t.Errorf("after the viewer's dislike: %s, want the next best %s", got, want.ID())
	}
	// Every starter disliked: the account's choice.
	for _, a := range starters {
		f.must(viewer, opVote, signIn(map[string]any{"versionId": a.ID(), "value": "dislike"}))
	}
	if got := f.viewAs(viewer); got != starters[0].ID() {
		t.Errorf("every starter disliked: %s, want rule 4", got)
	}
}

func TestATieGoesToTheAccountsChoice(t *testing.T) {
	discoverytest.BothWays(t, testATieGoesToTheAccountsChoice)
}

func testATieGoesToTheAccountsChoice(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	// A taste that says something only about a list: every version scores 0.
	f.saveTaste(viewer, `{"v":1,"ways":{"list":"rows"}}`)
	if got := f.viewAs(viewer); got != starters[0].ID() {
		t.Errorf("a tie with no account's choice: %s, want the first starter", got)
	}
	f.must(owner, opSelect, signIn(map[string]any{"versionId": starters[4].ID()}))
	if got := f.viewAs(viewer); got != starters[4].ID() {
		t.Errorf("a tie: %s, want the account's choice", got)
	}
	// The account's generated choice competes too, and wins the tie.
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[8]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	if got := f.viewAs(viewer); got != generated.ID {
		t.Errorf("a tie with a generated choice: %s, want the account's generated choice", got)
	}
	if got := f.viewAs(plainUser); got != generated.ID {
		t.Errorf("a person with no taste: %s, want the account's generated choice", got)
	}
}

func TestAStarterScoredHigherWinsOverTheAccountsChoice(t *testing.T) {
	discoverytest.BothWays(t, testAStarterScoredHigherWinsOverTheAccountsChoice)
}

func testAStarterScoredHigherWinsOverTheAccountsChoice(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[8]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	raw := tasteFor(t, starters[5], starters)
	parsed, _ := taste.Parse([]byte(raw), taste.Known{Looks: lookIDs()})
	if best, _ := taste.Best(parsed, append(slices.Clone(starters), generated.Arrangement), nil, generated.ID); best.ID() != starters[5].ID() {
		t.Fatal("the case does not score the starter strictly higher than the generated choice")
	}
	f.saveTaste(viewer, raw)
	if got := f.viewAs(viewer); got != starters[5].ID() {
		t.Errorf("a starter the taste scores higher: %s, want it over the account's choice", got)
	}
}

func TestADislikedAccountChoiceIsLeftOut(t *testing.T) {
	discoverytest.BothWays(t, testADislikedAccountChoiceIsLeftOut)
}

func testADislikedAccountChoiceIsLeftOut(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[8]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	f.saveTaste(viewer, `{"v":1,"ways":{"list":"rows"}}`)
	f.must(viewer, opVote, signIn(map[string]any{"versionId": generated.ID, "value": "dislike"}))
	if got := f.viewAs(viewer); got != starters[0].ID() {
		t.Errorf("a disliked account's choice: %s, want the first starter", got)
	}
	if got := f.viewAs(plainUser); got != generated.ID {
		t.Errorf("another person's dislike reached the user: %s", got)
	}
}

// The store's reads by id for one view of the sign-in screen, for a person
// with no look, with a look and no taste, with a taste, and with a taste
// beside an account's generated choice.
func TestTheReadsOfAView(t *testing.T) { discoverytest.BothWays(t, testTheReadsOfAView) }

func testTheReadsOfAView(t *testing.T) {
	starters := signInStarters(t)
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
		want  int
	}{
		{"no look", func(*fixture) {}, 4},
		{"a look, no taste", func(f *fixture) { f.mustLook(viewer, opLookSet, self(map[string]any{"mode": "dark"})) }, 4},
		{"a taste", func(f *fixture) { f.saveTaste(viewer, tasteFor(t, starters[5], starters)) }, 5},
		{"a taste and a generated choice", func(f *fixture) {
			generated := f.must(owner, opGenerate, signIn(nil)).Versions[8]
			f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
			f.saveTaste(viewer, tasteFor(t, starters[5], starters))
		}, 6},
	} {
		f := newFixture(t)
		tc.setup(f)
		counter := &countingReader{inner: f.rows}
		f.s.reader = counter
		f.viewAs(viewer)
		if got := counter.total(); got != tc.want {
			t.Errorf("%s: %d reads %v, want %d", tc.name, got, counter.n, tc.want)
		}
	}
}

func TestGenerateMoreChangesNobodysView(t *testing.T) {
	discoverytest.BothWays(t, testGenerateMoreChangesNobodysView)
}

func testGenerateMoreChangesNobodysView(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	f.saveTaste(viewer, tasteFor(t, starters[2], starters))
	before := map[string]string{viewer: f.viewAs(viewer), plainUser: f.viewAs(plainUser), owner: f.viewAs(owner)}
	for range 3 {
		f.must(owner, opGenerate, signIn(map[string]any{"count": 8}))
	}
	for who, was := range before {
		if got := f.viewAs(who); got != was {
			t.Errorf("%s: %s after generating, was %s", who, got, was)
		}
	}
}

func TestAnOwnChoiceThatNoLongerPassesIsSkipped(t *testing.T) {
	discoverytest.BothWays(t, testAnOwnChoiceThatNoLongerPassesIsSkipped)
}

func testAnOwnChoiceThatNoLongerPassesIsSkipped(t *testing.T) {
	f := newFixture(t)
	starters := signInStarters(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[9]
	f.must(viewer, opOwnChoiceSet, signIn(map[string]any{"versionId": generated.ID}))
	if got := f.viewAs(viewer); got != generated.ID {
		t.Errorf("the own choice of a generated version: %s", got)
	}
	f.must(owner, opSelect, signIn(map[string]any{"versionId": starters[2].ID()}))
	id := versionRowID(primaryAccount, "identity/sign-in", generated.ID)
	row := f.rows.get(versionConcept, id)
	delete(row, "id")
	row["arrangement"] = "{not json"
	f.rows.put(versionConcept, id, row)
	if got := f.viewAs(viewer); got != starters[2].ID() {
		t.Errorf("a broken own choice: %s, want the account's choice", got)
	}
	if l := f.must(viewer, opList, signIn(nil)); l.Mine != "" {
		t.Errorf("the list's mine names a version it does not hold: %q", l.Mine)
	}
}

func TestOwnChoiceRefusals(t *testing.T) {
	f := newFixture(t)
	home := generate.Starters(homeShape(t))
	for name, id := range map[string]any{
		"a version of another screen": home[len(home)-1].ID,
		"an unknown id":               "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"not an id":                   "first",
		"none":                        nil,
	} {
		if _, err := f.call(viewer, opOwnChoiceSet, signIn(map[string]any{"versionId": id})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	starter := signInStarters(t)[1].ID()
	for _, op := range []string{opOwnChoiceSet, opOwnChoiceClear} {
		args := signIn(map[string]any{"versionId": starter})
		if _, err := f.s.do(context.Background(), op, args); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s with no session: %v", op, err)
		}
		if _, err := f.call(stranger, op, args); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s by a stranger: %v", op, err)
		}
	}
	if len(f.rows.seen()) != 0 {
		t.Error("a refused own choice wrote")
	}
	// The own choice is the caller's alone: one row a person and screen.
	f.must(viewer, opOwnChoiceSet, signIn(map[string]any{"versionId": starter, "personId": plainUser}))
	f.must(viewer, opOwnChoiceSet, signIn(map[string]any{"versionId": signInStarters(t)[2].ID()}))
	if n := f.rows.count(ownChoiceConcept); n != 1 {
		t.Errorf("%d own choice rows, want 1", n)
	}
	if row := f.rows.get(ownChoiceConcept, ownChoiceRowID(primaryAccount, viewer, "identity/sign-in")); row["personId"] != viewer {
		t.Errorf("the row: %v", row)
	}
}

func homeShape(t *testing.T) screen.Shape {
	t.Helper()
	e, ok := catalogue.Screen("os/home")
	if !ok {
		t.Fatal("no os/home")
	}
	return e.Contents.Shape()
}

func TestTheViewCarriesThePersonsMode(t *testing.T) {
	f := newFixture(t)
	if v := f.viewOf(nil); v.Mode != "auto" {
		t.Errorf("a person with nothing saved: mode %q", v.Mode)
	}
	f.mustLook(viewer, opLookSet, self(map[string]any{"mode": "dark", "density": "compact", "look": "tidy"}))
	if v := f.viewOf(nil); v.Mode != "dark" || v.Density != "compact" || v.Look.ID != "tidy" {
		t.Errorf("the view: mode %q room %q look %q", v.Mode, v.Density, v.Look.ID)
	}
	// The look named previews over the person's.
	if v := f.viewOf(map[string]any{"look": "paper"}); v.Look.ID != "paper" || v.Mode != "dark" {
		t.Errorf("a preview: %s %s", v.Look.ID, v.Mode)
	}
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil || v.Mode != "" || v.Look.ID != "quiet" || v.Density != "normal" {
		t.Errorf("the view before sign-in: mode %q look %q room %q %v", v.Mode, v.Look.ID, v.Density, err)
	}
	if n := len(f.rows.seen()); n != 1 {
		t.Errorf("%d writes, want only the set", n)
	}
}
