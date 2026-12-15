package repo

import (
	"os"
	"strings"
	"testing"
)

// TestNoGoFileAtTheRoot holds this repository to its layout: a package's tests
// sit in its folder, the live tests and the checks on the apps' declarations
// in tests/live, the checks of this repository's own rules in tests/repo, and
// no Go file sits at the repository root.
func TestNoGoFileAtTheRoot(t *testing.T) {
	const root = "../.."
	if _, err := os.Stat(root + "/go.mod"); err != nil {
		t.Fatalf("the repository root should be two folders up, with its go.mod: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read the repository root: %v", err)
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			t.Errorf("%s is a Go file at the repository root: put it next to what it tests, or in tests/", e.Name())
		}
	}
}
