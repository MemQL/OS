package store

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
)

func signInShape(t *testing.T) screen.Shape {
	t.Helper()
	e, ok := catalogue.Screen("identity/sign-in")
	if !ok {
		t.Fatal("no sign-in screen")
	}
	return e.Contents.Shape()
}

// store puts versions into the fake as generate would have saved them.
func store(t *testing.T, rows *memoryRows, account string, shape screen.Shape, made []generate.Made) {
	t.Helper()
	for _, m := range made {
		o, _ := json.Marshal(m.Origin)
		rows.put(versionConcept, versionRowID(account, shape.Screen, m.ID), map[string]any{
			"accountId": account, "screen": shape.Screen, "shape": shape.Hash, "versionId": m.ID,
			"arrangement": string(m.Arrangement.StoredJSON()), "origin": string(o), "madeBy": owner,
		})
	}
}

func ids(l listing) []string {
	var out []string
	for _, v := range l.Versions {
		out = append(out, v.ID)
	}
	return out
}

func find(t *testing.T, l listing, id string) version {
	t.Helper()
	for _, v := range l.Versions {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("version %s is not in the list", id)
	return version{}
}

func TestListOfAFreshScreen(t *testing.T) { discoverytest.BothWays(t, testListOfAFreshScreen) }

func testListOfAFreshScreen(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	starters := generate.Starters(shape)
	if len(starters) != 8 {
		t.Fatalf("the sign-in screen has %d starters, want 8", len(starters))
	}
	for _, who := range []string{owner, developer, admin, plainUser, viewer} {
		l := f.must(who, opList, signIn(nil))
		if len(l.Versions) != 8 {
			t.Fatalf("%s sees %d versions", who, len(l.Versions))
		}
		for i, v := range l.Versions {
			s := starters[i]
			if v.ID != s.ID || v.Made != "starter" || v.Name != s.Origin.Choices["name"] || v.Likes != 0 || v.Dislikes != 0 || v.Mine != "" {
				t.Errorf("%s: version %d is %+v, want starter %s %s", who, i, v, s.Origin.Choices["name"], s.ID)
			}
			if v.Arrangement.ID() != s.ID {
				t.Errorf("%s: version %d carries an arrangement of id %s", who, i, v.Arrangement.ID())
			}
		}
		if l.AccountID != primaryAccount || l.Screen != "identity/sign-in" || l.Label != "Sign in" || l.Shape != shape.Hash {
			t.Errorf("%s: %s %s %s %s", who, l.AccountID, l.Screen, l.Label, l.Shape)
		}
		if l.Default != starters[0].ID || l.Chosen != "" || l.Generated != 0 || l.Limit != 40 {
			t.Errorf("%s: default %s chosen %q generated %d limit %d", who, l.Default, l.Chosen, l.Generated, l.Limit)
		}
		var screens []screenName
		for _, e := range catalogue.All() {
			screens = append(screens, screenName{Name: e.Contents.Screen, Label: e.Label})
		}
		if !slices.Equal(l.Screens, screens) {
			t.Errorf("%s: screens %v, want %v", who, l.Screens, screens)
		}
		if want := who == owner || who == developer; l.MayManage != want {
			t.Errorf("%s: mayManage %t", who, l.MayManage)
		}
	}
	if f.rows.count(versionConcept)+f.rows.count(voteConcept)+f.rows.count(choiceConcept) != 0 {
		t.Error("a list wrote a row")
	}
}

func TestTheListAsTheWireSeesIt(t *testing.T) {
	f := newFixture(t)
	caps := f.s.Capabilities()
	var names []string
	for _, c := range caps {
		names = append(names, c.Name)
	}
	slices.Sort(names)
	if want := []string{opAppearanceRead, opAppearanceSet, opSelect, opLookPreview, opLookRead, opLookSaveWelcome, opLookSet, opLookSnooze, opOwnChoiceClear, opOwnChoiceSet, opGenerate, opList, opVote, opViewRead}; !slices.Equal(names, want) {
		t.Fatalf("capabilities %v, want %v", names, want)
	}
	for _, c := range caps {
		if c.Name != opList {
			continue
		}
		nodes, err := c.Handler(as(viewer), signIn(nil), 0)
		if err != nil || len(nodes) != 1 {
			t.Fatalf("%v %v", nodes, err)
		}
		if nodes[0].ID != "identity/sign-in" || nodes[0].Concept != "integration:interfaceStore:result" {
			t.Errorf("the row is %s of %s", nodes[0].ID, nodes[0].Concept)
		}
		var row map[string]any
		if err := json.Unmarshal(nodes[0].Payload, &row); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"accountId", "screen", "label", "shape", "default", "chosen", "mayManage", "limit", "generated", "versions", "screens", "mine"} {
			if _, ok := row[key]; !ok {
				t.Errorf("the row has no %s", key)
			}
		}
		v := row["versions"].([]any)[0].(map[string]any)
		for _, key := range []string{"id", "arrangement", "made", "name", "likes", "dislikes", "mine"} {
			if _, ok := v[key]; !ok {
				t.Errorf("a version has no %s", key)
			}
		}
	}
}

func TestGenerateAddsDistinctVersions(t *testing.T) {
	discoverytest.BothWays(t, testGenerateAddsDistinctVersions)
}

func testGenerateAddsDistinctVersions(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	l := f.must(owner, opGenerate, signIn(nil))
	if len(l.Versions) != 12 || l.Generated != 4 {
		t.Fatalf("%d versions, %d generated", len(l.Versions), l.Generated)
	}
	starters := map[string]bool{}
	for _, s := range generate.Starters(shape) {
		starters[s.ID] = true
	}
	seen := map[string]bool{}
	sum := sha256.Sum256([]byte("interfaceGenerate\x00" + primaryAccount + "\x00identity/sign-in\x00" + shape.Hash + "\x000"))
	seed := binary.BigEndian.Uint64(sum[:8])
	for _, v := range l.Versions[8:] {
		if v.Made != "rules" || v.Name != "" || starters[v.ID] || seen[v.ID] {
			t.Errorf("version %+v", v)
		}
		seen[v.ID] = true
		if err := screen.Check(v.Arrangement, shape); err != nil || v.Arrangement.ID() != v.ID {
			t.Errorf("%s: %v, id %s", v.ID, err, v.Arrangement.ID())
		}
		row := f.rows.get(versionConcept, versionRowID(primaryAccount, "identity/sign-in", v.ID))
		var origin generate.Origin
		if err := json.Unmarshal([]byte(text(row, "origin")), &origin); err != nil || origin.Generator != "rules/1" || origin.By != "rules" || origin.Seed != seed {
			t.Errorf("%s: origin %s (%v)", v.ID, text(row, "origin"), err)
		}
		if text(row, "madeBy") != owner || text(row, "accountId") != primaryAccount || text(row, "shape") != shape.Hash || text(row, "versionId") != v.ID {
			t.Errorf("%s: row %v", v.ID, row)
		}
	}
	if again := f.must(viewer, opList, signIn(nil)); !slices.Equal(ids(again), ids(l)) || again.Generated != 4 {
		t.Errorf("the list read back differs: %v", ids(again))
	}
}

func TestGenerateTwiceNeverRepeats(t *testing.T) {
	discoverytest.BothWays(t, testGenerateTwiceNeverRepeats)
}

func testGenerateTwiceNeverRepeats(t *testing.T) {
	f := newFixture(t)
	f.must(owner, opGenerate, signIn(nil))
	l := f.must(developer, opGenerate, signIn(nil))
	if len(l.Versions) != 16 || l.Generated != 8 {
		t.Fatalf("%d versions, %d generated", len(l.Versions), l.Generated)
	}
	all := ids(l)
	slices.Sort(all)
	if len(slices.Compact(all)) != 16 {
		t.Error("a version was made twice")
	}
}

func TestGenerateCount(t *testing.T) { discoverytest.BothWays(t, testGenerateCount) }

func testGenerateCount(t *testing.T) {
	f := newFixture(t)
	if l := f.must(owner, opGenerate, signIn(map[string]any{"count": 1})); l.Generated != 1 {
		t.Errorf("count 1 made %d", l.Generated)
	}
	if l := f.must(owner, opGenerate, signIn(map[string]any{"count": int64(8)})); l.Generated != 9 {
		t.Errorf("count 8 made %d", l.Generated-1)
	}
	if l := f.must(owner, opGenerate, signIn(map[string]any{"count": float64(2)})); l.Generated != 11 {
		t.Errorf("count 2 as a number made %d", l.Generated-9)
	}
	before := len(f.rows.seen())
	for _, bad := range []any{0, -1, 9, 2.5, "4", true} {
		if _, err := f.call(owner, opGenerate, signIn(map[string]any{"count": bad})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("count %v: %v", bad, err)
		}
	}
	if len(f.rows.seen()) != before {
		t.Error("a refused count wrote")
	}
}

func TestGenerateNeedsAManager(t *testing.T) {
	discoverytest.BothWays(t, testGenerateNeedsAManager)
}

func testGenerateNeedsAManager(t *testing.T) {
	f := newFixture(t)
	refused, says := []string{admin, plainUser, viewer, stranger}, "only an owner or a developer of the account may change its screens"
	if auth.PlacesDecide() {
		refused, says = refused[1:], "this takes the permission"
	}
	for _, who := range refused {
		_, err := f.call(who, opGenerate, signIn(nil))
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", who, err)
		}
		if who != stranger && !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", who, err)
		}
	}
	if len(f.rows.seen()) != 0 {
		t.Error("a refused generate wrote")
	}
}

func TestGenerateStopsAtTheLimit(t *testing.T) {
	discoverytest.BothWays(t, testGenerateStopsAtTheLimit)
}

func testGenerateStopsAtTheLimit(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	var have []screen.Arrangement
	for _, s := range generate.Starters(shape) {
		have = append(have, s.Arrangement)
	}
	store(t, f.rows, primaryAccount, shape, generate.More(shape, have, nil, 1, 38))
	l := f.must(owner, opGenerate, signIn(map[string]any{"count": 4}))
	if l.Generated != 40 || len(l.Versions) != 48 {
		t.Fatalf("generated %d, %d versions", l.Generated, len(l.Versions))
	}
	before := len(f.rows.seen())
	_, err := f.call(owner, opGenerate, signIn(nil))
	if !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), "this screen already has 40 generated versions") {
		t.Errorf("a 41st version: %v", err)
	}
	if len(f.rows.seen()) != before {
		t.Error("the refusal wrote")
	}
}

func TestGenerateLeavesOutWhatWasDisliked(t *testing.T) {
	discoverytest.BothWays(t, testGenerateLeavesOutWhatWasDisliked)
}

func testGenerateLeavesOutWhatWasDisliked(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	var have []screen.Arrangement
	for _, s := range generate.Starters(shape) {
		have = append(have, s.Arrangement)
	}
	sum := sha256.Sum256([]byte("interfaceGenerate\x00" + primaryAccount + "\x00identity/sign-in\x00" + shape.Hash + "\x000"))
	would := generate.More(shape, have, nil, binary.BigEndian.Uint64(sum[:8]), 4)
	// A disliked version is one the screen does not have: a vote on it is
	// refused, so it is stored as if an earlier version had been removed.
	f.rows.put(voteConcept, voteRowID(primaryAccount, "identity/sign-in", would[0].ID, viewer), map[string]any{
		"accountId": primaryAccount, "screen": "identity/sign-in", "versionId": would[0].ID, "voterId": viewer, "value": "dislike",
	})
	l := f.must(owner, opGenerate, signIn(nil))
	if slices.Contains(ids(l), would[0].ID) {
		t.Error("a disliked version was made again")
	}
}

// storedAsRead checks a stored version: its arrangement reads, passes the
// checks for the shape, and its id is the SHA-256 of the stored text and the
// ID of what it reads as.
func storedAsRead(t *testing.T, row map[string]any, shape screen.Shape) screen.Arrangement {
	t.Helper()
	text, id := text(row, "arrangement"), text(row, "versionId")
	a, err := screen.ParseArrangement([]byte(text))
	if err != nil {
		t.Fatalf("version %s does not read: %v", id, err)
	}
	if err := screen.Check(a, shape); err != nil {
		t.Errorf("version %s does not pass the checks: %v", id, err)
	}
	sum := sha256.Sum256([]byte(text))
	if got := hex.EncodeToString(sum[:]); got != id || a.ID() != id {
		t.Errorf("version %s: the stored text hashes to %s, and reads as %s", id, got, a.ID())
	}
	return a
}

// A version that places no piece is stored in its former form, without the
// six pieces' options, as the release before the pieces stored it: "Make
// more" on sign-in writes the very rows that release wrote, so a rollback to
// it reads them.
func TestAVersionThatPlacesNoPieceIsStoredAsBeforeThePieces(t *testing.T) {
	discoverytest.BothWays(t, testAVersionThatPlacesNoPieceIsStoredAsBeforeThePieces)
}

func testAVersionThatPlacesNoPieceIsStoredAsBeforeThePieces(t *testing.T) {
	f := newFixture(t)
	f.must(owner, opGenerate, signIn(map[string]any{"count": 2}))
	var want []savedRow
	for _, r := range beforeThePieces(t) {
		if r.Concept == versionConcept {
			want = append(want, r)
		}
	}
	if n := f.rows.count(versionConcept); n != len(want) {
		t.Fatalf("%d versions stored, want %d", n, len(want))
	}
	for _, r := range want {
		row := f.rows.get(versionConcept, r.ID)
		delete(row, "id")
		if !maps.Equal(row, r.Fields) {
			t.Errorf("version row %s is\n%v\nwant, as stored before the pieces,\n%v", r.ID, row, r.Fields)
		}
		storedAsRead(t, row, signInShape(t))
	}
}

// figuresScreen is the example screen with figures, as an account's screen.
const figuresScreen = "example/figures"

func withAScreenOfFigures(t *testing.T, f *fixture) screen.Shape {
	t.Helper()
	k, ok := examples.ByID("figures")
	if !ok || k.Contents.Screen != figuresScreen {
		t.Fatalf("no example %s", figuresScreen)
	}
	f.s.screens = func(name string) (catalogue.Entry, bool) {
		if name == figuresScreen {
			return catalogue.Entry{Label: "Figures", Contents: k.Contents}, true
		}
		return catalogue.Screen(name)
	}
	return k.Contents.Shape()
}

// A version that places a piece is stored whole, its six pieces' options
// with the rest.
func TestAVersionThatPlacesAPieceIsStoredWhole(t *testing.T) {
	discoverytest.BothWays(t, testAVersionThatPlacesAPieceIsStoredWhole)
}

func testAVersionThatPlacesAPieceIsStoredWhole(t *testing.T) {
	f := newFixture(t)
	shape := withAScreenOfFigures(t, f)
	if !shape.Has(screen.RoleFigures) {
		t.Fatalf("%s has no figures", figuresScreen)
	}
	l := f.must(owner, opGenerate, map[string]any{"accountId": "self", "screen": figuresScreen, "count": 2})
	if l.Generated != 2 {
		t.Fatalf("%d versions made, want 2", l.Generated)
	}
	for _, v := range l.Versions {
		if v.Made != "rules" {
			continue
		}
		row := f.rows.get(versionConcept, versionRowID(primaryAccount, figuresScreen, v.ID))
		a := storedAsRead(t, row, shape)
		whole, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if text(row, "arrangement") != string(whole) || !strings.Contains(string(whole), `"figures":`) {
			t.Errorf("version %s is stored as\n%s\nwant it whole\n%s", v.ID, text(row, "arrangement"), whole)
		}
	}
}

func TestVoteCountsAndRemembersMine(t *testing.T) {
	f := newFixture(t)
	starters := generate.Starters(signInShape(t))
	a, b := starters[0].ID, starters[1].ID
	f.must(owner, opVote, signIn(map[string]any{"versionId": a, "value": "like"}))
	f.must(viewer, opVote, signIn(map[string]any{"versionId": a, "value": "dislike", "reason": "too plain"}))
	last := f.must(plainUser, opVote, signIn(map[string]any{"versionId": b, "value": "like"}))
	if v := find(t, last, b); v.Likes != 1 || v.Mine != "like" {
		t.Errorf("the voter's own answer shows B %+v", v)
	}
	l := f.must(viewer, opList, signIn(nil))
	if v := find(t, l, a); v.Likes != 1 || v.Dislikes != 1 || v.Mine != "dislike" {
		t.Errorf("A: %+v", v)
	}
	if v := find(t, l, b); v.Likes != 1 || v.Dislikes != 0 || v.Mine != "" {
		t.Errorf("B: %+v", v)
	}
	row := f.rows.get(voteConcept, voteRowID(primaryAccount, "identity/sign-in", a, viewer))
	if text(row, "reason") != "too plain" || text(row, "votedAt") != "2026-12-14T12:00:00Z" || text(row, "value") != "dislike" {
		t.Errorf("the viewer's vote row: %v", row)
	}
	l = f.must(viewer, opVote, signIn(map[string]any{"accountId": "v1:accounts:account:self", "versionId": a, "value": "none"}))
	if v := find(t, l, a); v.Likes != 1 || v.Dislikes != 0 || v.Mine != "" {
		t.Errorf("A after none: %+v", v)
	}
	if f.rows.count(voteConcept) != 3 {
		t.Errorf("%d vote rows, want 3: a second vote replaces the first", f.rows.count(voteConcept))
	}
}

func TestAVoteIsWrittenAsTheInstance(t *testing.T) {
	f := newFixture(t)
	a := generate.Starters(signInShape(t))[0].ID
	f.must(viewer, opVote, signIn(map[string]any{"versionId": a, "value": "like"}))
	seen := f.rows.seen()
	if len(seen) != 1 {
		t.Fatalf("%d writes", len(seen))
	}
	w := seen[0]
	if w.actor != "system:app:interface" || !w.internal || w.mutation != saveVote {
		t.Errorf("written by %q, internal %t, through %s", w.actor, w.internal, w.mutation)
	}
	if text(w.args, "voterId") != viewer || text(w.args, "accountId") != primaryAccount {
		t.Errorf("the row: %v", w.args)
	}
}

func TestVoteRefusals(t *testing.T) {
	f := newFixture(t)
	a := generate.Starters(signInShape(t))[0].ID
	if _, err := f.call(viewer, opVote, signIn(map[string]any{"versionId": a, "value": "like", "reason": strings.Repeat("é", 1000)})); err != nil {
		t.Errorf("1000 characters: %v", err)
	}
	before := len(f.rows.seen())
	for name, args := range map[string]map[string]any{
		"value love":            {"versionId": a, "value": "love"},
		"no value":              {"versionId": a},
		"1001 characters":       {"versionId": a, "value": "like", "reason": strings.Repeat("é", 1001)},
		"not UTF-8":             {"versionId": a, "value": "like", "reason": "\xff\xfe"},
		"a reason not text":     {"versionId": a, "value": "like", "reason": 7},
		"a version not there":   {"versionId": strings.Repeat("a", 64), "value": "like"},
		"a version id in upper": {"versionId": strings.ToUpper(a), "value": "like"},
		"a version id too long": {"versionId": a + "0", "value": "like"},
		"a full row id":         {"versionId": versionRowID(primaryAccount, "identity/sign-in", a), "value": "like"},
	} {
		if _, err := f.call(viewer, opVote, signIn(args)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := f.call(stranger, opVote, signIn(map[string]any{"versionId": a, "value": "like"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger: %v", err)
	}
	if len(f.rows.seen()) != before {
		t.Error("a refused vote wrote")
	}
}

func TestDefaultSelect(t *testing.T) { discoverytest.BothWays(t, testDefaultSelect) }

func testDefaultSelect(t *testing.T) {
	f := newFixture(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[8].ID
	l := f.must(owner, opSelect, signIn(map[string]any{"versionId": generated}))
	if l.Default != generated || l.Chosen != generated {
		t.Errorf("after the owner's choice: default %s chosen %s", l.Default, l.Chosen)
	}
	if l := f.must(viewer, opList, signIn(nil)); l.Default != generated || l.Chosen != generated {
		t.Errorf("read back: default %s chosen %s", l.Default, l.Chosen)
	}
	starter := generate.Starters(signInShape(t))[3].ID
	l = f.must(developer, opSelect, signIn(map[string]any{"versionId": starter}))
	if l.Default != starter || l.Chosen != starter {
		t.Errorf("after the developer's choice: default %s chosen %s", l.Default, l.Chosen)
	}
	row := f.rows.get(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"))
	if text(row, "firstChosenBy") != owner || text(row, "chosenBy") != developer || text(row, "versionId") != starter || text(row, "chosenAt") != "2026-12-14T12:00:00Z" {
		t.Errorf("the choice row: %v", row)
	}
	before := len(f.rows.seen())
	for _, who := range []string{admin, plainUser, viewer} {
		if _, err := f.call(who, opSelect, signIn(map[string]any{"versionId": generated})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", who, err)
		}
	}
	if _, err := f.call(owner, opSelect, signIn(map[string]any{"versionId": strings.Repeat("a", 64)})); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a version the screen does not have: %v", err)
	}
	if _, err := f.call(owner, opSelect, signIn(map[string]any{"versionId": "first"})); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a version id of the wrong form: %v", err)
	}
	if len(f.rows.seen()) != before {
		t.Error("a refused choice wrote")
	}
}

// otherShape is the sign-in screen as it would be with one role fewer.
func otherShape(t *testing.T) screen.Shape {
	t.Helper()
	e, _ := catalogue.Screen("identity/sign-in")
	for i := range e.Contents.Steps {
		e.Contents.Steps[i].Lead = ""
	}
	s := e.Contents.Shape()
	if s.Hash == signInShape(t).Hash {
		t.Fatal("the other shape is the same shape")
	}
	return s
}

func TestAChoiceThatNoLongerFits(t *testing.T) {
	f := newFixture(t)
	old := otherShape(t)
	made := generate.More(old, nil, nil, 7, 1)
	store(t, f.rows, primaryAccount, old, made)
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": primaryAccount, "screen": "identity/sign-in", "versionId": made[0].ID, "firstChosenBy": owner, "chosenBy": owner, "chosenAt": "2026-12-01T00:00:00Z",
	})
	l := f.must(viewer, opList, signIn(nil))
	if first := generate.Starters(signInShape(t))[0].ID; l.Default != first || l.Chosen != "" {
		t.Errorf("default %s chosen %q", l.Default, l.Chosen)
	}
	// A choice the reader cannot read is the same as none.
	f.s.reader = brokenReader{}
	if l := f.must(viewer, opList, signIn(nil)); l.Default != generate.Starters(signInShape(t))[0].ID || l.Chosen != "" {
		t.Errorf("with the choice unreadable: default %s chosen %q", l.Default, l.Chosen)
	}
}

func TestAChoiceOfAnotherAccountOrScreenIsNotTaken(t *testing.T) {
	f := newFixture(t)
	starter := generate.Starters(signInShape(t))[2].ID
	// A row under this screen's id that says it belongs elsewhere.
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": otherAccount, "screen": "identity/sign-in", "versionId": starter, "firstChosenBy": owner,
	})
	if l := f.must(viewer, opList, signIn(nil)); l.Chosen != "" {
		t.Errorf("chosen %q from another account's row", l.Chosen)
	}
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": primaryAccount, "screen": "identity/signed-out", "versionId": starter, "firstChosenBy": owner,
	})
	if l := f.must(viewer, opList, signIn(nil)); l.Chosen != "" {
		t.Errorf("chosen %q from another screen's row", l.Chosen)
	}
}

func TestVersionsOfAnotherShapeAreKeptAndNotShown(t *testing.T) {
	discoverytest.BothWays(t, testVersionsOfAnotherShapeAreKeptAndNotShown)
}

func testVersionsOfAnotherShapeAreKeptAndNotShown(t *testing.T) {
	f := newFixture(t)
	old := otherShape(t)
	made := generate.More(old, nil, nil, 7, 3)
	store(t, f.rows, primaryAccount, old, made)
	l := f.must(owner, opGenerate, signIn(nil))
	if l.Generated != 4 || len(l.Versions) != 12 {
		t.Errorf("generated %d, %d versions", l.Generated, len(l.Versions))
	}
	for _, m := range made {
		if slices.Contains(ids(l), m.ID) {
			t.Errorf("%s of another shape is shown", m.ID)
		}
		if row := f.rows.get(versionConcept, versionRowID(primaryAccount, "identity/sign-in", m.ID)); text(row, "shape") != old.Hash {
			t.Errorf("%s of another shape is gone", m.ID)
		}
	}
}

func TestABrokenStoredVersionIsNotShown(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	good := generate.More(shape, nil, nil, 3, 3)
	put := func(versionID, arrangement string) {
		f.rows.put(versionConcept, versionRowID(primaryAccount, shape.Screen, versionID), map[string]any{
			"accountId": primaryAccount, "screen": shape.Screen, "shape": shape.Hash, "versionId": versionID,
			"arrangement": arrangement, "origin": "{}", "madeBy": owner,
		})
	}
	put(good[0].ID, "{not json")
	bad := good[1].Arrangement
	bad.Frame = "nosuch"
	data, _ := json.Marshal(bad)
	put(bad.ID(), string(data))
	data, _ = json.Marshal(good[2].Arrangement)
	put(strings.Repeat("c", 64), string(data))
	l := f.must(viewer, opList, signIn(nil))
	if len(l.Versions) != 8 || l.Generated != 0 {
		t.Errorf("%d versions, %d generated: %v", len(l.Versions), l.Generated, ids(l))
	}
}

func TestAccountsDoNotMix(t *testing.T) { discoverytest.BothWays(t, testAccountsDoNotMix) }

func testAccountsDoNotMix(t *testing.T) {
	f := newFixture(t)
	b := map[string]any{"accountId": "client-b"}
	l := f.must(owner, opGenerate, signIn(b))
	generated := l.Versions[8].ID
	f.must(owner, opVote, signIn(map[string]any{"accountId": "client-b", "versionId": generated, "value": "like"}))
	f.must(owner, opVote, signIn(map[string]any{"accountId": "client-b", "versionId": l.Versions[0].ID, "value": "dislike"}))
	f.must(owner, opSelect, signIn(map[string]any{"accountId": "client-b", "versionId": generated}))

	self := f.must(owner, opList, signIn(nil))
	if len(self.Versions) != 8 || self.Generated != 0 || self.Chosen != "" || self.Default != l.Versions[0].ID {
		t.Errorf("account self sees %d versions, generated %d, chosen %q", len(self.Versions), self.Generated, self.Chosen)
	}
	for _, v := range self.Versions {
		if v.Likes != 0 || v.Dislikes != 0 || v.Mine != "" {
			t.Errorf("account self sees a vote of account B on %s", v.ID)
		}
	}
	if _, err := f.call(owner, opVote, signIn(map[string]any{"versionId": generated, "value": "like"})); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("a version of account B voted on in account self: %v", err)
	}
	if again := f.must(owner, opList, signIn(b)); again.Chosen != generated || again.Generated != 4 {
		t.Errorf("account B: chosen %s generated %d", again.Chosen, again.Generated)
	}
}

func TestEveryScreenOfTheCatalogue(t *testing.T) {
	f := newFixture(t)
	for _, e := range catalogue.All() {
		l := f.must(viewer, opList, signIn(map[string]any{"screen": e.Contents.Screen}))
		if l.Label != e.Label || l.Shape != e.Contents.Shape().Hash || len(l.Versions) == 0 || l.Default != l.Versions[0].ID {
			t.Errorf("%s: %s %s %d versions", e.Contents.Screen, l.Label, l.Shape, len(l.Versions))
		}
	}
}

type brokenReader struct{}

func (brokenReader) Get(context.Context, string, string) (app.Row, bool, error) {
	return app.Row{}, false, errors.New("the reader cannot read")
}
