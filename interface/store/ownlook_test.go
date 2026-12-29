package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"

	builtin "github.com/MemQL/OS/branding/kits"

	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
)

func (f *fixture) look(user, op string, args map[string]any) (ownLook, error) {
	f.t.Helper()
	return f.s.ownLook(as(user), op, args)
}

func (f *fixture) mustLook(user, op string, args map[string]any) ownLook {
	f.t.Helper()
	l, err := f.look(user, op, args)
	if err != nil {
		f.t.Fatalf("%s as %s: %v", op, user, err)
	}
	return l
}

// welcome is a whole result of picking, with the taste and the picks given.
func welcome(tasteJSON, picksJSON string) map[string]any {
	return self(map[string]any{"look": "paper", "kit": "neutral", "density": "roomy", "mode": "dark", "taste": tasteJSON, "picks": picksJSON})
}

const emptyTaste = `{"v":1,"looks":{},"traits":{},"ways":{}}`

// layoutPick is a pick of the layout step on a kind, chosen or passed.
func layoutPick(kind string, chosen bool) string {
	k, _ := examples.ByID(kind)
	shown := `["` + k.Ways[0].ID + `","` + k.Ways[1].ID + `"]`
	pick := `null`
	if chosen {
		pick = `"` + k.Ways[1].ID + `"`
	}
	return `{"kind":"` + kind + `","step":"layout","shown":` + shown + `,"chosen":` + pick + `}`
}

// tasteFor is a taste that scores the arrangement best among those given:
// one point for each of its traits.
func tasteFor(t *testing.T, a screen.Arrangement, among []screen.Arrangement) string {
	t.Helper()
	var parts []string
	for _, trait := range taste.Traits(a) {
		parts = append(parts, `"`+trait+`":1`)
	}
	raw := `{"v":1,"traits":{` + strings.Join(parts, ",") + `}}`
	parsed, err := taste.Parse([]byte(raw), taste.Known{Looks: lookIDs(), Ways: examples.Known()})
	if err != nil {
		t.Fatal(err)
	}
	if best, ok := taste.Best(parsed, among, nil, ""); !ok || best.ID() != a.ID() {
		t.Fatal("the taste does not pick the arrangement it was made for")
	}
	return raw
}

func TestALookOfNothingSaved(t *testing.T) { discoverytest.BothWays(t, testALookOfNothingSaved) }

func testALookOfNothingSaved(t *testing.T) {
	f := newFixture(t)
	for _, who := range []string{owner, developer, admin, plainUser, viewer} {
		l := f.mustLook(who, opLookRead, self(nil))
		if l.Has || l.Look != "" || l.Kit != "" || l.Density != "" || l.Mode != "" || l.PickedAt != "" || l.SnoozedAt != "" || l.Card != "first" {
			t.Errorf("%s: %+v", who, l)
		}
		want := lookEffective{Look: "quiet", Kit: "neutral", Density: "normal", Mode: "auto", SignInWay: "panel"}
		if l.Effective != want {
			t.Errorf("%s: effective %+v, want %+v", who, l.Effective, want)
		}
		if string(l.Taste) != emptyTaste || string(l.Picks) != `[]` {
			t.Errorf("%s: taste %s picks %s", who, l.Taste, l.Picks)
		}
	}
	// The account's look and room, and its first offered kit.
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "paper", "draw": "plain", "density": "compact"}))
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.clock = f.clock.Add(failedKept) // the answer with no kit above is held for two seconds
	if e := f.mustLook(viewer, opLookRead, self(nil)).Effective; e != (lookEffective{Look: "paper", Kit: "evergreen", Density: "compact", Mode: "auto", SignInWay: "panel"}) {
		t.Errorf("effective %+v, want the account's", e)
	}
	if f.rows.count(preferenceConcept) != 0 || len(f.rows.seen()) != 1 {
		t.Error("a read of the look wrote")
	}
}

func TestLookSet(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	for _, tc := range []struct {
		key, value string
		check      func(ownLook) bool
	}{
		{"look", "paper", func(l ownLook) bool { return l.Look == "paper" && l.Effective.Look == "paper" }},
		{"kit", "lagoon", func(l ownLook) bool { return l.Kit == "lagoon" && l.Effective.Kit == "lagoon" }},
		{"density", "roomy", func(l ownLook) bool { return l.Density == "roomy" && l.Effective.Density == "roomy" }},
		{"mode", "dark", func(l ownLook) bool { return l.Mode == "dark" && l.Effective.Mode == "dark" }},
	} {
		got := f.mustLook(viewer, opLookSet, self(map[string]any{tc.key: tc.value}))
		if !tc.check(got) || !got.Has {
			t.Errorf("set %s %s: %+v", tc.key, tc.value, got)
		}
		if read := f.mustLook(viewer, opLookRead, self(nil)); !tc.check(read) {
			t.Errorf("set %s %s, read back: %+v", tc.key, tc.value, read)
		}
	}
	// Each set keeps the others.
	l := f.mustLook(viewer, opLookRead, self(nil))
	if l.Look != "paper" || l.Kit != "lagoon" || l.Density != "roomy" || l.Mode != "dark" || l.Card != "first" {
		t.Errorf("after four sets: %+v", l)
	}
	// An empty text clears one to "as the account".
	l = f.mustLook(viewer, opLookSet, self(map[string]any{"kit": "", "mode": ""}))
	if l.Kit != "" || l.Mode != "" || l.Effective.Kit != "evergreen" || l.Effective.Mode != "auto" || l.Look != "paper" || l.Density != "roomy" {
		t.Errorf("after clearing kit and mode: %+v", l)
	}
	l = f.mustLook(viewer, opLookSet, self(map[string]any{"look": "", "density": ""}))
	if l.Has || l.Effective.Look != "quiet" || l.Effective.Density != "normal" {
		t.Errorf("after clearing everything: %+v", l)
	}
	if n := f.rows.count(preferenceConcept); n != 1 {
		t.Errorf("%d preference rows, want one", n)
	}
	for _, w := range f.rows.seen() {
		if w.mutation == savePreference && (w.actor != instanceActor || !w.internal || w.args["personId"] != viewer) {
			t.Errorf("a preference was written %+v", w)
		}
	}
}

func TestLookSetRefusals(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.mustLook(viewer, opLookSet, self(map[string]any{"look": "tidy", "kit": "onyx", "density": "compact", "mode": "light"}))
	before := f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer))
	writes := len(f.rows.seen())
	for _, bad := range []map[string]any{
		{"look": "loud"}, {"look": "Paper"}, {"look": 7},
		{"kit": "harbor"}, {"kit": "neutral"}, {"kit": "Lagoon"},
		{"density": "huge"}, {"density": "Roomy"},
		{"mode": "dim"}, {"mode": "Dark"}, {"mode": true},
		{"look": "paper", "mode": "dim"},
	} {
		if _, err := f.look(viewer, opLookSet, self(bad)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if len(f.rows.seen()) != writes {
		t.Error("a refused set wrote")
	}
	if after := f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer)); after["look"] != before["look"] || after["mode"] != before["mode"] {
		t.Errorf("the row changed: %v", after)
	}
}

func TestLookSaveWelcome(t *testing.T) {
	f := newFixture(t)
	sent := `{ "ways": {"list": "rows"}, "traits": {"frame=split": 1.5}, "looks": {"paper": 1, "quiet": -0.33}, "v": 1 }`
	picks := `[ {"chosen": "rows", "shown": ["cards", "rows"], "step": "layout", "kind": "list"} ]`
	l := f.mustLook(viewer, opLookSaveWelcome, welcome(sent, picks))
	wantTaste := `{"v":1,"looks":{"paper":1,"quiet":-0.33},"traits":{"frame=split":1.5},"ways":{"list":"rows"}}`
	wantPicks := `[{"kind":"list","step":"layout","shown":["cards","rows"],"chosen":"rows"}]`
	if !l.Has || l.Look != "paper" || l.Kit != "neutral" || l.Density != "roomy" || l.Mode != "dark" || string(l.Taste) != wantTaste || string(l.Picks) != wantPicks {
		t.Errorf("saved: %+v taste %s picks %s", l, l.Taste, l.Picks)
	}
	if l.PickedAt != f.clock.Format(time.RFC3339) || l.SnoozedAt != "" || l.Card != "none" {
		t.Errorf("pickedAt %q snoozedAt %q card %q", l.PickedAt, l.SnoozedAt, l.Card)
	}
	row := f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer))
	if row["taste"] != wantTaste || row["picks"] != wantPicks {
		t.Errorf("stored taste %v picks %v, want the canonical form", row["taste"], row["picks"])
	}
	if read := f.mustLook(viewer, opLookRead, self(nil)); string(read.Taste) != wantTaste || string(read.Picks) != wantPicks || read.Look != "paper" {
		t.Errorf("read back: %+v", read)
	}
}

// An empty look, kit, room or mode in a welcome's save is "as the account",
// as in interfaceLookSet: the page sends it when a pick is one the instance
// does not take (a kit the account no longer offers), and when the person's
// mode is the account's. The taste and picks are saved with it.
func TestLookSaveWelcomeAsTheAccount(t *testing.T) {
	f := newFixture(t)
	f.mustLook(viewer, opLookSet, self(map[string]any{"look": "tidy", "kit": "neutral", "density": "compact", "mode": "light"}))
	args := welcome(`{"v":1,"ways":{"list":"rows"}}`, `[{"kind":"list","step":"layout","shown":["cards","rows"],"chosen":"rows"}]`)
	for _, key := range []string{"look", "kit", "density", "mode"} {
		args[key] = ""
	}
	l := f.mustLook(viewer, opLookSaveWelcome, args)
	if !l.Has || l.Look != "" || l.Kit != "" || l.Density != "" || l.Mode != "" {
		t.Errorf("saved: %+v, want every value as the account", l)
	}
	if want := (lookEffective{Look: "quiet", Kit: "neutral", Density: "normal", Mode: "auto", SignInWay: "panel"}); l.Effective != want {
		t.Errorf("effective %+v, want the account's %+v", l.Effective, want)
	}
	if string(l.Taste) != `{"v":1,"looks":{},"traits":{},"ways":{"list":"rows"}}` || l.PickedAt == "" {
		t.Errorf("taste %s pickedAt %q, want the taste saved and the time of picking", l.Taste, l.PickedAt)
	}
	// One empty value beside three given: only that one is the account's.
	args = welcome(emptyTaste, `[]`)
	args["kit"] = ""
	if l = f.mustLook(viewer, opLookSaveWelcome, args); l.Kit != "" || l.Look != "paper" || l.Density != "roomy" || l.Mode != "dark" {
		t.Errorf("saved with an empty kit: %+v", l)
	}
}

func TestLookSaveWelcomeRefusals(t *testing.T) {
	f := newFixture(t)
	big := `{"v":1,"looks":{},"traits":{},"ways":{}` + strings.Repeat(" ", 8192) + `}`
	tastes := map[string]string{
		"an unknown look":       `{"v":1,"looks":{"loud":1}}`,
		"an unknown trait":      `{"v":1,"traits":{"frame=nosuch":1}}`,
		"an unknown way":        `{"v":1,"ways":{"list":"grid"}}`,
		"an unknown kind":       `{"v":1,"ways":{"table":"rows"}}`,
		"a key in another case": `{"v":1,"Looks":{}}`,
		"a repeated key":        `{"v":1,"looks":{"paper":1,"paper":2}}`,
		"over 8 KiB":            big,
		"not JSON":              `{v:1}`,
		"a score over 50":       `{"v":1,"looks":{"paper":51}}`,
	}
	for name, bad := range tastes {
		if _, err := f.look(viewer, opLookSaveWelcome, welcome(bad, `[]`)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("a taste with %s: %v", name, err)
		}
	}
	for name, bad := range map[string]string{
		"a step not known":   `[{"kind":"list","step":"shape","shown":["rows"],"chosen":null}]`,
		"a chosen not shown": `[{"kind":"list","step":"layout","shown":["rows"],"chosen":"cards"}]`,
		"an object":          `{}`,
	} {
		if _, err := f.look(viewer, opLookSaveWelcome, welcome(emptyTaste, bad)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("picks with %s: %v", name, err)
		}
	}
	for _, key := range []string{"look", "kit", "density", "mode", "taste", "picks"} {
		args := welcome(emptyTaste, `[]`)
		delete(args, key)
		if _, err := f.look(viewer, opLookSaveWelcome, args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("no %s: %v", key, err)
		}
	}
	// An empty look, kit, room or mode is "as the account" (TestLookSaveWelcomeAsTheAccount);
	// an empty taste or picks is no JSON text.
	for _, key := range []string{"taste", "picks"} {
		args := welcome(emptyTaste, `[]`)
		args[key] = ""
		if _, err := f.look(viewer, opLookSaveWelcome, args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("an empty %s: %v", key, err)
		}
	}
	for _, bad := range []map[string]any{{"look": "loud"}, {"kit": "evergreen"}, {"density": "huge"}, {"mode": "dim"}} {
		args := welcome(emptyTaste, `[]`)
		for k, v := range bad {
			args[k] = v
		}
		if _, err := f.look(viewer, opLookSaveWelcome, args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if len(f.rows.seen()) != 0 || f.rows.count(preferenceConcept) != 0 {
		t.Error("a refused welcome saved")
	}
}

func TestTheCard(t *testing.T) {
	f := newFixture(t)
	start := f.clock
	card := func(want, when string) {
		t.Helper()
		if l := f.mustLook(viewer, opLookRead, self(nil)); l.Card != want {
			t.Errorf("%s: card %q, want %q", when, l.Card, want)
		}
	}
	card("first", "never picked, never put off")

	// Three kinds asked by layout, the list only by a style.
	style := `{"kind":"list","step":"style","shown":["quiet","paper"],"chosen":"paper"}`
	f.mustLook(viewer, opLookSaveWelcome, welcome(emptyTaste, `[`+layoutPick("signin", true)+`,`+layoutPick("form", false)+`,`+layoutPick("detail", true)+`,`+style+`]`))
	card("none", "right after picking")
	f.clock = start.Add(6 * 24 * time.Hour)
	card("none", "6 days after picking")
	f.clock = start.Add(8 * 24 * time.Hour)
	card("checkin", "8 days after picking, the list's layout never asked")

	// Put off 3 days ago.
	f.clock = start.Add(5 * 24 * time.Hour)
	if l := f.mustLook(viewer, opLookSnooze, self(nil)); l.SnoozedAt != f.clock.Format(time.RFC3339) || l.Card != "none" {
		t.Errorf("snoozed: %+v", l)
	}
	f.clock = start.Add(8 * 24 * time.Hour)
	card("none", "8 days after picking, put off 3 days ago")
	f.clock = start.Add(36 * 24 * time.Hour)
	card("checkin", "36 days after picking, put off 31 days ago")

	// Every kind asked, counters and charts among them.
	f = newFixture(t)
	all := `[` + layoutPick("signin", true) + `,` + layoutPick("form", false) + `,` + layoutPick("detail", true) + `,` + layoutPick("list", false) + `,` + layoutPick("figures", true) + `]`
	f.mustLook(viewer, opLookSaveWelcome, welcome(emptyTaste, all))
	f.clock = start.Add(89 * 24 * time.Hour)
	card("none", "every kind asked, 89 days later")
	f.clock = start.Add(91 * 24 * time.Hour)
	card("checkin", "every kind asked, 91 days later")
	f.mustLook(viewer, opLookSnooze, self(nil))
	card("none", "every kind asked, 91 days later and just put off")

	// Never picked, put off.
	f = newFixture(t)
	f.clock = start
	f.mustLook(viewer, opLookSnooze, self(nil))
	card("none", "never picked, just put off")
	f.clock = start.Add(31 * 24 * time.Hour)
	card("checkin", "never picked, put off 31 days ago")
}

// A person whose picks asked the layout of every kind the welcome offered
// before counters and charts joined it, and never theirs, is offered the
// check-in once their last picks are 7 days old (design 11.2).
func TestTheCardOffersFiguresToAPersonNeverAskedIt(t *testing.T) {
	f := newFixture(t)
	start := f.clock
	before := `[` + layoutPick("signin", true) + `,` + layoutPick("form", false) + `,` + layoutPick("detail", true) + `,` + layoutPick("list", false) + `]`
	f.mustLook(viewer, opLookSaveWelcome, welcome(emptyTaste, before))
	for _, c := range []struct {
		after time.Duration
		want  string
	}{
		{0, "none"},
		{7*24*time.Hour - time.Second, "none"},
		{7 * 24 * time.Hour, "checkin"},
		{8 * 24 * time.Hour, "checkin"},
	} {
		f.clock = start.Add(c.after)
		if l := f.mustLook(viewer, opLookRead, self(nil)); l.Card != c.want {
			t.Errorf("%v after picks that never asked figures: card %q, want %q", c.after, l.Card, c.want)
		}
	}
}

// A taste may name a way of counters and charts, and picks may hold its
// layout step: both are saved in the instance's own form.
func TestATasteMayNameAFiguresWay(t *testing.T) {
	f := newFixture(t)
	sent := `{"v":1,"ways":{"figures":"grid","list":"rows"},"traits":{"figures=grid":1,"figures=table":-0.33}}`
	picks := `[{"kind":"figures","step":"layout","shown":["tiles","hero","grid","table"],"chosen":"grid"}]`
	l := f.mustLook(viewer, opLookSaveWelcome, welcome(sent, picks))
	wantTaste := `{"v":1,"looks":{},"traits":{"figures=grid":1,"figures=table":-0.33},"ways":{"figures":"grid","list":"rows"}}`
	if string(l.Taste) != wantTaste || string(l.Picks) != picks {
		t.Errorf("saved taste %s picks %s", l.Taste, l.Picks)
	}
	if _, err := taste.Parse([]byte(`{"v":1,"ways":{"figures":"pie"}}`), known()); err == nil {
		t.Error("a taste naming a way figures does not have was taken")
	}
}

func TestOnePersonCannotTouchAnothersLook(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.mustLook(viewer, opLookSet, self(map[string]any{"look": "paper", "kit": "onyx", "mode": "dark"}))
	f.mustLook(plainUser, opLookSet, self(map[string]any{"look": "tidy", "kit": "lagoon", "mode": "light"}))
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Look != "paper" || l.Kit != "onyx" || l.Mode != "dark" {
		t.Errorf("the viewer's look: %+v", l)
	}
	if l := f.mustLook(plainUser, opLookRead, self(nil)); l.Look != "tidy" || l.Kit != "lagoon" || l.Mode != "light" {
		t.Errorf("the user's look: %+v", l)
	}
	if l := f.mustLook(admin, opLookRead, self(nil)); l.Has {
		t.Errorf("the admin reads a look: %+v", l)
	}
	// A person's id given as an argument names nobody.
	if l := f.mustLook(admin, opLookRead, self(map[string]any{"personId": viewer, "voterId": viewer})); l.Has {
		t.Errorf("the admin reads another's look by naming them: %+v", l)
	}
	f.mustLook(admin, opLookSet, self(map[string]any{"personId": viewer, "look": "quiet"}))
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Look != "paper" {
		t.Errorf("the admin changed the viewer's look: %+v", l)
	}
	// Account B is the owner's own, apart.
	f.mustLook(owner, opLookSet, self(map[string]any{"accountId": "client-b", "look": "tidy"}))
	if l := f.mustLook(owner, opLookRead, self(nil)); l.Has {
		t.Errorf("the owner's look in account B shows in the primary account: %+v", l)
	}
	if n := f.rows.count(preferenceConcept); n != 4 {
		t.Errorf("%d preference rows, want 4", n)
	}
}

func TestLookRefusals(t *testing.T) {
	f := newFixture(t)
	for _, op := range []string{opLookRead, opLookSet, opLookSaveWelcome, opLookSnooze} {
		args := welcome(emptyTaste, `[]`)
		if _, err := f.s.ownLook(context.Background(), op, args); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s with no session: %v", op, err)
		}
		if _, err := f.look(stranger, op, args); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s by a stranger: %v", op, err)
		}
		args["accountId"] = "client-b"
		if _, err := f.look(viewer, op, args); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s in an account not theirs: %v", op, err)
		}
		args["accountId"] = ""
		if _, err := f.look(viewer, op, args); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s with no account: %v", op, err)
		}
	}
	if len(f.rows.seen()) != 0 {
		t.Error("a refused call wrote")
	}
	// A membership read cut short is returned as it is.
	blink := errors.New("the accounts were cut short")
	f.people.blink = blink
	if _, err := f.look(viewer, opLookSet, self(map[string]any{"look": "paper"})); !errors.Is(err, blink) || len(f.rows.seen()) != 0 {
		t.Errorf("a read cut short: %v", err)
	}
}

func TestAKitOrLookNoLongerThereFallsBack(t *testing.T) {
	discoverytest.BothWays(t, testAKitOrLookNoLongerThereFallsBack)
}

func testAKitOrLookNoLongerThereFallsBack(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.mustLook(viewer, opLookSet, self(map[string]any{"kit": "lagoon"}))
	if v := f.viewOf(nil); v.Brand.Kit != "lagoon" {
		t.Errorf("the view wears %s, want the person's lagoon", v.Brand.Kit)
	}
	// The account stops offering lagoon.
	f.brands.docs[primaryAccount] = brandDoc("Harbor", "", nil)
	f.clock = f.clock.Add(11 * time.Second)
	l := f.mustLook(viewer, opLookRead, self(nil))
	if l.Kit != "lagoon" || l.Effective.Kit != "harbor" {
		t.Errorf("the look: kit %q effective %q", l.Kit, l.Effective.Kit)
	}
	if v := f.viewOf(nil); v.Brand.Kit != "harbor" {
		t.Errorf("the view wears %s, want the first offered harbor", v.Brand.Kit)
	}
	// A look id that no longer exists.
	f.mustAppearance(owner, opAppearanceSet, self(map[string]any{"look": "tidy", "draw": "plain"}))
	row := f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer))
	delete(row, "id")
	row["look"] = "gone"
	row["density"] = "huge"
	row["mode"] = "dim"
	f.rows.put(preferenceConcept, preferenceRowID(primaryAccount, viewer), row)
	l = f.mustLook(viewer, opLookRead, self(nil))
	if l.Effective.Look != "tidy" || l.Effective.Density != "normal" || l.Effective.Mode != "auto" {
		t.Errorf("effective %+v, want the account's look and room and auto", l.Effective)
	}
	if v := f.viewOf(nil); v.Look.ID != "tidy" || v.Density != "normal" || v.Mode != "auto" {
		t.Errorf("the view: %s %s %s", v.Look.ID, v.Density, v.Mode)
	}
	// A stored taste and picks that no longer parse read as none.
	row["taste"] = `{"v":1,"looks":{"gone":1}}`
	row["picks"] = `not json`
	f.rows.put(preferenceConcept, preferenceRowID(primaryAccount, viewer), row)
	if l := f.mustLook(viewer, opLookRead, self(nil)); string(l.Taste) != emptyTaste || string(l.Picks) != `[]` {
		t.Errorf("taste %s picks %s", l.Taste, l.Picks)
	}
}

func TestSignInWay(t *testing.T) {
	f := newFixture(t)
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Effective.SignInWay != "panel" {
		t.Errorf("an empty taste: %s, want the first way", l.Effective.SignInWay)
	}
	f.mustLook(viewer, opLookSaveWelcome, welcome(`{"v":1,"ways":{"signin":"backdrop"}}`, `[]`))
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Effective.SignInWay != "backdrop" {
		t.Errorf("named by the taste: %s", l.Effective.SignInWay)
	}
	k, _ := examples.ByID("signin")
	var ways []screen.Arrangement
	for _, w := range k.Ways {
		ways = append(ways, w.Arrangement)
	}
	f.mustLook(viewer, opLookSaveWelcome, welcome(tasteFor(t, k.Ways[2].Arrangement, ways), `[]`))
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Effective.SignInWay != k.Ways[2].ID {
		t.Errorf("worked out by Best: %s, want %s", l.Effective.SignInWay, k.Ways[2].ID)
	}
}

func TestTheLookAsTheWireSeesIt(t *testing.T) {
	f := newFixture(t)
	handlers := map[string]bool{}
	for _, c := range f.s.Capabilities() {
		handlers[c.Name] = true
		if c.Name != opLookRead {
			continue
		}
		nodes, err := c.Handler(as(viewer), self(nil), 0)
		if err != nil || len(nodes) != 1 || nodes[0].Concept != resultConcept {
			t.Fatalf("%v %v", nodes, err)
		}
		for _, key := range []string{`"has":false`, `"look":""`, `"kit":""`, `"density":""`, `"mode":""`,
			`"effective":{"look":"quiet","kit":"neutral","density":"normal","mode":"auto","signInWay":"panel"}`,
			`"taste":` + emptyTaste, `"picks":[]`, `"pickedAt":""`, `"snoozedAt":""`, `"card":"first"`, `"kits":[{"id":"neutral","name":"Example Organization"}]`} {
			if !strings.Contains(string(nodes[0].Payload), key) {
				t.Errorf("the look has no %s: %s", key, nodes[0].Payload)
			}
		}
	}
	for _, op := range []string{opLookRead, opLookSet, opLookSaveWelcome, opLookSnooze, opOwnChoiceSet, opOwnChoiceClear} {
		if !handlers[op] {
			t.Errorf("no capability %s", op)
		}
	}
}

// The wire gives a stored kit's id in its short form, the part after the
// last colon; a kit may be named in either form and is kept in the list's.
func TestAKitNamedInItsShortForm(t *testing.T) {
	f := newFixture(t)
	const full = "v1:branding:brandKit:ABC123"
	f.brands.docs[primaryAccount] = listDoc(kitJSON("evergreen", "Example", "Evergreen", ""), kitJSON(full, "Harbor", "Harbor", ""))
	for _, given := range []string{"ABC123", full} {
		l := f.mustLook(viewer, opLookSet, self(map[string]any{"kit": given}))
		if l.Kit != full || l.Effective.Kit != full {
			t.Errorf("kit %s: kept %q, effective %q", given, l.Kit, l.Effective.Kit)
		}
		if v := f.viewOf(nil); v.Brand.Kit != full {
			t.Errorf("kit %s: the view wears %s", given, v.Brand.Kit)
		}
		f.mustLook(viewer, opLookSaveWelcome, self(map[string]any{"look": "paper", "kit": given, "density": "roomy", "mode": "dark", "taste": emptyTaste, "picks": `[]`}))
	}
	for _, bad := range []string{"brandKit:ABC123", "ABC", "v1:branding:brandKit:", ":ABC123"} {
		if _, err := f.look(viewer, opLookSet, self(map[string]any{"kit": bad})); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("kit %q: %v", bad, err)
		}
	}
}

// interleave runs other inside the next times writes of a preference, each
// before the stored row is read, as a second tab would.
func (f *fixture) interleave(times int, other func()) {
	busy := false
	f.rows.beforeWrite = func(mutation string) {
		if mutation != savePreference || busy || times == 0 {
			return
		}
		busy = true
		times--
		other()
		busy = false
	}
}

func TestTwoSavesAtOnceKeepBoth(t *testing.T) {
	for _, existing := range []bool{false, true} {
		f := newFixture(t)
		f.brands.docs[primaryAccount] = builtinDoc(t)
		if existing {
			f.mustLook(viewer, opLookSet, self(map[string]any{"look": "paper"}))
		}
		f.interleave(1, func() { f.mustLook(viewer, opLookSet, self(map[string]any{"kit": "lagoon"})) })
		f.mustLook(viewer, opLookSet, self(map[string]any{"mode": "dark"}))
		f.rows.beforeWrite = nil
		if l := f.mustLook(viewer, opLookRead, self(nil)); l.Kit != "lagoon" || l.Mode != "dark" || existing && l.Look != "paper" {
			t.Errorf("set mode beside set kit (a row before: %t): %+v", existing, l)
		}
	}

	f := newFixture(t)
	f.interleave(1, func() { f.mustLook(viewer, opLookSnooze, self(nil)) })
	f.mustLook(viewer, opLookSaveWelcome, welcome(`{"v":1,"ways":{"list":"rows"}}`, `[]`))
	f.rows.beforeWrite = nil
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.SnoozedAt == "" || l.PickedAt == "" || l.Look != "paper" || !strings.Contains(string(l.Taste), `"list":"rows"`) {
		t.Errorf("a welcome beside a snooze: %+v", l)
	}

	f = newFixture(t)
	f.interleave(1, func() { f.mustLook(viewer, opLookSaveWelcome, welcome(`{"v":1,"ways":{"list":"rows"}}`, `[]`)) })
	f.mustLook(viewer, opLookSnooze, self(nil))
	f.rows.beforeWrite = nil
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.SnoozedAt == "" || l.PickedAt == "" || l.Look != "paper" || !strings.Contains(string(l.Taste), `"list":"rows"`) {
		t.Errorf("a snooze beside a welcome: %+v", l)
	}
}

func TestASaveThatLosesTwiceAnswersAConflict(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	kits := []string{"lagoon", "onyx"}
	retries, losses := LookRetries(), LookConflicts()
	f.interleave(2, func() {
		f.mustLook(viewer, opLookSet, self(map[string]any{"kit": kits[0]}))
		kits = kits[1:]
	})
	_, err := f.look(viewer, opLookSet, self(map[string]any{"mode": "dark"}))
	f.rows.beforeWrite = nil
	var conflict *memql.StructuredError
	if !errors.As(err, &conflict) || conflict.Code != memql.ErrorCodeValidationFailed || conflict.Details["reason"] != "changed" {
		t.Fatalf("a save that lost twice: %v", err)
	}
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Kit != "onyx" || l.Mode != "" {
		t.Errorf("after the conflict: %+v", l)
	}
	// The first loss was made again; the second was not, and is counted apart.
	if n := LookRetries() - retries; n != 1 {
		t.Errorf("%d saves counted as made again, want 1", n)
	}
	if n := LookConflicts() - losses; n != 1 {
		t.Errorf("%d final losses counted, want 1", n)
	}
}

func TestTheStampStrictlyIncreases(t *testing.T) {
	f := newFixture(t)
	var last time.Time
	for i, mode := range []string{"dark", "light", "auto", "dark"} {
		f.mustLook(viewer, opLookSet, self(map[string]any{"mode": mode}))
		at, err := time.Parse(time.RFC3339Nano, text(f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer)), "updatedAt"))
		if err != nil || i > 0 && !at.After(last) {
			t.Fatalf("write %d in one clock tick: updatedAt %v after %v (%v)", i, at, last, err)
		}
		last = at
	}
}

func TestAStoredTasteKeepsItsKnownKeys(t *testing.T) {
	f := newFixture(t)
	f.mustLook(viewer, opLookSaveWelcome, welcome(emptyTaste, `[]`))
	row := f.rows.get(preferenceConcept, preferenceRowID(primaryAccount, viewer))
	delete(row, "id")
	row["taste"] = `{"v":1,"looks":{"gone":1,"paper":2},"traits":{"frame=nosuch":1,"frame=split":1},"ways":{"list":"grid","signin":"split","table":"rows"}}`
	f.rows.put(preferenceConcept, preferenceRowID(primaryAccount, viewer), row)
	want := `{"v":1,"looks":{"paper":2},"traits":{"frame=split":1},"ways":{"signin":"split"}}`
	if l := f.mustLook(viewer, opLookRead, self(nil)); string(l.Taste) != want || !l.Has || l.Effective.SignInWay != "split" {
		t.Errorf("taste %s, want the known keys kept: %s", l.Taste, want)
	}
}

func TestTheLookListsTheKitsOffered(t *testing.T) {
	type kit = lookKit
	builtins := func() []kit {
		var list []kit
		for _, k := range builtin.Builtin() {
			list = append(list, kit{ID: k.ID, Name: k.Label})
		}
		return list
	}
	for _, tc := range []struct {
		name string
		doc  string
		want func() []kit
	}{
		{"several", "", builtins},
		{"one", brandDoc("Harbor", "", nil), func() []kit { return []kit{{ID: "harbor", Name: "Harbor"}} }},
		{"one with no label", listDoc(kitJSON("v1:branding:brandKit:ABC123", "Harbor Co", "", "")), func() []kit { return []kit{{ID: "v1:branding:brandKit:ABC123", Name: "Harbor Co"}} }},
		{"none", "-", func() []kit { return []kit{{ID: "neutral", Name: testBrandName}} }},
	} {
		f := newFixture(t)
		switch tc.doc {
		case "":
			f.brands.docs[primaryAccount] = builtinDoc(t)
		case "-":
		default:
			f.brands.docs[primaryAccount] = tc.doc
		}
		want := tc.want()
		for _, op := range []string{opLookRead, opLookSnooze} {
			if l := f.mustLook(viewer, op, self(nil)); !reflect.DeepEqual(l.Kits, want) {
				t.Errorf("%s, %s: kits %+v, want %+v", tc.name, op, l.Kits, want)
			}
		}
		for _, k := range want {
			if l := f.mustLook(viewer, opLookSet, self(map[string]any{"kit": k.ID})); l.Kit != k.ID || l.Effective.Kit != k.ID || len(l.Kits) != len(want) {
				t.Errorf("%s: set kit %s: %+v", tc.name, k.ID, l)
			}
		}
	}
}

// between runs other once, after the guard passed the next write of a
// preference and before it is stored: two writers that both read one row.
func (f *fixture) between(other func()) {
	busy, done := false, false
	f.rows.betweenGuardAndStore = func(mutation string) {
		if mutation != savePreference || busy || done {
			return
		}
		busy, done = true, true
		other()
		busy = false
	}
}

func TestTwoWritersThatReadOneRowBothKeepTheirField(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.mustLook(viewer, opLookSet, self(map[string]any{"look": "paper"}))
	retries := LookRetries()
	f.between(func() { f.mustLook(viewer, opLookSet, self(map[string]any{"kit": "lagoon"})) })
	f.mustLook(viewer, opLookSet, self(map[string]any{"mode": "dark"}))
	f.rows.betweenGuardAndStore = nil
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Look != "paper" || l.Kit != "lagoon" || l.Mode != "dark" {
		t.Errorf("two writers of one row: %+v", l)
	}
	if n := LookRetries() - retries; n != 1 {
		t.Errorf("%d retries counted, want 1", n)
	}
	// Each stored write of the row came once: the first set, the kit, then
	// the mode after its retry.
	var modes []string
	for _, w := range f.rows.seen() {
		if w.mutation == savePreference {
			modes = append(modes, text(w.args, "kit")+"/"+text(w.args, "mode"))
		}
	}
	if !slices.Equal(modes, []string{"/", "lagoon/", "lagoon/dark"}) {
		t.Errorf("the writes stored: %v", modes)
	}
}

func TestTwoFirstSavesAtOnce(t *testing.T) {
	f := newFixture(t)
	f.brands.docs[primaryAccount] = builtinDoc(t)
	f.between(func() { f.mustLook(viewer, opLookSet, self(map[string]any{"kit": "lagoon"})) })
	f.mustLook(viewer, opLookSnooze, self(nil))
	f.rows.betweenGuardAndStore = nil
	if l := f.mustLook(viewer, opLookRead, self(nil)); l.Kit != "lagoon" || l.SnoozedAt == "" {
		t.Errorf("two first saves: %+v", l)
	}
}

// A person's look is never written unfenced: the guard refuses it.
func TestAnUnfencedWriteOfALookIsRefused(t *testing.T) {
	f := newFixture(t)
	err := write(as(viewer), f.rows, savePreference, map[string]any{
		"recordId": preferenceRowID(primaryAccount, viewer), "accountId": primaryAccount, "personId": viewer, "mode": "dark", "updatedAt": "2026-12-14T12:00:00Z",
	})
	if !errors.Is(err, memql.ErrCapabilityNotHeld) || f.rows.count(preferenceConcept) != 0 {
		t.Errorf("an unfenced write: %v", err)
	}
}

// TestTheSavesOfALookSayWhatAnEmptyTextIs holds the descriptions of the two
// operations that take a style, kit, room or mode to what an empty one means,
// as the store answers it (TestLookSaveWelcomeAsTheAccount): the account's.
func TestTheSavesOfALookSayWhatAnEmptyTextIs(t *testing.T) {
	data, err := tree.ReadFile("builtins.memql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, name := range []string{"interfaceLookSet", "interfaceLookSaveWelcome"} {
		at := strings.Index(text, "builtin "+name+" {")
		if at < 0 {
			t.Fatalf("no builtin %s", name)
		}
		from := strings.LastIndex(text[:at], "@description(")
		if from < 0 {
			t.Fatalf("builtin %s has no description", name)
		}
		said := text[from:at]
		if !strings.Contains(said, "an empty text") || !strings.Contains(said, "the account's") {
			t.Errorf("the description of %s does not say an empty text is the account's: %s", name, strings.TrimSpace(said))
		}
	}
}
