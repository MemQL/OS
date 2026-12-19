package wholesale

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/decisions"
)

// An intake manager or cluster operator is not a merchant by virtue of that role.
func (p *Provider) recordDecision(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	engine, ok := p.engine.(*memql.MemQLEngine)
	if !ok || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return nil, denied
	}
	ctx, failures := engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	person, err := auth.RequirePersonSession(ctx)
	ac, _ := auth.AccessFromContext(ctx)
	if err != nil || ac == nil || auth.IsClusterOperator(ac.Role) {
		return nil, denied
	}
	id, transition := trimmed(args["applicationId"]), trimmed(args["transition"])
	if id == "" || id != bareID(id) {
		return nil, denied
	}
	app, err := p.one(ctx, "applicationById", map[string]any{"applicationId": id})
	if err != nil || app["id"] != applicationConcept+":"+id {
		return nil, denied
	}
	account, site, store := trimmed(app["accountId"]), trimmed(app["siteId"]), trimmed(app["storeId"])
	if account == "" || site == "" || store == "" || !engine.MayAccessAccountContent(ctx, account) || !p.capable(ctx, account, auth.VerbCreate, auth.ResourceData) || !p.capable(ctx, account, "read", "app:deployables") || !p.capable(ctx, account, "read", "app:wholesale") || !p.capable(ctx, account, "execute", decisions.Part) {
		return nil, denied
	}
	if bound, ok := auth.SessionAccountFromContext(ctx); ok && bound.Account != bareID(account) {
		return nil, denied
	}
	memberships, err := engine.PersonAccounts(ctx, person)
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
	s, err := p.siteServingStore(ctx, site, store)
	binding, _ := s["binding"].(map[string]any)
	if err != nil || s["accountId"] != account || s["status"] == "archived" || bareID(trimmed(binding["storeId"])) != store {
		return nil, denied
	}
	program, err := p.settingsRowAt(ctx, store)
	if err != nil || program["siteId"] != site || program["storeId"] != store || program["accountId"] != account {
		return nil, denied
	}
	events, _, err := decisions.Read(id, site, store, account, func(key string) (map[string]any, error) {
		return p.one(ctx, "applicationDecisionById", map[string]any{"decisionId": key})
	})
	_, allowed := decisions.Fold(events)
	if err != nil || !slices.Contains(allowed, transition) || failures.Err() != nil {
		return nil, denied
	}
	key := decisions.Key(id, len(events))
	row := map[string]any{"decisionId": key, "applicationId": id, "accountId": account, "storeId": store, "siteId": site, "transition": transition, "decidedBy": userRef(person), "ownerUserId": app["ownerUserId"], "decidedAt": p.now().UTC().Format(time.RFC3339Nano)}
	ctx = memql.ContextWithRowVersionFence(ctx, decisions.Concept, key, time.Time{})
	if err := p.write(ctx, "appendApplicationDecision", decisions.Concept, key, row); err != nil {
		return nil, err
	}
	return receipt("wholesale:decision", map[string]any{"applicationId": id, "transition": transition})
}
