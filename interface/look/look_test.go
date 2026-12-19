package look_test

import (
	"slices"
	"strings"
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

func TestThreeLooksShip(t *testing.T) {
	var ids []string
	for _, l := range look.Looks() {
		ids = append(ids, l.ID)
		if err := l.Check(); err != nil {
			t.Errorf("look %s: %v", l.ID, err)
		}
	}
	if !slices.Equal(ids, []string{"quiet", "tidy", "square", "grouped", "paper", "tonal", "soft", "glass", "bold", "playful", "raised", "swiss", "terminal", "editorial", "blueprint", "sketch", "classic"}) {
		t.Fatalf("looks %v, want [quiet tidy square grouped paper tonal soft glass bold playful raised swiss terminal editorial blueprint sketch]", ids)
	}
	want := map[string]struct {
		family string
		place  int
		label  string
		skin   bool
	}{
		"quiet":   {"plain", 1, "Crisp and simple", false},
		"tidy":    {"plain", 2, "Neat and light", true},
		"paper":   {"soft", 1, "Soft, with serif titles", false},
		"tonal":   {"soft", 2, "Rounded and tinted", true},
		"soft":    {"soft", 3, "Soft and raised", true},
		"glass":   {"soft", 4, "Frosted glass", true},
		"square":  {"plain", 3, "Square and businesslike", true},
		"grouped": {"plain", 4, "Grouped lists", true},
		"bold":    {"strong", 1, "Bold outlines", true},
		"playful": {"strong", 2, "Round and friendly", true},
		"raised":  {"strong", 3, "Cards and shadows", true},
		"swiss":   {"strong", 4, "Big type, strict grid", true},

		"terminal":  {"character", 1, "Like a terminal", true},
		"editorial": {"character", 2, "Like a magazine", true},
		"blueprint": {"character", 3, "Like a drawing", true},
		"sketch":    {"character", 4, "Hand-drawn", true},
		"classic":   {"character", 5, "MemQL OS style", true},
	}
	for _, l := range look.Looks() {
		w := want[l.ID]
		if l.Name == "" || l.Family != w.family || l.Place != w.place || l.Label != w.label || l.Skin != w.skin {
			t.Errorf("look %s: name %q, family %q, place %d, label %q, skin %v; want %q, %d, %q, %v",
				l.ID, l.Name, l.Family, l.Place, l.Label, l.Skin, w.family, w.place, w.label, w.skin)
		}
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

func TestFamilies(t *testing.T) {
	if got := look.Families(); !slices.Equal(got, []string{"plain", "soft", "strong", "character"}) {
		t.Fatalf("Families() = %v", got)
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
		`family "loud"`:     func(l *look.Look) { l.Family = "loud" },
		"no family":         func(l *look.Look) { l.Family = "" },
		"place 0":           func(l *look.Look) { l.Place = 0 },
		"empty label":       func(l *look.Look) { l.Label = "" },
		"label of 41":       func(l *look.Look) { l.Label = strings.Repeat("é", 41) },
		"sink 0":            func(l *look.Look) { l.Colour.Sink = 0 },
		"sink 1":            func(l *look.Look) { l.Colour.Sink = 1 },
		"wash 0":            func(l *look.Look) { l.Colour.Wash = 0 },
		"wash 1":            func(l *look.Look) { l.Colour.Wash = 1 },
		"line 4":            func(l *look.Look) { l.Shape.Line = 4 },
		"line 0":            func(l *look.Look) { l.Shape.Line = 0 },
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
	// A line of 1 and a line of 3 pixels are the thinnest and the thickest.
	for _, w := range []int{1, 3} {
		l := quiet(t)
		l.Shape.Line = w
		if err := l.Check(); err != nil {
			t.Errorf("a line of %d: %v", w, err)
		}
	}
	// A label of 40 characters is the longest a look may have.
	l := quiet(t)
	l.Label = strings.Repeat("é", 40)
	if err := l.Check(); err != nil {
		t.Errorf("a label of 40: %v", err)
	}
	// Changing a copy leaves the shipped look as it was.
	if err := quiet(t).Check(); err != nil {
		t.Fatalf("shipped quiet: %v", err)
	}
}

func TestClassicLook(t *testing.T) {
	for _, l := range look.Looks() {
		if l.ID == "classic" && l.Type.Size["body"] == 16 && l.Shape.Panel == 16 && l.Shape.Control == 10 && strings.Contains(l.Type.Text, "Inter") {
			return
		}
	}
	t.Fatal("Classic style missing")
}
