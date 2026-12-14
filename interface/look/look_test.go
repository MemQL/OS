package look_test

import (
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/look"
)

func quiet(t *testing.T) look.Look {
	t.Helper()
	l, ok := look.ByID("quiet")
	if !ok {
		t.Fatal(`no look "quiet"`)
	}
	return l
}

func TestTwoLooksShip(t *testing.T) {
	var ids []string
	for _, l := range look.Looks() {
		ids = append(ids, l.ID)
		if err := l.Check(); err != nil {
			t.Errorf("look %s: %v", l.ID, err)
		}
	}
	if !slices.Equal(ids, []string{"quiet", "paper"}) {
		t.Fatalf("looks %v, want [quiet paper]", ids)
	}
	for _, id := range ids {
		if l, ok := look.ByID(id); !ok || l.ID != id {
			t.Errorf("ByID(%q) = %q, %v", id, l.ID, ok)
		}
	}
	if _, ok := look.ByID("loud"); ok {
		t.Error(`ByID("loud") found a look`)
	}
}

func TestLookCheckRefuses(t *testing.T) {
	cases := map[string]func(*look.Look){
		"control height 40": func(l *look.Look) { l.Control.Height["compact"] = 40 },
		"body 15":           func(l *look.Look) { l.Type.Size["body"] = 15 },
		"space out of order": func(l *look.Look) {
			l.Space = []int{0, 8, 4, 12, 16, 24, 32, 48, 64, 96}
		},
		"raise 1.2":         func(l *look.Look) { l.Colour.Raise = 1.2 },
		`problem.light red`: func(l *look.Look) { l.Colour.Problem.Light = "red" },
		"mark.medium 20":    func(l *look.Look) { l.BrandSizes.Mark["medium"] = 20 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			l := quiet(t)
			change(&l)
			if err := l.Check(); err == nil {
				t.Fatal("Check passed")
			}
		})
	}
	// Changing a copy leaves the shipped look as it was.
	if err := quiet(t).Check(); err != nil {
		t.Fatalf("shipped quiet: %v", err)
	}
}
