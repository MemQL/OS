package main

// erasing_gate_test.go -- every kind of record and every table of an app says what becomes of it
// when somebody is erased. Without the answer for a kind the Engine erases nobody, and a
// table without one would keep what nobody knows of. It needs no database.

import (
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/internal/erasing"
)

func TestEveryKindAndEveryTableSaysWhatBecomesOfIt(t *testing.T) {
	t.Setenv("MEMQL_DSL_PATH", "")
	if _, _, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for name, kind := range nodes.All() {
		folder, _, _ := strings.Cut(kind.DeclaredIn, "/")
		if !dsl.IsCoreDomain(folder) && !memql.IsPersonal(name) {
			kinds = append(kinds, name)
		}
	}
	for _, problem := range withoutALine(kinds, tablesMadeIn(t, os.DirFS(repository)), erasing.Answers()) {
		t.Error(problem)
	}
	files := 0
	for _, answer := range erasing.Answers() {
		if answer.Files {
			files++
		}
	}
	if files != 1 {
		t.Errorf("%d apps delete the files of what somebody uploaded, want one", files)
	}
}

// withoutALine names what is stored and has no answer, more than one, or an answer without words.
// An answer for a kind that is no more is right: an older store can still have it.
func withoutALine(kinds, tables []string, answers map[string]erasing.Answer) (problems []string) {
	lines := func(of func(erasing.Answer) map[string]string) map[string]int {
		said := map[string]int{}
		for _, app := range slices.Sorted(maps.Keys(answers)) {
			for name, line := range of(answers[app]) {
				said[name]++
				if strings.TrimSpace(line) == "" {
					problems = append(problems, name+": "+app+" answers without a word")
				}
			}
		}
		return said
	}
	for _, all := range []struct {
		names []string
		said  map[string]int
	}{
		{kinds, lines(func(a erasing.Answer) map[string]string { return a.Kinds })},
		{tables, lines(func(a erasing.Answer) map[string]string { return a.Tables })},
	} {
		for _, name := range slices.Sorted(slices.Values(all.names)) {
			switch all.said[name] {
			case 1:
			case 0:
				problems = append(problems, name+": no app says what becomes of it when somebody is erased (internal/erasing)")
			default:
				problems = append(problems, name+": more than one app says what becomes of it")
			}
		}
	}
	return problems
}

var makesATable = regexp.MustCompile(`(?i)CREATE\s+(?:UNLOGGED\s+)?TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?((?:[a-z_][a-z0-9_]*\.)?[a-z_][a-z0-9_]*)\s*\(`)

// tablesMadeIn are the tables that a file of a program makes. A temporary one is none.
func tablesMadeIn(t *testing.T, root fs.FS) (tables []string) {
	t.Helper()
	if err := fs.WalkDir(root, ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "node_modules" || name == "testdata" || name == "tests" || name == "scripts" || file != "." && strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if ext := path.Ext(file); ext != ".sql" && ext != ".go" || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		text, err := fs.ReadFile(root, file)
		for _, made := range makesATable.FindAllStringSubmatch(string(text), -1) {
			tables = append(tables, strings.TrimPrefix(made[1], "public."))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(tables)
	return slices.Compact(tables)
}

func TestWhatHasNoLineIsNamed(t *testing.T) {
	line := func(names ...string) map[string]string {
		lines := map[string]string{}
		for _, name := range names {
			lines[name] = "names nobody"
		}
		return lines
	}
	whole := map[string]erasing.Answer{"notes": {Kinds: line("v1:notes:note", "v1:notes:gone"), Tables: line("notes_read")}}
	for what, tc := range map[string]struct {
		kinds, tables []string
		answers       map[string]erasing.Answer
		want          []string
	}{
		"all have one":        {[]string{"v1:notes:note"}, []string{"notes_read"}, whole, nil},
		"a new kind":          {[]string{"v1:notes:note", "v1:notes:tag"}, nil, whole, []string{"v1:notes:tag: no app says"}},
		"a new table":         {nil, []string{"notes_kept"}, whole, []string{"notes_kept: no app says"}},
		"two apps say it":     {[]string{"v1:notes:note"}, nil, map[string]erasing.Answer{"a": whole["notes"], "b": whole["notes"]}, []string{"v1:notes:note: more than one"}},
		"a line has no words": {nil, nil, map[string]erasing.Answer{"a": {Kinds: map[string]string{"v1:notes:note": " "}}}, []string{"v1:notes:note: a answers without a word"}},
	} {
		got := withoutALine(tc.kinds, tc.tables, tc.answers)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %q, want %q", what, got, tc.want)
			continue
		}
		for i := range got {
			if !strings.HasPrefix(got[i], tc.want[i]) {
				t.Errorf("%s: %q, want %q", what, got[i], tc.want[i])
			}
		}
	}
}
