package generate_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
)

func arrangements(made []generate.Made) []screen.Arrangement {
	var out []screen.Arrangement
	for _, m := range made {
		out = append(out, m.Arrangement)
	}
	return out
}

func ids(made []generate.Made) []string {
	var out []string
	for _, m := range made {
		out = append(out, m.ID)
	}
	return out
}

func TestMoreIsRepeatable(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	have := arrangements(generate.Starters(s))[:3]
	first := generate.More(s, have, nil, 42, 6)
	second := generate.More(s, have, nil, 42, 6)
	if len(first) != 6 {
		t.Fatalf("%d versions, want 6", len(first))
	}
	if !slices.Equal(ids(first), ids(second)) {
		t.Fatalf("the same call gave %v then %v", ids(first), ids(second))
	}
	checkMade(t, s, first)
	for _, m := range first {
		want := map[string]string{"source": "space"}
		if m.Origin.By != "rules" || m.Origin.Generator != generate.Generator || m.Origin.Seed != 42 ||
			!maps.Equal(m.Origin.Choices, want) {
			t.Errorf("origin = %+v", m.Origin)
		}
	}
	one := generate.More(s, nil, nil, 1, 1)
	two := generate.More(s, nil, nil, 2, 1)
	if len(one) != 1 || len(two) != 1 {
		t.Fatalf("got %d and %d versions, want 1 each", len(one), len(two))
	}
	if one[0].ID == two[0].ID {
		t.Errorf("seeds 1 and 2 gave the same first version %s", one[0].ID)
	}
}

func TestMoreNeverRepeatsOrOffersDisliked(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	have := arrangements(generate.Starters(s))
	first := generate.More(s, have, nil, 7, 5)
	again := generate.More(s, have, ids(first), 7, 5)
	if len(first) != 5 || len(again) != 5 {
		t.Fatalf("got %d and %d versions, want 5 each", len(first), len(again))
	}
	excluded := map[string]bool{}
	for _, a := range have {
		excluded[a.ID()] = true
	}
	for _, id := range ids(first) {
		if excluded[id] {
			t.Errorf("first offers %s, which the screen has", id)
		}
		excluded[id] = true
	}
	for _, id := range ids(again) {
		if excluded[id] {
			t.Errorf("again offers %s, which the screen has or was disliked", id)
		}
	}
}

func TestMoreGivesDifferentLookingVersions(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	have := arrangements(generate.Starters(s))[:1] // centered-panel
	made := generate.More(s, have, nil, 3, 6)
	if len(made) != 6 {
		t.Fatalf("%d versions, want 6", len(made))
	}
	if d := generate.Distance(have[0], made[0].Arrangement); d < 8 {
		t.Errorf("the first version is at distance %d from centered-panel, want 8 or more", d)
	}
	for i, a := range made {
		for _, b := range made[i+1:] {
			if d := generate.Distance(a.Arrangement, b.Arrangement); d < 4 {
				t.Errorf("two versions at distance %d, want 4 or more", d)
			}
		}
	}
}

func TestMoreStopsWhenTheSpaceIsSpent(t *testing.T) {
	s := smallestShape
	have := arrangements(generate.Starters(s))
	space := generate.Space(s)
	made := generate.More(s, have, nil, 5, len(space)+10)
	if want := len(space) - len(have); len(made) != want {
		t.Fatalf("%d versions, want %d", len(made), want)
	}
	checkMade(t, s, made)
	for _, a := range have {
		if slices.Contains(ids(made), a.ID()) {
			t.Errorf("offers %s, which the screen has", a.ID())
		}
	}
}

func TestMoreOfNothing(t *testing.T) {
	s := shapeOf(t, "identity/sign-in")
	if made := generate.More(s, nil, nil, 1, 0); len(made) != 0 {
		t.Errorf("n = 0 gave %d versions", len(made))
	}
}
