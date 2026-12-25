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

// asNode is set by the live tests. It runs this program as a node when one of
// them has started it as one, and answers whether it did.
var asNode func() bool

// TestMain runs the tests from the repository's root, the nearest folder up
// that holds go.mod, since they name the repository's files by paths from
// there.
func TestMain(m *testing.M) {
	if asNode != nil && asNode() {
		return
	}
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
