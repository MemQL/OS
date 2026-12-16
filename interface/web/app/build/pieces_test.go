package build_test

import (
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/OS/interface/web/app/build"
)

// piecesDir is the pieces' folder in the page's tree: a bundle of its own,
// loaded only when a screen first has a piece.
const piecesDir = "src/pieces/"

// The first bundle and the welcome's hold nothing of the pieces, so a kind
// of piece makes neither grow.
func TestTheFirstAndTheWelcomeBundlesHoldNothingOfThePieces(t *testing.T) {
	for _, entry := range []string{"src/main.ts", "src/welcome/main.ts"} {
		for _, f := range holds(t, entry, piecesDir) {
			t.Errorf("the bundle %s holds %s", entry, f)
		}
	}
}

// The pieces' bundle is made of the pieces' own files only.
func TestThePiecesBundleHoldsOnlyThePieces(t *testing.T) {
	for _, f := range strays(t, "src/pieces/main.ts", piecesDir) {
		t.Errorf("the pieces' bundle holds %s", f)
	}
}

// Nothing under src/ outside src/pieces/ imports a value from it (import
// type is fine): the plain way loads the bundle by an address given at run
// time, so no other bundle carries it.
func TestNothingOutsideThePiecesImportsAValueFromThem(t *testing.T) {
	for _, bad := range into(t, os.DirFS(build.Dir()), piecesDir) {
		t.Error(bad)
	}
}

// Nothing under src/pieces/ imports a value from outside it (import type is
// fine): the pieces never carry the first bundle. The page hands a kind what
// it needs in its input.
func TestThePiecesImportNoValueFromOutsideThem(t *testing.T) {
	for _, bad := range outOf(t, os.DirFS(build.Dir()), piecesDir) {
		t.Error(bad)
	}
}

// The checks find a planted import of a value into the pieces and out of
// them, and pass imports of types and an address given at run time.
func TestTheImportChecksFindAPlantedImportOfThePieces(t *testing.T) {
	tree := fstest.MapFS{
		"src/draw/plain/pieces.ts": {Data: []byte(`import type { DrawPiece } from "../../pieces/types";
import type * as Pieces from "../../pieces/main";
const address = "/pieces.js";
export function load(a: string) { return import(a); }
`)},
		"src/draw/plain/plain.ts": {Data: []byte(`import { draw } from "../../pieces/main";
export const later = () => import("../../pieces/scale");
`)},
		"src/welcome/main.ts": {Data: []byte(`import { ticks } from "../pieces/scale";
`)},
		"src/pieces/main.ts": {Data: []byte(`import "./pieces.css";
import type { PieceRole } from "../view";
import type { DrawPiece } from "./types";
import { el } from "./dom";
import { PLAIN_ROLES } from "../draw/plain/roles";
`)},
		"src/pieces/scale.ts": {Data: []byte(`export { format } from "./format";
export * from "../state";
const x = require("../draw/way");
`)},
	}
	in := into(t, tree, piecesDir)
	slices.Sort(in)
	if want := []string{
		"src/draw/plain/plain.ts imports src/pieces/main",
		"src/draw/plain/plain.ts imports src/pieces/scale",
		"src/welcome/main.ts imports src/pieces/scale",
	}; !slices.Equal(in, want) {
		t.Errorf("imports into the pieces: %q, want %q", in, want)
	}
	out := outOf(t, tree, piecesDir)
	slices.Sort(out)
	if want := []string{
		"src/pieces/main.ts imports src/draw/plain/roles",
		"src/pieces/scale.ts imports src/draw/way",
		"src/pieces/scale.ts imports src/state",
	}; !slices.Equal(out, want) {
		t.Errorf("imports out of the pieces: %q, want %q", out, want)
	}
}

// The kinds keep one copy of what they share: the helpers that read a
// piece's data in read.ts, and the rule that keeps words for a screen reader
// alone from sight in pieces.css, the groups table's caption with it.
func TestTheKindsKeepOneCopyOfWhatTheyShare(t *testing.T) {
	for _, bad := range copies(t, os.DirFS(build.Dir())) {
		t.Error(bad)
	}
}

// The check finds a helper declared again and a rule for .mi-spoken written
// again, and passes a name that only begins like theirs, a comment, and an
// import.
func TestTheCopiesCheckFindsAPlantedCopy(t *testing.T) {
	tree := fstest.MapFS{
		"src/pieces/read.ts": {Data: []byte(`export const isObject = (v: unknown): v is object => typeof v === "object";
export const isText = (v: unknown): v is string => typeof v === "string";
`)},
		"src/pieces/groups.ts": {Data: []byte(`import { isObject } from "./read";
const isText = (v: unknown): v is string => typeof v === "string";
const isTextual = true;
`)},
		"src/pieces/links.ts": {Data: []byte(`  export function isObject(v: unknown) { return v !== null; }
// isText is read.ts's.
`)},
		"src/pieces/pieces.css": {Data: []byte(`@scope (.mi) to (:scope .mi) {
  /* .mi-spoken: words for a screen reader alone. */
  .mi-spoken,
  .mi-groups-table > caption { position: absolute; }
}
`)},
		"src/pieces/calendar.css": {Data: []byte(`@scope (.mi) to (:scope .mi) {
  .mi-calendar .mi-spoken { position: absolute; }
  .mi-spoken-time { color: red; }
}
`)},
	}
	got := copies(t, tree)
	slices.Sort(got)
	if want := []string{
		"src/pieces/calendar.css styles .mi-spoken",
		"src/pieces/groups.ts declares isText",
		"src/pieces/links.ts declares isObject",
	}; !slices.Equal(got, want) {
		t.Errorf("copies: %q, want %q", got, want)
	}

	alone := fstest.MapFS{"src/pieces/pieces.css": {Data: []byte(`.mi-spoken { position: absolute; }
.mi-spoken { clip-path: inset(50%); }
`)}}
	if got, want := copies(t, alone), []string{
		"src/pieces/pieces.css styles .mi-spoken without the groups table's caption",
		"src/pieces/pieces.css styles .mi-spoken twice",
		"src/pieces/pieces.css styles .mi-spoken without the groups table's caption",
	}; !slices.Equal(got, want) {
		t.Errorf("copies in a lone sheet: %q, want %q", got, want)
	}
	if got, want := copies(t, fstest.MapFS{}), []string{"src/pieces/pieces.css styles no .mi-spoken"}; !slices.Equal(got, want) {
		t.Errorf("copies in an empty tree: %q, want %q", got, want)
	}
}

var (
	// sharedHelper is a declaration of one of read.ts's helpers.
	sharedHelper = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(?:const|let|var|function)\s+(isObject|isText)\b`)
	// spokenClass is the class .mi-spoken in a selector, not a longer name.
	spokenClass = regexp.MustCompile(`\.mi-spoken(?:$|[^a-zA-Z0-9_-])`)
	// cssComment is a comment in a stylesheet.
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// cssPrelude is what stands before a block: a rule's selectors, or an
	// at-rule's prelude.
	cssPrelude = regexp.MustCompile(`([^{};]+)\{`)
)

// copies lists the copies, under the pieces' folder, of what the kinds
// share: isObject or isText declared outside read.ts, a rule for .mi-spoken
// outside pieces.css or a second one in it, and pieces.css's rule for
// .mi-spoken without the groups table's caption, or none at all.
func copies(t *testing.T, tree fs.FS) []string {
	t.Helper()
	var found []string
	scripts, err := fs.Glob(tree, piecesDir+"*.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range scripts {
		if f == piecesDir+"read.ts" {
			continue
		}
		for _, m := range sharedHelper.FindAllStringSubmatch(readFile(t, tree, f), -1) {
			found = append(found, f+" declares "+m[1])
		}
	}
	sheets, err := fs.Glob(tree, piecesDir+"*.css")
	if err != nil {
		t.Fatal(err)
	}
	shared := false
	for _, f := range sheets {
		for _, m := range cssPrelude.FindAllStringSubmatch(cssComment.ReplaceAllString(readFile(t, tree, f), ""), -1) {
			var selectors []string
			for _, s := range strings.Split(m[1], ",") {
				selectors = append(selectors, strings.Join(strings.Fields(s), " "))
			}
			if !slices.ContainsFunc(selectors, spokenClass.MatchString) {
				continue
			}
			switch {
			case f != piecesDir+"pieces.css":
				found = append(found, f+" styles .mi-spoken")
				continue
			case shared:
				found = append(found, f+" styles .mi-spoken twice")
			}
			shared = true
			if !slices.Contains(selectors, ".mi-groups-table > caption") {
				found = append(found, f+" styles .mi-spoken without the groups table's caption")
			}
		}
	}
	if !shared {
		found = append(found, piecesDir+"pieces.css styles no .mi-spoken")
	}
	return found
}

func readFile(t *testing.T, tree fs.FS, name string) string {
	t.Helper()
	b, err := fs.ReadFile(tree, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
