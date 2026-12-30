// Package reads serves the permission-scoped discovery reads, myApps,
// appForMe and appDiscoveryGaps, from which any interface learns what each
// person may do, and instanceApps, which says what the instance has: the builtins of the domain discovery, the plug-in discovery
// that runs them, and the grants on app:interface they require. It depends on
// no interface, so a node serves the reads with or without one.
package reads

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"

	"github.com/MemQL/OS/discovery"
	"github.com/uptrace/bun"
)

//go:embed *.memql memql.toml
var tree embed.FS

// PluginName is the plug-in that runs the reads.
const PluginName = "discovery"

const resultConcept = "integration:" + PluginName + ":result"

// names are the reads of the catalogue, by the name their builtins' executors give.
var names = []string{"myApps", "appForMe", "appDiscoveryGaps"}

func init() {
	dsl.RegisterTree("discovery", tree)
	memql.RegisterPlugin(PluginName, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("the discovery reads require the instance engine")
		}
		return provider{engine, clockOf(p.BunDB)}, nil
	})
}

// provider answers each read with discovery's answer for the signed-in
// person, as one result row.
type provider struct {
	engine *memql.MemQLEngine
	// now is the time by the database's clock, which a license goes by.
	now func(context.Context) (time.Time, error)
}

func clockOf(open func() *bun.DB) func(context.Context) (time.Time, error) {
	return func(ctx context.Context) (now time.Time, err error) {
		if open == nil || open() == nil {
			return now, errors.New("this node has no database")
		}
		return now, open().QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now)
	}
}

func (provider) IntegrationName() string { return PluginName }

func (p provider) Capabilities() []memql.IntegrationCapability {
	caps := make([]memql.IntegrationCapability, 0, len(names)+1)
	answers := map[string]func(context.Context, map[string]any) (any, error){"instanceApps": p.instanceApps}
	for _, name := range names {
		answers[name] = func(ctx context.Context, args map[string]any) (any, error) {
			return discovery.Read(ctx, p.engine, name, args)
		}
	}
	for name, read := range answers {
		caps = append(caps, memql.IntegrationCapability{Name: name, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			answer, err := read(ctx, args)
			if err != nil {
				return nil, err
			}
			payload, err := json.Marshal(answer)
			if err != nil {
				return nil, err
			}
			return []memorynodes.MemoryNode{{ID: name, Concept: resultConcept, Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: payload}}, nil
		}})
	}
	return caps
}
