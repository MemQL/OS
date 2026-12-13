package branding

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

const testAccount = "v1:accounts:account:self"

func newTestCatalog(t *testing.T, account string) (*catalog, *memoryRows, *memoryFiles) {
	t.Helper()
	rows, files := newMemoryRows(), newMemoryFiles()
	c := &catalog{ctx: t.Context(), rows: rows, files: files, hold: &testGate{}, starter: starterKit(account, "Example")}
	if err := c.loadDefault(); err != nil {
		t.Fatal(err)
	}
	return c, rows, files
}

func onlyAsset(t *testing.T, k kit) asset {
	t.Helper()
	if len(k.Assets) != 1 {
		t.Fatalf("expected one asset, got %d", len(k.Assets))
	}
	for _, a := range k.Assets {
		return a
	}
	return asset{}
}

func (c *catalog) mustUpload(t *testing.T, kitID, revision string, extra map[string]any, data []byte) kit {
	t.Helper()
	args := uploadArgs("logo", data, map[string]any{"accountId": c.starter.AccountID, "kitId": kitID, "expectedRevision": revision, "mode": "light", "description": "Mark"})
	maps.Copy(args, extra)
	up, err := parseUpload(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	k, id, err := c.uploadAsset(args, up)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if a, ok := k.Assets[id]; !ok || a.ID != id || a.AddedAt == "" {
		t.Fatalf("the upload's asset %q is missing from the kit or undated", id)
	}
	return k
}

func (c *catalog) mustReadAsset(t *testing.T, kitID, assetID, revision string) []byte {
	t.Helper()
	args := map[string]any{"accountId": c.starter.AccountID, "kitId": kitID, "assetId": assetID}
	if revision != "" {
		args["revision"] = revision
	}
	row, err := c.readAsset(args)
	if err != nil {
		t.Fatalf("read %s at %q: %v", assetID, revision, err)
	}
	data, err := base64.StdEncoding.DecodeString(row["content"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The first upload persists the starter. The original is kept byte for byte,
// and both the starter as it was and the new revision stay readable.
func TestUploadKeepsTheOriginalAndRecordsEachRevision(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	starter := c.starter
	logo := svgDoc("0 0 120 40", `<path d="M0 0h1v1z"/>`)
	k := c.mustUpload(t, starter.ID, starter.Revision, nil, logo)
	a := onlyAsset(t, k)
	if k.ID != starter.ID || k.Revision == "" || k.Revision == starter.Revision || a.SHA256 != sum(logo) || a.Size != int64(len(logo)) || a.Kind != "logo" || a.Mode != "light" {
		t.Fatalf("unexpected kit %+v with %+v", k, a)
	}
	keys := files.originals()
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "branding/") || string(files.files[keys[0]]) != string(logo) {
		t.Fatalf("stored %v", keys)
	}
	if got := c.mustReadAsset(t, k.ID, a.ID, ""); string(got) != string(logo) {
		t.Fatal("the original changed on its way back")
	}
	before, err := c.readRevision(starter.ID, starter.Revision)
	if err != nil || before.Name != "Example" || len(before.Assets) != 0 || !reflect.DeepEqual(before.Light, starter.Light) {
		t.Fatalf("the starter as it was: %+v, %v", before, err)
	}
	after, err := c.readRevision(starter.ID, k.Revision)
	if err != nil || onlyAsset(t, after).ID != a.ID {
		t.Fatalf("the new revision: %+v, %v", after, err)
	}
	// A stale revision writes neither a file nor a row.
	writes := rows.written()
	png := encodePNG(t, 8, 8)
	if _, _, err := c.uploadAsset(uploadArgs("logo", png, map[string]any{"accountId": testAccount, "kitId": k.ID, "expectedRevision": starter.Revision, "description": "Mark"}), mustParse(t, png)); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("stale upload: %v", err)
	}
	if len(files.originals()) != 1 || !slices.Equal(rows.written(), writes) {
		t.Fatal("a refused upload wrote something")
	}
}

// A read answers with at most 2 MiB of the file, so its answer fits the
// smallest message a client accepts. The parts join into the original.
func TestALargeOriginalIsReadInParts(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	large := encodeRawPNG(t, 1300, 1300)
	if len(large) <= 4<<20 {
		t.Fatalf("the test needs more than two parts, got %d bytes", len(large))
	}
	k := c.mustUpload(t, c.starter.ID, c.starter.Revision, nil, large)
	a := onlyAsset(t, k)
	read := func(offset any) (map[string]any, error) {
		args := map[string]any{"accountId": testAccount, "kitId": k.ID, "assetId": a.ID}
		if offset != nil {
			args["offset"] = offset
		}
		return c.readAsset(args)
	}
	var joined []byte
	parts := 0
	for offset := 0; offset < len(large); parts++ {
		var at any
		if offset > 0 {
			at = float64(offset)
		}
		row, err := read(at)
		if err != nil {
			t.Fatalf("read at %d: %v", offset, err)
		}
		part, err := base64.StdEncoding.DecodeString(row["content"].(string))
		if err != nil || len(part) == 0 || len(part) > 2<<20 || row["offset"] != offset || row["size"] != int64(len(large)) || row["sha256"] != sum(large) {
			t.Fatalf("part at %d: %d bytes, offset %v, size %v, %v", offset, len(part), row["offset"], row["size"], err)
		}
		joined = append(joined, part...)
		offset += len(part)
	}
	if parts != 3 || !bytes.Equal(joined, large) {
		t.Fatalf("%d parts do not join into the original", parts)
	}
	if row, err := read(0); err != nil || row["offset"] != 0 {
		t.Fatalf("an explicit start: %v, %v", row["offset"], err)
	}
	for _, offset := range []any{float64(len(large)), float64(-1), 1.5, "0"} {
		if _, err := read(offset); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Fatalf("offset %v: %v", offset, err)
		}
	}
}

func mustParse(t *testing.T, data []byte) upload {
	t.Helper()
	up, err := parseUpload(t.Context(), uploadArgs("logo", data, map[string]any{"description": "Mark"}))
	if err != nil {
		t.Fatal(err)
	}
	return up
}

// Replacing or deleting an asset changes the current kit only. Each earlier
// revision keeps the file it held.
func TestReplacedAndDeletedAssetsStayInTheirRevisions(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	first, second := svgDoc("0 0 10 10", `<path d="M0 0h1v1z"/>`), svgDoc("0 0 20 10", `<path d="M0 0h2v1z"/>`)
	r1 := c.mustUpload(t, c.starter.ID, c.starter.Revision, nil, first)
	a1 := onlyAsset(t, r1)
	r2 := c.mustUpload(t, r1.ID, r1.Revision, nil, second)
	a2 := onlyAsset(t, r2)
	if a1.ID == a2.ID {
		t.Fatal("a replacement kept the old asset's ID")
	}
	if _, err := c.readAsset(map[string]any{"accountId": testAccount, "kitId": r2.ID, "assetId": a1.ID}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("the replaced asset is still current: %v", err)
	}
	if got := c.mustReadAsset(t, r1.ID, a1.ID, r1.Revision); string(got) != string(first) {
		t.Fatal("the earlier revision lost its file")
	}
	deleted, err := c.deleteAsset(map[string]any{"accountId": testAccount, "kitId": r2.ID, "expectedRevision": r2.Revision, "assetId": a2.ID})
	if err != nil || len(deleted) != 1 || len(deleted[0].Assets) != 0 || deleted[0].Revision == r2.Revision {
		t.Fatalf("delete: %+v, %v", deleted, err)
	}
	if _, err := c.readAsset(map[string]any{"accountId": testAccount, "kitId": r2.ID, "assetId": a2.ID}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("the deleted asset is still current: %v", err)
	}
	if got := c.mustReadAsset(t, r2.ID, a2.ID, r2.Revision); string(got) != string(second) {
		t.Fatal("the deleted asset's revision lost its file")
	}
	if _, err := c.deleteAsset(map[string]any{"accountId": testAccount, "kitId": r2.ID, "expectedRevision": r2.Revision, "assetId": a2.ID}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("delete at a stale revision: %v", err)
	}
}

// Every read checks the stored bytes against the hash and size the kit
// recorded. A changed or missing file is never returned.
func TestAnOriginalIsCheckedOnEveryRead(t *testing.T) {
	logo := svgDoc("0 0 10 10", `<path d="M0 0h1v1z"/>`)
	for _, tc := range []struct {
		name   string
		change func([]byte) []byte
	}{
		{"one byte changed", func(b []byte) []byte { b = append([]byte(nil), b...); b[len(b)/2] ^= 1; return b }},
		{"a byte added", func(b []byte) []byte { return append(append([]byte(nil), b...), ' ') }},
		{"a byte missing", func(b []byte) []byte { return append([]byte(nil), b[:len(b)-1]...) }},
		{"gone", func([]byte) []byte { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, files := newTestCatalog(t, testAccount)
			k := c.mustUpload(t, c.starter.ID, c.starter.Revision, nil, logo)
			key := files.originals()[0]
			if changed := tc.change(files.files[key]); changed == nil {
				delete(files.files, key)
			} else {
				files.files[key] = changed
			}
			row, err := c.readAsset(map[string]any{"accountId": testAccount, "kitId": k.ID, "assetId": onlyAsset(t, k).ID})
			if err == nil || row != nil {
				t.Fatalf("returned %v", row)
			}
		})
	}
}

// The same file in two accounts is two files, so neither account's
// originals depend on the other's.
func TestOriginalsAreKeptPerAccount(t *testing.T) {
	logo := svgDoc("0 0 10 10", `<path d="M0 0h1v1z"/>`)
	c, _, files := newTestCatalog(t, testAccount)
	c.mustUpload(t, c.starter.ID, c.starter.Revision, nil, logo)
	other := &catalog{ctx: t.Context(), rows: newMemoryRows(), files: files, hold: &testGate{}, starter: starterKit("v1:accounts:account:other", "Other")}
	if err := other.loadDefault(); err != nil {
		t.Fatal(err)
	}
	k := other.mustUpload(t, other.starter.ID, other.starter.Revision, nil, logo)
	c.mustUpload(t, c.starter.ID, mustCurrent(t, c, c.starter.ID).Revision, map[string]any{"mode": "dark"}, logo)
	if keys := files.originals(); len(keys) != 2 {
		t.Fatalf("stored %v", keys)
	}
	if got := other.mustReadAsset(t, k.ID, onlyAsset(t, k).ID, ""); string(got) != string(logo) {
		t.Fatal("the other account's copy changed")
	}
}

func mustCurrent(t *testing.T, c *catalog, id string) kit {
	t.Helper()
	k, err := c.read(id)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A revision row is looked up by an ID made from the kit and the revision. A
// row under that ID naming another kit, account or revision is not it.
func TestARevisionBelongsToItsKitAndAccount(t *testing.T) {
	const kitA, kitB = kitConcept + ":A", kitConcept + ":B"
	light, dark := starterModes()
	row := func(account, kitID, revision string) map[string]any {
		return map[string]any{"accountId": account, "kitId": kitID, "revision": revision, "name": "Kit", "light": light, "dark": dark, "status": "active"}
	}
	for _, tc := range []struct {
		name string
		row  map[string]any
		ok   bool
	}{
		{"its own", row(testAccount, kitA, "R"), true},
		{"another kit", row(testAccount, kitB, "R"), false},
		{"another account", row("v1:accounts:account:other", kitA, "R"), false},
		{"another revision", row(testAccount, kitA, "S"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rows, _ := newTestCatalog(t, testAccount)
			rows.put(versionConcept, versionID(kitA, "R"), tc.row)
			k, err := c.readRevision(kitA, "R")
			if tc.ok != (err == nil) || err != nil && !errors.Is(err, memql.ErrInvalidArgument) || tc.ok && (k.ID != kitA || k.Revision != "R") {
				t.Fatalf("got %+v, %v", k, err)
			}
		})
	}
	if versionID(kitA, "R") == versionID(kitB, "R") || versionID(kitA, "R") == versionID(kitA, "S") || versionID(kitA, "R") != versionID(kitA, "R") {
		t.Fatal("revision IDs must be distinct per kit and revision, and stable")
	}
}

func TestPaletteIsPartOfTheRevision(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	colors := []any{color("Evergreen", "#1F6F4A"), color("Night", "#0B1D2A")}
	got, err := c.setPalette(map[string]any{"accountId": testAccount, "kitId": c.starter.ID, "expectedRevision": c.starter.Revision, "colors": colors})
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Palette, []swatch{{"Evergreen", "#1F6F4A"}, {"Night", "#0B1D2A"}}) {
		t.Fatalf("set: %+v, %v", got, err)
	}
	current, err := c.resolve(map[string]any{"accountId": testAccount})
	if err != nil || !reflect.DeepEqual(current[0].Palette, got[0].Palette) || current[0].Revision != got[0].Revision {
		t.Fatalf("resolve: %+v, %v", current, err)
	}
	old, err := c.resolve(map[string]any{"accountId": testAccount, "kitId": c.starter.ID, "revision": c.starter.Revision})
	if err != nil || len(old[0].Palette) != 0 || old[0].Revision != c.starter.Revision {
		t.Fatalf("the starter's revision: %+v, %v", old, err)
	}
	if _, err := c.setPalette(map[string]any{"accountId": testAccount, "kitId": c.starter.ID, "expectedRevision": c.starter.Revision, "colors": colors}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("stale palette: %v", err)
	}
	if _, err := c.resolve(map[string]any{"accountId": testAccount, "revision": c.starter.Revision}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("a revision without its kit: %v", err)
	}
}

// Editing, palette changes and deletion all keep the revision they replace.
func TestEveryChangeRecordsItsRevision(t *testing.T) {
	c, _, _ := newTestCatalog(t, testAccount)
	light, dark := starterModes()
	created, err := c.create(map[string]any{"accountId": testAccount, "name": "Ocean", "light": light, "dark": dark})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := c.update(map[string]any{"accountId": testAccount, "kitId": created[0].ID, "expectedRevision": created[0].Revision, "name": "Deep ocean", "light": light, "dark": dark})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := c.remove(map[string]any{"accountId": testAccount, "kitId": created[0].ID, "expectedRevision": updated[0].Revision})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []kit{created[0], updated[0], deleted[0]} {
		got, err := c.readRevision(want.ID, want.Revision)
		if err != nil || got.Name != want.Name || got.Status != want.Status {
			t.Fatalf("revision %s: %+v, %v", want.Revision, got, err)
		}
	}
	// A deleted kit is not current, but an output that used it can still read it.
	if _, err := c.resolve(map[string]any{"accountId": testAccount, "kitId": created[0].ID}); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("resolved a deleted kit: %v", err)
	}
	if got, err := c.resolve(map[string]any{"accountId": testAccount, "kitId": created[0].ID, "revision": updated[0].Revision}); err != nil || got[0].Name != "Deep ocean" {
		t.Fatalf("the deleted kit's last revision: %+v, %v", got, err)
	}
}

// Without the account's gate, or without file storage, nothing is written.
func TestUploadWritesNothingWithoutGateOrStorage(t *testing.T) {
	logo := svgDoc("0 0 10 10", `<path d="M0 0h1v1z"/>`)
	for _, tc := range []struct {
		name  string
		setup func(*catalog)
	}{
		{"gate lost", func(c *catalog) { c.hold = &testGate{err: errors.New("the gate was lost")} }},
		{"no gate", func(c *catalog) { c.hold = nil }},
		{"no file storage", func(c *catalog) { c.files = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rows, files := newTestCatalog(t, testAccount)
			tc.setup(c)
			args := uploadArgs("logo", logo, map[string]any{"accountId": testAccount, "kitId": c.starter.ID, "expectedRevision": c.starter.Revision, "description": "Mark"})
			if _, _, err := c.uploadAsset(args, mustParse(t, logo)); err == nil {
				t.Fatal("uploaded")
			}
			if len(files.keys()) != 0 || len(rows.written()) != 0 {
				t.Fatal("wrote without the gate or storage")
			}
		})
	}
}

// A revision row is written once. The guard refuses a second write under the
// same ID even from the Branding operation that holds its permit.
func TestRevisionsCannotBeRewritten(t *testing.T) {
	ctx := context.WithValue(auth.ContextWithInternalOrigin(t.Context()), permitKey{}, permit{mutation: "saveBrandKitVersion", id: "v"})
	again := &memql.GuardedWrite{Concept: versionConcept, Mutation: "saveBrandKitVersion", ID: "v", Prior: map[string]any{"revision": "R"}}
	if err := guardWrite(ctx, again); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("rewrote a revision: %v", err)
	}
	first := &memql.GuardedWrite{Concept: versionConcept, Mutation: "saveBrandKitVersion", ID: "v"}
	if err := guardWrite(ctx, first); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("a first write still needs the account's permission: %v", err)
	}
}
