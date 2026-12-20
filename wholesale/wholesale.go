// Package wholesale takes a store's wholesale applications.
//
// A visitor posts the application form on the store's site. The shopper
// surface runs the submit builtin as the site's owner, and the builtin
// decides whether the store takes the application before the app's own
// mutation writes it. An operator opens or closes a store's applications with
// the settings builtin, and whoever may reveal a sealed field declares there
// the fields the store's application takes beyond its own (package fields);
// the fields the store seals are written as ciphertext, and an owner opens one
// at a time with the reveal builtin. Only these builtins write the app's rows.
package wholesale

import (
	"context"
	"embed"
	"errors"
	"log/slog"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

//go:embed *.memql memql.toml
var tree embed.FS

const (
	// Domain is the app's DSL domain.
	Domain             = "wholesale"
	applicationConcept = "v1:wholesale:application"
	settingsConcept    = "v1:wholesale:wholesaleSettings"
	// checksActor is the system actor of the reads that judge a call rather
	// than answer its caller: a submission's site, whether its id is taken
	// and whether its address has an application, and whose a store's
	// settings are. It sees every row, and no row it reads is answered.
	checksActor = "wholesale:checks"
)

// Provider is the app's plug-in: the submit, settings and reveal builtins.
type Provider struct {
	engine memql.QueryRunner
	// capable asks the instance engine whether the caller holds a part in an
	// account (memql.MemQLEngine.OrganizationCapable).
	capable func(ctx context.Context, account, verb, resource string) bool
	logger  *slog.Logger
	now     func() time.Time
}

func init() {
	dsl.RegisterTree(Domain, tree)
	for _, concept := range []string{applicationConcept, settingsConcept, decisions.Concept, program.Concept} {
		memql.RegisterOrganizationOwned(concept, "app:wholesale")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin(Domain, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("wholesale requires the instance engine")
		}
		return &Provider{engine: p.Engine, capable: engine.OrganizationCapable, logger: p.Logger, now: time.Now}, nil
	})
	shopper.RegisterForm(applicationForm())
}

func (*Provider) IntegrationName() string { return Domain }

func (p *Provider) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "recordApplicationDecision", Handler: p.recordDecision},
		{Name: "updateProgram", Handler: p.updateProgram},
		{Name: "submitApplication", Handler: p.submitApplication},
		{Name: "setWholesaleSettings", Handler: p.setSettings},
		{Name: "revealApplicationField", Handler: p.revealApplicationField},
	}
}
