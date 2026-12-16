package view_test

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/examples"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/taste"
	"github.com/MemQL/OS/interface/view"
)

// twoKits are a default kit with a mark for each mode, and a second with
// one mark for both.
func twoKits() []view.OfferedKit {
	mode := func(background, text, accent, onAccent string) look.Mode {
		return look.Mode{Background: background, Text: text, Accent: accent, OnAccent: onAccent}
	}
	return []view.OfferedKit{
		{ID: "harbor", Brand: view.Brand{Name: "Harbor", Kit: "harbor", Label: "Harbor blue", Mark: mark, MarkDark: darkMark}, Kit: look.Kit{
			Light: mode("#F7F9FC", "#101828", "#1D4ED8", "#FFFFFF"),
			Dark:  mode("#0B1220", "#E6EAF2", "#7AA2FF", "#0B1220"),
		}},
		{ID: "neutral", Brand: view.Brand{Name: "Harbor", Kit: "neutral", Label: "Grey", Mark: mark}, Kit: look.Neutral()},
	}
}

// threeLooks are the first three looks.
func threeLooks() []look.Look { return look.Looks()[:3] }

func TestWelcomeHoldsEveryPart(t *testing.T) {
	kits, looks, kinds := twoKits(), threeLooks(), examples.Kinds()
	w := view.NewWelcome(kits, looks, kinds)
	if w.Format != 1 || w.Brand != "Harbor" || w.Draw != "plain" {
		t.Errorf("format %d, brand %q, draw %q", w.Format, w.Brand, w.Draw)
	}
	wantKits := []view.WelcomeKit{
		{ID: "harbor", Name: "Harbor", Label: "Harbor blue", Mark: mark, MarkDark: darkMark},
		{ID: "neutral", Name: "Harbor", Label: "Grey", Mark: mark},
	}
	if !reflect.DeepEqual(w.Kits, wantKits) {
		t.Errorf("the kits are %+v", w.Kits)
	}
	if len(w.Looks) != len(looks) {
		t.Fatalf("%d looks, want %d", len(w.Looks), len(looks))
	}
	for i, l := range looks {
		got := w.Looks[i]
		if got.ID != l.ID || got.Name != l.Name || got.Label != l.Label || got.Family != l.Family ||
			!reflect.DeepEqual(got.Values, view.Values(l)) {
			t.Errorf("look %d is %+v, want %s", i, got, l.ID)
		}
		// Every look has colours for every kit, worked out as a view's are.
		if len(w.Colours[l.ID]) != len(kits) {
			t.Errorf("look %s has colours for %d kits", l.ID, len(w.Colours[l.ID]))
		}
		for _, k := range kits {
			want := view.Colours{Light: look.Derive(l, k.Kit.Light, false), Dark: look.Derive(l, k.Kit.Dark, true)}
			if got := w.Colours[l.ID][k.ID]; got != want {
				t.Errorf("look %s, kit %s: colours %+v, want %+v", l.ID, k.ID, got, want)
			}
		}
	}
	if len(w.Colours) != len(looks) {
		t.Errorf("colours for %d looks", len(w.Colours))
	}
	if len(w.Kinds) != len(kinds) {
		t.Fatalf("%d kinds, want %d", len(w.Kinds), len(kinds))
	}
	for i, k := range kinds {
		got := w.Kinds[i]
		if got.ID != k.ID || got.Name != k.Name || got.Group != k.Group || got.Room != k.Room ||
			!reflect.DeepEqual(got.Contents, k.Contents) || !reflect.DeepEqual(got.State, k.State) || len(got.Ways) != len(k.Ways) {
			t.Errorf("kind %d is %s, want %s", i, got.ID, k.ID)
			continue
		}
		for j, way := range k.Ways {
			g := got.Ways[j]
			if g.ID != way.ID || g.Label != way.Label || !reflect.DeepEqual(g.Arrangement, way.Arrangement) {
				t.Errorf("kind %s, way %d is %s, want %s", k.ID, j, g.ID, way.ID)
			}
			// Every way has its traits, each one known.
			if len(g.Traits) == 0 || !slices.Equal(g.Traits, taste.Traits(way.Arrangement)) {
				t.Errorf("kind %s, way %s: traits %q", k.ID, way.ID, g.Traits)
			}
			for _, trait := range g.Traits {
				if !taste.KnownTrait(trait) {
					t.Errorf("kind %s, way %s: the trait %q is not known", k.ID, way.ID, trait)
				}
			}
		}
	}
}

// Made once and worn with kits, the parts that depend on the code alone give
// the same document as a document made in one go.
func TestWelcomePartsWornWithKitsAreTheDocument(t *testing.T) {
	parts := view.WelcomeParts(look.Looks(), examples.Kinds())
	for _, kits := range [][]view.OfferedKit{twoKits(), twoKits()[1:]} {
		if got, want := parts.With(kits), view.NewWelcome(kits, look.Looks(), examples.Kinds()); !reflect.DeepEqual(got, want) {
			t.Errorf("with %d kits the documents differ", len(kits))
		}
	}
}

// A kit whose id comes again is offered once, the first time.
func TestWelcomeOffersAKitOnce(t *testing.T) {
	kits := append(twoKits(), view.OfferedKit{ID: "harbor", Brand: view.Brand{Name: "Other"}, Kit: look.Neutral()})
	w := view.NewWelcome(kits, threeLooks(), examples.Kinds())
	if len(w.Kits) != 2 || w.Kits[0].Name != "Harbor" {
		t.Errorf("the kits are %+v", w.Kits)
	}
	l := threeLooks()[0]
	if got := w.Colours[l.ID]["harbor"].Light.Background; got != "#F7F9FC" {
		t.Errorf("harbor's background is %s, not the first harbor's", got)
	}
}

// The document's field names, at each level, as the page's types declare
// them in src/welcome/types.ts. Both the Go document and the TypeScript are
// held to this list, so a rename on either side fails.
var welcomeFields = map[string][]string{
	"WelcomeDoc":   {"format", "brand", "kits", "looks", "colours", "kinds", "draw", "account"},
	"Applied":      {"look", "kit", "density"},
	"WelcomeKit":   {"id", "name", "label", "mark", "markDark"},
	"WelcomeLook":  {"id", "name", "label", "family", "values"},
	"WelcomeKind":  {"id", "name", "group", "contents", "state", "ways", "room"},
	"WelcomeWay":   {"id", "label", "arrangement", "traits"},
	"WelcomeState": {"step", "values", "facts", "options", "items", "pieces"},
}

// optional are the fields a document may leave out.
var optional = map[string]bool{
	"WelcomeDoc.account": true, "WelcomeKit.mark": true, "WelcomeKit.markDark": true, "WelcomeKind.room": true,
	"WelcomeState.values": true, "WelcomeState.facts": true, "WelcomeState.options": true, "WelcomeState.items": true,
	"WelcomeState.pieces": true,
}

// keysOf are an object's keys, sorted.
func keysOf(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(m))
}

// holdsFields fails when the object has a key the type does not declare, or
// lacks one the type requires.
func holdsFields(t *testing.T, typ string, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", typ, err)
	}
	for k := range m {
		if !slices.Contains(welcomeFields[typ], k) {
			t.Errorf("%s has the field %q, which the page's type does not declare", typ, k)
		}
	}
	for _, k := range welcomeFields[typ] {
		if _, ok := m[k]; !ok && !optional[typ+"."+k] {
			t.Errorf("%s lacks the field %q", typ, k)
		}
	}
	return m
}

func TestWelcomeHasThePageTypesFieldNames(t *testing.T) {
	w := view.NewWelcome(twoKits(), threeLooks(), examples.Kinds())
	w.Account = &view.WelcomeAccount{Look: w.Looks[0].ID, Kit: w.Kits[0].ID, Density: "normal"}
	raw, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	doc := holdsFields(t, "WelcomeDoc", raw)
	holdsFields(t, "Applied", doc["account"])
	var kits, looks, kinds []json.RawMessage
	for field, into := range map[string]*[]json.RawMessage{"kits": &kits, "looks": &looks, "kinds": &kinds} {
		if err := json.Unmarshal(doc[field], into); err != nil {
			t.Fatalf("%s: %v", field, err)
		}
	}
	for _, k := range kits {
		holdsFields(t, "WelcomeKit", k)
	}
	for _, l := range looks {
		holdsFields(t, "WelcomeLook", l)
	}
	var colours map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc["colours"], &colours); err != nil {
		t.Fatal(err)
	}
	for id, byKit := range colours {
		for kit, c := range byKit {
			if got := keysOf(t, c); !slices.Equal(got, []string{"dark", "light"}) {
				t.Errorf("colours of %s in %s: %q", kit, id, got)
			}
		}
	}
	room := false
	for _, k := range kinds {
		m := holdsFields(t, "WelcomeKind", k)
		_, has := m["room"]
		room = room || has
		holdsFields(t, "WelcomeState", m["state"])
		var ways []json.RawMessage
		if err := json.Unmarshal(m["ways"], &ways); err != nil {
			t.Fatal(err)
		}
		for _, w := range ways {
			holdsFields(t, "WelcomeWay", w)
		}
	}
	if !room {
		t.Error("no kind has a room")
	}
}

// The page's types declare exactly the fields of the list.
func TestThePageTypesHaveTheWelcomeFieldNames(t *testing.T) {
	src, err := os.ReadFile("../web/app/src/welcome/types.ts")
	if err != nil {
		t.Fatal(err)
	}
	field := regexp.MustCompile(`(?m)^  (\w+)\??:`)
	for typ, want := range welcomeFields {
		start := strings.Index(string(src), "export interface "+typ+" {")
		if start < 0 {
			t.Errorf("types.ts declares no interface %s", typ)
			continue
		}
		body := string(src[start:])
		body = body[:strings.Index(body, "\n}")]
		var got []string
		for _, m := range field.FindAllStringSubmatch(body, -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("types.ts: %s has the fields %q, want %q", typ, got, want)
		}
	}
}
