package build_test

import (
	"os"
	"slices"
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
