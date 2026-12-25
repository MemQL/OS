package repo

import (
	"os/exec"
	"strings"
	"testing"
)

// appFolders are the folders of the apps. Every rule about apps reads this
// list, so that a new app is added in one place.
var appFolders = []string{"branding", "deployables", "email", "pipelines", "wholesale", "campaigns", "fleet", "commerceapp", "work", "people"}

// appPatterns names every package of every app to the Go tool.
func appPatterns() []string {
	var patterns []string
	for _, folder := range appFolders {
		patterns = append(patterns, "./"+folder+"/...")
	}
	return patterns
}

// Check transitive dependencies too. Tests may exercise a caller and an app
// together, but shipping an app must not pull in an interface.
func TestAppsIndependentOfInterface(t *testing.T) {
	cmd := exec.Command("go", append([]string{"list", "-deps"}, appPatterns()...)...)
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("app dependencies: %v: %s", err, out)
	}
	for _, path := range strings.Fields(string(out)) {
		if path == "github.com/MemQL/OS/interface" || strings.HasPrefix(path, "github.com/MemQL/OS/interface/") {
			t.Errorf("app depends on %s", path)
		}
	}
}
