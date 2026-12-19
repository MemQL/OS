//go:build live

package live

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/deployables/sites"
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
	if _, err := owner.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args)); err == nil {
		t.Fatal("implicit owner sales")
	}
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	id, _ := me[0]["id"].(string)
	if id == "" {
		t.Fatal("missing signed-in id")
	}
	grant := fmt.Sprintf("%x", sha256.Sum256([]byte("self/"+strings.TrimPrefix(id, "v1:identity:user:"))))
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", grant)
	if r := read(); r["summary"] != nil || r["state"] != "unavailable" {
		t.Fatal("fabricated sales")
	}
	now := time.Now().UTC()
	if err := commerce.Publish(dir, commerce.Store{Account: "self", ID: "alpha", Binding: commerce.Binding{Domain: "sample.myshopify.com", Development: true}}, commerce.Dataset{References: true, Currency: "USD", Zone: "America/Denver", Since: now.AddDate(0, 0, -55), AsOf: now, Events: []commerce.Event{{At: now.Add(-time.Hour), Order: true, Total: 1535, Gross: 1535, Units: 1, Product: "Fixture", Buyer: "fixture-private", ProductID: "catalogue-private"}}}); err != nil {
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
	args["siteId"] = "shop"
	mut("updateSitePreviewBinding", map[string]any{"siteId": "shop", "storeId": "alpha"})
	checkPlacements := func(person *livePerson, expected string) {
		t.Helper()
		const op = "deployableDetails"
		rows := person.mustRows(t, ctx, op, call(t, "builtin "+op, map[string]any{"siteId": "shop", "accountId": "self"}))
		if len(rows) != 1 {
			t.Fatal("no site details")
		}
		got, err := json.Marshal(rows[0]["reportPlacements"])
		if err != nil || string(got) != expected {
			t.Fatal("unexpected store report entry points", string(got))
		}
	}
	checkPlacements(owner, `["production","sandbox"]`)
	// Existing site viewers can open details, but cannot request sales.
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": "viewer-one"}))
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	checkPlacements(viewer, "null")
	dev := enrol(t, ctx, identity, owner, "developer")
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": "developer-one"}))
	dev.signIn(t, ctx, identity, "member")
	dev.connect(t, ctx, api)
	current := func() map[string]any {
		result := read()
		encoded, err := json.Marshal(result)
		if err != nil || strings.Contains(string(encoded), "fixture-private") || strings.Contains(string(encoded), "catalogue-private") {
			t.Fatal("private references reached API")
		}
		return result["summary"].(map[string]any)["windows"].([]any)[0].(map[string]any)
	}
	w := current()
	if w["products"] != nil || w["buyers"] == nil {
		t.Fatal("missing buyer summary or leaked private index")
	}
	key := w["ranks"].(map[string]any)["products"].([]any)[0].(map[string]any)["key"]
	args["product"] = key
	if detail := current(); detail["product"] != "Fixture" || detail["buyers"] != nil || detail["products"] != nil {
		t.Fatal("wrong product projection")
	}
	reject(viewer)
	reject(dev)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	reject(owner)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", grant)
	args["product"] = "other"
	reject(owner)
	delete(args, "product")
	checkPlacements(dev, "null")
	reject(dev)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	checkPlacements(owner, "null")
	reject(owner)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", grant)
	checkPlacements(owner, `["production","sandbox"]`)
	for _, placement := range []string{"production", "sandbox"} {
		args["placement"] = placement
		for _, period := range []string{"day", "week", "month", "quarter", "twelve-months"} {
			args["period"] = period
			r := read()
			if r["state"] != "ready" || r["shared"] != true || r["placement"] != placement {
				t.Fatal("shared store missing", period)
			}
			reject(viewer)
		}
	}
	mut("createStore", map[string]any{"storeId": "beta", "domain": "another.myshopify.com", "isDevelopment": true})
	mut("updateSitePreviewBinding", map[string]any{"siteId": "shop", "storeId": "beta"})
	if r := read(); r["state"] != "unavailable" || r["summary"] != nil || r["shared"] != false {
		t.Fatal("previous store readings exposed after rebinding")
	}
	args["placement"] = "production"
	if r := read(); r["state"] != "ready" || r["shared"] != false {
		t.Fatal("production binding changed")
	}
}
