package branding

import (
	"crypto/rand"
	"errors"
	"strings"

	"github.com/MemQL/Engine/component/memql"
)

func (c *catalog) resolve(args map[string]any) ([]kit, error) {
	// An output that used a revision reads it again, as it was.
	if _, pinned := args["revision"]; pinned {
		id, err := kitID(text(args, "kitId"))
		if err != nil {
			return nil, invalid("a revision is read with its kit")
		}
		k, err := c.readRevision(id, text(args, "revision"))
		if err != nil {
			return nil, err
		}
		return []kit{k}, nil
	}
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
	var kits []kit
	ctx := c.ctx
	cursors := map[string]bool{}
	storedStarter, hasDefault := false, false
	for {
		page, cursor, err := c.rows.read(ctx, "storedAccountKits", map[string]any{"accountId": c.starter.AccountID})
		if err != nil {
			return nil, err
		}
		for _, row := range page {
			if text(row, "accountId") != c.starter.AccountID {
				return nil, denied
			}
			if text(row, "id") == c.starter.ID {
				storedStarter = true
			}
			if text(row, "status") == "archived" {
				continue
			}
			k, err := c.decode(row, text(row, "id"))
			if err != nil {
				return nil, err
			}
			hasDefault = hasDefault || k.ID == c.selected
			kits = append(kits, k)
		}
		if cursor == "" {
			break
		}
		if cursors[cursor] {
			return nil, errors.New("repeated brand kit cursor")
		}
		cursors[cursor] = true
		ctx = memql.ContextWithCursor(c.ctx, cursor)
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
	return c.edit(k, args)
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
	return c.edit(k, args)
}

func (c *catalog) remove(args map[string]any) ([]kit, error) {
	k, err := c.current(args)
	if err != nil {
		return nil, err
	}
	if k.ID == c.selected {
		return nil, invalid("select a different default before deleting this brand kit")
	}
	next := k
	next.Status = "archived"
	return c.save(k, next)
}

// edit replaces a kit's name and mode colors, and whether it is offered when
// the call says. A call that does not say keeps it.
func (c *catalog) edit(prev kit, args map[string]any) ([]kit, error) {
	next := prev
	next.Name = strings.TrimSpace(text(args, "name"))
	next.Light, next.Dark = palette(args, "light"), palette(args, "dark")
	if raw := args["offered"]; raw != nil {
		offered, ok := raw.(bool)
		if !ok {
			return nil, invalid("expected offered as true or false")
		}
		next.Offered = offered
	}
	if next.Offered && !prev.Offered {
		if err := c.roomToOffer(next.ID); err != nil {
			return nil, err
		}
	}
	if err := next.validate(); err != nil {
		return nil, err
	}
	return c.save(prev, next)
}

// setPalette replaces a kit's named colors at the expected revision.
func (c *catalog) setPalette(args map[string]any) ([]kit, error) {
	colors, err := parsePalette(args["colors"])
	if err != nil {
		return nil, err
	}
	prev, err := c.current(args)
	if err != nil {
		return nil, err
	}
	next := prev
	next.Palette = colors
	return c.save(prev, next)
}

func (c *catalog) save(prev, next kit) ([]kit, error) {
	saved, err := c.persist(prev, next)
	if err != nil {
		return nil, err
	}
	return []kit{saved}, nil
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

// roomToOffer refuses to offer one more kit of an account that already offers
// eleven others, so the kits people may wear stay few to read.
func (c *catalog) roomToOffer(id string) error {
	kits, err := c.list(nil)
	if err != nil {
		return err
	}
	offered := 0
	for _, k := range kits {
		if k.Offered && k.ID != id {
			offered++
		}
	}
	if offered >= maxWornKits-1 {
		return invalid("an account may have at most 11 other offered kits: stop offering one first")
	}
	return nil
}
