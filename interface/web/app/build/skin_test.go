package build_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
	"github.com/MemQL/OS/interface/web/app/build/skin"
)

const roomy = `/* The look's skin. */
@scope (.mi[data-look="tidy"]) to (:scope .mi) {
  /* The page. */
  :scope {
    background-color: var(--mi-c-sunken);
  }

  @container mi (width < 720px) {
    .mi-column {
      border: none;
    }
  }
}
`

func TestASkinComesOutMinifiedAndStillOneBlock(t *testing.T) {
	tree := fstest.MapFS{"src/draw/plain/skins/tidy.css": {Data: []byte(roomy)}}
	out, err := build.Skin(tree, "tidy", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) >= len(roomy) || bytes.Contains(out, []byte("/*")) || bytes.Contains(out, []byte("\n  ")) {
		t.Errorf("not minified:\n%s", out)
	}
	if !bytes.HasPrefix(out, []byte("@scope (.mi[data-look=")) && !bytes.HasPrefix(out, []byte("@scope(.mi[data-look=")) {
		t.Errorf("does not start with the @scope block:\n%s", out)
	}
	if problems := skin.Check("tidy", out); len(problems) != 0 {
		t.Errorf("the minified skin breaks the rules: %v\n%s", problems, out)
	}
	whole, err := build.Skin(tree, "tidy", false)
	if err != nil || string(whole) != roomy {
		t.Errorf("Skin without minify = %q, %v; want the file as it is", whole, err)
	}
}

func TestEverySkinOfTheTreeComesOutWithinTheRules(t *testing.T) {
	ids, err := build.Skins(webapp.Source())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ids, "tidy") {
		t.Fatalf("Skins() = %v, without tidy", ids)
	}
	for _, id := range ids {
		out, err := build.Skin(webapp.Source(), id, true)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if problems := skin.Check(id, out); len(problems) != 0 {
			t.Errorf("%s, minified, breaks the rules: %v", id, problems)
		}
	}
}

// What the minifier joins across a comment is a declaration the rules
// refuse. Such a skin is refused as written, for the comment, and as served,
// for what it becomes: either alone keeps it from being built.
func TestASkinIsCheckedAsWrittenAndAsServed(t *testing.T) {
	for _, line := range []string{
		".mi-action { opa/**/city: 0; }",
		".mi-action { dis/**/play: none; }",
		".mi-action { display: no/**/ne; }",
		".mi-action { visi/**/bility: hidden; }",
		".mi-action { co/**/lor: var(--mi-c-surface); }",
	} {
		css := "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n" + line + "\n}\n"
		tree := fstest.MapFS{"src/draw/plain/skins/tidy.css": {Data: []byte(css)}}
		if out, err := build.Skin(tree, "tidy", true); err == nil || !strings.Contains(err.Error(), "as written") {
			t.Errorf("%s: built as %q, %v; want refused as written", line, out, err)
		}
		if out, err := build.Skin(tree, "tidy", false); err == nil {
			t.Errorf("%s: the source given as %q, want refused", line, out)
		}
		t.Run(line, func(t *testing.T) {
			build.SkipTheWrittenCheck(t)
			if out, err := build.Skin(tree, "tidy", true); err == nil || !strings.Contains(err.Error(), "as served") {
				t.Errorf("with only the served check: built as %q, %v; want refused as served", out, err)
			}
		})
	}
}

func TestSkinsListsTheTree(t *testing.T) {
	tree := fstest.MapFS{
		"src/draw/plain/skins/tidy.css":   {Data: []byte(roomy)},
		"src/draw/plain/skins/square.css": {Data: []byte(roomy)},
		"src/draw/plain/skins/notes.txt":  {Data: []byte("not a skin")},
		"src/draw/plain/plain.css":        {Data: []byte(".mi{}")},
	}
	ids, err := build.Skins(tree)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []string{"square", "tidy"}) {
		t.Errorf("Skins() = %v, want [square tidy]", ids)
	}
	if ids, err := build.Skins(fstest.MapFS{"src/main.ts": {Data: []byte("")}}); err != nil || len(ids) != 0 {
		t.Errorf("a tree with no skins: %v, %v", ids, err)
	}
}

func TestAnUnknownSkinIsAnError(t *testing.T) {
	tree := fstest.MapFS{"src/draw/plain/skins/tidy.css": {Data: []byte(roomy)}, "src/x.css": {Data: []byte(roomy)}}
	for _, id := range []string{"nope", "", "Tidy", "../x", "../../x", "a/b", "tidy.css", ".tidy", "-tidy"} {
		if out, err := build.Skin(tree, id, true); err == nil {
			t.Errorf("Skin(%q) = %d bytes, no error", id, len(out))
		} else if !strings.Contains(err.Error(), "skin") {
			t.Errorf("Skin(%q): %v does not say it is a skin", id, err)
		}
	}
}

// TestTidyWritesItsFieldRulesForAllFieldControls holds the skin of the look
// tidy to field rules covering text boxes, text areas and selects, written
// as .mi-field :is(input, textarea, select), never as .mi-field input, and within the
// rules as written and minified.
func TestTidyWritesItsFieldRulesForAllFieldControls(t *testing.T) {
	written, err := build.Skin(webapp.Source(), "tidy", false)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(written, []byte(".mi-field :is(input, textarea, select)")) || bytes.Contains(written, []byte(".mi-field input")) {
		t.Fatalf("tidy's field rules are not written as .mi-field :is(input, textarea, select)")
	}
	if problems := skin.Check("tidy", written); len(problems) != 0 {
		t.Errorf("tidy as written breaks the rules: %v", problems)
	}
	minified, err := build.Skin(webapp.Source(), "tidy", true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(minified, []byte(":is(input,textarea,select)")) {
		t.Errorf("the minified tidy lost its :is(input,textarea,select):\n%s", minified)
	}
	if problems := skin.Check("tidy", minified); len(problems) != 0 {
		t.Errorf("tidy minified breaks the rules: %v", problems)
	}
}
