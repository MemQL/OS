package skin_test

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/interface/look"
	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
	"github.com/MemQL/OS/interface/web/app/build/skin"
)

// Every skin the page carries keeps the rules, as written.
func TestEverySkinKeepsTheRules(t *testing.T) {
	ids, err := build.Skins(webapp.Source())
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		t.Fatal("the page carries no skin")
	}
	for _, id := range ids {
		css, err := fs.ReadFile(webapp.Source(), build.SkinPath(id))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range skin.Check(id, css) {
			t.Errorf("%s: %s", build.SkinPath(id), p)
		}
	}
}

// A look has "skin": true exactly when its skin's file is there.
func TestEveryLookWithASkinHasItsFileAndEveryFileItsLook(t *testing.T) {
	ids, err := build.Skins(webapp.Source())
	if err != nil {
		t.Fatal(err)
	}
	looks := map[string]bool{}
	for _, l := range look.Looks() {
		looks[l.ID] = l.Skin
	}
	for _, p := range skin.Agree(looks, ids) {
		t.Error(p)
	}
}

func TestAgreeFindsEachWayTheyDiffer(t *testing.T) {
	looks := map[string]bool{"quiet": false, "tidy": true, "square": true, "paper": false}
	got := skin.Agree(looks, []string{"tidy", "paper", "nobody"})
	want := []string{"square", "paper", "nobody"}
	if len(got) != len(want) {
		t.Fatalf("Agree = %q, want one problem naming each of %v", got, want)
	}
	for _, id := range want {
		if !strings.Contains(fmt.Sprint(got), id) {
			t.Errorf("Agree = %q, nothing names %s", got, id)
		}
	}
	if got := skin.Agree(map[string]bool{"quiet": false, "tidy": true}, []string{"tidy"}); len(got) != 0 {
		t.Errorf("looks and skins that agree: %q", got)
	}
}

// A file in the skins' folder whose name is no look's id is not a skin that
// can be served or checked: Skins reports it, so it escapes neither test.
func TestASkinWhoseNameIsNoIDIsAnError(t *testing.T) {
	for _, name := range []string{"Tidy.css", "tidy two.css", "-tidy.css", "ti_dy.css"} {
		tree := fstest.MapFS{"src/draw/plain/skins/" + name: {Data: []byte("")}, "src/draw/plain/skins/tidy.css": {Data: []byte("")}}
		if ids, err := build.Skins(tree); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("Skins with %s = %v, %v; want an error naming it", name, ids, err)
		}
	}
}
