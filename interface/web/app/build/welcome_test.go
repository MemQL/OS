package build_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/MemQL/OS/interface/web/app/build"
)

// welcomeDir is the welcome's folder in the page's tree: a bundle of its own.
const welcomeDir = "src/welcome/"

// inputs bundles the entry, relative to the app's folder, with the build's
// own options, and returns the files the bundle is made of, by their paths
// from that folder.
func inputs(t *testing.T, entry string) []string {
	t.Helper()
	o := build.Options(false, build.Dir())
	o.EntryPoints = []string{entry}
	o.Metafile = true
	result := api.Build(o)
	if len(result.Errors) > 0 {
		t.Fatalf("bundle %s: %s", entry, result.Errors[0].Text)
	}
	var meta struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(result.Metafile), &meta); err != nil {
		t.Fatal(err)
	}
	var files []string
	for f := range meta.Inputs {
		files = append(files, f)
	}
	return files
}

// The welcome is a bundle of its own, loaded only on a first visit: the
// page's first bundle holds none of it, so the welcome cannot make it grow.
func TestThePageBundleHoldsNothingOfTheWelcome(t *testing.T) {
	for _, f := range holds(t, "src/main.ts", welcomeDir) {
		t.Errorf("the page's bundle holds %s", f)
	}
}

// The welcome's bundle is made of the welcome's own files only.
func TestTheWelcomeBundleHoldsOnlyTheWelcome(t *testing.T) {
	for _, f := range strays(t, "src/welcome/main.ts", welcomeDir) {
		t.Errorf("the welcome's bundle holds %s", f)
	}
}

// The ways a file names another module.
var (
	// An import or export from a module, at the start of a line or after a
	// ";": whether it is type-only ("import type {…}", "import type * as",
	// "import type A from", "export type {…}", "export type *"; not
	// "import type from", a default import named type), and the module.
	staticImport = regexp.MustCompile(`(?m)(?:^|;)[ \t]*(?:import|export)(\s+type\s+(?:[{*]|[A-Za-z_$][\w$]*\s+from\b))?(?:[^;"'` + "`" + `]*?\bfrom)?\s*["']([^"']+)["']`)
	// A dynamic import, its module in quotes or in a template literal with
	// no substitution.
	dynamicImport = regexp.MustCompile("\\bimport\\s*\\(\\s*(?:\"([^\"]+)\"|'([^']+)'|`([^`$]+)`)")
	// A require, bare or in "import x = require(…)"; with "import type x ="
	// before it, it is type-only.
	required = regexp.MustCompile("(\\bimport\\s+type\\s+[A-Za-z_$][\\w$]*\\s*=\\s*)?\\brequire\\s*\\(\\s*(?:\"([^\"]+)\"|'([^']+)'|`([^`$]+)`)")
)

// valueImport is one import of a value: the file that imports and the module
// it names, resolved against the file's folder when it is relative.
type valueImport struct{ file, module string }

// valueImports lists every import of a value in the TypeScript files under
// src/ of the tree: an import or export from a module that is not
// "import type" or "export type", a side-effect import, a dynamic import, or
// a require that is not "import type x = require".
func valueImports(t *testing.T, tree fs.FS) []valueImport {
	t.Helper()
	var found []valueImport
	err := fs.WalkDir(tree, "src", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) != ".ts" {
			return err
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		text := string(data)
		var modules []string
		for _, m := range staticImport.FindAllStringSubmatch(text, -1) {
			if m[1] == "" {
				modules = append(modules, m[2])
			}
		}
		for _, m := range dynamicImport.FindAllStringSubmatch(text, -1) {
			modules = append(modules, m[1]+m[2]+m[3])
		}
		for _, m := range required.FindAllStringSubmatch(text, -1) {
			if m[1] == "" {
				modules = append(modules, m[2]+m[3]+m[4])
			}
		}
		for _, module := range modules {
			if strings.HasPrefix(module, "./") || strings.HasPrefix(module, "../") {
				module = path.Join(path.Dir(name), module)
			}
			found = append(found, valueImport{name, module})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// into are the imports of a value from the folder dir (such as
// "src/welcome/") by a file under src/ outside it.
func into(t *testing.T, tree fs.FS, dir string) []string {
	var bad []string
	for _, i := range valueImports(t, tree) {
		if !strings.HasPrefix(i.file, dir) && strings.HasPrefix(i.module+"/", dir) {
			bad = append(bad, i.file+" imports "+i.module)
		}
	}
	return bad
}

// outOf are the imports by a file under the folder dir of a value from
// outside it.
func outOf(t *testing.T, tree fs.FS, dir string) []string {
	var bad []string
	for _, i := range valueImports(t, tree) {
		if strings.HasPrefix(i.file, dir) && !strings.HasPrefix(i.module, dir) {
			bad = append(bad, i.file+" imports "+i.module)
		}
	}
	return bad
}

// holds are the files of the bundle made from entry that are under the
// folder dir.
func holds(t *testing.T, entry, dir string) []string {
	var found []string
	for _, f := range inputs(t, entry) {
		if strings.HasPrefix(f, dir) {
			found = append(found, f)
		}
	}
	return found
}

// strays are the files of the bundle made from entry that are not under the
// folder dir; it fails when the bundle has no input.
func strays(t *testing.T, entry, dir string) []string {
	files := inputs(t, entry)
	if len(files) == 0 {
		t.Fatalf("the bundle %s has no input", entry)
	}
	var found []string
	for _, f := range files {
		if !strings.HasPrefix(f, dir) {
			found = append(found, f)
		}
	}
	return found
}

// Nothing under src/ outside src/welcome/ imports a value from src/welcome/
// (a type-only import, import type, is fine): the first bundle never carries
// the welcome.
func TestNothingOutsideTheWelcomeImportsAValueFromIt(t *testing.T) {
	for _, bad := range into(t, os.DirFS(build.Dir()), welcomeDir) {
		t.Error(bad)
	}
}

// Nothing under src/welcome/ imports a value from outside it (import type is
// fine): the welcome never carries the first bundle. The page hands it what
// it needs when it calls start.
func TestTheWelcomeImportsNoValueFromOutsideIt(t *testing.T) {
	for _, bad := range outOf(t, os.DirFS(build.Dir()), welcomeDir) {
		t.Error(bad)
	}
}

// The checks find a planted import of a value either way, and pass imports
// of types.
func TestTheImportChecksFindAPlantedImport(t *testing.T) {
	tree := fstest.MapFS{
		"src/main.ts": {Data: []byte(`import { start } from "./welcome/main";
import type { WelcomeDoc } from "./welcome/types";
export type { Pick } from "./welcome/types";
import "./page.css";
`)},
		"src/late.ts": {Data: []byte(`export async function late() {
  return import("./welcome/rules");
}
`)},
		"src/fine.ts": {Data: []byte(`import {
  a,
  b,
} from "./view";
// A word "from" in a comment, and "./welcome/main" in a string, import nothing.
export const note = "./welcome/main";
`)},
		"src/welcome/main.ts": {Data: []byte(`import "./welcome.css";
import type { Palette } from "../view";
import { draw } from "../draw/way";
export { parse } from "./parse";
export * from "../state";
`)},
		"src/welcome/parse.ts": {Data: []byte(`import { isObject } from "./types";
export function parse() { return import("../http/views"); }
`)},
		// Forms a first checker missed: an import = require, a bare require,
		// a template literal with no substitution, an import after a ; on
		// one line, and a default import named type.
		"src/welcome/more.ts": {Data: []byte("import x = require(\"../legacy\");\n" +
			"const y = require('../bare');\n" +
			"export const later = () => import(`../tpl`);\n" +
			"const z = 1; import { a } from \"../after\";\n" +
			"import type from \"../named-type\";\n" +
			"import type T = require(\"../type-require\");\n" +
			"import type { A } from \"../types-only\"; import type * as N from \"../ns-only\";\n" +
			"import type D from \"../default-type\";\n" +
			"export type Alias = \"../not-an-import\";\n")},
		"src/late2.ts": {Data: []byte("const q = 1; import { w } from \"./welcome/main\";\n" +
			"const r = require(\"./welcome/rules\");\n" +
			"import type from \"./welcome/types\";\n")},
	}
	in := into(t, tree, welcomeDir)
	slices.Sort(in)
	if want := []string{
		"src/late.ts imports src/welcome/rules",
		"src/late2.ts imports src/welcome/main",
		"src/late2.ts imports src/welcome/rules",
		"src/late2.ts imports src/welcome/types",
		"src/main.ts imports src/welcome/main",
	}; !slices.Equal(in, want) {
		t.Errorf("imports into the welcome: %q, want %q", in, want)
	}
	out := outOf(t, tree, welcomeDir)
	slices.Sort(out)
	if want := []string{
		"src/welcome/main.ts imports src/draw/way",
		"src/welcome/main.ts imports src/state",
		"src/welcome/more.ts imports src/after",
		"src/welcome/more.ts imports src/bare",
		"src/welcome/more.ts imports src/legacy",
		"src/welcome/more.ts imports src/named-type",
		"src/welcome/more.ts imports src/tpl",
		"src/welcome/parse.ts imports src/http/views",
	}; !slices.Equal(out, want) {
		t.Errorf("imports out of the welcome: %q, want %q", out, want)
	}
}
