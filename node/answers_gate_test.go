package main

// answers_gate_test.go -- that everybody has been asked about each call and each
// kind of record. What they get is in tests/live/answers.txt, which a test on a
// running instance writes and holds (tests/live/answers_live_test.go). This one
// needs neither an instance nor a database, so whoever adds a call or a kind, or
// takes one away, hears at once that the file has to be written anew.

import (
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestEveryCallAndEveryKindHasItsAnswers(t *testing.T) {
	answers, err := os.ReadFile(filepath.Join(repository, "tests", "live", "answers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEMQL_DSL_PATH", "")
	if _, _, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	functions := discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot()
	for _, problem := range answeredOtherwise(functions, nodes.All(), appsFromElsewhere(t, repository), string(answers)) {
		t.Error(problem)
	}
}

// The calls and the kinds here are made up, so that a change is told once.
func TestTheFileOfAnswersNoticesAChange(t *testing.T) {
	const answers = `# What everybody gets.
noteShare, with a Member | theirs | changes note: this one | everybody
noteShare, with a Viewer | theirs | refused: capability_not_held | everybody
notesTop10 | theirs | shows note: this one | everybody
read v1:notes:note |  | shows note: theirs | everybody
make v1:notes:note | theirs | makes note: theirs | everybody
asks for their own access |  | their role: viewer | everybody
`
	for what, tc := range map[string]struct {
		change func(functions map[string]*memql.Function, kinds map[string]*nodes.Concept)
		want   string // how the one problem begins, "" for none
	}{
		"nothing is changed": {func(map[string]*memql.Function, map[string]*nodes.Concept) {}, ""},
		"a call is new": {
			func(functions map[string]*memql.Function, _ map[string]*nodes.Concept) {
				functions["noteEnd"] = &memql.Function{Name: "noteEnd", Origin: "unified:notes/mutations.memql", Enabled: true}
			}, "noteEnd: nobody has been asked for it."},
		"a call of the server's is a client's now": {
			func(functions map[string]*memql.Function, _ map[string]*nodes.Concept) {
				functions["noteSweep"].ServerOnly = false
			}, "noteSweep: nobody has been asked for it."},
		"a call is gone": {
			func(functions map[string]*memql.Function, _ map[string]*nodes.Concept) {
				delete(functions, "noteShare")
			},
			"noteShare: it has answers and is there no more."},
		"a kind is new": {
			func(_ map[string]*memql.Function, kinds map[string]*nodes.Concept) {
				kinds["v1:notes:folder"] = &nodes.Concept{Name: "v1:notes:folder", DeclaredIn: "notes/concepts.memql"}
			}, "read v1:notes:folder: nobody has been asked for it."},
		"a kind is gone": {
			func(_ map[string]*memql.Function, kinds map[string]*nodes.Concept) { delete(kinds, "v1:notes:note") },
			"read v1:notes:note: it has answers and is there no more."},
	} {
		t.Run(what, func(t *testing.T) {
			functions := map[string]*memql.Function{
				"noteShare":  {Name: "noteShare", Origin: "unified:notes/builtins.memql", Enabled: true},
				"notesTop10": {Name: "notesTop10", Origin: "unified:notes/queries.memql", Enabled: true},
				// Nobody is asked for these.
				"noteSweep": {Name: "noteSweep", Origin: "unified:notes/builtins.memql", Enabled: true, ServerOnly: true},
				"noteOld":   {Name: "noteOld", Origin: "unified:notes/queries.memql"},
				"boardRead": {Name: "boardRead", Origin: "unified:boards/builtins.memql", Enabled: true},
			}
			kinds := map[string]*nodes.Concept{
				"v1:notes:note":   {Name: "v1:notes:note", DeclaredIn: "notes/concepts.memql"},
				"v1:boards:board": {Name: "v1:boards:board", DeclaredIn: "boards/concepts.memql"},
			}
			tc.change(functions, kinds)
			problems := answeredOtherwise(functions, kinds, map[string]bool{"boards": true}, answers)
			if tc.want == "" && len(problems) == 0 {
				return
			}
			if tc.want == "" || len(problems) != 1 || !strings.HasPrefix(problems[0], tc.want) {
				t.Errorf("want one problem that begins %q, got %q", tc.want, problems)
			}
		})
	}
}

// aCallOrAKind is the part of a question that names a call or the reading of a
// kind. The other questions are said in words, or are one more about a kind.
var aCallOrAKind = regexp.MustCompile(`^(?:[A-Za-z]\w*|read v1:[\w:]+)(?:,| \|)`)

// answeredOtherwise compares what a client can call and which kinds there are
// with what the file has answers to, both ways, the apps from elsewhere aside.
func answeredOtherwise(functions map[string]*memql.Function, kinds map[string]*nodes.Concept, elsewhere map[string]bool, answers string) (problems []string) {
	from := func(file string) bool { // whether it is one of those from elsewhere
		app, _, _ := strings.Cut(strings.TrimPrefix(file, "unified:"), "/")
		return elsewhere[app]
	}
	there, asked := map[string]bool{}, map[string]bool{}
	for _, f := range functions {
		if f.Enabled && !f.ServerOnly && !from(f.Origin) {
			there[f.Name] = true
		}
	}
	for name, kind := range kinds {
		if !from(kind.DeclaredIn) {
			there["read "+name] = true
		}
	}
	for line := range strings.Lines(answers) {
		if name := aCallOrAKind.FindString(line); name != "" {
			asked[strings.TrimRight(name, ", |")] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(there)) {
		if !asked[name] {
			problems = append(problems, fmt.Sprintf("%s: nobody has been asked for it. Run make answers, and read which lines are new", name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(asked)) {
		if !there[name] {
			problems = append(problems, fmt.Sprintf("%s: it has answers and is there no more. Run make answers, and read which lines are gone", name))
		}
	}
	return problems
}
