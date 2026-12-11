package pipelines

import (
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/dsl"
)

// Linking the package registers its tree and the workbench node type its poll
// runs on: the engine refuses a second registration of either.
func TestTheTreeAndTheNodeTypeAreRegistered(t *testing.T) {
	for name, again := range map[string]func(){
		"tree":      func() { dsl.RegisterTree("pipelines", fstest.MapFS{}) },
		"node type": func() { app.RegisterNodeType("workbench", "again") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a second registration of the %s passed, so the package registered none", name)
				}
			}()
			again()
		}()
	}
}
