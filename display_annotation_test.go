package main

// display_annotation_test.go -- a MemQL app declares no display annotation.
//
// A MemQL app knows no screen: presentation belongs to the interface. Today's
// DSL carries @displayCard, which tells a screen which fields fill the slots
// of a card, and today's linter accepts it. So this check is the one thing
// that keeps it out of every .memql file here (decision 67). Each annotation
// left out of an app goes into the list of what was left out, with its concept
// and the fields it named.

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoDisplayAnnotation holds this repository to the rule.
func TestNoDisplayAnnotation(t *testing.T) {
	found, err := displayAnnotations(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("%s declares @displayCard: leave it out, and add its concept and the fields it named "+
			"to the list of what was left out", f)
	}
}

// TestTheDisplayCheckCatchesWhatItIsFor runs the check on trees that keep the
// rule and on trees that break it.
func TestTheDisplayCheckCatchesWhatItIsFor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // what the check reports, in order
	}{
		{"a concept with no annotation",
			map[string]string{"app/dsl/app/concepts.memql": "concept site {\n  title string\n}\n"},
			nil},
		{"an annotation on a concept",
			map[string]string{"app/dsl/app/concepts.memql": "concept a {}\n@displayCard(primary=\"title\")\nconcept site {\n  title string\n}\n"},
			[]string{"app/dsl/app/concepts.memql:2"}},
		{"two files, the second one breaking it",
			map[string]string{
				"a/dsl/a/concepts.memql": "concept a {}\n",
				"b/dsl/b/concepts.memql": "  @displayCard(primary=\"name\") concept b {}\n",
			},
			[]string{"b/dsl/b/concepts.memql:1"}},
		{"a list that names it is not DSL",
			map[string]string{"app/left-out.md": "site: @displayCard(primary=\"hostname\")\n"},
			nil},
		{"a hidden folder is not read",
			map[string]string{".cache/engine/dsl/platform/concepts.memql": "@displayCard(primary=\"x\")\nconcept x {}\n"},
			nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range tc.files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := displayAnnotations(root)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

// displayAnnotations returns "<file>:<line>" for each line of a .memql file
// under root that holds @displayCard, paths relative to root. A hidden folder
// is never loaded as DSL, so it is not read.
func displayAnnotations(root string) ([]string, error) {
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(path) != ".memql" {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 0, 64*1024), 16*1024*1024) // a description can run long
		for n := 1; s.Scan(); n++ {
			if strings.Contains(s.Text(), "@displayCard") {
				found = append(found, fmt.Sprintf("%s:%d", filepath.ToSlash(rel), n))
			}
		}
		return s.Err()
	})
	return found, err
}
