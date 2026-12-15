package catalogue

import (
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/look"
	"github.com/MemQL/OS/interface/screen"
)

func TestCatalogueListsTheScreens(t *testing.T) {
	want := []struct{ name, label string }{
		{"identity/sign-in", "Sign in"},
		{"identity/add-passkey", "Add a passkey"},
		{"identity/signed-out", "Signed out"},
		{"os/home", "Home"},
		{"os/screens", "Screens"},
		{"os/sandbox", "Sandbox"},
		{"os/look", "Your look"},
	}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("the catalogue has %d screens, want %d", len(all), len(want))
	}
	for i, w := range want {
		e := all[i]
		if e.Contents.Screen != w.name || e.Label != w.label {
			t.Errorf("entry %d is %q %q, want %q %q", i, e.Contents.Screen, e.Label, w.name, w.label)
		}
		if err := e.Contents.Check(); err != nil {
			t.Errorf("%s: %v", w.name, err)
		}
		if before := i < 3; e.Contents.BeforeSignIn != before {
			t.Errorf("%s: beforeSignIn %t, want %t", w.name, e.Contents.BeforeSignIn, before)
		}
		got, ok := Screen(w.name)
		if !ok || got.Label != w.label || got.Contents.Screen != w.name {
			t.Errorf("Screen(%q) = %q %q %t", w.name, got.Contents.Screen, got.Label, ok)
		}
	}
	if _, ok := Screen("identity/nosuch"); ok {
		t.Error("an unknown screen was found")
	}
}

func TestCatalogueGivesCopies(t *testing.T) {
	first := All()
	first[0].Label = "changed"
	first[0].Contents.Steps[0].Title = "changed"
	first[0].Contents.Words = map[string]string{"changed": "changed"}
	if len(first[0].Contents.Steps[0].Actions) > 0 {
		first[0].Contents.Steps[0].Actions[0].Label = "changed"
	}
	one, _ := Screen("identity/sign-in")
	one.Contents.Steps[0].Title = "changed too"

	again := All()
	if again[0].Label != "Sign in" {
		t.Errorf("the label became %q", again[0].Label)
	}
	step := again[0].Contents.Steps[0]
	if step.Title == "changed" || step.Title == "changed too" {
		t.Errorf("the step's title became %q", step.Title)
	}
	if len(step.Actions) > 0 && step.Actions[0].Label == "changed" {
		t.Error("an action's label changed")
	}
	if again[0].Contents.Words["changed"] != "" {
		t.Error("the words changed")
	}
	if again, _ := Screen("identity/sign-in"); again.Contents.Steps[0].Title == "changed too" {
		t.Error("Screen gave the catalogue's own contents")
	}
}

func TestSignedInScreensHaveStarters(t *testing.T) {
	for _, name := range []string{"os/home", "os/screens", "os/sandbox", "os/look"} {
		e, ok := Screen(name)
		if !ok {
			t.Fatalf("no screen %s", name)
		}
		s := e.Contents.Shape()
		made := generate.Starters(s)
		if len(made) < 6 {
			t.Errorf("%s: %d starters, want at least 6", name, len(made))
		}
		for _, m := range made {
			if err := screen.Check(m.Arrangement, s); err != nil {
				t.Errorf("%s %s: %v", name, m.Origin.Choices["name"], err)
			}
		}
	}
}

func TestCatalogueGivesCopiesOfLists(t *testing.T) {
	first, _ := Screen("os/screens")
	var manage *screen.Step
	for i := range first.Contents.Steps {
		if first.Contents.Steps[i].ID == "manage" {
			manage = &first.Contents.Steps[i]
		}
	}
	if manage == nil || manage.Collection == nil || len(manage.Fields) < 3 || len(manage.Fields[2].Options) == 0 {
		t.Fatal("os/screens has no step manage with a collection and a choice with options")
	}
	manage.Collection.Label = "changed"
	manage.Collection.Actions[0].Label = "changed"
	manage.Fields[2].Options[0].Label = "changed"
	home, _ := Screen("os/home")
	home.Contents.Steps[1].Facts[0].Label = "changed"

	again, _ := Screen("os/screens")
	for _, s := range again.Contents.Steps {
		if s.ID != "manage" {
			continue
		}
		if s.Collection.Label == "changed" || s.Collection.Actions[0].Label == "changed" || s.Fields[2].Options[0].Label == "changed" {
			t.Error("a change to a copy reached the catalogue")
		}
	}
	if h, _ := Screen("os/home"); h.Contents.Steps[1].Facts[0].Label == "changed" {
		t.Error("a fact's label changed")
	}
}

func TestScreensProblemSaysARefusal(t *testing.T) {
	e, ok := Screen("os/screens")
	if !ok {
		t.Fatal("no screen os/screens")
	}
	for _, s := range e.Contents.Steps {
		if s.ID != "problem" {
			continue
		}
		for _, n := range s.Notices {
			if n.ID == "refused" {
				if n.Tone != "problem" || n.Text != "Your account can't see these screens." {
					t.Fatalf("the notice refused is %q %q", n.Tone, n.Text)
				}
				return
			}
		}
		t.Fatal("the step problem of os/screens has no notice refused")
	}
	t.Fatal("os/screens has no step problem")
}

// TestYourLookSaysItsWords holds os/look to the brief: its title and lead,
// the four choices whose options the flow supplies, Home, and a problem step
// with Try again; and home offers it.
func TestYourLookSaysItsWords(t *testing.T) {
	e, ok := Screen("os/look")
	if !ok {
		t.Fatal("no screen os/look")
	}
	var steps []string
	for _, s := range e.Contents.Steps {
		steps = append(steps, s.ID)
		switch s.ID {
		case "look":
			if s.Title != "Your look" || s.Lead != "How your screens are drawn. A change is saved at once." {
				t.Errorf("the step look says %q %q", s.Title, s.Lead)
			}
			want := [][2]string{{"look", "Style"}, {"kit", "Colour"}, {"density", "Room"}, {"mode", "Light or dark"}}
			if len(s.Fields) != len(want) {
				t.Fatalf("%d fields, want %d", len(s.Fields), len(want))
			}
			for i, w := range want {
				f := s.Fields[i]
				if f.ID != w[0] || f.Label != w[1] || f.Kind != "choice" || len(f.Options) != 0 || f.Does == "" {
					t.Errorf("field %d is %q %q %q with %d options, does %q", i, f.ID, f.Label, f.Kind, len(f.Options), f.Does)
				}
			}
			if len(s.Actions) != 1 || s.Actions[0].Label != "Home" || s.Actions[0].Weight != "quiet" {
				t.Errorf("the step look's actions are %+v", s.Actions)
			}
		case "problem":
			if len(s.Actions) == 0 || s.Actions[0].Label != "Try again" || s.Actions[0].Weight != "primary" {
				t.Errorf("the step problem's actions are %+v", s.Actions)
			}
		}
	}
	if len(steps) != 3 || steps[0] != "loading" || steps[1] != "look" || steps[2] != "problem" {
		t.Errorf("the steps are %v", steps)
	}
	home, _ := Screen("os/home")
	found := false
	for _, a := range home.Contents.Steps[1].Actions {
		if a.Label == "Your look" && a.Weight == "secondary" && a.Does == "openLook" {
			found = true
		}
	}
	if !found {
		t.Error("home has no secondary action Your look that does openLook")
	}
}

// The Screens page names each look of its Look choice by a word of its own
// screen, so it needs no other read to name them. Every look has one, and it
// is the look's name.
func TestScreensNamesEveryLookByAWord(t *testing.T) {
	e, ok := Screen("os/screens")
	if !ok {
		t.Fatal("no screen os/screens")
	}
	for _, l := range look.Looks() {
		got, has := e.Contents.Words["look-"+l.ID]
		if !has {
			t.Errorf("os/screens has no word look-%s", l.ID)
			continue
		}
		if got != l.Name {
			t.Errorf("os/screens word look-%s is %q, want the look's name %q", l.ID, got, l.Name)
		}
	}
}
