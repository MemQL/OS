package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/view"
)

func sameView(t *testing.T, got, want view.View) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("the view differs\ngot  %.400s\nwant %.400s", g, w)
	}
}

// freshView is the view every account starts with, before sign-in.
func freshView(t *testing.T, name string) view.View {
	t.Helper()
	e, _ := catalogue.Screen(name)
	e.Contents = identity.AsHere(e.Contents)
	quiet, _ := look.ByID("quiet")
	v, err := view.Assemble(e.Contents, generate.Starters(e.Contents.Shape())[0].Arrangement, quiet, "normal", view.Brand{Name: testBrandName, Kit: "neutral"}, look.Neutral(), "plain", "")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// freshPersonView is the view every person starts with: as before sign-in,
// in the device's mode.
func freshPersonView(t *testing.T, name string) view.View {
	t.Helper()
	v := freshView(t, name)
	v.Mode = "auto"
	return v
}

func TestViewOfAFreshScreen(t *testing.T) {
	f := newFixture(t)
	for _, who := range []string{owner, developer, admin, plainUser, viewer} {
		v, err := f.s.viewRead(as(who), signIn(nil))
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		sameView(t, v, freshPersonView(t, "identity/sign-in"))
	}
	for _, e := range catalogue.All() {
		v, err := f.s.viewRead(as(viewer), signIn(map[string]any{"screen": e.Contents.Screen}))
		if err != nil {
			t.Fatalf("%s: %v", e.Contents.Screen, err)
		}
		sameView(t, v, freshPersonView(t, e.Contents.Screen))
	}
	if len(f.rows.seen()) != 0 {
		t.Error("a view wrote")
	}
}

func TestViewFollowsTheChoiceAndTheLook(t *testing.T) {
	discoverytest.BothWays(t, testViewFollowsTheChoiceAndTheLook)
}

func testViewFollowsTheChoiceAndTheLook(t *testing.T) {
	f := newFixture(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[9]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
	v := f.viewOf(nil)
	if v.Version != generated.ID || v.Arrangement.ID() != generated.ID || v.Look.ID != "paper" || v.Draw != "plain" {
		t.Errorf("version %s look %s", v.Version, v.Look.ID)
	}
	paper, _ := look.ByID("paper")
	if v.Colours.Light != look.Derive(paper, look.Neutral().Light, false) {
		t.Error("the colours are not worked out by the look paper")
	}
	// A starter chosen.
	starter := generate.Starters(signInShape(t))[5].ID
	f.must(developer, opSelect, signIn(map[string]any{"versionId": starter}))
	if v := f.viewOf(map[string]any{"accountId": "v1:accounts:account:self"}); v.Version != starter {
		t.Errorf("after a starter is chosen the view is %s", v.Version)
	}
}

func TestViewCarriesTheAccountsRoom(t *testing.T) {
	discoverytest.BothWays(t, testViewCarriesTheAccountsRoom)
}

func testViewCarriesTheAccountsRoom(t *testing.T) {
	f := newFixture(t)
	if v := f.viewOf(nil); v.Density != "normal" {
		t.Errorf("a fresh account's view has room %q", v.Density)
	}
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "quiet", "draw": "plain", "density": "roomy"}))
	if v := f.viewOf(nil); v.Density != "roomy" {
		t.Errorf("the view has room %q, want the account's roomy", v.Density)
	}
	if v := f.viewOf(map[string]any{"look": "paper"}); v.Density != "roomy" || v.Look.ID != "paper" {
		t.Errorf("a view in another look has room %q in %s", v.Density, v.Look.ID)
	}
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil || v.Density != "roomy" {
		t.Errorf("the view before sign-in has room %q: %v", v.Density, err)
	}
	// Account B's room is its own.
	if v, err := f.s.viewRead(as(owner), signIn(map[string]any{"accountId": "client-b"})); err != nil || v.Density != "normal" {
		t.Errorf("account B's view has room %q: %v", v.Density, err)
	}
}

// A version stored before room left the arrangement holds density and no
// collection: it no longer parses, so the view falls back to the first
// starter, and the list leaves it out.
func TestAVersionStoredInTheFormerFormFallsBack(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	good := generate.More(shape, nil, nil, 5, 1)[0].Arrangement
	data, _ := json.Marshal(good)
	former := strings.Replace(string(data), `"collection":"cards"`, `"density":"normal"`, 1)
	if former == string(data) {
		t.Fatal("the case changes nothing")
	}
	sum := sha256.Sum256([]byte(former))
	id := hex.EncodeToString(sum[:])
	f.rows.put(versionConcept, versionRowID(primaryAccount, shape.Screen, id), map[string]any{
		"accountId": primaryAccount, "screen": shape.Screen, "shape": shape.Hash, "versionId": id,
		"arrangement": former, "origin": `{"by":"rules","generator":"rules/1","seed":5,"choices":{"source":"space"}}`, "madeBy": owner,
	})
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, shape.Screen), map[string]any{
		"accountId": primaryAccount, "screen": shape.Screen, "versionId": id, "firstChosenBy": owner, "chosenBy": owner, "chosenAt": "2026-12-01T00:00:00Z",
	})
	first := generate.Starters(shape)[0].ID
	if v := f.viewOf(nil); v.Version != first {
		t.Errorf("the view shows %s, want the first starter %s", v.Version, first)
	}
	v, err := f.s.PublicView(context.Background(), shape.Screen)
	if err != nil || v.Version != first {
		t.Errorf("the view before sign-in shows %s: %v", v.Version, err)
	}
	l := f.must(viewer, opList, signIn(nil))
	if slices.Contains(ids(l), id) || l.Default != first {
		t.Errorf("the list holds %v, default %s", ids(l), l.Default)
	}
}

// A version stored before the pieces joined lacks their six options. It
// reads with each at its first value, under the id it was saved with, and
// stays chosen: the view, the view before sign-in and the list show it.
func TestAVersionStoredBeforeThePiecesReadsAndStaysChosen(t *testing.T) {
	f := newFixture(t)
	shape := signInShape(t)
	good := generate.More(shape, nil, nil, 5, 1)[0].Arrangement
	data, _ := json.Marshal(good)
	former := strings.Replace(string(data),
		`,"figures":"tiles","shares":"pie","calendar":"month","links":"web","process":"across","groups":"board"`, "", 1)
	if former == string(data) {
		t.Fatal("the case changes nothing")
	}
	sum := sha256.Sum256([]byte(former))
	id := hex.EncodeToString(sum[:])
	f.rows.put(versionConcept, versionRowID(primaryAccount, shape.Screen, id), map[string]any{
		"accountId": primaryAccount, "screen": shape.Screen, "shape": shape.Hash, "versionId": id,
		"arrangement": former, "origin": `{"by":"rules","generator":"rules/1","seed":5,"choices":{"source":"space"}}`, "madeBy": owner,
	})
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, shape.Screen), map[string]any{
		"accountId": primaryAccount, "screen": shape.Screen, "versionId": id, "firstChosenBy": owner, "chosenBy": owner, "chosenAt": "2026-12-01T00:00:00Z",
	})
	if v := f.viewOf(nil); v.Version != id || v.Arrangement.Frame != good.Frame {
		t.Errorf("the view shows %s in frame %s, want the stored version %s in %s", v.Version, v.Arrangement.Frame, id, good.Frame)
	}
	v, err := f.s.PublicView(context.Background(), shape.Screen)
	if err != nil || v.Version != id {
		t.Errorf("the view before sign-in shows %s: %v", v.Version, err)
	}
	l := f.must(viewer, opList, signIn(nil))
	if l.Chosen != id || l.Default != id || l.Generated != 1 {
		t.Errorf("the list has chosen %q, default %q and %d generated, want %s chosen and 1", l.Chosen, l.Default, l.Generated, id)
	}
	if got := find(t, l, id); got.Made != "rules" || got.Arrangement.Options != good.Options {
		t.Errorf("the stored version is listed as %+v, want made by rules with %+v", got, good.Options)
	}
}

// savedRow is a row as testdata/before-the-pieces.json holds it.
type savedRow struct {
	Concept string         `json:"concept"`
	ID      string         `json:"id"`
	Fields  map[string]any `json:"fields"`
}

// beforeThePieces reads the rows of testdata/before-the-pieces.json, in the
// order they were written.
func beforeThePieces(t *testing.T) []savedRow {
	t.Helper()
	data, err := os.ReadFile("testdata/before-the-pieces.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []savedRow
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// testdata/before-the-pieces.json holds rows of the sign-in screen as the
// release before the pieces joined wrote them, through its own operations,
// copied from its run: two versions made with "Make more", the account's
// choice of the first, the viewer's like and the developer's dislike of it,
// the owner's like of split-brand, the viewer's own choice of top-bar and the
// user's of the second made version, and the admin's look with a taste that
// scores top-bar-centered best, then their dislike of it. They read on this
// line and mean what they meant then: each person sees what they saw, the
// list holds what it held, and a dislike still keeps a version away.
func TestWhatWasSavedBeforeThePiecesMeansTheSame(t *testing.T) {
	discoverytest.BothWays(t, testWhatWasSavedBeforeThePiecesMeansTheSame)
}

func testWhatWasSavedBeforeThePiecesMeansTheSame(t *testing.T) {
	const (
		madeSplit      = "c9b691f15000c6c5f1738c31f91a33ae9726dd08e3fd16910891e9c44ec941b6"
		madeFull       = "854e3224f05efc068338a27fa365d1b5e656a254662136b2144ea1ec4a2116cd"
		splitBrand     = "14e5bab4d207b39dbb5250b94d45ca7aa1e619e55785cf0c33914a3044c8577b"
		topBar         = "e5881ceac3323f0fed5396bc537296021f088e31f734d3efac479617fe676dec"
		topBarCentered = "2db4c023f8873ea95eedfec2b7d19a39b5c2d801756bc8ccd5799a69fa0cf723"
	)
	f := newFixture(t)
	saved := map[string]string{} // each made version's arrangement, as saved
	for _, r := range beforeThePieces(t) {
		f.rows.put(r.Concept, r.ID, r.Fields)
		if r.Concept == versionConcept {
			saved[text(r.Fields, "versionId")] = text(r.Fields, "arrangement")
		}
	}

	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil || v.Version != madeSplit || v.Arrangement.Frame != "split" {
		t.Errorf("before sign-in: %s in %s (%v), want the account's choice %s in split", v.Version, v.Arrangement.Frame, err, madeSplit)
	}
	sees := map[string]struct {
		version string
		frame   string
	}{
		owner:     {madeSplit, "split"},
		developer: {madeSplit, "split"},
		admin:     {madeSplit, "split"}, // their taste's best, top-bar-centered, is disliked
		viewer:    {topBar, "top"},
		plainUser: {madeFull, "full"},
	}
	for who, want := range sees {
		v, err := f.s.viewRead(as(who), signIn(nil))
		if err != nil || v.Version != want.version || string(v.Arrangement.Frame) != want.frame {
			t.Errorf("%s sees %s in %s (%v), want %s in %s", who, v.Version, v.Arrangement.Frame, err, want.version, want.frame)
		}
	}

	// The list, as the viewer read it then: the starters, then the made
	// versions, with every vote.
	l := f.must(viewer, opList, signIn(nil))
	if l.Chosen != madeSplit || l.Default != madeSplit || l.Mine != topBar || l.Generated != 2 {
		t.Errorf("the viewer's list: chosen %q, default %q, mine %q, %d generated", l.Chosen, l.Default, l.Mine, l.Generated)
	}
	var listed []string
	for _, v := range l.Versions {
		listed = append(listed, fmt.Sprintf("%s %s %d %d %s", v.ID, v.Made, v.Likes, v.Dislikes, v.Mine))
	}
	want := []string{
		"145651eeb46813c351e41946312a545b0eb78aa66a90294fb1e776294739e24b starter 0 0 ",
		"03af6c5be503a3db9fbf1acf86d3e2c892ab0fbf876e677c59c3ca7b7e875e17 starter 0 0 ",
		splitBrand + " starter 1 0 ",
		"c344f033c6714bf0b5c96e3248479ef741c113efd40b860462e4d3c2309a2283 starter 0 0 ",
		topBar + " starter 0 0 ",
		topBarCentered + " starter 0 1 ",
		"977f66bcc9923e9dceedee83b0635a449b0f2607ff55853a81998894ded0a1c6 starter 0 0 ",
		"be90b010d24cd81c62dce3a37582604b7fc4ceced3b61117862f28462c6f4a7f starter 0 0 ",
		madeSplit + " rules 1 1 like",
		madeFull + " rules 0 0 ",
	}
	if !slices.Equal(listed, want) {
		t.Errorf("the viewer's list:\n%s\nwant\n%s", strings.Join(listed, "\n"), strings.Join(want, "\n"))
	}
	// Each made version reads as it was saved.
	for id, arrangement := range saved {
		a := find(t, l, id).Arrangement
		out, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Replace(string(out), `,"figures":"tiles","shares":"pie","calendar":"month","links":"web","process":"across","groups":"board"`, "", 1); got != arrangement {
			t.Errorf("%s reads as\n%s\nsaved as\n%s", id, out, arrangement)
		}
	}
	// Each person's own vote and own choice.
	for who, own := range map[string]struct{ mine, voted, vote string }{
		owner:     {"", splitBrand, "like"},
		developer: {"", madeSplit, "dislike"},
		admin:     {"", topBarCentered, "dislike"},
		plainUser: {madeFull, "", ""},
	} {
		l := f.must(who, opList, signIn(nil))
		if l.Mine != own.mine || l.Chosen != madeSplit {
			t.Errorf("%s's list: mine %q, chosen %q; want mine %q", who, l.Mine, l.Chosen, own.mine)
		}
		for _, v := range l.Versions {
			if v.ID == own.voted && v.Mine != own.vote || v.ID != own.voted && v.Mine != "" {
				t.Errorf("%s's own vote on %s is %q", who, v.ID, v.Mine)
			}
		}
	}
	// "Make more" goes on from the two made then, with the two it would have
	// made next.
	l = f.must(owner, opGenerate, signIn(map[string]any{"count": 2}))
	var next []string
	for _, v := range l.Versions[len(listed):] {
		next = append(next, v.ID)
	}
	if !slices.Equal(next, []string{
		"af701c34f5052495d2b61576540e46d45b83edac637d3e128a19a75a62f0bc83",
		"88ca9fd4313ad00aa9f17cb8880c8743e598f81d972c3b7ff38836e737b901e9",
	}) {
		t.Errorf("Make more made %v next", next)
	}
}

func TestViewWithAnotherLook(t *testing.T) { discoverytest.BothWays(t, testViewWithAnotherLook) }

func testViewWithAnotherLook(t *testing.T) {
	f := newFixture(t)
	v := f.viewOf(map[string]any{"look": "paper"})
	if v.Look.ID != "paper" {
		t.Errorf("the view's look is %s", v.Look.ID)
	}
	if a := f.mustAppearance(owner, opAppearanceRead, self(nil)); a.Look != "quiet" {
		t.Errorf("the stored look became %s", a.Look)
	}
	if len(f.rows.seen()) != 0 {
		t.Error("a view with another look wrote")
	}
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
	if v := f.viewOf(map[string]any{"look": "quiet"}); v.Look.ID != "quiet" {
		t.Errorf("quiet asked over a stored paper gives %s", v.Look.ID)
	}
	if v := f.viewOf(map[string]any{"look": ""}); v.Look.ID != "paper" {
		t.Errorf("an empty look gives %s, want the account's", v.Look.ID)
	}
	for _, bad := range []any{"loud", "Paper", 7} {
		if _, err := f.s.viewRead(as(viewer), signIn(map[string]any{"look": bad})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("look %v: %v", bad, err)
		}
	}
}

func TestViewRefusals(t *testing.T) {
	f := newFixture(t)
	if _, err := f.s.viewRead(as(stranger), signIn(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger: %v", err)
	}
	// A stranger who also names an unknown look is told only that they may not.
	if _, err := f.s.viewRead(as(stranger), signIn(map[string]any{"look": "loud"})); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger with a bad look: %v", err)
	}
	if _, err := f.s.viewRead(context.Background(), signIn(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("no session: %v", err)
	}
	for _, bad := range []map[string]any{{"screen": "identity/nosuch"}, {"screen": ""}, {"accountId": ""}, {"accountId": 7}} {
		if _, err := f.s.viewRead(as(viewer), signIn(bad)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	// Branding's failure never reaches the caller.
	f.brands.err = errors.New("storage unavailable")
	if _, err := f.s.viewRead(as(viewer), signIn(nil)); err != nil {
		t.Errorf("with Branding failing: %v", err)
	}
}

// afterSignIn is a screen of the catalogue that is not shown before sign-in.
const afterSignIn = "identity/after-test"

func withAScreenAfterSignIn(f *fixture) {
	f.s.screens = func(name string) (catalogue.Entry, bool) {
		if name == afterSignIn {
			e, _ := catalogue.Screen("identity/sign-in")
			e.Label = "After"
			e.Contents.Screen = afterSignIn
			e.Contents.BeforeSignIn = false
			return e, true
		}
		return catalogue.Screen(name)
	}
}

func TestPublicViewOnlyBeforeSignIn(t *testing.T) {
	f := newFixture(t)
	withAScreenAfterSignIn(f)
	for _, name := range []string{"identity/sign-in", "identity/add-passkey", "identity/signed-out"} {
		v, err := f.s.PublicView(context.Background(), name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sameView(t, v, freshView(t, name))
	}
	for _, name := range []string{afterSignIn, "identity/nosuch", ""} {
		if _, err := f.s.PublicView(context.Background(), name); !errors.Is(err, ErrNotPublic) {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A member still reads the screen after sign-in.
	if v, err := f.s.viewRead(as(viewer), signIn(map[string]any{"screen": afterSignIn})); err != nil || v.Screen != afterSignIn {
		t.Errorf("a member's view of the screen after sign-in: %s %v", v.Screen, err)
	}
}

func TestPublicViewShowsTheChosenDefault(t *testing.T) {
	discoverytest.BothWays(t, testPublicViewShowsTheChosenDefault)
}

func testPublicViewShowsTheChosenDefault(t *testing.T) {
	f := newFixture(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[10]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "image/svg+xml", harborMark)
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != generated.ID || v.Look.ID != "paper" || v.Brand.Name != "Harbor" || v.Brand.Mark == "" {
		t.Errorf("version %s look %s brand %s", v.Version, v.Look.ID, v.Brand.Name)
	}
	signedIn, err := f.s.viewRead(as(viewer), signIn(nil))
	if err != nil {
		t.Fatal(err)
	}
	// A person's view is the visitor's, in the device's mode.
	if signedIn.Mode != "auto" {
		t.Errorf("the signed-in view's mode is %q", signedIn.Mode)
	}
	signedIn.Mode = ""
	sameView(t, v, signedIn)
	first := generate.Starters(signInShape(t))[0].ID

	// The reader fails: the first starter, the first look.
	reader := f.s.reader
	f.s.reader = brokenReader{}
	if v, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil || v.Version != first || v.Look.ID != "quiet" {
		t.Errorf("with the reader failing: %s %s %v", v.Version, v.Look.ID, err)
	}
	f.s.reader = nil
	if v, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil || v.Version != first {
		t.Errorf("with no reader: %s %v", v.Version, err)
	}
	f.s.reader = reader

	// The choice names a stored row that fails its checks.
	row := f.rows.get(versionConcept, versionRowID(primaryAccount, "identity/sign-in", generated.ID))
	delete(row, "id")
	row["arrangement"] = "{not json"
	f.rows.put(versionConcept, versionRowID(primaryAccount, "identity/sign-in", generated.ID), row)
	if v, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil || v.Version != first {
		t.Errorf("a broken stored version: %s %v", v.Version, err)
	}

	// The choice names a version of another shape.
	old := otherShape(t)
	made := generate.More(old, nil, nil, 7, 1)
	store(t, f.rows, primaryAccount, old, made)
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": primaryAccount, "screen": "identity/sign-in", "versionId": made[0].ID, "firstChosenBy": owner, "chosenBy": owner,
	})
	if v, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil || v.Version != first {
		t.Errorf("a choice of another shape: %s %v", v.Version, err)
	}

	// The choice names a version that was never stored.
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": primaryAccount, "screen": "identity/sign-in", "versionId": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "firstChosenBy": owner, "chosenBy": owner,
	})
	if v, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil || v.Version != first {
		t.Errorf("a choice of nothing: %s %v", v.Version, err)
	}
}

func TestAStoredVersionOfAnotherAccountIsNotShown(t *testing.T) {
	discoverytest.BothWays(t, testAStoredVersionOfAnotherAccountIsNotShown)
}

func testAStoredVersionOfAnotherAccountIsNotShown(t *testing.T) {
	f := newFixture(t)
	// Account B's version, copied under the primary account's id for it.
	b := f.must(owner, opGenerate, signIn(map[string]any{"accountId": "client-b"})).Versions[8]
	row := f.rows.get(versionConcept, versionRowID(otherAccount, "identity/sign-in", b.ID))
	delete(row, "id")
	f.rows.put(versionConcept, versionRowID(primaryAccount, "identity/sign-in", b.ID), row)
	f.rows.put(choiceConcept, choiceRowID(primaryAccount, "identity/sign-in"), map[string]any{
		"accountId": primaryAccount, "screen": "identity/sign-in", "versionId": b.ID, "firstChosenBy": owner, "chosenBy": owner,
	})
	if v := f.viewOf(nil); v.Version != generate.Starters(signInShape(t))[0].ID {
		t.Errorf("the view shows %s, a version whose row names account B", v.Version)
	}
}

func TestPublicViewIsThePrimaryAccounts(t *testing.T) {
	discoverytest.BothWays(t, testPublicViewIsThePrimaryAccounts)
}

func testPublicViewIsThePrimaryAccounts(t *testing.T) {
	f := newFixture(t)
	b := map[string]any{"accountId": "client-b"}
	generated := f.must(owner, opGenerate, signIn(b)).Versions[8]
	f.must(owner, opSelect, signIn(map[string]any{"accountId": "client-b", "versionId": generated.ID}))
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"accountId": "client-b", "look": "paper", "draw": "plain"}))
	f.brands.docs[otherAccount] = brandDoc("Harbor", "image/svg+xml", harborMark)
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	sameView(t, v, freshView(t, "identity/sign-in"))
	for _, asked := range f.brands.asked {
		if asked != primaryAccount {
			t.Errorf("Branding was asked for %s", asked)
		}
	}
	// Account B's own view is its own.
	if v, err := f.s.viewRead(as(owner), signIn(b)); err != nil || v.Version != generated.ID || v.Look.ID != "paper" || v.Brand.Name != "Harbor" {
		t.Errorf("account B's view: %s %s %s %v", v.Version, v.Look.ID, v.Brand.Name, err)
	}
}

func TestPublicViewNeedsNoSession(t *testing.T) {
	f := newFixture(t)
	v, err := f.s.PublicView(context.Background(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Brand, view.Brand{Name: testBrandName, Kit: "neutral"}) {
		t.Errorf("brand %+v", v.Brand)
	}
	f.people.broken = errors.New("the accounts cannot be read")
	if _, err := f.s.PublicView(context.Background(), "identity/sign-in"); err != nil {
		t.Errorf("PublicView asked about people: %v", err)
	}
}

func TestTheAppearanceAndTheViewAsTheWireSeesThem(t *testing.T) {
	discoverytest.BothWays(t, testTheAppearanceAndTheViewAsTheWireSeesThem)
}

func testTheAppearanceAndTheViewAsTheWireSeesThem(t *testing.T) {
	f := newFixture(t)
	handlers := map[string]func(context.Context, map[string]any, int) ([]map[string]any, error){}
	for _, c := range f.s.Capabilities() {
		handler := c.Handler
		handlers[c.Name] = func(ctx context.Context, args map[string]any, n int) ([]map[string]any, error) {
			nodes, err := handler(ctx, args, n)
			if err != nil {
				return nil, err
			}
			var out []map[string]any
			for _, node := range nodes {
				if node.Concept != resultConcept {
					t.Errorf("a row of %s", node.Concept)
				}
				var row map[string]any
				if err := json.Unmarshal(node.Payload, &row); err != nil {
					t.Fatal(err)
				}
				out = append(out, row)
			}
			return out, nil
		}
	}
	for _, op := range []string{opAppearanceRead, opAppearanceSet, opViewRead} {
		if handlers[op] == nil {
			t.Fatalf("no capability %s", op)
		}
	}
	rows, err := handlers[opAppearanceSet](as(owner), self(map[string]any{"look": "paper", "draw": "plain"}), 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
	for _, key := range []string{"accountId", "look", "draw", "density", "looks", "draws", "mayManage"} {
		if _, ok := rows[0][key]; !ok {
			t.Errorf("the appearance has no %s", key)
		}
	}
	if rows, err = handlers[opAppearanceRead](as(viewer), self(nil), 0); err != nil || len(rows) != 1 || rows[0]["look"] != "paper" {
		t.Fatalf("%v %v", rows, err)
	}
	if rows, err = handlers[opViewRead](as(viewer), signIn(nil), 0); err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
	for _, key := range []string{"format", "screen", "version", "contents", "arrangement", "look", "density", "brand", "colours", "draw"} {
		if _, ok := rows[0][key]; !ok {
			t.Errorf("the view has no %s", key)
		}
	}
	if _, err := handlers[opViewRead](as(stranger), signIn(nil), 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("a stranger: %v", err)
	}
}

// blinkingReader notes each read as failed, as the engine's tolerant readers
// do, and finds nothing.
type blinkingReader struct{ err error }

func (b blinkingReader) Get(ctx context.Context, _, _ string) (app.Row, bool, error) {
	auth.NoteReadFailure(ctx, b.err)
	return app.Row{}, false, nil
}

func TestAReadThatFailsWhileTheViewIsBuiltDoesNotReachThePerson(t *testing.T) {
	discoverytest.BothWays(t, testAReadThatFailsWhileTheViewIsBuiltDoesNotReachThePerson)
}

func testAReadThatFailsWhileTheViewIsBuiltDoesNotReachThePerson(t *testing.T) {
	f := newFixture(t)
	generated := f.must(owner, opGenerate, signIn(nil)).Versions[9]
	f.must(owner, opSelect, signIn(map[string]any{"versionId": generated.ID}))
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain"}))
	f.s.reader = blinkingReader{errors.New("a page of rows was cut short")}
	v, err := f.s.viewRead(as(viewer), signIn(nil))
	if err != nil {
		t.Fatalf("a read that failed while the view was built reached the person: %v", err)
	}
	if v.Version != generate.Starters(signInShape(t))[0].ID || v.Look.ID != "quiet" {
		t.Errorf("the view is %s in %s, want the first starter in quiet", v.Version, v.Look.ID)
	}
	// The membership read is still the person's: when it fails, the call does.
	f.s.reader = f.rows
	f.people.blink = errors.New("the accounts were cut short")
	if _, err := f.s.viewRead(as(viewer), signIn(nil)); err == nil {
		t.Error("a membership read that failed gave a view")
	}
}
