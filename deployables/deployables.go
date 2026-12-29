// Package deployables is the Go side of the Deployables app: its DSL tree and
// the guards of its concepts, joined to a node through the engine's seam.
package deployables

import (
	"embed"

	_ "github.com/MemQL/OS/deployables/build"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

func init() {
	dsl.RegisterTree("deployables", tree)
	memql.RegisterOrganizationOwned("v1:deployables:site", "app:deployables")
	for _, concept := range []string{"v1:deployables:site", "v1:deployables:store", CustomDomainConcept} {
		memql.RegisterShownBy(concept, "deployables/see")
	}
	memql.RegisterPersonal(sandboxGrant)
	memql.RegisterWriteGuard("v1:deployables:site", guardSite)
	memql.RegisterWriteGuard(CustomDomainConcept, guardCustomDomain)
}
