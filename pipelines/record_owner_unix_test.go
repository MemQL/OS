//go:build unix

package pipelines

import (
	"os"
	"syscall"
	"testing"
)

func TestRecordsRefuseForeignDirectoryOwner(t *testing.T) {
	info, err := os.Stat(privateRecords(t))
	if err != nil {
		t.Fatal(err)
	}
	if !ownedRecords(info) {
		t.Fatal("private directory rejected")
	}
	// Vary only the in-memory stat result. No privileged filesystem operation.
	info.Sys().(*syscall.Stat_t).Uid++
	if ownedRecords(info) {
		t.Fatal("foreign-owned directory accepted")
	}
}
