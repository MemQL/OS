package branding

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/MemQL/Engine/app"
)

// storagePrefix is where Branding keeps files in the instance's file store.
const storagePrefix = "branding/"

// maxReadBytes bounds the part of a file one read returns. In base64 it stays
// under the 4 MiB message a client accepts unless configured otherwise.
const maxReadBytes = 2 << 20

// files is the instance's file store under the app's prefix: a file is
// written once, and read back no larger than its record says.
type files interface {
	PutImmutable(ctx context.Context, key string, data []byte) error
	ReadWithLimit(ctx context.Context, key string, limit int64) ([]byte, error)
}

// storage joins the app's read and write handles on the file store.
type storage struct {
	*app.Storage
	*app.StorageWriter
}

var noStorage = errors.New("brand assets need the instance's file storage")

// accountDir is where an account keeps its files: by the account, so no
// account's files depend on another's.
func accountDir(account string) string {
	sum := sha256.Sum256([]byte(account))
	return storagePrefix + "accounts/" + hex.EncodeToString(sum[:]) + "/"
}

// originalKey is where an account keeps an original: by content, so the same
// file uploaded again is the same file.
func originalKey(account, sha string) string {
	return accountDir(account) + "originals/" + sha
}

// uploadAsset adds an original to a kit at the expected revision. The file is
// stored before the kit names it, so a kit never names a missing file.
func (c *catalog) uploadAsset(args map[string]any, up upload) (kit, string, error) {
	prev, err := c.current(args)
	if err != nil {
		return kit{}, "", err
	}
	a := up.asset
	a.ID, a.AddedAt = rand.Text(), time.Now().UTC().Format(time.RFC3339Nano)
	next, err := prev.withAsset(a)
	if err != nil {
		return kit{}, "", err
	}
	if c.files == nil {
		return kit{}, "", noStorage
	}
	if err := c.failures.Err(); err != nil {
		return kit{}, "", err
	}
	if err := c.verify(); err != nil {
		return kit{}, "", err
	}
	if err := c.files.PutImmutable(c.ctx, originalKey(c.starter.AccountID, a.SHA256), up.data); err != nil {
		return kit{}, "", err
	}
	saved, err := c.persist(prev, next)
	return saved, a.ID, err
}

// readAsset returns an asset's record and a part of its original, from the
// kit's current revision or from the revision named. A part starts at the
// offset given, or at the start, and holds at most 2 MiB.
func (c *catalog) readAsset(args map[string]any) (map[string]any, error) {
	id, err := kitID(text(args, "kitId"))
	if err != nil {
		return nil, err
	}
	var k kit
	if _, pinned := args["revision"]; pinned {
		k, err = c.readRevision(id, text(args, "revision"))
	} else {
		k, err = c.read(id)
	}
	if err != nil {
		return nil, err
	}
	a, ok := k.Assets[text(args, "assetId")]
	if !ok {
		return nil, invalid("brand asset unavailable in this kit")
	}
	offset, err := offsetIn(args, a.Size)
	if err != nil {
		return nil, err
	}
	data, err := c.original(a)
	if err != nil {
		return nil, err
	}
	row := a.fields()
	delete(row, "id")
	row["assetId"], row["kitId"], row["accountId"], row["revision"] = a.ID, k.ID, k.AccountID, k.Revision
	row["content"] = base64.StdEncoding.EncodeToString(data[offset:min(offset+maxReadBytes, len(data))])
	row["offset"] = offset
	return row, nil
}

// original reads an asset's file and checks it against the asset's record.
func (c *catalog) original(a asset) ([]byte, error) {
	return c.stored(originalKey(c.starter.AccountID, a.SHA256), a.SHA256, a.Size)
}

// stored reads a file a kit names and checks it against the kit's record of
// it. A file that changed or went missing is never returned.
func (c *catalog) stored(key, sha string, size int64) ([]byte, error) {
	if c.files == nil {
		return nil, noStorage
	}
	data, err := c.files.ReadWithLimit(c.ctx, key, size)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != size || hex.EncodeToString(sum[:]) != sha {
		return nil, errors.New("a brand file does not match its record")
	}
	return data, nil
}

// deleteAsset removes an asset from a kit at the expected revision. The
// revisions that held it keep it, and so does the file store.
func (c *catalog) deleteAsset(args map[string]any) ([]kit, error) {
	prev, err := c.current(args)
	if err != nil {
		return nil, err
	}
	next, err := prev.withoutAsset(text(args, "assetId"))
	if err != nil {
		return nil, err
	}
	saved, err := c.persist(prev, next)
	if err != nil {
		return nil, err
	}
	return []kit{saved}, nil
}
