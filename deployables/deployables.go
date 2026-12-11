// Package deployables is the Go side of the Deployables app: its DSL tree,
// joined to a node through the engine's seam.
package deployables

import (
	"embed"

	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

func init() {
	dsl.RegisterTree("deployables", tree)
}
