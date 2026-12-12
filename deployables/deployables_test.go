package deployables

import (
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/dsl"
)

// Linking the package registers its tree: the engine refuses a second
// registration of a domain it already holds.
func TestTheTreeIsRegistered(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a second registration of the deployables tree passed, so the package registered none")
		}
	}()
	dsl.RegisterTree("deployables", fstest.MapFS{})
}
