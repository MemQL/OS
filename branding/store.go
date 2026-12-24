package branding

import (
	"context"
	"errors"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// A catalog is scoped to one authorized request. Its default is a single
// pointer, never competing flags written on several kits.
type catalog struct {
	ctx      context.Context
	rows     rows
	files    files
	starter  kit
	selected string
	hold     gate
	failures *auth.ReadFailures
}

// rows is the engine as the catalog uses it: the Branding queries and
// mutations, by name.
type rows interface {
	read(ctx context.Context, query string, args map[string]any) ([]map[string]any, string, error)
	write(ctx context.Context, mutation string, args map[string]any) error
}

// gate is the account's write gate, held for a whole change.
type gate interface{ Verify(context.Context) error }

// engineRows runs the Branding queries and mutations by name on the engine.
type engineRows struct{ engine memql.QueryRunner }

func (e engineRows) read(ctx context.Context, query string, args map[string]any) ([]map[string]any, string, error) {
	q, err := parser.RenderCall("query "+query, args)
	if err != nil {
		return nil, "", err
	}
	result, err := e.engine.Execute(ctx, q)
	if err != nil {
		discovery.NoteReadFailure(ctx, err)
		return nil, "", err
	}
	if result == nil {
		return nil, "", errors.New("branding read returned no result")
	}
	cursor := ""
	if meta := result.GetMeta(); meta != nil {
		cursor = meta.Cursor
	}
	return memql.MaterializeRows(result.OutputPayload()), cursor, nil
}

func (e engineRows) write(ctx context.Context, mutation string, args map[string]any) error {
	q, err := parser.RenderCall("mutation "+mutation, args)
	if err != nil {
		return err
	}
	_, err = e.engine.Execute(ctx, q)
	return err
}

func one(ctx context.Context, r rows, name string, args map[string]any) (map[string]any, error) {
	found, _, err := r.read(ctx, name, args)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, nil
	}
	if len(found) != 1 {
		return nil, errors.New("ambiguous branding row")
	}
	return found[0], nil
}

func (c *catalog) loadDefault() error {
	account := c.starter.AccountID
	id := defaultID(account)
	row, err := one(c.ctx, c.rows, "storedBrandDefault", map[string]any{"accountId": account, "defaultId": id})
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
	row, err := one(c.ctx, c.rows, "storedBrandKit", map[string]any{"accountId": c.starter.AccountID, "kitId": id})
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
	return c.decode(row, id)
}

var unavailable = fmt.Errorf("%w: brand kit unavailable in this account", memql.ErrInvalidArgument)

// decode reads a kit, current or at a revision, from its row.
func (c *catalog) decode(row map[string]any, id string) (kit, error) {
	k := kit{ID: id, AccountID: text(row, "accountId"), Status: text(row, "status"), Name: text(row, "name"), Revision: text(row, "revision"), Light: palette(row, "light"), Dark: palette(row, "dark")}
	// A kit saved before it could be offered is not.
	k.Offered, _ = row["offered"].(bool)
	if k.AccountID != c.starter.AccountID || k.Revision == "" || k.Status != "active" && k.Status != "archived" {
		return kit{}, unavailable
	}
	var err error
	if k.Palette, err = decodePalette(row["palette"]); err != nil {
		return kit{}, err
	}
	if k.Assets, err = decodeAssets(row["assets"]); err != nil {
		return kit{}, err
	}
	if k.Outputs, err = decodeOutputs(row["outputs"]); err != nil {
		return kit{}, err
	}
	return k, k.validate()
}

// Only the Branding operations may authorize a change. A direct insert or
// a different integration with internal origin must never bypass selection.
type permitKey struct{}
type permit struct{ account, mutation, id, priorRevision string }

func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	p, ok := ctx.Value(permitKey{}).(permit)
	row := w.Row()
	if !ok || !auth.OriginFromContext(ctx).IsInternal() || p.mutation != w.Mutation || p.id != w.ID || p.account != text(row, "accountId") {
		return denied
	}
	// A revision is written once, under the ID its kit and revision give it.
	if w.Concept == versionConcept && w.Prior != nil {
		return invalid("brand kit revision already recorded")
	}
	if !w.OrganizationCapable(p.account, "execute", "app:branding/manage") || w.Prior != nil && text(w.Prior, "accountId") != p.account {
		return denied
	}
	if w.Concept == versionConcept {
		if named, err := kitID(text(row, "kitId")); err != nil || versionID(named, text(row, "revision")) != w.ID {
			return invalid("brand kit revision recorded under another ID")
		}
	}
	if w.Concept == kitConcept && (text(w.Prior, "revision") != p.priorRevision || text(w.Prior, "status") == "archived") {
		return invalid("brand kit changed")
	}
	return nil
}

func (c *catalog) write(name, id, prior string, args map[string]any) error {
	if err := c.failures.Err(); err != nil {
		return err
	}
	if err := c.verify(); err != nil {
		return err
	}
	ctx := context.WithValue(c.ctx, permitKey{}, permit{c.starter.AccountID, name, id, prior})
	return c.rows.write(ctx, name, args)
}

// verify confirms the account's gate is still held. A change made without it
// could decide against a state another replica has already changed.
func (c *catalog) verify() error {
	if c.hold == nil {
		return errors.New("brand kit change without the account's gate")
	}
	return c.hold.Verify(c.ctx)
}
