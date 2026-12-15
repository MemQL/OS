// Package store is the interface's own part of the node: the versions of its
// screens made for an account, the votes on them and the version each
// account shows, kept as records of the domain interface, and the operations
// on them, run by the plug-in interfaceStore.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

// PluginName is the plug-in that runs the store's operations.
const PluginName = "interfaceStore"

const (
	primaryAccount = "v1:accounts:account:self" // the Engine names the primary account "self"

	versionConcept = "v1:interface:interfaceVersion"
	voteConcept    = "v1:interface:interfaceVote"
	choiceConcept  = "v1:interface:interfaceChoice"

	resultConcept = "integration:" + PluginName + ":result"
)

// The operations, by the name their builtins' executors give.
const (
	opList     = "versionList"
	opGenerate = "versionGenerate"
	opVote     = "versionVote"
	opSelect   = "defaultSelect"
)

func init() {
	dsl.RegisterTree("interface", tree)
	for _, concept := range []string{versionConcept, voteConcept, choiceConcept} {
		memql.RegisterOrganizationOwned(concept, "app:interface")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin(PluginName, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("the interface store requires the instance engine")
		}
		return &service{people: engine, rows: engineRows{engine}, now: time.Now}, nil
	})
}

// service runs the operations. Its reader is set by the wiring.
type service struct {
	people people
	rows   rows
	reader reader
	now    func() time.Time
}

func (*service) IntegrationName() string { return PluginName }

func (s *service) Capabilities() []memql.IntegrationCapability {
	var caps []memql.IntegrationCapability
	for _, op := range []string{opList, opGenerate, opVote, opSelect} {
		caps = append(caps, memql.IntegrationCapability{Name: op, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			l, err := s.do(ctx, op, args)
			if err != nil {
				return nil, err
			}
			payload, err := json.Marshal(l)
			if err != nil {
				return nil, err
			}
			return []memorynodes.MemoryNode{{ID: l.Screen, Concept: resultConcept, Type: memorynodes.NodeTypeObject, CreatedAt: s.now().UTC(), Payload: payload}}, nil
		}})
	}
	return caps
}

func text(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return s
}
