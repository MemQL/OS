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

// olderTexts are the texts in the source that have an older title all the same, by their file and
// how they begin, each with why nobody reads it where places decide.
var olderTexts = map[string]map[string]string{
	"interface/store/access.go":               {"%w: only an owner or a developer of the account": whereRoles},
	"interface/web/app/src/flow/ownership.ts": {"Instance Owner": whereRoles, "Organization Owner": whereRoles},
	"campaigns/linkkey.go":                    {"the link key requires": whereRoles},
	"campaigns/move.go":                       {"moving people needs": whereRoles},
	"email/connection.go":                     {"%w: the email connection requires": whereRoles},
	"people/changes.go":                       {"Builds the company's apps": whereRoles, "Runs the company's apps": whereRoles},
	"people/discovery.go":                     {"Their role in this company": whereRoles},
	"people/invite.go":                        {"Nobody is invited here as a developer": whereRoles},
	"cmd/os-deploy/main.go":                   {"os-deploy COMMAND": "the help is for either instance, and says which part is for the older roles"},
	"internal/deploycmd/people.go": {
		"the roles are admin": whereRoles, "only somebody who manages this organization": whereRoles, "%s is not among the people you see": whereRoles,
		"wholesale, reviews and email are roles": whereRoles, "%s helps run the instance itself": whereRoles, "%w. The Instance Owner runs": whereRoles,
		"The Instance Owner runs": whereRoles, "the Instance Owner runs: person-roles": whereRoles, "only the Instance Owner can say": whereRoles,
	},
}

const whereRoles = "it is said only where roles decide"

// A new text with an older title needs a reason here, and one that is gone leaves the list.
func TestEveryTextWithAnOlderTitleHasAReason(t *testing.T) {
	const root = "../.."
	seen := map[string]bool{}
	check := func(file, text string) {
		if !strings.Contains(text, " ") || !olderTitles.MatchString(text) {
			return
		}
		for begins := range olderTexts[file] {
			if strings.HasPrefix(strings.TrimSpace(text), begins) {
				seen[file+begins] = true
				return
			}
		}
		t.Errorf("%s: %q has the title %q", file, text[:min(len(text), 160)], olderTitles.FindString(text))
	}
	comment, quoted := regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:(^|\s)//.*$)`), regexp.MustCompile("\"[^\"\n]*\"|'[^'\n]*'|`[^`]*`")
	for _, dir := range []string{"interface", "email", "people", "campaigns", "cmd/os-deploy", "internal/deploycmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == "testdata" || name == "test" || name == "node_modules" || name == "preview" || name == "standin" {
					return filepath.SkipDir
				}
				return nil
			}
			file, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			file = filepath.ToSlash(file)
			switch {
			case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
				parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
				if err != nil {
					return err
				}
				ast.Inspect(parsed, func(n ast.Node) bool {
					if text, ok := n.(*ast.BasicLit); ok && text.Kind == token.STRING {
						if says, err := strconv.Unquote(text.Value); err == nil {
							check(file, says)
						}
					}
					return true
				})
			case strings.HasSuffix(path, ".ts"):
				src, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				for _, text := range quoted.FindAllString(comment.ReplaceAllString(string(src), ""), -1) {
					check(file, text[1:len(text)-1])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for file, texts := range olderTexts {
		for begins := range texts {
			if !seen[file+begins] {
				t.Errorf("%s has no text any more that begins with %q", file, begins)
			}
		}
	}
}
