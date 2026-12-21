// Package build bundles the interface app's TypeScript for a browser with
// esbuild, in memory, and writes the policy its page is served with. Go
// builds the page this way, so the tests and the preview need no Node.
package build

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// Output is a bundle: its script and its stylesheet, either of which may be
// empty.
type Output struct{ JS, CSS []byte }

// Named is one of the page's bundles: its name, which its files are served
// as (<name>.js and <name>.css), and its entry in the page's tree.
type Named struct{ Name, Entry string }

// bundles are the page's bundles, the first one first. A later bundle is
// loaded only when the page needs it, and carries none of the first.
var bundles = []Named{
	{Name: "app", Entry: "src/main.ts"},
	{Name: "welcome", Entry: "src/welcome/main.ts"},
	{Name: "pieces", Entry: "src/pieces/main.ts"},
	{Name: "ownership", Entry: "src/flow/ownership.ts"},
	{Name: "generated", Entry: "src/flow/generated.ts"},
	{Name: "actions", Entry: "src/flow/actions.ts"},
	{Name: "directory", Entry: "src/flow/directory.ts"},
	{Name: "workspace", Entry: "src/flow/navigation.ts"},
	{Name: "guide", Entry: "src/flow/guide.ts"},
	{Name: "statistics", Entry: "src/flow/statistics.ts"},
}

// Bundles returns the page's bundles, the first one first.
func Bundles() []Named { return append([]Named(nil), bundles...) }

// Dir returns the absolute path of interface/web/app in this checkout, found
// from this file's own path. It serves what runs from a checkout: the tests
// and the preview.
func Dir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("build: no path for this source file")
	}
	return filepath.Dir(filepath.Dir(file))
}

// Bundle bundles the entry, relative to Dir() or absolute, and everything it
// imports into one ES2022 module for a browser. A stylesheet the code imports
// comes out as the CSS. An error lists each problem with its file and line.
func Bundle(entry string, minify bool) (Output, error) {
	return bundle(entry, Options(minify, Dir()))
}

// BundleFrom is Bundle reading from the tree given, with the entry a path in
// it such as src/main.ts. It reads nothing from disk, so a node can bundle the
// tree it carries. An import is relative and names a file of the tree, with or
// without its extension .ts.
func BundleFrom(source fs.FS, entry string, minify bool) (Output, error) {
	o := Options(minify, "/")
	o.Plugins = []api.Plugin{lateModules(), routes(source), fromTree(source)}
	return bundle(entry, o)
}

// Options are the build's options with the working directory given, with no
// entry: the one place they are made, for every bundle and for a test that
// reads what a bundle is made of.
func Options(minify bool, dir string) api.BuildOptions {
	return api.BuildOptions{
		Bundle:            true,
		Plugins:           []api.Plugin{lateModules(), routes(os.DirFS(dir))},
		Write:             false,
		Format:            api.FormatESModule,
		Target:            api.ES2022,
		Platform:          api.PlatformBrowser,
		AbsWorkingDir:     dir,
		External:          []string{"/inter.woff2"},
		Outfile:           "app.js",
		MinifyWhitespace:  minify,
		MinifyIdentifiers: minify,
		MinifySyntax:      minify,
		LogLevel:          api.LogLevelSilent,
	}
}

// Keep the signed-in workspace and report code out of the initial page.
// Use the same module boundaries for disk, embedded and dependency checks.
func lateModules() api.Plugin {
	return api.Plugin{Name: "late-modules", Setup: func(b api.PluginBuild) {
		if len(b.InitialOptions.EntryPoints) != 1 {
			return
		}
		entry := b.InitialOptions.EntryPoints[0]
		external := func(filter, url string) {
			b.OnResolve(api.OnResolveOptions{Filter: filter}, func(api.OnResolveArgs) (api.OnResolveResult, error) {
				return api.OnResolveResult{Path: url, External: true}, nil
			})
		}
		if entry == "src/main.ts" || strings.HasSuffix(entry, ".live.ts") {
			external("^[.]/flow/navigation$", "/workspace.js")
		}
		if entry == "src/flow/generated.ts" {
			external("^[.]/statistics$", "/statistics.js")
		}
	}}
}

func bundle(entry string, o api.BuildOptions) (Output, error) {
	o.EntryPoints = []string{entry}
	result := api.Build(o)
	if len(result.Errors) > 0 {
		problems := make([]string, len(result.Errors))
		for i, m := range result.Errors {
			problems[i] = message(m)
		}
		return Output{}, fmt.Errorf("bundle %s: %s", entry, strings.Join(problems, "; "))
	}
	var out Output
	for _, f := range result.OutputFiles {
		switch filepath.Ext(f.Path) {
		case ".js":
			out.JS = f.Contents
		case ".css":
			out.CSS = f.Contents
		}
	}
	if len(out.JS) == 0 {
		return Output{}, errors.New("bundle " + entry + ": no script came out")
	}
	return out, nil
}

// Project launch routes and the request validator from the same catalogue in disk and
// embedded builds. No independently maintained route manifest or network
// request is needed. Authorization is checked live, never by this list.
func routes(source fs.FS) api.Plugin {
	return api.Plugin{Name: "routes", Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: "^memql:routes$"}, func(api.OnResolveArgs) (api.OnResolveResult, error) {
			return api.OnResolveResult{Path: "apps", Namespace: "routes"}, nil
		})
		b.OnLoad(api.OnLoadOptions{Filter: "^apps$", Namespace: "routes"}, func(api.OnLoadArgs) (api.OnLoadResult, error) {
			raw, err := fs.ReadFile(source, "src/builtin/apps.json")
			if err != nil {
				return api.OnLoadResult{}, err
			}
			var apps []struct {
				Path      string `json:"path"`
				Screen    string `json:"screen"`
				Inventory string `json:"inventory"`
				Change    string `json:"change"`
				Sections  []struct {
					ID     string `json:"id"`
					Detail string `json:"detail,omitempty"`
				} `json:"sections"`
				Forms []struct {
					Sections   []string `json:"sections"`
					Operations []string `json:"operations"`
					Fields     []struct {
						ID         string `json:"id"`
						Argument   string `json:"argument"`
						Label      string `json:"label"`
						Kind       string `json:"kind"`
						Required   bool   `json:"required"`
						Validation string `json:"validation"`
					} `json:"fields"`
				} `json:"forms"`
			}
			if err := json.Unmarshal(raw, &apps); err != nil {
				return api.OnLoadResult{}, err
			}
			for i, a := range apps {
				if a.Screen == "" || a.Inventory == "" || a.Path == "" {
					return api.OnLoadResult{}, errors.New("incomplete app route")
				}
				// Only section IDs used by form validators are needed at startup.
				used := map[string]bool{}
				for _, form := range a.Forms {
					for _, section := range form.Sections {
						used[section] = true
					}
				}
				remaining := a.Sections[:0]
				for _, section := range a.Sections {
					if used[section.ID] {
						remaining = append(remaining, section)
					}
				}
				apps[i].Sections = remaining
			}
			encoded, err := json.Marshal(apps)
			data := string(encoded)
			return api.OnLoadResult{Contents: &data, Loader: api.LoaderJSON}, err
		})
	}}
}

// treeNamespace is where the files of a tree live in a build.
const treeNamespace = "tree"

// loaders are the kinds of file a tree may hold, by extension.
var loaders = map[string]api.Loader{".ts": api.LoaderTS, ".css": api.LoaderCSS, ".json": api.LoaderJSON}

// fromTree is the plug-in that finds every file of a build in the tree: the
// entry by its path, an import relative to the file that imports it.
func fromTree(source fs.FS) api.Plugin {
	return api.Plugin{Name: "tree", Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
			want := args.Path
			if args.Kind == api.ResolveCSSURLToken && want == "/inter.woff2" {
				return api.OnResolveResult{Path: want, External: true}, nil
			}
			if args.Kind != api.ResolveEntryPoint {
				if !strings.HasPrefix(want, "./") && !strings.HasPrefix(want, "../") {
					return api.OnResolveResult{}, fmt.Errorf("%q is not a relative import of the tree", want)
				}
				want = path.Join(path.Dir(args.Importer), want)
			}
			want = path.Clean(want)
			for _, name := range []string{want, want + ".ts"} {
				if info, err := fs.Stat(source, name); err == nil && info.Mode().IsRegular() {
					return api.OnResolveResult{Path: name, Namespace: treeNamespace}, nil
				}
			}
			return api.OnResolveResult{}, fmt.Errorf("the tree has no file %s", want)
		})
		b.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: treeNamespace}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
			loader, ok := loaders[path.Ext(args.Path)]
			if !ok {
				return api.OnLoadResult{}, fmt.Errorf("%s is not TypeScript, a stylesheet or JSON", args.Path)
			}
			data, err := fs.ReadFile(source, args.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			text := string(data)
			return api.OnLoadResult{Contents: &text, Loader: loader}, nil
		})
	}}
}

// message writes one of esbuild's messages as "file:line:column: text".
func message(m api.Message) string {
	if m.Location == nil {
		return m.Text
	}
	return fmt.Sprintf("%s:%d:%d: %s", m.Location.File, m.Location.Line, m.Location.Column, m.Text)
}
