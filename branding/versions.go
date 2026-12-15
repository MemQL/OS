package branding

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// A revision row keeps a kit as it was at one revision: its name, modes,
// palette, assets and outputs. It is written once and never changes, so an
// output can name the revision it used and read it again later.
const versionConcept = "v1:branding:brandKitVersion"

// versionID names the row that keeps a kit at one revision.
func versionID(kitID, revision string) string {
	sum := sha256.Sum256([]byte(kitID + "\x00" + revision))
	return versionConcept + ":" + hex.EncodeToString(sum[:])
}

// persist saves next as the kit's new revision, after prev, and keeps it as
// a revision, each with its outputs. The starter is computed until its first
// change, so that change keeps the starter, as it was, first.
func (c *catalog) persist(prev, next kit) (kit, error) {
	prior := prev.Revision
	if prev.ID == c.starter.ID && prior == c.starter.Revision {
		starter, err := c.withOutputs(nil, prev)
		if err != nil {
			return kit{}, err
		}
		if err := c.keepRevision(starter); err != nil {
			return kit{}, err
		}
		prev, prior = starter, ""
	}
	next, err := c.withOutputs(prev.Outputs, next)
	if err != nil {
		return kit{}, err
	}
	next.Revision = rand.Text()
	if err := c.keepRevision(next); err != nil {
		return kit{}, err
	}
	fields := next.fields()
	if next.Status == "archived" {
		fields["archivedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := c.write("saveBrandKit", next.ID, prior, fields); err != nil {
		return kit{}, err
	}
	return next, nil
}

// keepRevision writes the row that keeps a kit at one revision, once. A
// retry finds the row its first attempt wrote.
func (c *catalog) keepRevision(k kit) error {
	id := versionID(k.ID, k.Revision)
	row, err := one(c.ctx, c.rows, "storedBrandKitVersion", map[string]any{"accountId": k.AccountID, "versionId": id})
	if err != nil {
		return err
	}
	if err := c.failures.Err(); err != nil {
		return err
	}
	if row != nil {
		if !sameKit(row, k.ID) || text(row, "revision") != k.Revision {
			return errors.New("brand kit revision recorded for another kit")
		}
		return nil
	}
	fields := k.fields()
	delete(fields, "offeredTo") // a revision is never found as offered
	fields["versionId"] = id
	return c.write("saveBrandKitVersion", id, "", fields)
}

// readRevision reads a kit as it was at a revision, whether or not that
// revision is current, or the kit still active.
func (c *catalog) readRevision(id, revision string) (kit, error) {
	row, err := one(c.ctx, c.rows, "storedBrandKitVersion", map[string]any{"accountId": c.starter.AccountID, "versionId": versionID(id, revision)})
	if err != nil {
		return kit{}, err
	}
	if err := c.failures.Err(); err != nil {
		return kit{}, err
	}
	if row == nil {
		// Until its first change, the starter's one revision is computed.
		if id == c.starter.ID && revision == c.starter.Revision {
			return c.starter, nil
		}
		return kit{}, unavailable
	}
	if !sameKit(row, id) || text(row, "revision") != revision {
		return kit{}, unavailable
	}
	return c.decode(row, id)
}

// sameKit reports whether a row names the kit, in either spelling of its ID.
func sameKit(row map[string]any, id string) bool {
	named, err := kitID(text(row, "kitId"))
	return err == nil && named == id
}
