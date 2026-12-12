package branding

import (
	"context"
	"errors"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// A catalog is scoped to one authorized request. Its default is a single
// pointer, never competing flags written on several kits.
type catalog struct {
	ctx      context.Context
	engine   memql.QueryRunner
	starter  kit
	selected string
	hold     *memql.GateHold
	failures *auth.ReadFailures
}

func one(ctx context.Context, engine memql.QueryRunner, name string, args map[string]any) (map[string]any, error) {
	q, err := parser.RenderCall("query "+name, args)
	if err != nil {
		return nil, err
	}
	result, err := engine.Execute(ctx, q)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("branding read returned no result")
	}
	rows := memql.MaterializeRows(result.OutputPayload())
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) != 1 {
		return nil, errors.New("ambiguous branding row")
	}
	return rows[0], nil
}

func (c *catalog) loadDefault() error {
	account := c.starter.AccountID
	id := defaultID(account)
	row, err := one(c.ctx, c.engine, "storedBrandDefault", map[string]any{"accountId": account, "defaultId": id})
	if err != nil {
		return err
	}
	if err := c.failures.Err(); err != nil {
		return err
	}
	if row == nil {
		c.selected = c.starter.ID
		return nil
	}
	kit, err := kitID(text(row, "kitId"))
	if err != nil || text(row, "id") != id || text(row, "accountId") != account {
		return errors.New("invalid brand selection")
	}
	c.selected = kit
	return nil
}

func (c *catalog) read(id string) (kit, error) {
	row, err := one(c.ctx, c.engine, "storedBrandKit", map[string]any{"accountId": c.starter.AccountID, "kitId": id})
	if err != nil {
		return kit{}, err
	}
	if err := c.failures.Err(); err != nil {
		return kit{}, err
	}
	if row == nil && id == c.starter.ID {
		return c.starter, nil
	}
	if text(row, "id") != id || text(row, "status") != "active" {
		return kit{}, unavailable
	}
	return c.decode(row)
}

var unavailable = fmt.Errorf("%w: brand kit unavailable in this account", memql.ErrInvalidArgument)

func (c *catalog) decode(row map[string]any) (kit, error) {
	k := kit{ID: text(row, "id"), AccountID: text(row, "accountId"), Status: text(row, "status"), Name: text(row, "name"), Revision: text(row, "revision"), Light: palette(row, "light"), Dark: palette(row, "dark")}
	if k.AccountID != c.starter.AccountID || k.Revision == "" || k.Status != "active" {
		return kit{}, unavailable
	}
	return k, k.validate()
}

// Only the Branding operations may authorize a change. A direct insert or
// a different integration with internal origin must never bypass selection.
type permitKey struct{}
type permit struct{ account, mutation, id, priorRevision string }

func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	p, ok := ctx.Value(permitKey{}).(permit)
	if !ok || !auth.OriginFromContext(ctx).IsInternal() || p.mutation != w.Mutation || p.id != w.ID || p.account != text(w.Row(), "accountId") {
		return denied
	}
	if !w.OrganizationCapable(p.account, "execute", "app:branding/manage") || w.Prior != nil && text(w.Prior, "accountId") != p.account {
		return denied
	}
	if w.Concept == kitConcept && (text(w.Prior, "revision") != p.priorRevision || text(w.Prior, "status") == "archived") {
		return invalid("brand kit changed")
	}
	return nil
}

func (c *catalog) write(name, id, prior string, args map[string]any) error {
	q, err := parser.RenderCall("mutation "+name, args)
	if err != nil {
		return err
	}
	if err := c.failures.Err(); err != nil {
		return err
	}
	if err := c.hold.Verify(c.ctx); err != nil {
		return err
	}
	ctx := context.WithValue(c.ctx, permitKey{}, permit{c.starter.AccountID, name, id, prior})
	_, err = c.engine.Execute(ctx, q)
	return err
}
