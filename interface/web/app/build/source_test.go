package build_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

func sameOutput(t *testing.T, got, want build.Output) {
	t.Helper()
	if !bytes.Equal(got.JS, want.JS) {
		t.Errorf("the script differs: %d bytes from the tree, %d from the checkout", len(got.JS), len(want.JS))
	}
	if !bytes.Equal(got.CSS, want.CSS) {
		t.Errorf("the stylesheet differs: %d bytes from the tree, %d from the checkout", len(got.CSS), len(want.CSS))
	}
}

func TestBundleFromMatchesBundle(t *testing.T) {
	want, err := build.Bundle("src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := build.BundleFrom(webapp.Source(), "src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CSS) == 0 {
		t.Error("no stylesheet came out of the tree")
	}
	sameOutput(t, got, want)
}

// A node's file system may be read-only and holds no checkout: bundling from
// the embedded tree reads nothing from disk, not the working directory and
// not a temporary one.
func TestBundlingFromTheEmbeddedTreeNeedsNoDirectory(t *testing.T) {
	want, err := build.Bundle("src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Chmod(gone, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(gone, "no-such-directory"))
	t.Setenv("PWD", gone)
	got, err := build.BundleFrom(webapp.Source(), "src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	sameOutput(t, got, want)
}

func TestBundleFromReportsAMissingImport(t *testing.T) {
	tree := fstest.MapFS{"src/main.ts": {Data: []byte(`import "./nowhere";` + "\n")}}
	_, err := build.BundleFrom(tree, "src/main.ts", false)
	if err == nil {
		t.Fatal("BundleFrom gave no error")
	}
}
