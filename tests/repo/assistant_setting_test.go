package repo

// assistant_setting_test.go -- an assistant is listed in the setting for assistants.
//
// The sign-in node has one setting for the assistants it accepts and two for
// every other client, and it does not start with a client in the wrong one. The
// everyday tests start no node from a script, and nothing starts one from a page.
// So the Engine reads here, as such a node does, the lists of clients that the
// scripts, the manifests and the pages of this repository give.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/identity"
)

// The list of a setting is the first one after its name and before the next
// setting's. Two ways to give one are not read: a manifest that has the value
// above the name, and a script that has the list in a variable of its own.
var (
	clientSetting = regexp.MustCompile(`MEMQL_(?:IDENTITY_(?:EXTRA_)?REGISTERED|ASSISTANT)_CLIENTS`)
	clientList    = regexp.MustCompile(`(?s)\[\s*\{.*?\}\s*\]`)
)

func TestAnAssistantIsListedInItsOwnSetting(t *testing.T) {
	lists := 0
	err := filepath.WalkDir("../..", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && (strings.HasPrefix(name, ".") && name != ".." || name == "node_modules" || name == "bin") {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() || strings.HasSuffix(name, ".go") {
			return nil
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		read, problems := clientListsIn(t, string(text))
		lists += read
		for _, problem := range problems {
			t.Errorf("%s: %s", filepath.ToSlash(file), problem)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if lists == 0 {
		t.Error("no list of clients was read, so clientSetting and clientList have to find them anew")
	}
}

// clientListsIn gives the Engine the lists in a text, one after the other: how many
// there are, and what the Engine says of each it does not take.
func clientListsIn(t *testing.T, text string) (lists int, problems []string) {
	t.Helper()
	named := clientSetting.FindAllStringIndex(text, -1)
	if len(named) == 0 {
		return 0, nil
	}
	for _, setting := range []string{"MEMQL_IDENTITY_REGISTERED_CLIENTS", "MEMQL_IDENTITY_EXTRA_REGISTERED_CLIENTS", "MEMQL_ASSISTANT_CLIENTS"} {
		t.Setenv(setting, "")
	}
	for i, at := range named {
		setting, after := text[at[0]:at[1]], text[at[1]:]
		if i+1 < len(named) {
			after = text[at[1]:named[i+1][0]]
		}
		list := clientList.FindString(after)
		if list == "" {
			continue
		}
		lists++
		t.Setenv(setting, strings.ReplaceAll(list, `\"`, `"`))
		settings, err := identity.LoadConfigFromEnv()
		if err == nil {
			err = settings.ValidateAssistants()
		}
		if err != nil {
			problems = append(problems, err.Error())
			t.Setenv(setting, "")
		}
	}
	return lists, problems
}

func TestTheRuleOnAssistantsCatchesWhatItIsFor(t *testing.T) {
	const (
		ordinary = "MEMQL_IDENTITY_REGISTERED_CLIENTS"
		extra    = "MEMQL_IDENTITY_EXTRA_REGISTERED_CLIENTS"
		own      = "MEMQL_ASSISTANT_CLIENTS"
		board    = `{"clientId":"board","redirectURIs":["https://board.example.test/cb"]}`
		helper   = `{"clientId":"https://assistant.example/client.json","redirectURIs":["https://assistant.example/callback"],"name":"Helper","assistant":"helper"}`
	)
	noLabel := strings.Replace(helper, `,"assistant":"helper"`, "", 1)
	for _, tc := range []struct {
		name, text string
		lists      int
		problems   []string // how each begins
	}{
		{"each in its own", "export " + ordinary + "='[" + board + "]'\nexport " + own + "='[" + helper + "]'\n", 2, nil},
		{"a list that is quoted", ordinary + "=\"[" + strings.ReplaceAll(board, `"`, `\"`) + "]\"\n", 1, nil},
		{"an assistant among the others", ordinary + "=[" + board + "," + helper + "]\nNEXT=1\n", 1, []string{ordinary}},
		{"one among the extra ones", extra + "=[" + helper + "]\n", 1, []string{extra}},
		{"one in a manifest", "- name: " + ordinary + "\n  value: '[" + helper + "]'\n", 1, []string{ordinary}},
		{"one below its key", "- name: " + ordinary + "\n  value: |\n    [\n      " + helper + "\n    ]\n", 1, []string{ordinary}},
		{"one that is folded below its key", "- name: " + ordinary + "\n  value: >-\n    [" + helper + "]\n", 1, []string{ordinary}},
		{"one after a comment", "- name: " + ordinary + "\n  # Who may sign in here.\n  value: '[" + helper + "]'\n", 1, []string{ordinary}},
		{"one after another key", ordinary + ":\n  required: true\n  default: '[" + helper + "]'\n", 1, []string{ordinary}},
		{"one in a block of a page", "Set `" + ordinary + "`:\n\n```json\n[" + helper + "]\n```\n", 1, []string{ordinary}},
		{"one on more lines", ordinary + "=[\n  " + board + ",\n  " + helper + "\n]\n", 1, []string{ordinary}},
		{"one in each of the two", ordinary + "=[" + helper + "]\n" + extra + "=[" + helper + "]\n", 2, []string{ordinary, extra}},
		{"one that stands in both kinds", own + "=[" + helper + "]\n" + ordinary + "=[" + noLabel + "]\n", 2, []string{ordinary}},
		{"no assistant among them", own + "=[" + helper + "," + board + "]\n", 1, []string{own}},
		{"one with a callback that others can read", own + "=[" + strings.Replace(helper, "https://assistant.example/callback", "http://assistant.example/callback", 1) + "]\n", 1, []string{own}},
		{"a page that names the setting", "in `" + ordinary + "`, see [the page](PAGE.md).\n", 0, nil},
		{"a page that names one and then gives another", "Not in `" + ordinary + "`:\n\n    " + own + "=[" + helper + "]\n", 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lists, problems := clientListsIn(t, tc.text)
			said := len(problems) == len(tc.problems)
			for i := 0; said && i < len(problems); i++ {
				said = strings.HasPrefix(problems[i], tc.problems[i]+": ")
			}
			if lists != tc.lists || !said {
				t.Errorf("read %d lists with the problems %q, want %d and %q", lists, problems, tc.lists, tc.problems)
			}
		})
	}
}
