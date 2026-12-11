package main

// capability_rows_test.go -- every verb an app here requires has a row here.
//
// An app guards an operation with @requiresCapability("<verb>", "<resource>"),
// and only a capability seed row with that verb on that resource lets anyone
// call it. Today's linter only asks that some row name the resource, at any
// verb, so an operation that needs execute passes beside a read row alone. This
// check closes that gap for the apps here: each part brings the rows that
// guard what it brings, so the row must be here too.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEveryRequiredVerbHasARow holds this repository to the rule.
func TestEveryRequiredVerbHasARow(t *testing.T) {
	missing, err := missingCapabilityRows(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range missing {
		t.Errorf("%s: no app here has a capability row with that verb on that resource: "+
			"bring the owner and developer rows with the part that requires it", m)
	}
}

// TestTheVerbCheckCatchesWhatItIsFor runs the check on trees that keep the
// rule and on trees that break it.
func TestTheVerbCheckCatchesWhatItIsFor(t *testing.T) {
	const (
		need      = "@requiresCapability(\"execute\", \"app:a/part\")\nbuiltin doIt { x string }\n"
		execRow   = "seed capability cap-owner-execute-a { roleSlug: \"owner\" verb: \"execute\" resourceType: \"app:a/part\" predefined: true }\n"
		readRow   = "seed capability cap-owner-read-a { roleSlug: \"owner\" verb: \"read\" resourceType: \"app:a/part\" predefined: true }\n"
		otherRow  = "seed capability cap-owner-execute-b { roleSlug: \"owner\" verb: \"execute\" resourceType: \"app:b/part\" predefined: true }\n"
		multiLine = "seed capability cap-owner-execute-a {\n  roleSlug: \"owner\"\n  verb: \"execute\"\n  resourceType: \"app:a/part\"\n  predefined: true\n}\n"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // what the check reports, in order
	}{
		{"a requirement with its row",
			map[string]string{"a/builtins.memql": need, "a/seeds.memql": execRow},
			nil},
		{"a requirement with only a read row",
			map[string]string{"a/builtins.memql": need, "a/seeds.memql": readRow},
			[]string{"a/builtins.memql:1 requires execute on app:a/part"}},
		{"a row for another resource",
			map[string]string{"a/builtins.memql": need, "a/seeds.memql": otherRow},
			[]string{"a/builtins.memql:1 requires execute on app:a/part"}},
		{"the row in another app's folder",
			map[string]string{"a/builtins.memql": need, "b/seeds.memql": execRow},
			nil},
		{"a row written over several lines",
			map[string]string{"a/builtins.memql": need, "a/seeds.memql": multiLine},
			nil},
		{"a comment that names the annotation is not a requirement",
			map[string]string{"a/builtins.memql": "// no @requiresCapability(\"execute\", \"app:a/part\") here\nbuiltin doIt { x string }\n"},
			nil},
		{"a row in a hidden folder does not count",
			map[string]string{"a/builtins.memql": need, ".cache/engine/dsl/rbac/seeds.memql": execRow},
			[]string{"a/builtins.memql:1 requires execute on app:a/part"}},
		{"a requirement in a hidden folder is not read",
			map[string]string{".cache/engine/dsl/platform/builtins.memql": need},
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
			got, err := missingCapabilityRows(root)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

var (
	requirement   = regexp.MustCompile(`@requiresCapability\(\s*"([^"]+)"\s*,\s*"([^"]+)"\s*\)`)
	capabilityRow = regexp.MustCompile(`seed\s+capability\s+[\w-]+\s*\{([^}]*)\}`)
	rowVerb       = regexp.MustCompile(`verb:\s*"([^"]+)"`)
	rowResource   = regexp.MustCompile(`resourceType:\s*"([^"]+)"`)
)

// missingCapabilityRows returns "<file>:<line> requires <verb> on <resource>"
// for each requirement under root that no capability row under root grants,
// paths relative to root. A hidden folder is never loaded as DSL, so it is not
// read, and a comment is not a requirement.
func missingCapabilityRows(root string) ([]string, error) {
	type need struct{ at, verb, resource string }
	var needs []need
	granted := map[string]bool{} // "<verb> <resource>"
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
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, row := range capabilityRow.FindAllStringSubmatch(string(body), -1) {
			v, r := rowVerb.FindStringSubmatch(row[1]), rowResource.FindStringSubmatch(row[1])
			if v != nil && r != nil {
				granted[v[1]+" "+r[1]] = true
			}
		}
		for n, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, m := range requirement.FindAllStringSubmatch(line, -1) {
				needs = append(needs, need{fmt.Sprintf("%s:%d", filepath.ToSlash(rel), n+1), m[1], m[2]})
			}
		}
		return nil
	})
	var missing []string
	for _, n := range needs {
		if !granted[n.verb+" "+n.resource] {
			missing = append(missing, fmt.Sprintf("%s requires %s on %s", n.at, n.verb, n.resource))
		}
	}
	return missing, err
}
