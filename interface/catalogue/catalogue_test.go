package catalogue

import (
	"testing"
)

func TestCatalogueListsTheScreens(t *testing.T) {
	want := []struct{ name, label string }{
		{"identity/sign-in", "Sign in"},
		{"identity/add-passkey", "Add a passkey"},
		{"identity/signed-out", "Signed out"},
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
