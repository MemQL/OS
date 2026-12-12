package branding

import (
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

func (c *catalog) resolve(args map[string]any) ([]kit, error) {
	id := c.selected
	explicit := args["kitId"] != nil
	if explicit {
		var err error
		id, err = kitID(text(args, "kitId"))
		if err != nil {
			return nil, err
		}
	}
	k, err := c.read(id)
	// A switch followed by deletion may have overtaken this read. Refresh
	// once, only for an implicit choice. Never substitute for an explicit ID.
	if !explicit && errors.Is(err, unavailable) {
		if refreshErr := c.loadDefault(); refreshErr != nil {
			return nil, refreshErr
		}
		if c.selected != id {
			k, err = c.read(c.selected)
		}
	}
	if err != nil {
		return nil, err
	}
	return []kit{k}, nil
}

var missingDefault = errors.New("no active default brand kit")

func (c *catalog) list(_ map[string]any) ([]kit, error) {
	before := c.selected
	kits, err := c.activeKits()
	if errors.Is(err, missingDefault) {
		if refreshErr := c.loadDefault(); refreshErr != nil {
			return nil, refreshErr
		}
		if c.selected != before {
			return c.activeKits()
		}
	}
	return kits, err
}

func (c *catalog) activeKits() ([]kit, error) {
	q, err := parser.RenderCall("query storedAccountKits", map[string]any{"accountId": c.starter.AccountID})
	if err != nil {
		return nil, err
	}
	var kits []kit
	ctx := c.ctx
	cursors := map[string]bool{}
	storedStarter, hasDefault := false, false
	for {
		result, err := c.engine.Execute(ctx, q)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, errors.New("branding list returned no result")
		}
		for _, row := range memql.MaterializeRows(result.OutputPayload()) {
			if text(row, "accountId") != c.starter.AccountID {
				return nil, denied
			}
			if text(row, "id") == c.starter.ID {
				storedStarter = true
			}
			if text(row, "status") == "archived" {
				continue
			}
			k, err := c.decode(row)
			if err != nil {
				return nil, err
			}
			hasDefault = hasDefault || k.ID == c.selected
			kits = append(kits, k)
		}
		meta := result.GetMeta()
		if meta == nil || meta.Cursor == "" {
			break
		}
		if cursors[meta.Cursor] {
			return nil, errors.New("repeated brand kit cursor")
		}
		cursors[meta.Cursor] = true
		ctx = memql.ContextWithCursor(c.ctx, meta.Cursor)
	}
	if !storedStarter {
		kits = append(kits, c.starter)
		hasDefault = hasDefault || c.selected == c.starter.ID
	}
	if !hasDefault {
		return nil, missingDefault
	}
	return kits, nil
}

func (c *catalog) create(args map[string]any) ([]kit, error) {
	k := kit{ID: kitConcept + ":" + rand.Text(), AccountID: c.starter.AccountID, Status: "active"}
	return c.save(k, args)
}

func (c *catalog) current(args map[string]any) (kit, error) {
	id, err := kitID(text(args, "kitId"))
	if err != nil {
		return kit{}, err
	}
	k, err := c.read(id)
	if err != nil {
		return kit{}, err
	}
	if text(args, "expectedRevision") != k.Revision {
		return kit{}, invalid("brand kit changed")
	}
	return k, nil
}

func (c *catalog) update(args map[string]any) ([]kit, error) {
	k, err := c.current(args)
	if err != nil {
		return nil, err
	}
	return c.save(k, args)
}

func (c *catalog) remove(args map[string]any) ([]kit, error) {
	k, err := c.current(args)
	if err != nil {
		return nil, err
	}
	if k.ID == c.selected {
		return nil, invalid("select a different default before deleting this brand kit")
	}
	k.Status = "archived"
	return c.save(k, nil)
}

func (c *catalog) save(k kit, args map[string]any) ([]kit, error) {
	prior := k.Revision
	if k.ID == c.starter.ID && prior == c.starter.Revision {
		prior = ""
	}
	if k.Status == "active" {
		k.Name = strings.TrimSpace(text(args, "name"))
		k.Light, k.Dark = palette(args, "light"), palette(args, "dark")
		if err := k.validate(); err != nil {
			return nil, err
		}
	}
	k.Revision = rand.Text()
	fields := k.fields()
	if k.Status == "archived" {
		fields["archivedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := c.write("saveBrandKit", k.ID, prior, fields); err != nil {
		return nil, err
	}
	return []kit{k}, nil
}

func (c *catalog) selectDefault(args map[string]any) ([]kit, error) {
	target, err := kitID(text(args, "kitId"))
	if err != nil {
		return nil, err
	}
	expected, err := kitID(text(args, "expectedDefaultId"))
	if err != nil || expected != c.selected {
		return nil, invalid("account default changed")
	}
	k, err := c.read(target)
	if err != nil {
		return nil, err
	}
	if k.ID != c.selected {
		id := defaultID(k.AccountID)
		if err := c.write("saveBrandDefault", id, "", map[string]any{"accountId": k.AccountID, "kitId": k.ID, "defaultId": id}); err != nil {
			return nil, err
		}
		c.selected = k.ID
	}
	return []kit{k}, nil
}
