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

type merchantReview struct {
	ctx context.Context
	program.Review
	actor  string
	events []string
}

// Neither an intake manager nor whoever helps run the instance is a merchant by virtue of that
// role. Whoever owns the instance is, in its own organization. Where places decide it is
// whoever may decide on applications.
func (p *Provider) currentMerchant(ctx context.Context, args map[string]any, decision bool) (*merchantReview, error) {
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
	// Where places decide the instance reads the website, which has to be of the account that
	// the permission was asked for in (scope.Bound).
	reading, err := ctx, error(nil)
	if !discovery.NeedsDataRight() {
		reading, err = discovery.InstanceFor(ctx, "system:wholesale:site")
	}
	if err != nil {
		return nil, denied
	}
	s, err := p.siteServingStore(reading, site, store)
	if err != nil {
		return nil, denied
	}
	settings, err := p.settingsRowAt(ctx, store)
	scope := program.Scope{Account: account, Site: site, Store: store, Owner: trimmed(settings["ownerUserId"])}
	siteAt, settingsAt, appAt := rowTime(s["createdAt"]), rowTime(settings["createdAt"]), rowTime(app["createdAt"])
	if err != nil || !scope.Bound(s, settings, app, id) || siteAt.IsZero() || settingsAt.IsZero() || id != "" && appAt.IsZero() {
		return nil, denied
	}
	var events []string
	state, position := "", ""
	if id != "" {
		events, _, err = decisions.Read(id, site, store, account, func(key string) (map[string]any, error) {
			return p.one(ctx, "applicationDecisionById", map[string]any{"decisionId": key})
		})
		if err != nil {
			return nil, denied
		}
		state, position = decisions.Assess(events).Decision, decisions.Key(id, len(events))
	}
	review, err := program.Read(scope, id, state, position, func(stream string) ([]map[string]any, error) {
		rows, _, err := p.rows(memql.ContextWithCursor(auth.ContextWithInternalOrigin(ctx), ""), "wholesaleProgramEvents", map[string]any{"streamId": stream})
		discovery.NoteReadFailure(ctx, err)
		return rows, err
	})
	if err != nil || failures.Err() != nil {
		return nil, denied
	}
	review.Access = decisions.Assess(events)
	actor := userRef(person)
	if rev, supplied := args["programRevision"]; (!decision || supplied) && rev != review.Revision(actor, siteAt, settingsAt, appAt) {
		return nil, denied
	}

	// A concurrent binding change, rule update, evidence entry or decision
	// invalidates this review before the append can commit.
	ctx = memql.ContextWithRowVersionFence(ctx, "v1:deployables:site", site, siteAt)
	ctx = memql.ContextWithRowVersionFence(ctx, settingsConcept, store, settingsAt)
	if id != "" {
		ctx = memql.ContextWithRowVersionFence(ctx, applicationConcept, id, appAt)
		ctx = memql.ContextWithRowVersionFence(ctx, decisions.Concept, position, time.Time{})
	}
	for _, next := range review.Next() {
		ctx = memql.ContextWithRowVersionFence(ctx, program.Concept, next, time.Time{})
	}
	return &merchantReview{ctx, review, actor, events}, nil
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
