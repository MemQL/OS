// Package store is the interface's own part of the node: the versions of its
// screens made for an account, the votes on them, the version each account
// shows, the account's look, and each person's own look and own choice of
// version, kept as records of the domain interface; the operations on them,
// run by the plug-in interfaceStore; and the view of a screen put together
// for a person or for a visitor before sign-in.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"

	"github.com/MemQL/OS/discovery"
	// The store's builtins require app:interface, whose grants are declared
	// with the discovery reads: their tree is registered with this one.
	_ "github.com/MemQL/OS/discovery/reads"
	"github.com/MemQL/OS/interface/catalogue"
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

	appearanceConcept = "v1:interface:interfaceAppearance"
	preferenceConcept = "v1:interface:interfacePreference"
	ownChoiceConcept  = "v1:interface:interfaceOwnChoice"

	resultConcept = "integration:" + PluginName + ":result"
)

// The operations, by the name their builtins' executors give.
const (
	opList     = "versionList"
	opGenerate = "versionGenerate"
	opVote     = "versionVote"
	opSelect   = "defaultSelect"

	opAppearanceRead = "appearanceRead"
	opAppearanceSet  = "appearanceSet"
	opViewRead       = "viewRead"

	opLookPreview     = "lookPreview"
	opLookRead        = "lookRead"
	opLookSet         = "lookSet"
	opLookSaveWelcome = "lookSaveWelcome"
	opLookSnooze      = "lookSnooze"
	opOwnChoiceSet    = "ownChoiceSet"
	opOwnChoiceClear  = "ownChoiceClear"
)

func init() {
	dsl.RegisterTree("interface", tree)
	for _, concept := range []string{versionConcept, voteConcept, choiceConcept, appearanceConcept, preferenceConcept, ownChoiceConcept} {
		memql.RegisterOrganizationOwned(concept, "app:interface")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin(PluginName, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("the interface store requires the instance engine")
		}
		return &service{
			engine: engine, people: engine, rows: engineRows{engine}, now: time.Now,
			screens: catalogue.Screen, brandName: fallbackName(os.Getenv("MEMQL_IDENTITY_BRAND_NAME")),
		}, nil
	})
}

// service runs the operations. Its reader and its brands are set by the
// wiring.
type service struct {
	feeds   map[string]*changeFeed
	engine  *memql.MemQLEngine
	fleet   completions
	guides  bool
	people  people
	rows    rows
	reader  reader
	now     func() time.Time
	screens func(name string) (catalogue.Entry, bool) // the catalogue
	brands  brands                                    // Branding, or nil when the node has none
	kits    kitCache                                  // each account's kits, as Branding last gave them
	// brandName is the name a screen shows when the account's brand gives none.
	brandName string
}

func (*service) IntegrationName() string { return PluginName }

func (s *service) Capabilities() []memql.IntegrationCapability {
	var caps []memql.IntegrationCapability
	add := func(op string, run func(context.Context, map[string]any) (id string, row any, err error)) {
		caps = append(caps, memql.IntegrationCapability{Name: op, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			id, row, err := run(ctx, args)
			if err != nil {
				return nil, err
			}
			payload, err := json.Marshal(row)
			if err != nil {
				return nil, err
			}
			return []memorynodes.MemoryNode{{ID: id, Concept: resultConcept, Type: memorynodes.NodeTypeObject, CreatedAt: s.now().UTC(), Payload: payload}}, nil
		}})
	}
	for _, op := range []string{opList, opGenerate, opVote, opSelect, opOwnChoiceSet, opOwnChoiceClear} {
		add(op, func(ctx context.Context, args map[string]any) (string, any, error) {
			l, err := s.do(ctx, op, args)
			return l.Screen, l, err
		})
	}
	for _, op := range []string{opAppearanceRead, opAppearanceSet} {
		add(op, func(ctx context.Context, args map[string]any) (string, any, error) {
			a, err := s.appearance(ctx, op, args)
			return a.AccountID, a, err
		})
	}
	for _, op := range []string{opLookRead, opLookSet, opLookSaveWelcome, opLookSnooze} {
		add(op, func(ctx context.Context, args map[string]any) (string, any, error) {
			l, err := s.ownLook(ctx, op, args)
			return text(args, "accountId"), l, err
		})
	}
	add(opLookPreview, func(ctx context.Context, args map[string]any) (string, any, error) {
		row, err := s.preview(ctx, args)
		return text(args, "accountId"), row, err
	})
	add(opViewRead, func(ctx context.Context, args map[string]any) (string, any, error) {
		v, err := s.viewRead(ctx, args)
		return v.Screen, v, err
	})
	add("interfaceChanges", s.changes)
	add("interfaceGuide", s.guidePreview)
	// The shared appForMe, with the guide and views this interface offers.
	add("interfaceAppForMe", func(ctx context.Context, args map[string]any) (string, any, error) {
		answer, err := discovery.Read(ctx, s.engine, "appForMe", args)
		if err == nil {
			if guided, ok := s.guided(ctx, answer, len(args) == 1); ok {
				return "interfaceAppForMe", guided, nil
			}
		}
		return "interfaceAppForMe", answer, err
	})
	return caps
}

func text(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return s
}
