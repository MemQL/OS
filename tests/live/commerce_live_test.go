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

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/deployables/sites"
)

func TestCommerceLive(t *testing.T) { eachWay(t, testCommerceLive) }

func testCommerceLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_FLEET", "")
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "sales"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	dir := t.TempDir()
	t.Setenv("MEMQL_COMMERCE_DIR", dir)
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	if strings.Contains(discoveryRead(t, ctx, owner, "myApps", nil), `"id":"fleet"`) {
		t.Error("registered but disabled app offered")
	}
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "fleet"})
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
	for _, id := range []string{"shop", "missing"} {
		result := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "deployables", "recordId": id})
		if strings.Contains(result, "deployableDetails.read") != (id == "shop") {
			t.Errorf("incorrect site discovery for %s", id)
		}
	}
	section := map[string]any{"app": "deployables", "recordId": "shop", "section": "release"}
	release := discoveryRead(t, ctx, owner, "appForMe", section)
	if !strings.Contains(release, "deployableChange.pause") || strings.Contains(release, "deployableChange.resume") || !strings.Contains(release, "revision") {
		t.Error("missing fenced release alternatives")
	}
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "deployables", "section": "release"})
	args := map[string]any{"accountId": "self", "siteId": "shop", "period": "week", "placement": "production"}
	const name = "commerceStatistics"
	read := func() map[string]any {
		rows := owner.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatal("report count")
		}
		return rows[0]
	}
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	id, _ := me[0]["id"].(string)
	if id == "" {
		t.Fatal("missing signed-in id")
	}
	// Whoever owns the instance is never on the list, and reads the sales all along.
	reader := func(person string) string {
		return fmt.Sprintf("%x", sha256.Sum256([]byte("self/"+memql.BareShortId(person))))
	}
	// A list says who else reads them. Where places decide it is ticked.
	reads := func(id string, also ...string) {
		t.Helper()
		if auth.PlacesDecide() {
			mayToo(t, ctx, owner, id, append(also, "commerce/sales")...)
		} else {
			t.Setenv("MEMQL_COMMERCE_READERS_SHA256", reader(id))
		}
	}
	readsNoMore := func(id string, also ...string) {
		t.Helper()
		if auth.PlacesDecide() {
			mayToo(t, ctx, owner, id, also...)
		} else {
			t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
		}
	}
	checkWorkflows(t, ctx, owner, fm{"app": "deployables"}, "deployables.registration")
	if a := discoveryRead(t, ctx, owner, "appForMe", fm{"app": "deployables"}); strings.Contains(a, "deployableSource") || strings.Contains(a, "connection") || strings.Contains(a, "repoUrl") {
		t.Error("source credentials or command in discovery")
	}
	overview := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "commerce"})
	if !strings.Contains(overview, `"placements":["production","sandbox"]`) || strings.Contains(overview, "commerceStatistics") {
		t.Error("missing placement selector or premature report")
	}
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "commerce", "recordId": "shop", "placement": "invalid"})
	discoverySales := func(placement string) bool {
		t.Helper()
		return strings.Contains(discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "commerce", "recordId": "shop", "placement": placement}), "commerceStatistics")
	}
	if !discoverySales("production") || discoverySales("sandbox") {
		t.Fatal("discovery ignored placement binding")
	}
	for op, expect := range map[string]string{"deployableInventory.list": "[visitors visits views]", "commerceStatistics.report": "[day week month quarter twelve-months]"} {
		target := fm{"app": "deployables"}
		field := "metric"
		if op == "commerceStatistics.report" {
			target = fm{"app": "commerce", "recordId": "shop", "placement": "production"}
			field = "period"
		}
		task := discovered(t, ctx, owner, target)[op]
		found := false
		for _, input := range task.Inputs {
			if input.Name == field && fmt.Sprint(input.Choices) == expect {
				found = true
			}
			if input.Name == "product" && (input.Source != "previous" || input.Required) {
				t.Error("product must come from this report")
			}
		}
		if !found {
			t.Error("wrong choices", op)
		}
		f, ok := node.Engine().Functions().Lookup(task.Operation)
		if !ok || task.Effect != f.Description || task.Effect == "" {
			t.Error("did not use the installed description", op)
		}
	}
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
	stores := fm{"siteId": "shop", "accountId": "self", "section": "stores"}
	// Where places decide the settings per store go by a call of their own, and nobody needs this one.
	perStore := "deployables.storeOverrides"
	if auth.PlacesDecide() {
		perStore = "!" + perStore
	}
	storeView := owner.mustRows(t, ctx, "deployableSection", call(t, "builtin deployableSection", stores))[0]
	checkProjection(t, ctx, owner, stores, storeView["revision"], "bind", "bindTest")
	checkWorkflows(t, ctx, owner, fm{"app": "deployables", "recordId": "shop"}, "deployables.storeSetup", perStore, "!deployables.preview")
	t.Setenv("MEMQL_GENERATED_CHANGES", "off")
	checkWorkflows(t, ctx, owner, fm{"app": "deployables"}, "!deployables.registration")
	if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", fm{"app": "deployables", "recordId": "shop", "section": "stores"}), "deployableChange.") {
		t.Fatal("disabled changes offered")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	// Existing site viewers can open details, but cannot request sales.
	joins(t, ctx, owner, "viewer-one", "deployables/see")
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	checkPlacements(viewer, "null")
	checkWorkflows(t, ctx, viewer, fm{"app": "deployables"}, "!deployables.registration")
	// A matching business reader alone cannot bypass the operational grant.
	viewerID := viewer.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", reader(viewerID))
	reject(viewer)
	checkPlacements(viewer, "null")
	discoveryDenied(t, ctx, viewer, "appForMe", fm{"app": "commerce"})
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	viewerSite := discoveryRead(t, ctx, viewer, "appForMe", map[string]any{"app": "deployables", "recordId": "shop"})
	if !strings.Contains(viewerSite, "deployableHealth") || !strings.Contains(viewerSite, "visitors") || !auth.PlacesDecide() && (strings.Contains(viewerSite, `"requests"`) || strings.Contains(viewerSite, "history-")) {
		t.Error("viewer reporting options incorrect")
	}
	if !strings.Contains(viewerSite, "deployableSection") || strings.Contains(viewerSite, "deployableChange") {
		t.Error("invalid viewer sections")
	}
	if !strings.Contains(viewerSite, "deployableDetails.read") {
		t.Error("viewer can execute details but discovery omitted the read")
	}
	if strings.Contains(viewerSite, "commerceStatistics") {
		t.Error("site read implied sales")
	}
	dev := enrol(t, ctx, identity, owner, "developer")
	joins(t, ctx, owner, "developer-one")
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
	reads("developer-one")
	if r := dev.mustRows(t, ctx, name, call(t, "builtin "+name, args)); len(r) != 1 || r[0]["state"] != "ready" {
		t.Fatal("a developer on the list is refused")
	}
	reject(viewer)
	readsNoMore("developer-one")
	args["product"] = "other"
	reject(owner)
	delete(args, "product")
	checkPlacements(dev, "null")
	if !strings.Contains(discoveryRead(t, ctx, dev, "appDiscoveryGaps", nil), "storefront only") {
		t.Error("developer report unavailable")
	}
	discoveryDenied(t, ctx, dev, "appForMe", map[string]any{"app": "commerce"})
	discoveryDenied(t, ctx, viewer, "appForMe", map[string]any{"app": "commerce"})
	if !discoverySales("sandbox") {
		t.Fatal("new binding missing from discovery")
	}
	reads("developer-one")
	checkPlacements(dev, `["production","sandbox"]`)
	readsNoMore("developer-one")
	checkPlacements(dev, "null")
	discoveryDenied(t, ctx, dev, "appForMe", map[string]any{"app": "commerce", "recordId": "shop", "placement": "production"})
	reject(dev)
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
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "self/alpha/sample.myshopify.com")
	if discoverySales("sandbox") || !discoverySales("production") {
		t.Fatal("pin ignored by discovery")
	}
	args["placement"] = "sandbox"
	reject(owner)
	checkPlacements(owner, `["production"]`)
	args["placement"] = "production"
	if r := read(); r["state"] != "ready" || r["shared"] != false {
		t.Fatal("production binding changed")
	}

	if auth.PlacesDecide() {
		// A member reads the sales while it is ticked for them.
		reads("viewer-one", "deployables/see")
		if r := viewer.mustRows(t, ctx, name, call(t, "builtin "+name, args)); len(r) != 1 || r[0]["state"] != "ready" {
			t.Fatal("a member with the permission is refused")
		}
		checkPlacements(viewer, `["production"]`)
		readsNoMore("viewer-one", "deployables/see")
		reject(viewer)
		checkPlacements(viewer, "null")
		return
	}

	// A separate Organization Owner may report without control of the instance.
	// They do not inherit the independent reader grant. The Instance Owner needs none.
	// Membership and the reader list alone were insufficient above. Supply
	// the app permission explicitly before separating the roles.
	salesGrant := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "user", "subjectId": "viewer-one", "verb": "execute", "resourceType": "app:deployables/sales", "effect": "allow"}))[0]
	if salesGrant["ok"] != true {
		t.Fatal("grant refused")
	}
	// Recheck the operational grant independently of the reader list.
	viewer.signIn(t, ctx, identity, "granted")
	viewer.connect(t, ctx, api)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", reader(viewerID))
	if !strings.Contains(discoveryRead(t, ctx, viewer, "myApps", nil), `"id":"commerce"`) {
		t.Error("missing app after both grants")
	}
	if rows := viewer.mustRows(t, ctx, "storeById", call(t, "query storeById", fm{"storeId": "v1:deployables:store:alpha"})); len(rows) != 0 {
		t.Fatal("sales grant disclosed a private store")
	}
	reject(viewer)
	checkPlacements(viewer, "null")
	if strings.Contains(discoveryRead(t, ctx, viewer, "appForMe", fm{"app": "commerce", "recordId": "shop", "placement": "production"}), name) {
		t.Error("offered report for an unreadable store")
	}
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	actor := memql.BareShortId(id)
	if err := node.Engine().StartOwnership(ctx, actor, ""); err != nil {
		t.Fatal(err)
	}
	owner.signIn(t, ctx, identity, "separate")
	owner.connect(t, ctx, api)
	stillReads := func() {
		t.Helper()
		if read()["state"] != "ready" || !discoverySales("production") {
			t.Fatal("the Instance Owner lost the sales")
		}
	}
	stillReads()
	recipient := "developer-one"
	proof := strings.Repeat("a", 64)
	for _, r := range []memql.OwnershipRequest{
		{Action: "invite", Scope: "organization", Actor: actor, Email: "developer@example.test", Subject: recipient, Digest: proof},
		{Action: "accept", Scope: "organization", Actor: recipient, Digest: proof},
	} {
		if _, err := node.Engine().Ownership(ctx, r); err != nil {
			t.Fatal(r.Action, err)
		}
	}
	dev.signIn(t, ctx, identity, "organization")
	dev.connect(t, ctx, api)
	reject(dev)
	discoveryDenied(t, ctx, dev, "appForMe", fm{"app": "commerce"})
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", reader(recipient))
	checkPlacements(dev, `["production"]`)
	if !strings.Contains(discoveryRead(t, ctx, dev, "appForMe", fm{"app": "commerce", "recordId": "shop", "placement": "production"}), name) {
		t.Error("organization reader cannot discover authorized report")
	}
	if r := dev.mustRows(t, ctx, name, call(t, "builtin "+name, args)); len(r) != 1 || r[0]["state"] != "ready" {
		t.Fatal("organization reader denied")
	}
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	reject(dev)
	checkPlacements(dev, "null")
	stillReads()
}
