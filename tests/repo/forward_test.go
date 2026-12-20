package repo

import (
	"os"
	"strings"
	"testing"
)

// Redirection by the background process alone lets the polling loop read
// a previous address or fail on a missing file before kubectl starts.
func TestForwardLogBeforeStartingChild(t *testing.T) {
	raw, err := os.ReadFile("../../scripts/cluster-test-helpers.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, fn, ok := strings.Cut(string(raw), "forward_service() {")
	before, _, launch := strings.Cut(fn, `"${k[@]}" port-forward`)
	if !ok || !launch || !strings.Contains(before, `: >"$log"`) {
		t.Fatal("forward log must be reset before background launch")
	}
}
