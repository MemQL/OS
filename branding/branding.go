// Package branding owns the brand kits used to produce an account's outputs.
package branding

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery"
)

//go:embed *.memql memql.toml
var tree embed.FS

type service struct {
	engine *memql.MemQLEngine
	gateDB func() *sql.DB
	files  files  // the instance's file store, set by the app's wiring
	reader reader // reads as the instance what a kit shows to anyone, set by the app's wiring
}

func init() {
	dsl.RegisterTree("branding", tree)
	for _, concept := range []string{kitConcept, defaultConcept, versionConcept} {
		memql.RegisterOrganizationOwned(concept, "app:branding")
		memql.RegisterShownBy(concept, "branding/see")
		memql.RegisterWriteGuard(concept, guardWrite)
	}
	memql.RegisterPlugin("branding", func(p memql.PluginContext) (memql.IntegrationProvider, error) {
		engine, ok := p.Engine.(*memql.MemQLEngine)
		if !ok {
			return nil, errors.New("branding requires the instance engine")
		}
		return &service{engine: engine, gateDB: p.GateDB}, nil
	})
	app.RegisterWiring("branding", func(w *app.Wiring) error {
		s, ok := w.Plugin("branding").(*service)
		if !ok {
			return errors.New("branding provider unavailable")
		}
		reads, err := w.Storage(storagePrefix)
		if err != nil {
			return err
		}
		writes, err := w.ImmutableStorage(storagePrefix)
		if err != nil {
			return err
		}
		s.files = storage{reads, writes}
		r, err := w.Reader(kitConcept, defaultConcept)
		if err != nil {
			return err
		}
		s.reader = r
		return nil
	})
}

func (*service) IntegrationName() string { return "branding" }

// An action answers with result rows: kits, or an asset with its original.
type action func(*catalog, map[string]any) ([]map[string]any, error)

// operation is one Branding call. When check is set, it runs before the
// account's gate is taken, after a first authorization: an upload is decoded
// and checked without holding up the account's other changes, and only for
// someone who may make them.
type operation struct {
	name  string
	write bool
	run   action
	check func(context.Context, map[string]any) (action, error)
}

var operations = []operation{
	{name: "resolve", run: kits((*catalog).resolve)},
	{name: "list", run: kits((*catalog).list)},
	{name: "create", write: true, run: kits((*catalog).create)},
	{name: "update", write: true, run: kits((*catalog).update)},
	{name: "selectDefault", write: true, run: kits((*catalog).selectDefault)},
	{name: "delete", write: true, run: kits((*catalog).remove)},
	{name: "setPalette", write: true, run: kits((*catalog).setPalette)},
	{name: "deleteAsset", write: true, run: kits((*catalog).deleteAsset)},
	{name: "readAsset", run: single((*catalog).readAsset)},
	{name: "listOutputs", run: single((*catalog).listOutputs)},
	{name: "readOutput", run: single((*catalog).readOutput)},
	{name: "uploadAsset", write: true, check: func(ctx context.Context, args map[string]any) (action, error) {
		up, err := parseUpload(ctx, args)
		if err != nil {
			return nil, err
		}
		return func(c *catalog, args map[string]any) ([]map[string]any, error) {
			k, id, err := c.uploadAsset(args, up)
			if err != nil {
				return nil, err
			}
			row := c.row(k)
			row["assetId"] = id
			return []map[string]any{row}, nil
		}, nil
	}},
}

// kits answers with each kit as a row.
func kits(run func(*catalog, map[string]any) ([]kit, error)) action {
	return func(c *catalog, args map[string]any) ([]map[string]any, error) {
		found, err := run(c, args)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(found))
		for _, k := range found {
			out = append(out, c.row(k))
		}
		return out, nil
	}
}

// single answers with one row.
func single(run func(*catalog, map[string]any) (map[string]any, error)) action {
	return func(c *catalog, args map[string]any) ([]map[string]any, error) {
		row, err := run(c, args)
		if err != nil {
			return nil, err
		}
		return []map[string]any{row}, nil
	}
}

// row is a kit as Branding answers with it. Its outputs are listed and read
// on their own.
func (c *catalog) row(k kit) map[string]any {
	data := k.fields()
	delete(data, "outputs")
	delete(data, "offeredTo")
	data["isDefault"] = k.ID == c.selected
	return data
}

func (s *service) Capabilities() []memql.IntegrationCapability {
	var caps []memql.IntegrationCapability
	for _, op := range operations {
		caps = append(caps, memql.IntegrationCapability{Name: op.name, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			return s.run(ctx, args, op)
		}})
	}
	return caps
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
		discovery.NoteReadFailure(ctx, err)
		return zero, err
	}
	// Forwarded and HTTP sessions may carry a claimed role. Require the
	// primary account's fresh stored role to corroborate it in that case.
	if !auth.RoleIsOwnSession(ctx) && (len(accounts) == 0 || !accounts[0].Primary) {
		return zero, denied
	}
	var a memql.PersonAccount
	if discovery.NeedsDataRight() {
		if a, err = memberAccount(accounts, account, ac.Role, write); err != nil {
			return zero, err
		}
		capable := s.engine.OrganizationCapable
		if !s.engine.MayAccessAccountContent(ctx, account) || !capable(ctx, account, "read", "data") || !capable(ctx, account, "read", "app:branding") ||
			write && !capable(ctx, account, "execute", "app:branding/manage") {
			return zero, denied
		}
	} else if a, err = s.permitted(ctx, accounts, account, write); err != nil {
		return zero, err
	}
	// The primary account is seeded before the owner names it.
	if a.Primary {
		row, err := one(ctx, engineRows{s.engine}, "clientAccountById", map[string]any{"accountId": account})
		if err != nil {
			discovery.NoteReadFailure(ctx, err)
			return zero, err
		}
		if text(row, "id") != account || text(row, "status") != "active" || text(row, "configuredAt") == "" {
			return zero, denied
		}
	}
	return a, nil
}

// permitted is authorize where places decide: the permission to see the look, or to change it,
// says who may.
func (s *service) permitted(ctx context.Context, accounts []memql.PersonAccount, account string, write bool) (memql.PersonAccount, error) {
	permission := "branding/see"
	if write {
		permission = "branding/change"
	}
	at := slices.IndexFunc(accounts, func(a memql.PersonAccount) bool { return accountPrefix+a.AccountID == account })
	if at < 0 || !s.engine.MayAccessAccountContent(ctx, account) {
		return memql.PersonAccount{}, denied
	}
	if !discovery.Permitted(ctx, s.engine, account, permission) {
		return memql.PersonAccount{}, discovery.NotPermitted(permission)
	}
	return accounts[at], nil
}

// storageContext is the context in which a catalog reads and writes its rows. Their rule keeps them
// for the Owner. So where places decide the instance does it for whoever admit let in, and
// the row says who that was.
func storageContext(ctx context.Context) (context.Context, error) {
	if !discovery.NeedsDataRight() {
		var err error
		if ctx, err = discovery.InstanceFor(ctx, "system:branding:look"); err != nil {
			return nil, err
		}
	}
	return auth.ContextWithInternalOrigin(ctx), nil
}

// admit authorizes the caller with fresh reads of the target account. What could
// not be read is an error of its own, and not a refusal.
func (s *service) admit(ctx context.Context, user, account string, write bool) (context.Context, *auth.ReadFailures, memql.PersonAccount, error) {
	ctx, failures := s.engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	member, err := s.authorize(ctx, user, account, write)
	return ctx, failures, member, cmp.Or(discovery.Unread(ctx, failures), err)
}

func (s *service) run(ctx context.Context, args map[string]any, op operation) ([]memorynodes.MemoryNode, error) {
	account, err := accountID(text(args, "accountId"))
	if err != nil {
		return nil, err
	}
	user, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return nil, denied
	}
	run := op.run
	if op.check != nil {
		if _, _, _, err := s.admit(ctx, user, account, op.write); err != nil {
			return nil, err
		}
		if run, err = op.check(ctx, args); err != nil {
			return nil, err
		}
	}
	// Serialize changes across replicas. A switch and a deletion must never
	// both decide against yesterday's default. Recheck access after waiting.
	var hold *memql.GateHold
	if op.write {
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
	ctx, failures, member, err := s.admit(ctx, user, account, op.write)
	if err != nil {
		return nil, err
	}
	if ctx, err = storageContext(ctx); err != nil {
		return nil, err
	}
	c := catalog{ctx: ctx, rows: engineRows{s.engine}, files: s.files, starter: starterKit(account, member.Name), failures: failures}
	if hold != nil {
		c.hold = hold
	}
	if err := c.loadDefault(); err != nil {
		return nil, err
	}
	rows, err := run(&c, args)
	if err != nil {
		return nil, err
	}
	if err := failures.Err(); err != nil {
		return nil, err
	}
	out := make([]memorynodes.MemoryNode, 0, len(rows))
	for _, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		out = append(out, memorynodes.MemoryNode{ID: text(row, "kitId"), Concept: "integration:branding:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: b})
	}
	return out, nil
}
