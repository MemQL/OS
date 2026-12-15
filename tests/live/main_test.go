// Package live holds the tests of the system as a whole: the live tests, which
// start nodes under the build tag live (and live e7 on an installation), the
// helpers they share, and the checks on the apps' declarations, which share
// helpers with them.
package live

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain runs the tests from the repository's root, the nearest folder up
// that holds go.mod, since they name the repository's files by paths from
// there.
func TestMain(m *testing.M) {
	for {
		if _, err := os.Stat("go.mod"); err == nil {
			os.Exit(m.Run())
		}
		here, err := os.Getwd()
		if err != nil || here == filepath.Dir(here) || os.Chdir("..") != nil {
			panic("no go.mod in this folder or any folder above it")
		}
	}
}
