package build

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/MemQL/OS/interface/web/app/build/skin"
)

// skinDir is where a look's skins are in the page's tree.
const skinDir = "src/draw/plain/skins"

// skinID is what a look's id may be: lower-case letters, digits and hyphens,
// a letter first. Nothing else names a skin, so no id leaves skinDir.
var skinID = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// SkinPath is the path in the page's tree of the skin of the look id, such as
// src/draw/plain/skins/tidy.css.
func SkinPath(id string) string { return skinDir + "/" + id + ".css" }

// Skins returns the ids of the looks whose skins the tree holds, in order:
// one for each file src/draw/plain/skins/<id>.css. A stylesheet there whose
// name is no look's id is an error, so no skin escapes the checks.
func Skins(source fs.FS) ([]string, error) {
	names, err := fs.Glob(source, skinDir+"/*.css")
	if err != nil {
		return nil, err
	}
	var ids, bad []string
	for _, name := range names {
		if id := strings.TrimSuffix(path.Base(name), ".css"); skinID.MatchString(id) {
			ids = append(ids, id)
		} else {
			bad = append(bad, path.Base(name))
		}
	}
	slices.Sort(ids)
	if len(bad) > 0 {
		return ids, fmt.Errorf("the skins' folder holds %s, whose name is no look's id: lower-case letters, digits and hyphens, a letter first", strings.Join(bad, ", "))
	}
	return ids, nil
}

// checkWritten and checkServed check a skin as written and as it is served.
// Both are the skin's rules; a test may switch off the first to show the
// second refuses on its own.
var checkWritten, checkServed = skin.Check, skin.Check

// Skin returns the skin of the look id from the tree, minified when minify:
// its one @scope block, as a stylesheet of its own. An id the tree holds no
// skin for is an error, and so is a skin that breaks the rules as written or
// as it would be served: what is served is what is checked, for the
// minifier joins what a comment separates.
func Skin(source fs.FS, id string, minify bool) ([]byte, error) {
	if !skinID.MatchString(id) {
		return nil, fmt.Errorf("no skin %q: not a look's id", id)
	}
	css, err := fs.ReadFile(source, SkinPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no skin %q in the tree", id)
	}
	if err != nil {
		return nil, fmt.Errorf("skin %s: %w", id, err)
	}
	if problems := checkWritten(id, css); len(problems) > 0 {
		return nil, refused(id, "as written", problems)
	}
	if !minify {
		return css, nil
	}
	result := api.Transform(string(css), api.TransformOptions{
		Loader:           api.LoaderCSS,
		Sourcefile:       SkinPath(id),
		MinifyWhitespace: true,
		MinifySyntax:     true,
		Charset:          api.CharsetUTF8,
		LogLevel:         api.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		problems := make([]string, len(result.Errors))
		for i, m := range result.Errors {
			problems[i] = message(m)
		}
		return nil, fmt.Errorf("skin %s: %s", id, strings.Join(problems, "; "))
	}
	if problems := checkServed(id, result.Code); len(problems) > 0 {
		return nil, refused(id, "as served", problems)
	}
	return result.Code, nil
}

// refused is the error of a skin that breaks the rules in the form named.
func refused(id, form string, problems []skin.Problem) error {
	said := make([]string, len(problems))
	for i, p := range problems {
		said[i] = p.String()
	}
	return fmt.Errorf("skin %s breaks the rules %s: %s", id, form, strings.Join(said, "; "))
}
