//go:build live

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/sdk/go/client"
)

// Exercise Branding with the same signed-in people who use Deployables.
// A kit is selected within the output's account, even for a cluster owner.
func verifyBrandKits(t *testing.T, ctx context.Context, owner, dev, admin *livePerson) {
	t.Helper()
	const (
		self  = "v1:accounts:account:self"
		other = "v1:accounts:account:brand-test"
	)
	one := func(p *livePerson, name string, args map[string]any) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d kits", name, len(rows))
		}
		for _, key := range []string{"kitId", "name", "revision"} {
			if value, _ := rows[0][key].(string); value == "" {
				t.Fatalf("%s omitted %s", name, key)
			}
		}
		return rows[0]
	}
	refused := func(p *livePerson, name, text string) string {
		t.Helper()
		_, err := p.queries.ExecuteNamed(ctx, name, text)
		var reply *client.QueryError
		if !errors.As(err, &reply) || !engineReference.MatchString(reply.Reference) || reply.Message != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("%s: expected safe refusal with a reference, got %v", name, err)
		}
		return reply.Code
	}
	reject := func(p *livePerson, name string, args map[string]any) string {
		t.Helper()
		return refused(p, name, call(t, "builtin "+name, args))
	}
	defaultFor := func(p *livePerson, account string) client.Row {
		t.Helper()
		row := one(p, "brandKitResolve", map[string]any{"accountId": account})
		if row["isDefault"] != true || row["status"] != "active" || row["light"] == nil || row["dark"] == nil {
			t.Fatal("missing active default with both modes")
		}
		return row
	}
	// The SDK returns short IDs on the wire. Exercise both input spellings.
	starter := defaultFor(owner, "self")
	shared := defaultFor(dev, self)
	if starter["accountId"] != "self" || shared["accountId"] != "self" || starter["kitId"] != shared["kitId"] || starter["revision"] != shared["revision"] {
		t.Fatalf("starter mismatched account=%q vs %q, same ID=%t, same revision=%t", starter["accountId"], shared["accountId"], starter["kitId"] == shared["kitId"], starter["revision"] == shared["revision"])
	}
	if code := reject(admin, "brandKitResolve", map[string]any{"accountId": self}); code != "PermissionDenied" {
		t.Fatalf("admin read returned %s", code)
	}
	light := map[string]any{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"}
	dark := map[string]any{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}
	create := map[string]any{"accountId": "self", "name": "Ocean", "light": light, "dark": dark}
	if code := reject(dev, "brandKitCreate", create); code != "PermissionDenied" {
		t.Fatalf("developer create returned %s", code)
	}
	bad := maps.Clone(create)
	bad["dark"] = light
	if code := reject(owner, "brandKitCreate", bad); code != "InvalidArgument" {
		t.Fatalf("invalid dark mode returned %s", code)
	}
	created := one(owner, "brandKitCreate", create)
	if created["accountId"] != "self" || created["isDefault"] != false || created["kitId"] == starter["kitId"] || !reflect.DeepEqual(created["light"], light) || !reflect.DeepEqual(created["dark"], dark) {
		t.Fatal("kit was not saved separately with both supplied modes")
	}
	id := created["kitId"].(string)
	update := maps.Clone(create)
	update["name"], update["kitId"], update["expectedRevision"] = "Deep ocean", id, created["revision"]
	updated := one(owner, "brandKitUpdate", update)
	if updated["revision"] == created["revision"] || updated["name"] != update["name"] || updated["kitId"] != id {
		t.Fatal("updating a kit did not advance its revision")
	}
	if chosen := one(dev, "brandKitResolve", map[string]any{"accountId": self, "kitId": id}); chosen["kitId"] != id || chosen["revision"] != updated["revision"] || chosen["isDefault"] != false {
		t.Fatal("explicit selection did not resolve the updated non-default kit")
	}
	update["name"] = "Obsolete edit"
	reject(owner, "brandKitUpdate", update)

	selectKit := map[string]any{"accountId": self, "kitId": id, "expectedDefaultId": starter["kitId"]}
	reject(dev, "brandKitSelectDefault", selectKit)
	if defaultFor(owner, self)["kitId"] != starter["kitId"] {
		t.Fatal("non-default edits or refused selection changed the default")
	}
	one(owner, "brandKitSelectDefault", selectKit)
	remove := map[string]any{"accountId": self, "kitId": id, "expectedRevision": updated["revision"]}
	reject(owner, "brandKitDelete", remove)
	refused(owner, "insert", fmt.Sprintf(`insert("v1:branding:brandKit", id=%s, payload={"name":"Bypass"})`, parser.QuoteString(id)))

	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": other, "name": "Secondary"}))
	list := func(account string) []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, "brandKitList", call(t, "builtin brandKitList", map[string]any{"accountId": account}))
	}
	second := defaultFor(owner, other)
	if rows := list(other); len(rows) != 1 || rows[0]["accountId"] != "brand-test" || rows[0]["kitId"] != second["kitId"] {
		t.Fatal("listing kits leaked a different account's rows")
	}
	if code := reject(dev, "brandKitResolve", map[string]any{"accountId": other}); code != "PermissionDenied" {
		t.Fatalf("nonmember read returned %s", code)
	}
	if second["accountId"] != "brand-test" || second["kitId"] == id || second["kitId"] == starter["kitId"] {
		t.Fatal("new account inherited another account's kit")
	}
	// Both accounts admit this owner. A valid revision from one still cannot
	// authorize an edit, a read, or a default selection in the other.
	foreign := maps.Clone(update)
	foreign["accountId"], foreign["expectedRevision"] = other, updated["revision"]
	reject(owner, "brandKitUpdate", foreign)
	reject(owner, "brandKitResolve", map[string]any{"accountId": other, "kitId": id})
	reject(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": id, "expectedDefaultId": second["kitId"]})
	if defaultFor(owner, other)["kitId"] != second["kitId"] {
		t.Fatal("another account's kit became the default")
	}
	// Customize the virtual starter. Its first edit persists the same ID.
	custom := maps.Clone(create)
	custom["accountId"], custom["kitId"], custom["expectedRevision"] = other, second["kitId"], second["revision"]
	saved := one(owner, "brandKitUpdate", custom)
	if got := defaultFor(owner, other); got["kitId"] != second["kitId"] || got["revision"] == second["revision"] || got["revision"] != saved["revision"] || got["name"] != custom["name"] || !reflect.DeepEqual(got["light"], light) || !reflect.DeepEqual(got["dark"], dark) {
		t.Fatal("customized starter did not persist in its account")
	}
	dropStarter := map[string]any{"accountId": other, "kitId": second["kitId"], "expectedRevision": saved["revision"]}
	reject(owner, "brandKitDelete", dropStarter)
	replacement := one(owner, "brandKitCreate", map[string]any{"accountId": other, "name": "Replacement", "light": light, "dark": dark})
	one(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": replacement["kitId"], "expectedDefaultId": second["kitId"]})
	reject(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": second["kitId"], "expectedDefaultId": second["kitId"]})
	one(owner, "brandKitDelete", dropStarter)
	reject(owner, "brandKitResolve", map[string]any{"accountId": other, "kitId": second["kitId"]})
	if rows := list(other); len(rows) != 1 || rows[0]["kitId"] != replacement["kitId"] || defaultFor(owner, other)["kitId"] != replacement["kitId"] {
		t.Fatal("deleting a customized starter resurrected it or lost its replacement")
	}
	if got := defaultFor(dev, self); got["kitId"] != id || got["name"] != updated["name"] || got["revision"] != updated["revision"] {
		t.Fatal("a refused write changed the selected kit")
	}
	one(owner, "brandKitSelectDefault", map[string]any{"accountId": self, "kitId": starter["kitId"], "expectedDefaultId": id})
	if deleted := one(owner, "brandKitDelete", remove); deleted["status"] != "archived" || deleted["kitId"] != id {
		t.Fatal("delete did not archive the selected row")
	}
	reject(owner, "brandKitResolve", map[string]any{"accountId": self, "kitId": id})
	if defaultFor(dev, self)["kitId"] != starter["kitId"] {
		t.Fatal("deletion changed the account default")
	}
	if rows := list(self); len(rows) != 1 || rows[0]["kitId"] != starter["kitId"] || rows[0]["isDefault"] != true {
		t.Fatal("listing kits after deletion must return the active starter alone")
	}
	// Push the default and archived starter beyond the first storage page.
	// The listing must still have every active kit exactly once.
	want := map[any]bool{replacement["kitId"]: true}
	for i := 0; i < 51; i++ {
		k := one(owner, "brandKitCreate", map[string]any{"accountId": other, "name": fmt.Sprintf("Edition %d", i), "light": light, "dark": dark})
		want[k["kitId"]] = false
	}
	for _, row := range list(other) {
		isDefault, ok := want[row["kitId"]]
		if !ok || row["accountId"] != "brand-test" || row["isDefault"] != isDefault {
			t.Fatal("duplicate, unexpected account or wrong default across pages")
		}
		delete(want, row["kitId"])
	}
	if len(want) != 0 {
		t.Fatalf("listing skipped %d kits across pages", len(want))
	}
	verifyOfferedKit(t, ctx, owner, dev, one, reject, create)
	verifyBrandKitRace(t, ctx, owner)
}

// Only who may change a kit offers it. Stored, an offered kit is found by
// the read PublicBrand makes, its account in offeredTo, until it is no
// longer offered or is archived.
func verifyOfferedKit(t *testing.T, ctx context.Context, owner, dev *livePerson, one func(*livePerson, string, map[string]any) client.Row, reject func(*livePerson, string, map[string]any) string, create map[string]any) {
	t.Helper()
	found := func() []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, "raw", fmt.Sprintf("concept==%s && offeredTo==%s", parser.QuoteString("v1:branding:brandKit"), parser.QuoteString("v1:accounts:account:self")))
	}
	offer := maps.Clone(create)
	offer["name"], offer["offered"] = "Lagoon", true
	if code := reject(dev, "brandKitCreate", offer); code != "PermissionDenied" {
		t.Fatalf("a developer offering a kit returned %s", code)
	}
	worn := one(owner, "brandKitCreate", offer)
	if _, leaked := worn["offeredTo"]; worn["offered"] != true || leaked {
		t.Fatalf("the offered kit answered offered=%v offeredTo leaked=%t", worn["offered"], leaked)
	}
	if rows := found(); len(rows) != 1 || rows[0]["name"] != "Lagoon" || rows[0]["offered"] != true {
		t.Fatalf("the offered kit as stored: %v", rows)
	}
	unmark := maps.Clone(offer)
	unmark["kitId"], unmark["expectedRevision"], unmark["offered"] = worn["kitId"], worn["revision"], false
	if code := reject(dev, "brandKitUpdate", unmark); code != "PermissionDenied" {
		t.Fatalf("a developer unmarking a kit returned %s", code)
	}
	if len(found()) != 1 {
		t.Fatal("a refused unmark changed the kit")
	}
	unmarked := one(owner, "brandKitUpdate", unmark)
	if unmarked["offered"] != false || len(found()) != 0 {
		t.Fatalf("an unmarked kit is still found as offered: %v", unmarked["offered"])
	}
	again := maps.Clone(unmark)
	again["expectedRevision"], again["offered"] = unmarked["revision"], true
	marked := one(owner, "brandKitUpdate", again)
	if marked["offered"] != true || len(found()) != 1 {
		t.Fatal("marking the kit again did not offer it")
	}
	one(owner, "brandKitDelete", map[string]any{"accountId": "self", "kitId": worn["kitId"], "expectedRevision": marked["revision"]})
	if len(found()) != 0 {
		t.Fatal("an archived kit is still found as offered")
	}
}

// A second stream lets the two requests race even if each stream serves
// its own calls in order.
func verifyBrandKitRace(t *testing.T, ctx context.Context, owner *livePerson) {
	t.Helper()
	peer := &livePerson{token: owner.token}
	peer.connect(t, ctx, os.Getenv("LIVE_API_STREAM"))
	run := func(name string, args map[string]any) client.Row {
		t.Helper()
		rows := owner.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d rows", name, len(rows))
		}
		return rows[0]
	}
	self := map[string]any{"accountId": "self"}
	starter := run("brandKitResolve", self)
	kit := run("brandKitCreate", map[string]any{"accountId": "self", "name": "Candidate", "light": starter["light"], "dark": starter["dark"]})
	selectKit := map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedDefaultId": starter["kitId"]}
	remove := map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": kit["revision"]}
	start := make(chan struct{})
	compete := func(p *livePerson, name string, args map[string]any) <-chan error {
		t.Helper()
		query := call(t, "builtin "+name, args)
		done := make(chan error, 1)
		go func() {
			<-start
			_, err := p.queries.ExecuteNamed(ctx, name, query)
			done <- err
		}()
		return done
	}
	selected := compete(owner, "brandKitSelectDefault", selectKit)
	deleted := compete(peer, "brandKitDelete", remove)
	close(start)
	selErr, delErr := <-selected, <-deleted
	if (selErr == nil) == (delErr == nil) {
		t.Fatalf("expected one winner, select=%v delete=%v", selErr, delErr)
	}
	want, loser := starter["kitId"], selErr
	if selErr == nil {
		want, loser = kit["kitId"], delErr
	}
	var refusal *client.QueryError
	if !errors.As(loser, &refusal) || !engineReference.MatchString(refusal.Reference) || (refusal.Code != "InvalidArgument" && refusal.Code != "PermissionDenied") {
		t.Fatalf("expected a typed refusal with a reference, got %v", loser)
	}
	if row := run("brandKitResolve", self); row["kitId"] != want || row["isDefault"] != true || row["status"] != "active" {
		t.Fatal("concurrent selection and deletion left the wrong active default")
	}
	if selErr == nil {
		run("brandKitSelectDefault", map[string]any{"accountId": "self", "kitId": starter["kitId"], "expectedDefaultId": kit["kitId"]})
		run("brandKitDelete", remove)
	}
	if rows := owner.mustRows(t, ctx, "brandKitList", call(t, "builtin brandKitList", self)); len(rows) != 1 || rows[0]["kitId"] != starter["kitId"] || rows[0]["isDefault"] != true {
		t.Fatal("the race candidate survived deletion or the starter was not restored")
	}
}

// Originals go through the same calls as kits. An unsafe or disguised file is
// refused, and an original comes back byte for byte from every revision that
// held it, from the instance's file store rather than from a row.
func verifyBrandAssets(t *testing.T, ctx context.Context, owner, dev, admin *livePerson) {
	t.Helper()
	store := os.Getenv("MEMQL_FILE_STORAGE_DIR")
	if store == "" {
		t.Fatal("run this through `make test-live`, which names the file store")
	}
	one := func(p *livePerson, name string, args map[string]any) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d rows", name, len(rows))
		}
		return rows[0]
	}
	refused := func(p *livePerson, name, text string) string {
		t.Helper()
		_, err := p.queries.ExecuteNamed(ctx, name, text)
		var reply *client.QueryError
		if !errors.As(err, &reply) || !engineReference.MatchString(reply.Reference) || reply.Message != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("%s: expected safe refusal with a reference, got %v", name, err)
		}
		return reply.Code
	}
	reject := func(p *livePerson, name string, args map[string]any) string {
		t.Helper()
		return refused(p, name, call(t, "builtin "+name, args))
	}
	original := func(row client.Row) []byte {
		t.Helper()
		data, err := base64.StdEncoding.DecodeString(client.RowString(row, "content"))
		if err != nil {
			t.Fatalf("unreadable original: %v", err)
		}
		return data
	}
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	kit := one(owner, "brandKitResolve", map[string]any{"accountId": "self"})
	upload := func(revision any, kind string, data []byte, extra map[string]any) map[string]any {
		args := map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": revision, "kind": kind, "content": base64.StdEncoding.EncodeToString(data)}
		maps.Copy(args, extra)
		return args
	}
	logo := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 40"><title>Example</title><path d="M0 0h120v40H0z" fill="#1F6F4A"/></svg>`)
	light := map[string]any{"mode": "light", "description": "Primary logo"}
	if code := reject(dev, "brandAssetUpload", upload(kit["revision"], "logo", logo, light)); code != "PermissionDenied" {
		t.Fatalf("developer upload returned %s", code)
	}
	for name, args := range map[string]map[string]any{
		"a script in a drawing": upload(kit["revision"], "logo", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><script>alert(1)</script></svg>`), light),
		"a page as an image":    upload(kit["revision"], "image", []byte("<!DOCTYPE html><html><body>Hello</body></html>"), map[string]any{"name": "Page", "description": "A page"}),
		"a drawing as a font":   upload(kit["revision"], "font", logo, map[string]any{"family": "Example Sans", "weight": 400, "style": "normal"}),
		"an undescribed logo":   upload(kit["revision"], "logo", logo, map[string]any{"mode": "light"}),
	} {
		if code := reject(owner, "brandAssetUpload", args); code != "InvalidArgument" {
			t.Fatalf("%s returned %s", name, code)
		}
	}

	first := one(owner, "brandAssetUpload", upload(kit["revision"], "logo", logo, light))
	id := client.RowString(first, "assetId")
	meta, _ := client.RowObject(first, "assets")[id].(map[string]any)
	if id == "" || first["kitId"] != kit["kitId"] || first["revision"] == kit["revision"] || first["content"] != nil || meta["sha256"] != digest(logo) ||
		meta["size"] != float64(len(logo)) || meta["mediaType"] != "image/svg+xml" || meta["width"] != float64(120) || meta["height"] != float64(40) {
		t.Fatalf("the upload recorded %v", meta)
	}
	stored := false
	_ = filepath.WalkDir(filepath.Join(store, "branding"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			data, _ := os.ReadFile(path)
			stored = stored || bytes.Equal(data, logo)
		}
		return nil
	})
	if !stored {
		t.Fatal("the original is not in the instance's file store under the app's prefix")
	}
	read := one(dev, "brandAssetRead", map[string]any{"accountId": "v1:accounts:account:self", "kitId": kit["kitId"], "assetId": id})
	if !bytes.Equal(original(read), logo) || read["sha256"] != digest(logo) || read["revision"] != first["revision"] || read["mediaType"] != "image/svg+xml" {
		t.Fatal("the original did not come back as uploaded")
	}
	if code := reject(admin, "brandAssetRead", map[string]any{"accountId": "self", "kitId": kit["kitId"], "assetId": id}); code != "PermissionDenied" {
		t.Fatalf("admin read returned %s", code)
	}
	// Another account of the same owner cannot reach this kit's originals.
	const other = "v1:accounts:account:brand-assets"
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": other, "name": "Assets"}))
	reject(owner, "brandAssetRead", map[string]any{"accountId": other, "kitId": kit["kitId"], "assetId": id})
	foreign := upload(first["revision"], "logo", logo, light)
	foreign["accountId"] = other
	reject(owner, "brandAssetUpload", foreign)

	// A replacement leaves the earlier original in its revision.
	raster := livePNG(t, 64, 32, png.DefaultCompression)
	second := one(owner, "brandAssetUpload", upload(first["revision"], "logo", raster, map[string]any{"mode": "light", "description": "Raster logo"}))
	reject(owner, "brandAssetUpload", upload(first["revision"], "logo", raster, light))
	if code := reject(dev, "brandAssetRead", map[string]any{"accountId": "self", "kitId": kit["kitId"], "assetId": id}); code != "InvalidArgument" {
		t.Fatalf("reading a replaced asset as current returned %s", code)
	}
	if old := one(dev, "brandAssetRead", map[string]any{"accountId": "self", "kitId": kit["kitId"], "assetId": id, "revision": first["revision"]}); !bytes.Equal(original(old), logo) {
		t.Fatal("the replaced original is gone from its revision")
	}

	// A font's weight crosses the wire as a number.
	ttf := liveFont(t)
	withFont := one(owner, "brandAssetUpload", upload(second["revision"], "font", ttf, map[string]any{"family": "Example Sans", "weight": 400, "style": "normal"}))
	fonts := 0
	for _, a := range client.RowObject(withFont, "assets") {
		if a, _ := a.(map[string]any); a["kind"] == "font" && a["weight"] == float64(400) && a["family"] == "Example Sans" && a["sha256"] == digest(ttf) {
			fonts++
		}
	}
	if fonts != 1 {
		t.Fatal("the font was not recorded with its family and weight")
	}

	// Named colors are part of the revision.
	colors := []any{map[string]any{"name": "Evergreen", "value": "#1F6F4A"}, map[string]any{"name": "Night", "value": "#0B1D2A"}}
	colored := one(owner, "brandKitSetPalette", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": withFont["revision"], "colors": colors})
	if got := client.RowObject(colored, "palette"); !reflect.DeepEqual(got["colors"], colors) || colored["revision"] == withFont["revision"] {
		t.Fatalf("the palette was recorded as %v", got)
	}
	if code := reject(owner, "brandKitSetPalette", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": colored["revision"], "colors": []any{"#1F6F4A"}}); code != "InvalidArgument" {
		t.Fatalf("an unnamed color returned %s", code)
	}

	// Removing an asset leaves it in the revisions that held it.
	secondID := client.RowString(second, "assetId")
	removed := one(owner, "brandAssetDelete", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": colored["revision"], "assetId": secondID})
	if _, ok := client.RowObject(removed, "assets")[secondID]; ok || len(client.RowObject(removed, "assets")) != 1 {
		t.Fatal("the removed asset is still current")
	}
	if old := one(dev, "brandAssetRead", map[string]any{"accountId": "self", "kitId": kit["kitId"], "assetId": secondID, "revision": colored["revision"]}); !bytes.Equal(original(old), raster) {
		t.Fatal("the removed original is gone from its revision")
	}
	before := one(dev, "brandKitResolve", map[string]any{"accountId": "self", "kitId": kit["kitId"], "revision": kit["revision"]})
	if before["revision"] != kit["revision"] || before["name"] != kit["name"] || len(client.RowObject(before, "assets")) != 0 || !reflect.DeepEqual(before["light"], kit["light"]) {
		t.Fatal("the kit as it was before its first upload is gone")
	}
	if current := one(dev, "brandKitResolve", map[string]any{"accountId": "self"}); current["revision"] != removed["revision"] || current["isDefault"] != true {
		t.Fatal("the account's default is not the kit's latest revision")
	}

	// An original at the size limit goes up in one call and comes back in
	// parts, each small enough for the client's default message size.
	large := livePNG(t, 2040, 2040, png.NoCompression)
	if len(large) > 16<<20 || len(large) < 16<<20-200_000 {
		t.Fatalf("the large original is %d bytes", len(large))
	}
	big := one(owner, "brandAssetUpload", upload(removed["revision"], "image", large, map[string]any{"name": "Large", "description": "An original at the size limit"}))
	var joined []byte
	for parts := 0; len(joined) < len(large); parts++ {
		args := map[string]any{"accountId": "self", "kitId": kit["kitId"], "assetId": big["assetId"]}
		if parts > 0 {
			args["offset"] = len(joined)
		}
		read := one(dev, "brandAssetRead", args)
		part := original(read)
		if parts > 8 || len(part) == 0 || len(part) > 2<<20 || read["offset"] != float64(len(joined)) || read["size"] != float64(len(large)) {
			t.Fatalf("part %d: %d bytes at %v of %v", parts, len(part), read["offset"], read["size"])
		}
		joined = append(joined, part...)
	}
	if !bytes.Equal(joined, large) {
		t.Fatal("the large original did not come back whole")
	}
	refused(owner, "insert", fmt.Sprintf(`insert("v1:branding:brandKitVersion", id=%s, payload={"name":"Bypass"})`, parser.QuoteString("v1:branding:brandKitVersion:bypass")))
}

func livePNG(t *testing.T, w, h int, level png.CompressionLevel) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: level}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// liveFont is a small TrueType font that ships with the image module's tests.
func liveFont(t *testing.T) []byte {
	t.Helper()
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "golang.org/x/image").Output()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "font", "testdata", "glyfTest.ttf"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The files made from a kit for each platform are listed with the kit's
// revision and read in parts. A change makes them anew where they depend on
// it, each stored once by its content, and the revision before keeps its own.
func verifyBrandOutputs(t *testing.T, ctx context.Context, owner, dev, admin *livePerson) {
	t.Helper()
	store := os.Getenv("MEMQL_FILE_STORAGE_DIR")
	if store == "" {
		t.Fatal("run this through `make test-live`, which names the file store")
	}
	one := func(p *livePerson, name string, args map[string]any) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d rows", name, len(rows))
		}
		return rows[0]
	}
	reject := func(p *livePerson, name string, args map[string]any) string {
		t.Helper()
		_, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		var reply *client.QueryError
		if !errors.As(err, &reply) || !engineReference.MatchString(reply.Reference) || reply.Message != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("%s: expected safe refusal with a reference, got %v", name, err)
		}
		return reply.Code
	}
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	list := func(p *livePerson, args map[string]any) (client.Row, map[string]map[string]any) {
		t.Helper()
		row := one(p, "brandOutputList", args)
		out := map[string]map[string]any{}
		for name, value := range client.RowObject(row, "outputs") {
			out[name], _ = value.(map[string]any)
		}
		return row, out
	}
	read := func(p *livePerson, kitID any, name string, revision any) []byte {
		t.Helper()
		var data []byte
		for parts := 0; ; parts++ {
			args := map[string]any{"accountId": "self", "kitId": kitID, "name": name}
			if revision != nil {
				args["revision"] = revision
			}
			if len(data) > 0 {
				args["offset"] = len(data)
			}
			row := one(p, "brandOutputRead", args)
			part, err := base64.StdEncoding.DecodeString(client.RowString(row, "content"))
			if err != nil || parts > 8 || len(part) == 0 || len(part) > 2<<20 || row["offset"] != float64(len(data)) || row["name"] != name {
				t.Fatalf("%s part %d: %d bytes at %v, %v", name, parts, len(part), row["offset"], err)
			}
			if data = append(data, part...); float64(len(data)) >= row["size"].(float64) {
				return data
			}
		}
	}

	kit := one(owner, "brandKitResolve", map[string]any{"accountId": "self"})
	if _, ok := kit["outputs"]; ok {
		t.Fatal("a kit answers with its outputs")
	}
	row, before := list(dev, map[string]any{"accountId": "self"})
	if row["kitId"] != kit["kitId"] || row["revision"] != kit["revision"] || len(before) != 48 {
		t.Fatalf("listed %d outputs of %v at %v", len(before), row["kitId"], row["revision"])
	}
	for name, o := range before {
		if o["sha256"] == nil && o["missing"] == nil {
			t.Fatalf("%s is neither made nor missing: %v", name, o)
		}
	}
	ico := read(dev, kit["kitId"], "web/favicon.ico", nil)
	if digest(ico) != before["web/favicon.ico"]["sha256"] || float64(len(ico)) != before["web/favicon.ico"]["size"] || ico[2] != 1 {
		t.Fatal("the icon file read back is not the one listed")
	}
	if code := reject(admin, "brandOutputList", map[string]any{"accountId": "self"}); code != "PermissionDenied" {
		t.Fatalf("admin list returned %s", code)
	}
	if code := reject(dev, "brandOutputRead", map[string]any{"accountId": "self", "kitId": kit["kitId"], "name": "web/nothing.png"}); code != "InvalidArgument" {
		t.Fatalf("an unknown output returned %s", code)
	}

	icon := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><circle cx="32" cy="32" r="28" fill="#1F6F4A"/></svg>`)
	changed := one(owner, "brandAssetUpload", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": kit["revision"], "kind": "icon", "content": base64.StdEncoding.EncodeToString(icon)})
	if _, ok := changed["outputs"]; ok {
		t.Fatal("an upload answers with the kit's outputs")
	}
	row, after := list(owner, map[string]any{"accountId": "self", "kitId": kit["kitId"]})
	if row["revision"] != changed["revision"] || after["web/favicon.svg"]["sha256"] != digest(icon) || after["ios/icon-1024.png"]["sha256"] == before["ios/icon-1024.png"]["sha256"] {
		t.Fatal("the outputs do not follow the uploaded icon")
	}
	if img, err := png.Decode(bytes.NewReader(read(owner, kit["kitId"], "ios/icon-1024.png", nil))); err != nil || img.Bounds() != image.Rect(0, 0, 1024, 1024) {
		t.Fatalf("the iOS icon: %v", err)
	}
	if _, pinned := list(dev, map[string]any{"accountId": "self", "kitId": kit["kitId"], "revision": kit["revision"]}); !reflect.DeepEqual(pinned, before) {
		t.Fatal("the revision before the upload lost its outputs")
	}
	if old := read(dev, kit["kitId"], "web/favicon.svg", kit["revision"]); digest(old) != before["web/favicon.svg"]["sha256"] {
		t.Fatal("the revision before the upload reads another file")
	}

	// An override replaces one output, and the icon file that holds it;
	// removing it brings back the output the kit makes.
	small := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for i := range small.Pix {
		small.Pix[i] = []byte{0xC0, 0x20, 0x20, 0xff}[i%4]
	}
	var hand bytes.Buffer
	if err := png.Encode(&hand, small); err != nil {
		t.Fatal(err)
	}
	if code := reject(owner, "brandAssetUpload", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": changed["revision"], "kind": "override", "name": "web/favicon-32.png", "content": base64.StdEncoding.EncodeToString(hand.Bytes())}); code != "InvalidArgument" {
		t.Fatalf("an override of another size returned %s", code)
	}
	overridden := one(owner, "brandAssetUpload", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": changed["revision"], "kind": "override", "name": "web/favicon-16.png", "content": base64.StdEncoding.EncodeToString(hand.Bytes())})
	_, withOverride := list(dev, map[string]any{"accountId": "self", "kitId": kit["kitId"]})
	if withOverride["web/favicon-16.png"]["override"] != overridden["assetId"] || withOverride["web/favicon.ico"]["sha256"] == after["web/favicon.ico"]["sha256"] {
		t.Fatal("the override did not replace its output and the icon file")
	}
	if img, err := png.Decode(bytes.NewReader(read(dev, kit["kitId"], "web/favicon-16.png", nil))); err != nil || color.NRGBAModel.Convert(img.At(8, 8)) != small.At(8, 8) {
		t.Fatalf("the overridden output is not the override: %v", err)
	}
	restored := one(owner, "brandAssetDelete", map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": overridden["revision"], "assetId": overridden["assetId"]})
	if _, back := list(dev, map[string]any{"accountId": "self", "kitId": kit["kitId"], "revision": restored["revision"]}); !reflect.DeepEqual(back, after) {
		t.Fatal("removing the override did not bring back the made outputs")
	}

	kept := map[string]bool{}
	_ = filepath.WalkDir(filepath.Join(store, "branding"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && filepath.Base(filepath.Dir(path)) == "outputs" {
			data, _ := os.ReadFile(path)
			kept[filepath.Base(path)] = digest(data) == filepath.Base(path)
		}
		return nil
	})
	for name, o := range after {
		if sha, made := o["sha256"].(string); made && !kept[sha] {
			t.Fatalf("%s is not stored under its digest", name)
		}
	}
}
