package wholesale

import (
	"context"
	"os"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

// programReview is an application's program, or its store's alone, as the rows
// say it now. ctx fences a write on every row that was read.
type programReview struct {
	ctx context.Context
	program.Review
	events                    []string
	siteAt, settingsAt, appAt time.Time
}

type merchantReview struct {
	*programReview
	actor string
}

// reviewOf reads the program of one store's site, and of one application when it
// is given, as ctx may. It asks nothing about who the caller is.
func (p *Provider) reviewOf(ctx context.Context, account, site, store string, app map[string]any) (*programReview, error) {
	// Where places decide the instance reads the website, which has to be of the account that
	// the permission was asked for in (scope.Bound).
	reading, err := ctx, error(nil)
	if !discovery.NeedsDataRight() {
		reading, err = discovery.InstanceFor(ctx, "system:wholesale:site")
	}
	if err != nil {
		return nil, err
	}
	s, err := p.siteServingStore(reading, site, store)
	if err != nil {
		return nil, err
	}
	settings, err := p.settingsRowAt(ctx, store)
	if err != nil {
		return nil, err
	}
	id := bareID(trimmed(app["id"]))
	scope := program.Scope{Account: account, Site: site, Store: store, Owner: trimmed(settings["ownerUserId"])}
	r := &programReview{siteAt: rowTime(s["createdAt"]), settingsAt: rowTime(settings["createdAt"]), appAt: rowTime(app["createdAt"])}
	if !scope.Bound(s, settings, app, id) || r.siteAt.IsZero() || r.settingsAt.IsZero() || id != "" && r.appAt.IsZero() {
		return nil, denied
	}
	state, position := "", ""
	if id != "" {
		r.events, _, err = decisions.Read(id, site, store, account, func(key string) (map[string]any, error) {
			return p.one(ctx, "applicationDecisionById", map[string]any{"decisionId": key})
		})
		if err != nil {
			return nil, err
		}
		state, position = decisions.Assess(r.events).Decision, decisions.Key(id, len(r.events))
	}
	r.Review, err = program.Read(scope, id, state, position, func(stream string) ([]map[string]any, error) {
		rows, _, err := p.rows(memql.ContextWithCursor(auth.ContextWithInternalOrigin(ctx), ""), "wholesaleProgramEvents", map[string]any{"streamId": stream})
		discovery.NoteReadFailure(ctx, err)
		return rows, err
	})
	if err != nil {
		return nil, err
	}
	r.Access = decisions.Assess(r.events)

	// A concurrent binding change, rule update, evidence entry or decision
	// invalidates this review before the append can commit.
	ctx = memql.ContextWithRowVersionFence(ctx, "v1:deployables:site", site, r.siteAt)
	ctx = memql.ContextWithRowVersionFence(ctx, settingsConcept, store, r.settingsAt)
	if id != "" {
		ctx = memql.ContextWithRowVersionFence(ctx, applicationConcept, id, r.appAt)
		ctx = memql.ContextWithRowVersionFence(ctx, decisions.Concept, position, time.Time{})
	}
	for _, next := range r.Next() {
		ctx = memql.ContextWithRowVersionFence(ctx, program.Concept, next, time.Time{})
	}
	r.ctx = ctx
	return r, nil
}

// currentMerchant is merchantOf for a reviewed step: the call names the revision
// it was decided on, and nothing has changed since. A decision may leave it out.
func (p *Provider) currentMerchant(ctx context.Context, args map[string]any, decision bool) (*merchantReview, error) {
	v, err := p.merchantOf(ctx, args, decision)
	if err != nil {
		return nil, err
	}
	if rev, supplied := args["programRevision"]; (!decision || supplied) && rev != v.Revision(v.actor, v.siteAt, v.settingsAt, v.appAt) {
		return nil, denied
	}
	return v, nil
}

// Neither an intake manager nor whoever helps run the instance is a merchant by virtue of that
// role. Whoever owns the instance is, in its own organization. Where places decide it is
// whoever may decide on applications.
func (p *Provider) merchantOf(ctx context.Context, args map[string]any, decision bool) (*merchantReview, error) {
	engine, ok := p.engine.(*memql.MemQLEngine)
	if !ok || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return nil, denied
	}
	called := ctx
	ctx, failures := engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	ctx = discovery.Asking(ctx)
	// Whoever makes the change hears of what was not read, and not only that it is denied.
	defer func() { discovery.PassOn(called, discovery.Unread(ctx, failures)) }()
	person, err := auth.RequirePersonSession(ctx)
	ac, _ := auth.AccessFromContext(ctx)
	if err != nil || ac == nil || ac.Synthetic {
		return nil, denied
	}
	id, _ := args["applicationId"].(string)
	account, site, store := trimmed(args["accountId"]), trimmed(args["siteId"]), trimmed(args["storeId"])
	var app map[string]any
	if id != "" || decision {
		if id == "" || id != bareID(id) {
			return nil, denied
		}
		app, err = p.one(ctx, "applicationById", map[string]any{"applicationId": id})
		if err != nil || app["id"] != applicationConcept+":"+id {
			return nil, denied
		}
		if decision {
			account, site, store = trimmed(app["accountId"]), trimmed(app["siteId"]), trimmed(app["storeId"])
		}
	}
	if account == "" || site == "" || store == "" || !engine.MayAccessAccountContent(ctx, account) || !discovery.ByPlace(func() bool {
		return !discovery.HelpsRunInstance(ac.Role, account) && p.capable(ctx, account, auth.VerbCreate, auth.ResourceData) && p.capable(ctx, account, "read", "app:deployables") && p.capable(ctx, account, "read", "app:wholesale") && p.capable(ctx, account, "execute", decisions.Part)
	}, func() bool { return p.permitted(ctx, account, "decide") }) {
		return nil, denied
	}
	if bound, ok := auth.SessionAccountFromContext(ctx); ok && bound.Account != bareID(account) {
		return nil, denied
	}
	memberships, err := engine.PersonAccounts(ctx, person)
	discovery.NoteReadFailure(ctx, err)
	if err != nil {
		return nil, denied
	}
	member := false
	for _, m := range memberships {
		if m.AccountID == bareID(account) {
			member = true
		}
	}
	if !member {
		return nil, denied
	}
	review, err := p.reviewOf(ctx, account, site, store, app)
	if err != nil || failures.Err() != nil {
		return nil, denied
	}
	return &merchantReview{review, userRef(person)}, nil
}

func (p *Provider) recordDecision(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	v, err := p.currentMerchant(ctx, args, true)
	transition := trimmed(args["transition"])
	if err != nil || !decisions.Allows(v.Application, v.events, transition, trimmed(args["expectedPosition"])) || transition == "approve" && v.Waiting() {
		return nil, denied
	}
	row := map[string]any{
		"decisionId": v.Position, "applicationId": v.Application, "accountId": v.Account, "storeId": v.Store, "siteId": v.Site,
		"transition": transition, "decidedBy": v.actor, "ownerUserId": v.Owner, "decidedAt": p.clock().UTC().Format(time.RFC3339Nano),
	}
	if err := p.write(v.ctx, "appendApplicationDecision", decisions.Concept, v.Position, row); err != nil {
		return nil, err
	}
	return receipt("wholesale:decision", map[string]any{"applicationId": v.Application, "transition": transition})
}

func (p *Provider) updateProgram(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	v, err := p.currentMerchant(ctx, args, false)
	if err != nil {
		return nil, err
	}
	action, _ := args["operation"].(string)
	version, _ := args["versionKey"].(string)
	text, _ := args["documentKey"].(string)
	reference, _ := args["evidenceKey"].(string)
	row, err := v.Append(action, version, text, reference, v.actor, p.clock())
	if err != nil {
		return nil, memql.ErrInvalidArgument
	}
	if err := p.write(v.ctx, "appendWholesaleProgramEvent", program.Concept, row["eventId"].(string), row); err != nil {
		return nil, err
	}
	return receipt("wholesale:program", map[string]any{"operation": action})
}
