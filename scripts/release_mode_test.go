package scripts

import (
	"os/exec"
	"strings"
	"testing"
)

func TestReleaseClusterRequiresPinsBeforeProvision(t *testing.T) {
	t.Setenv("E7_ENGINE_DIR", t.TempDir())
	t.Setenv("E7_CLUSTER", "")
	t.Setenv("E7_KUBECONFIG", "")
	t.Setenv("D8_ENGINE_PINS", "")
	t.Setenv("D8_OS_PINS", "")
	cmd := exec.Command("bash", "scripts/test-e7.sh", "--release-images")
	cmd.Dir = ".."
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "D8_ENGINE_PINS") {
		t.Fatalf("expected missing release pin error; got %v: %s", err, out)
	}
}
