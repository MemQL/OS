package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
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

// A version stored in a former form no longer reads or passes the checks:
// one from before room left the arrangement holds density and no
// collection; one from before the pieces were added lacks their six
// options. The view falls back to the first starter, and the list leaves it
// out.
func TestAVersionStoredInTheFormerFormFallsBack(t *testing.T) {
	shape := signInShape(t)
	good := generate.More(shape, nil, nil, 5, 1)[0].Arrangement
	data, _ := json.Marshal(good)
	// Each former form: room among the options, before collection took its
	// place; and none of the six pieces' options, before they were added.
	formers := map[string]string{
		"room among the options": strings.Replace(string(data), `"collection":"cards"`, `"density":"normal"`, 1),
		"without the pieces' options": strings.Replace(string(data),
			`,"figures":"tiles","shares":"pie","calendar":"month","links":"web","process":"across","groups":"board"`, "", 1),
	}
	for name, former := range formers {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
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
		})
	}
}

func TestViewWithAnotherLook(t *testing.T) {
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
