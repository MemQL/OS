// Package wholesale takes a store's wholesale applications.
//
// A visitor posts the application form on the store's site. The shopper
// surface runs the submit builtin as nobody, and the builtin decides as the app
// itself whether the store takes the application before the app's own mutation
// writes it. An operator opens or closes a store's applications with
// the settings builtin, and whoever may reveal a sealed field declares there
// the fields the store's application takes beyond its own (package fields);
// the fields the store seals are written as ciphertext, and an owner opens one
// at a time with the reveal builtin. Where a store names an address for its
// team, the schedule tells that team of each new application, by email. It
// writes to applicants and buyers too, with the organization's own templates;
// they read the terms, accept them and read the price sheet through the private
// links of those emails. Where a worker for the store is configured, an approval
// sets the wholesale tag on the buyer's customer there and a revocation takes it
// away. Only these builtins write the app's rows.
package wholesale

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log/slog"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/email"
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
	// and whether its address has an open application, and whose a store's
	// settings are. It sees every row, and no row it reads is answered. A
	// visitor's post, which nobody is signed in for, is all its work.
	checksActor = "wholesale:checks"
)

// gateHold is an open write gate: the transaction holding a post's lock.
type gateHold interface {
	Release()
	Verify(context.Context) error
}

// Provider is the app's plug-in: the submit, settings and reveal builtins, and
// the pass that tells a store's team of its applications.
type Provider struct {
	engine memql.QueryRunner
	// hold takes write gates on the gate pool (poolHold).
	hold func(ctx context.Context, keys ...string) (gateHold, error)
	// mail is the instance's email app, which the notices to a store's team go
	// out through. The wiring sets it, before the node runs a schedule.
	mail mailer
	// siteHost answers where a link to an organization's site opens, or why
	// nowhere (campaigns.Worker.SiteLinkHost). The wiring sets it too.
	siteHost func(ctx context.Context, account, siteID string) (host, refused string, err error)
	// lastTurn is the store that had the last turn, and the next pass begins behind
	// it (tellOne). One pass runs at a time on a node. "" on one that has started.
	lastTurn string
	// capable asks the instance engine whether the caller holds a part in an
	// account (memql.MemQLEngine.OrganizationCapable).
	capable func(ctx context.Context, account, verb, resource string) bool
	logger  *slog.Logger
	now     func() time.Time
}

func init() {
	dsl.RegisterTree(Domain, tree)
	for _, concept := range []string{applicationConcept, settingsConcept, teamConcept, noticeConcept, decisions.Concept, program.Concept,
		emailsConcept, applicantEmailConcept, linkConcept} {
		memql.RegisterOrganizationOwned(concept, "app:wholesale")
		memql.RegisterShownBy(concept, "wholesale/see")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin(Domain, func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		if p.GateDB == nil {
			return nil, errors.New("wholesale: no GateDB in the plug-in context: a post takes its lock on the gate pool (PluginContext.GateDB)")
		}
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("wholesale requires the instance engine")
		}
		return &Provider{engine: p.Engine, hold: poolHold(p.GateDB), capable: engine.OrganizationCapable, logger: p.Logger, now: time.Now}, nil
	})
	shopper.RegisterForm(applicationForm())
	app.RegisterWiring(Domain, func(w *app.Wiring) error {
		provider, ok := w.Plugin(Domain).(*Provider)
		if !ok {
			return errors.New("wholesale: the app's own plug-in is unavailable")
		}
		mail, ok := w.Plugin("email").(*email.Service)
		if !ok {
			return errors.New("wholesale: the email app, which a store's team is told through, is unavailable")
		}
		campaigns, ok := w.Plugin("campaigns").(*campaigns.Worker)
		if !ok {
			return errors.New("wholesale: the campaigns app, which knows where an organization's links open, is unavailable")
		}
		provider.mail, provider.siteHost = mail, campaigns.SiteLinkHost
		return nil
	})
}

// poolHold takes write gates on the gate pool.
func poolHold(pool func() *sql.DB) func(ctx context.Context, keys ...string) (gateHold, error) {
	return func(ctx context.Context, keys ...string) (gateHold, error) {
		db, err := memql.ResolveWriteGatePool(pool, Domain, "PluginContext.GateDB")
		if err != nil {
			return nil, err
		}
		hold, err := memql.AcquireGateHold(ctx, db, 0, keys...)
		if err != nil {
			return nil, err // a nil gate, never a nil *GateHold in the interface
		}
		return hold, nil
	}
}

func (*Provider) IntegrationName() string { return Domain }

func (p *Provider) Capabilities() []memql.IntegrationCapability {
	return []memql.IntegrationCapability{
		{Name: "recordApplicationDecision", Handler: p.recordDecision},
		{Name: "updateProgram", Handler: p.updateProgram},
		{Name: "submitApplication", Handler: p.submitApplication},
		{Name: "setWholesaleSettings", Handler: p.setSettings},
		// The team is told of every application from then on, so the engine first asks whether
		// its caller may leave something that lasts.
		{Name: "setWholesaleTeam", Outlasts: true, Handler: p.setTeam},
		{Name: "revealApplicationField", Handler: p.revealApplicationField},
		{Name: "notifyTeam", Handler: p.notifyTeam},
		// Both leave email, with its private links, to go after the caller's session.
		{Name: "setWholesaleEmails", Outlasts: true, Handler: p.setEmails},
		{Name: "sendApplicantEmail", Outlasts: true, Handler: p.sendEmail},
		{Name: "mailApplicants", Handler: p.mailApplicants},
		{Name: "syncAccess", Handler: p.syncAccess},
		{Name: "readTerms", Handler: shopper.AnswersVisitors(p.readTerms)},
		{Name: "acceptTerms", Handler: p.acceptTerms},
		{Name: "readPriceSheet", Handler: shopper.AnswersVisitors(p.readPriceSheet)},
	}
}
