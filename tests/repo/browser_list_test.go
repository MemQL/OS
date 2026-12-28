package repo

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The browser tests are in folders that ./... leaves out, because each needs a
// browser. So one that make test-web does not name runs nowhere, and nothing fails.
func TestEveryBrowserTestIsRun(t *testing.T) {
	var folders []string
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != "../.." && strings.HasPrefix(d.Name(), "."):
			return fs.SkipDir
		case d.IsDir() && strings.HasSuffix(filepath.ToSlash(path), "/testdata/browser"):
			folders = append(folders, "."+strings.TrimPrefix(filepath.ToSlash(path), "../.."))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(folders) == 0 {
		t.Fatal("there are no browser tests, or they are somewhere else than in testdata/browser")
	}
	run := strings.Fields(dryRun(t, "../..", "test-web"))
	for _, folder := range folders {
		if !slices.Contains(run, folder) {
			t.Errorf("make test-web does not run the tests in %s", folder)
		}
	}
}

// The driver of the pages' tests is installed once. WebKit is kept elsewhere, in a
// folder that people empty to make room, so it is looked for each time.
func TestWebKitComesAgainWhenItWasRemoved(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Makefile", "scripts/moved.txt", "interface/web/app/package-lock.json", "artifacts/testdata/browser/package.json", "artifacts/testdata/browser/package-lock.json"} {
		text, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, name), text)
	}
	const bring = "cli.js install webkit"
	first := dryRun(t, root, "test-artifacts")
	if !strings.Contains(first, bring) || !strings.Contains(first, "npm ci") {
		t.Fatalf("a first run brings the driver and WebKit, but it is\n%s", first)
	}
	installed := regexp.MustCompile(`(?m)^touch (\S+)$`).FindStringSubmatch(first)
	if installed == nil {
		t.Fatalf("nothing says that the driver is there:\n%s", first)
	}
	writeFile(t, filepath.Join(root, installed[1]), nil)
	if again := dryRun(t, root, "test-artifacts"); !strings.Contains(again, bring) || strings.Contains(again, "npm ci") {
		t.Errorf("with the driver there, a run looks for WebKit and leaves the driver, but it is\n%s", again)
	}
}

func writeFile(t *testing.T, name string, text []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, text, 0o644); err != nil {
		t.Fatal(err)
	}
}

// dryRun is what make would run for a target, with what comes before it. It runs nothing.
func dryRun(t *testing.T, root, target string) string {
	t.Helper()
	cmd := exec.Command("make", "-n", target)
	cmd.Dir = root
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "MAKE") })
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %v: %s", target, err, out)
	}
	return string(out)
}
