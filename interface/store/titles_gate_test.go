package store

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"

	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/identity"
	"github.com/MemQL/OS/interface/screen"
)

// olderTitles are what somebody is called where roles decide. Where places decide there are the
// Owner, the Manager and the team, and what connects somebody's conversations is their agent provider.
var olderTitles = regexp.MustCompile(`(?i)\b(administrators?|admins?|developers?|viewers?|assistants?|(instance|organi[sz]ation) owners?)\b`)

func TestNoScreenHasAnOlderTitleWherePlacesDecide(t *testing.T) {
	t.Setenv(auth.PlacesEnv, "on")
	t.Setenv("MEMQL_OS_PAGE", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	all := append([]screen.Contents{identity.FirstOwnerContents(), identity.OwnershipContents(false), identity.OwnershipContents(true)}, identity.TeamContents()...)
	for _, entry := range catalogue.All() {
		all = append(all, identity.AsHere(entry.Contents))
	}
	for _, contents := range all {
		if err := contents.Check(); err != nil {
			t.Errorf("%s: %v", contents.Screen, err)
		}
		data, err := json.Marshal(contents)
		if err != nil {
			t.Fatal(err)
		}
		var read any
		if err := json.Unmarshal(data, &read); err != nil {
			t.Fatal(err)
		}
		for _, text := range textsIn(read) {
			if title := olderTitles.FindString(text); title != "" {
				t.Errorf("%s says %q: %s", contents.Screen, title, text)
			}
		}
	}
}

// textsIn are the texts of a JSON value, without the names of its fields and the ids that no one reads.
func textsIn(value any) (all []string) {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		for _, one := range v {
			all = append(all, textsIn(one)...)
		}
	case map[string]any:
		for key, one := range v {
			if key != "id" && key != "does" && key != "screen" {
				all = append(all, textsIn(one)...)
			}
		}
	}
	return all
}

// olderTexts are the texts in the source that have an older title or the older word for an agent
// provider all the same: by why nobody reads it where places decide, and then by their file. Each
// line stands there whole, so that one that changes is looked at again.
type olderTexts map[string]map[string][]string

const listOfOlderTexts = "testdata/older_titles.json"

// A new text with an older title needs a reason in the list, and one that is gone leaves it.
func TestEveryTextWithAnOlderTitleHasAReason(t *testing.T) {
	data, err := os.ReadFile(listOfOlderTexts)
	if err != nil {
		t.Fatal(err)
	}
	var list olderTexts
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	reasons := map[[2]string]string{}
	for why, files := range list {
		for file, texts := range files {
			for _, text := range texts {
				if reasons[[2]string{file, text}] != "" {
					t.Errorf("%s has %q twice in the list", file, text)
				}
				reasons[[2]string{file, text}] = why
			}
		}
	}
	found := textsWithAnOlderTitle(t, "../..")
	for one := range found {
		if reasons[one] == "" {
			t.Errorf("%s: %q has the title %q, and no reason in %s", one[0], one[1], olderTitles.FindString(one[1]), listOfOlderTexts)
		}
	}
	for one := range reasons {
		if !found[one] {
			t.Errorf("%s has no text any more that is %q", one[0], one[1])
		}
	}
}

// textsWithAnOlderTitle are those of the source, each with its file: every string of the programs and
// the pages, and what the declarations say of themselves.
func textsWithAnOlderTitle(t *testing.T, root string) map[[2]string]bool {
	t.Helper()
	found := map[[2]string]bool{}
	comment := regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:(^|\s)//.*$)`)
	quoted := regexp.MustCompile("\"[^\"\n]*\"|'[^'\n]*'|`[^`]*`")
	described := regexp.MustCompile(`(?m)@description\("((?:[^"\\]|\\.)*)"\)|^\s*///\s?(.*)$`)
	for _, dir := range []string{"interface", "email", "people", "campaigns", "deployables", "work", "cmd/os-deploy", "internal/deploycmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == "testdata" || name == "test" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			file, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			has := func(text string) {
				for _, line := range strings.Split(text, "\n") {
					if olderTitles.MatchString(line) {
						found[[2]string{filepath.ToSlash(file), line}] = true
					}
				}
			}
			if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
				if err != nil {
					return err
				}
				ast.Inspect(parsed, func(n ast.Node) bool {
					if text, ok := n.(*ast.BasicLit); ok && text.Kind == token.STRING {
						if says, err := strconv.Unquote(text.Value); err == nil {
							has(says)
						}
					}
					return true
				})
			}
			if !strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".memql") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".memql") {
				for _, says := range described.FindAllStringSubmatch(string(src), -1) {
					has(says[1] + says[2])
				}
				return nil
			}
			for _, text := range quoted.FindAllString(comment.ReplaceAllString(string(src), ""), -1) {
				has(text[1 : len(text)-1])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}
