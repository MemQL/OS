//go:build live

package live

import (
	"context"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/deployables/sites"
	"os"
	"testing"
	"time"
)

func TestCommerceLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "sales"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	dir := t.TempDir()
	t.Setenv("MEMQL_COMMERCE_DIR", dir)
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := sites.UploadBundle(ctx, files, "shop", map[string][]byte{"index.html": []byte("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	mut := func(name string, args map[string]any) { owner.mustRows(t, ctx, name, call(t, "mutation "+name, args)) }
	mut("createSite", map[string]any{"siteId": "shop", "hostname": "sales.example.test", "accountId": "self", "kind": "shopify_storefront", "bundleRef": ref, "status": "live"})
	mut("createStore", map[string]any{"storeId": "alpha", "domain": "sample.myshopify.com", "isDevelopment": true})
	mut("updateSiteStoreBinding", map[string]any{"siteId": "shop", "storeId": "alpha"})
	args := map[string]any{"accountId": "self", "siteId": "shop", "period": "week", "placement": "production"}
	const name = "commerceStatistics"
	read := func() map[string]any {
		rows := owner.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatal("report count")
		}
		return rows[0]
	}
	if r := read(); r["summary"] != nil || r["state"] != "unavailable" {
		t.Fatal("fabricated sales")
	}
	now := time.Now().UTC()
	if err := commerce.Publish(dir, commerce.Store{Account: "self", ID: "alpha", Binding: commerce.Binding{Domain: "sample.myshopify.com", Development: true}}, commerce.Dataset{Currency: "USD", Zone: "America/Denver", Since: now.AddDate(0, 0, -55), AsOf: now, Events: []commerce.Event{{At: now.Add(-time.Hour), Order: true, Total: 1535, Gross: 1535, Units: 1, Product: "Fixture"}}}); err != nil {
		t.Fatal(err)
	}
	if r := read(); r["state"] != "ready" || r["summary"] == nil || r["development"] != true {
		t.Fatalf("missing development report %v", r["state"])
	}
	reject := func(person *livePerson) {
		if _, err := person.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args)); err == nil {
			t.Fatal("unexpected sales access")
		}
	}
	reject(viewer)
	args["placement"] = "sandbox"
	reject(owner)
	args["placement"] = "production"
	args["accountId"] = "other"
	reject(owner)
	args["accountId"] = "self"
	args["siteId"] = "other"
	reject(owner)
}
