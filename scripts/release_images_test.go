package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// OS selects the app-linked entry point and feature tags for each role.
// Engine owns the shared build, labeling, and registry digest checks.
func TestOSImagesUsePinnedEngineRecipe(t *testing.T) {
	engine := t.TempDir()
	if err := os.Mkdir(filepath.Join(engine, "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	goTool := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(goTool, []byte(`#!/bin/sh
test "$*" = 'list -find -f {{if not .Module.Replace}}{{.Module.Dir}}{{end}} github.com/MemQL/Engine/app' || exit 1
printf '%s\n' "$FIXTURE_ENGINE"
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE_ENGINE", engine)
	recipe := `image_release_init() { echo "$*"; }
release_node() { echo "$*"; }
image_release_finish() { echo finish; }
`
	if err := os.WriteFile(filepath.Join(engine, "scripts", "release-images.sh"), []byte(recipe), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ target, mode string }{{"images", "build"}, {"publish-images", "publish"}} {
		cmd := exec.Command("make", "-s", "-C", "..", tc.target, "GO="+goTool)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", tc.target, err, out)
		}
		want := strings.Join([]string{"OS " + tc.mode, "identity ./node identity identity", "api ./node bff bff", "sites ./node - sites", "workbench ./node - workbench ./deploy/workbench-image/Dockerfile", "finish", ""}, "\n")
		if string(out) != want {
			t.Errorf("%s selected the wrong node builds:\n%s", tc.target, out)
		}
	}
}

func TestImagesRequireReleasedEngine(t *testing.T) {
	goTool := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(goTool, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", "-s", "-C", "..", "images", "GO="+goTool)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the pinned Engine module must supply its image recipe") {
		t.Fatalf("missing released recipe: %v: %s", err, out)
	}
}
