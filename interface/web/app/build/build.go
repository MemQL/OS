// Package build bundles the interface app's TypeScript for a browser with
// esbuild, in memory, and writes the policy its page is served with. Go
// builds the page this way, so the tests and the preview need no Node.
package build

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// Output is a bundle: its script and its stylesheet, either of which may be
// empty.
type Output struct{ JS, CSS []byte }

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
	result := api.Build(api.BuildOptions{
		EntryPoints:       []string{entry},
		Bundle:            true,
		Write:             false,
		Format:            api.FormatESModule,
		Target:            api.ES2022,
		Platform:          api.PlatformBrowser,
		AbsWorkingDir:     Dir(),
		Outfile:           "app.js",
		MinifyWhitespace:  minify,
		MinifyIdentifiers: minify,
		MinifySyntax:      minify,
		LogLevel:          api.LogLevelSilent,
	})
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

// message writes one of esbuild's messages as "file:line:column: text".
func message(m api.Message) string {
	if m.Location == nil {
		return m.Text
	}
	return fmt.Sprintf("%s:%d:%d: %s", m.Location.File, m.Location.Line, m.Location.Column, m.Text)
}
