// Package work holds the record of what was done for a person through an
// assistant: the goal they asked for, a run at it and each step of the run,
// kept as rows of the domain work and written by its plug-in, the Recorder. It
// runs nothing: whoever carries out an action calls the recorder before and
// after it. The plug-in answers the reads too: a person their own record, and
// an account's owner the goals of everybody in it.
package work

import (
	"database/sql"
	"embed"
	"errors"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

// pluginName names the plug-in, the recorder, and the app's wiring.
const pluginName = "work"

const (
	goalConcept = "v1:work:workGoal"
	runConcept  = "v1:work:workRun"
	stepConcept = "v1:work:workStep"
)

func init() {
	dsl.RegisterTree("work", tree)
	for _, concept := range []string{goalConcept, runConcept, stepConcept} {
		memql.RegisterOwnerStampedAtBirth(concept, "A record of work is about the person it was done for.")
		memql.RegisterPersonal(concept)
	}
	memql.RegisterPlugin(pluginName, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok || engine == nil || p.GateDB == nil {
			return nil, errors.New("work requires the instance engine and its write-gate pool")
		}
		return newRecorder(engine, engineRows{engine: engine, db: func() *sql.DB { return p.GateDB() }}), nil
	})
	app.RegisterWiring(pluginName, func(w *app.Wiring) error {
		if _, ok := From(w); !ok {
			return errors.New("work provider unavailable")
		}
		return nil
	})
}

// From is the Work app's recorder on this node. It is there once the engine's
// plug-ins are, so any app's wiring may ask for it, whatever order the wirings
// run in. Of the wiring, an *app.Wiring, it needs only the plug-ins.
func From(w interface {
	Plugin(name string) memql.IntegrationProvider
}) (*Recorder, bool) {
	r, ok := w.Plugin(pluginName).(*Recorder)
	return r, ok
}
