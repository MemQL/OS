package repo

import (
	"os/exec"
	"strings"
	"testing"
)

// Check transitive dependencies too. Tests may exercise a caller and an app
// together, but shipping an app must not pull in an interface.
func TestAppsIndependentOfInterface(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./branding/...", "./deployables/...", "./email/...", "./pipelines/...", "./wholesale/...", "./campaigns/...", "./fleet/...", "./commerceapp/...")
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
