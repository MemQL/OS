// Package pipelines is the Go side of the Pipelines app.
package pipelines

import (
	"embed"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

func init() {
	dsl.RegisterTree("pipelines", tree)
	app.RegisterNodeType("workbench", "Runs the builds and the polls of Pipelines.")
}
