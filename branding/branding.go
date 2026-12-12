// Package branding owns the brand kits used to produce an account's outputs.
package branding

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
)

//go:embed *.memql memql.toml
var tree embed.FS

type service struct {
	engine *memql.MemQLEngine
	gateDB func() *sql.DB
}

func init() {
	dsl.RegisterTree("branding", tree)
	for _, concept := range []string{kitConcept, defaultConcept} {
		memql.RegisterOrganizationOwned(concept, "app:branding")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin("branding", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("branding requires the instance engine")
		}
		return &service{engine: engine, gateDB: p.GateDB}, nil
	})
}

func (*service) IntegrationName() string { return "branding" }

type action func(*catalog, map[string]any) ([]kit, error)

func (s *service) Capabilities() []memql.IntegrationCapability {
	var ops []memql.IntegrationCapability
	for _, op := range []struct {
		name  string
		write bool
		run   action
	}{
		{"resolve", false, (*catalog).resolve},
		{"list", false, (*catalog).list},
		{"create", true, (*catalog).create},
		{"update", true, (*catalog).update},
		{"selectDefault", true, (*catalog).selectDefault},
		{"delete", true, (*catalog).remove},
	} {
		ops = append(ops, memql.IntegrationCapability{Name: op.name, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			return s.run(ctx, args, op.write, op.run)
		}})
	}
	return ops
}

var denied = fmt.Errorf("%w: no access to brand kits in this account", memql.ErrCapabilityNotHeld)

// Use the target account's membership and capabilities. A session's current
// account and access to the account directory prove neither.
func (s *service) authorize(ctx context.Context, user, account string, write bool) (memql.PersonAccount, error) {
	var zero memql.PersonAccount
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil {
		return zero, denied
	}
	accounts, err := s.engine.PersonAccounts(ctx, user)
	if err != nil {
		return zero, err
	}
	// Forwarded and HTTP sessions may carry a claimed role. Require the
	// primary account's fresh stored role to corroborate it in that case.
	if !auth.RoleIsOwnSession(ctx) && (len(accounts) == 0 || !accounts[0].Primary) {
		return zero, denied
	}
	a, err := memberAccount(accounts, account, ac.Role, write)
	if err != nil {
		return zero, err
	}
	capable := s.engine.OrganizationCapable
	if !s.engine.MayAccessAccountContent(ctx, account) || !capable(ctx, account, "read", "data") || !capable(ctx, account, "read", "app:branding") ||
		write && !capable(ctx, account, "execute", "app:branding/manage") {
		return zero, denied
	}
	// The primary account is seeded before the owner names it.
	if a.Primary {
		row, err := one(ctx, s.engine, "clientAccountById", map[string]any{"accountId": account})
		if err != nil {
			return zero, err
		}
		if text(row, "id") != account || text(row, "status") != "active" || text(row, "configuredAt") == "" {
			return zero, denied
		}
	}
	return a, nil
}

func (s *service) run(ctx context.Context, args map[string]any, write bool, run action) ([]memorynodes.MemoryNode, error) {
	account, err := accountID(text(args, "accountId"))
	if err != nil {
		return nil, err
	}
	user, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return nil, denied
	}
	// Serialize changes across replicas. A switch and a deletion must never
	// both decide against yesterday's default. Recheck access after waiting.
	var hold *memql.GateHold
	if write {
		pool, err := memql.ResolveWriteGatePool(s.gateDB, "brand kit", "GateDB")
		if err != nil {
			return nil, err
		}
		hold, err = memql.AcquireGateHold(ctx, pool, 0, "branding:"+account)
		if err != nil {
			return nil, err
		}
		defer hold.Release()
		ctx = hold.Context(ctx)
	}
	ctx, failures := s.engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	member, err := s.authorize(ctx, user, account, write)
	if err != nil {
		return nil, err
	}
	if err := failures.Err(); err != nil {
		return nil, err
	}
	c := catalog{ctx: auth.ContextWithInternalOrigin(ctx), engine: s.engine, starter: starterKit(account, member.Name), hold: hold, failures: failures}
	if err := c.loadDefault(); err != nil {
		return nil, err
	}
	kits, err := run(&c, args)
	if err != nil {
		return nil, err
	}
	if err := failures.Err(); err != nil {
		return nil, err
	}
	out := make([]memorynodes.MemoryNode, 0, len(kits))
	for _, k := range kits {
		data := k.fields()
		data["isDefault"] = k.ID == c.selected
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		out = append(out, memorynodes.MemoryNode{ID: k.ID, Concept: "integration:branding:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b})
	}
	return out, nil
}
