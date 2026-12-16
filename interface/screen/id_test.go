package screen_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/screen"
)

// pinnedA is A's id. It changes only if the arrangement format, the options
// A holds or the shape hash of add-passkey changes, and then every saved id
// changes with it. The six pieces' options left it as it was: A places no
// piece, so it is hashed without them.
const pinnedA = "c316a7bbab66b9bcebfab51fa7c048b84a1426f49955c3a6bc39cb22cddb9e0f"

func TestIDIsStableAndDistinct(t *testing.T) {
	a := baseA(t)
	id := a.ID()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(id) {
		t.Fatalf("ID = %q, want 64 lower-case hex characters", id)
	}
	if id != pinnedA {
		t.Fatalf("ID = %s, want the pinned %s", id, pinnedA)
	}
	wider := with(a, func(a *screen.Arrangement) { a.Options.Width = "wide" })
	if wider.ID() == id {
		t.Fatal("changing width kept the id")
	}
	first, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(with(a, func(*screen.Arrangement) {}))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("two marshals differ:\n%s\n%s", first, second)
	}
}

// piecesAtFirst is how an arrangement writes the six pieces' options, each
// at its first value: last among its options.
const piecesAtFirst = `,"figures":"tiles","shares":"pie","calendar":"month","links":"web","process":"across","groups":"board"`

// formerJSON is the arrangement as JSON without the six pieces' options, as
// every arrangement was written before they joined.
func formerJSON(t testing.TB, a screen.Arrangement) string {
	t.Helper()
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	former := strings.Replace(string(data), piecesAtFirst, "", 1)
	if former == string(data) {
		t.Fatalf("the arrangement does not hold the six options as %s: %s", piecesAtFirst, data)
	}
	return former
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// An arrangement that places no piece, with each piece's option at its first
// value, is hashed as it was written before the pieces joined, byte for
// byte: so a version saved then keeps its id.
func TestAnArrangementThatPlacesNoPieceKeepsItsFormerID(t *testing.T) {
	for name, a := range map[string]screen.Arrangement{"A": baseA(t), "B": baseB(t), "C": baseC(t), "D": baseD(t)} {
		if got, want := a.ID(), hashOf([]byte(formerJSON(t, a))); got != want {
			t.Errorf("%s: ID = %s, want the hash of its former form %s", name, got, want)
		}
	}
	// A list's arrangement places no piece either.
	s := listShape()
	list := centerOf(t, s, "brand", "title", "collection", "actions")
	if err := screen.Check(list, s); err != nil {
		t.Fatal(err)
	}
	if got, want := list.ID(), hashOf([]byte(formerJSON(t, list))); got != want {
		t.Errorf("a list: ID = %s, want the hash of its former form %s", got, want)
	}
}

// An arrangement that places a piece is hashed whole, its six pieces'
// options with the rest. So is one that places none but holds a piece's
// option at another value than its first: no two arrangements share an id.
func TestAnArrangementWithAPieceIsHashedWhole(t *testing.T) {
	s := pieceShape("figures")
	a := centerOf(t, s, "brand", "title", "figures")
	if err := screen.Check(a, s); err != nil {
		t.Fatal(err)
	}
	whole, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := a.ID(), hashOf(whole); got != want {
		t.Errorf("figures placed: ID = %s, want the hash of the whole %s", got, want)
	}
	if a.ID() == hashOf([]byte(formerJSON(t, a))) {
		t.Error("an arrangement with figures was hashed without the pieces' options")
	}
	hero := with(a, func(a *screen.Arrangement) { a.Options.Figures = "hero" })
	if hero.ID() == a.ID() {
		t.Error("drawing the figures another way kept the id")
	}

	bars := with(baseA(t), func(a *screen.Arrangement) { a.Options.Shares = "bars" })
	whole, err = json.Marshal(bars)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bars.ID(), hashOf(whole); got != want || got == pinnedA {
		t.Errorf("A with shares bars: ID = %s, want the hash of the whole %s, not A's", got, want)
	}
}

// StoredJSON is what ID hashes and what a version keeps: an arrangement that
// places no piece in its former form, byte for byte, and one that places a
// piece whole. ParseArrangement reads either back as the same arrangement.
func TestStoredJSONIsWhatIDHashes(t *testing.T) {
	a := baseA(t)
	if got, want := string(a.StoredJSON()), formerJSON(t, a); got != want {
		t.Errorf("A is stored as\n%s\nwant its former form\n%s", got, want)
	}
	figures := centerOf(t, pieceShape("figures"), "brand", "title", "figures")
	whole, err := json.Marshal(figures)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(figures.StoredJSON()); got != string(whole) {
		t.Errorf("an arrangement with figures is stored as\n%s\nwant it whole\n%s", got, whole)
	}
	for name, x := range map[string]screen.Arrangement{"A": a, "figures": figures} {
		if got := hashOf(x.StoredJSON()); got != x.ID() {
			t.Errorf("%s: its stored JSON hashes to %s, its ID is %s", name, got, x.ID())
		}
		back, err := screen.ParseArrangement(x.StoredJSON())
		if err != nil || back.Options != x.Options || !maps.EqualFunc(back.Regions, x.Regions, slices.Equal) || back.ID() != x.ID() {
			t.Errorf("%s reads back as %+v (%v)", name, back, err)
		}
	}
}
