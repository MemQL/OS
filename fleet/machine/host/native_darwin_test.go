//go:build cgo

package host

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// A program for Intel also runs on Apple Silicon, under Rosetta. It still says what
// the Mac has: its processor, and its memory in the pages that the kernel counts in.
// To see the difference, run this test with GOARCH=amd64.
func TestAMacSaysTheSameUnderRosetta(t *testing.T) {
	info, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if info.ARM != strings.HasPrefix(info.Chip, "Apple") {
		t.Errorf("ARM is %v with %s", info.ARM, info.Chip)
	}
	said, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		t.Fatal(err)
	}
	page, err := counter("hw.pagesize")
	if first, _, _ := strings.Cut(string(said), "\n"); err != nil || !strings.Contains(first, fmt.Sprintf("page size of %d bytes", page)) {
		t.Error(page, err, first)
	}
}
