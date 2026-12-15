package taste_test

import (
	"slices"
	"testing"

	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
	"github.com/MemQL/OS/interface/taste"
)

// starters returns the starters of the sign-in screen.
func starters(t testing.TB) []screen.Arrangement {
	t.Helper()
	c, ok := identity.Screen("identity/sign-in")
	if !ok {
		t.Fatal("no sign-in screen")
	}
	var out []screen.Arrangement
	for _, m := range generate.Starters(c.Shape()) {
		out = append(out, m.Arrangement)
	}
	if len(out) < 3 {
		t.Fatalf("%d starters, want at least 3", len(out))
	}
	return out
}

func TestTraitsListTheFrameThenEachOptionInOrder(t *testing.T) {
	a := starters(t)[0]
	got := taste.Traits(a)
	if len(got) != 1+len(screen.AllOptions) {
		t.Fatalf("%d traits, want %d: %v", len(got), 1+len(screen.AllOptions), got)
	}
	if got[0] != "frame="+string(a.Frame) {
		t.Fatalf("first trait %q, want the frame", got[0])
	}
	for i, o := range screen.AllOptions {
		v, _ := a.Options.Get(o.Name)
		if got[i+1] != o.Name+"="+v {
			t.Fatalf("trait %d is %q, want %q", i+1, got[i+1], o.Name+"="+v)
		}
	}
	for _, want := range []string{"surface=" + a.Options.Surface, "align=" + a.Options.Align} {
		if !slices.Contains(got, want) {
			t.Fatalf("traits %v lack %q", got, want)
		}
	}
}

func TestKnownTrait(t *testing.T) {
	for _, trait := range []string{"frame=split", "frame=center", "surface=plain", "align=center"} {
		if !taste.KnownTrait(trait) {
			t.Errorf("KnownTrait(%q) is false", trait)
		}
	}
	for _, trait := range []string{"colour=red", "surface=glass", "frame=diagonal", "surfaceplain", "", "=", "frame=", "surface="} {
		if taste.KnownTrait(trait) {
			t.Errorf("KnownTrait(%q) is true", trait)
		}
	}
}
