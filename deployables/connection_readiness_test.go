package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestSandboxStoreMetadataReview(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const account = "v1:accounts:account:self"
	const user = "v1:identity:user:operator"
	const pkg = "v1:deployables:package:project"
	const full = "v1:deployables:site:web"
	const at = "2026-10-08T16:00:00Z"
	const candidate = "blob://sites/web/staged/"
	const domain = "testing.myshopify.com"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	ctx = auth.ContextWithSessionAccount(ctx, user, auth.SessionAccount{Account: "self", SetBy: auth.SessionAccountChosen})
	site := map[string]any{"id": full, "kind": "shopify_storefront", "packageId": pkg, "packageDeployableName": "shop", "status": "draft", "candidateRef": candidate, "accountId": account, "createdAt": at}
	source := map[string]any{"id": pkg, "ownerUserId": user, "accountId": account, "status": "active", "createdAt": at, "autoDeploy": false}
	item := map[string]any{"name": "shop", "kind": "shopify_storefront", "binding": map[string]any{"store": "excluded.myshopify.com"}, "testing": map[string]any{"binding": map[string]any{"store": domain}}}
	outcome := map[string]any{"name": "shop", "siteId": full, "candidateRef": candidate}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "accountId": account, "packageId": pkg, "createdAt": at, "status": "succeeded", "requestedBy": user, "automatic": false, "deployables": []any{outcome}, "report": map[string]any{"ok": true, "deployables": []any{item}}}
	var catalog []map[string]any
	grants := map[string]bool{partPrefix + "store": true, partPrefix + "preview": true, partPrefix + "deploy": true, "app:pipelines/repositories": true}
	r := inventoryReader{owner: true, preview: true, pipelineReader: true, canCreate: true, canRead: true, can: func(k string) bool { return grants[k] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "storeChoices":
			return catalog, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeployments":
			return []map[string]any{run}, nil
		case "storeById":
			for _, row := range catalog {
				if row["id"] == "v1:deployables:store:"+args["storeId"].(string) {
					return []map[string]any{row}, nil
				}
			}
			return nil, nil
		}
		t.Fatal(name)
		return nil, nil
	}}
	page := func() *operationPage {
		v, err := r.section(ctx, account, map[string]any{"siteId": "web", "section": "stores"})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "excluded") || strings.Contains(string(b), "blob://") {
			t.Fatal("private operand in review")
		}
		return v
	}
	v := page()
	cmd := v.changes["registerTestStore"]
	if cmd.name != "builtin shopifySandboxStoreEnsure" || len(cmd.fields) != 3 || cmd.fields["domain"] != domain || cmd.fields["siteId"] != full || cmd.fields["candidateRef"] != candidate {
		t.Fatal("missing or unsafe registration")
	}
	for _, test := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{run, "accountId", "other"}, {run, "status", "failed"}, {item, "kind", "static"}, {item, "testing", nil}, {site, "status", "archived"}, {site, "candidateRef", "blob://sites/other/staged/"}, {source, "autoDeploy", true}, {outcome, "name", "another"}, {outcome, "refusal", map[string]any{}},
	} {
		old := test.row[test.key]
		test.row[test.key] = test.value
		if page().changes["registerTestStore"].name != "" {
			t.Fatal("unsafe", test.key)
		}
		test.row[test.key] = old
	}
	for _, g := range []string{partPrefix + "preview", partPrefix + "deploy", "app:pipelines/repositories"} {
		if auth.PlacesDecide() {
			break // the permission for stores is all it takes there
		}
		grants[g] = false
		if page().changes["registerTestStore"].name != "" {
			t.Fatal("missing grant", g)
		}
		grants[g] = true
	}
	r.owner = false
	if page().changes["registerTestStore"].name != "" {
		t.Fatal("owner only")
	}
	r.owner = true
	// In its own organization whoever owns the instance registers it for a repository that somebody
	// else added and a build that somebody else began. In another account both have to be theirs.
	for in, theirs := range map[string]bool{"self": false, "client": true} {
		in := "v1:accounts:account:" + in
		for _, row := range []map[string]any{site, source, run} {
			row["accountId"] = in
		}
		session := auth.ContextWithSessionAccount(ctx, user, auth.SessionAccount{Account: strings.TrimPrefix(in, "v1:accounts:account:"), SetBy: auth.SessionAccountChosen})
		offered := func() bool {
			v, err := r.section(session, in, map[string]any{"siteId": "web", "section": "stores"})
			return err == nil && v.changes["registerTestStore"].name != ""
		}
		if !offered() {
			t.Errorf("not offered in %s", in)
		}
		for key, row := range map[string]map[string]any{"ownerUserId": source, "requestedBy": run} {
			row[key] = "v1:identity:user:somebody"
			if got := offered(); got == theirs {
				t.Errorf("in %s with the %s of somebody else: offered %v", in, key, got)
			}
			row[key] = user
		}
	}
	for _, row := range []map[string]any{site, source, run} {
		row["accountId"] = account
	}
	catalog = []map[string]any{
		{"id": "v1:deployables:store:first", "accountId": account, "domain": "repeated.myshopify.com", "createdAt": at},
		{"id": "v1:deployables:store:second", "accountId": account, "domain": "repeated.myshopify.com", "createdAt": at},
	}
	ambiguous := page()
	if len(ambiguous.changes) != 0 || len(ambiguous.Choices) != 0 || len(ambiguous.Records) != 0 {
		t.Fatal("duplicate domains must block even unrelated registration")
	}
	if _, err := ambiguous.apply(ctx, map[string]any{"operation": "registerTestStore", "revision": v.Revision}, nil); err == nil {
		t.Fatal("ambiguous catalog allowed a previous registration")
	}
	catalog = catalog[:1]
	if page().changes["registerTestStore"].name == "" {
		t.Fatal("an unrelated unambiguous store must not block registration")
	}
	catalog = []map[string]any{{"id": "v1:deployables:store:testing", "accountId": account, "domain": domain, "createdAt": at}}
	after := page()
	if after.changes["registerTestStore"].name != "" || after.Revision == v.Revision {
		t.Fatal("registration replay")
	}
	if _, err := after.apply(ctx, map[string]any{"operation": "registerTestStore", "revision": v.Revision}, nil); err == nil {
		t.Fatal("stale registration")
	}
	site["previewBinding"] = map[string]any{"storeId": "testing"}
	catalog[0]["apiVersion"] = "excluded"
	before := page()
	b, _ := json.Marshal(before.Facts)
	if !strings.Contains(string(b), "Private setup required") {
		t.Fatal("missing setup status")
	}
	catalog[0]["apiVersion"] = "2026-07"
	catalog[0]["storefrontTokenRef"] = "SHOPIFY_TESTING_STOREFRONT_TOKEN"
	ready := page()
	b, _ = json.Marshal(ready)
	if strings.Contains(string(b), "SHOPIFY_") || !strings.Contains(string(b), "Configured locally") || ready.Revision == before.Revision {
		t.Fatal("connection projection")
	}
	catalog[0]["createdAt"] = "2026-10-08T16:01:00Z"
	if page().Revision == ready.Revision {
		t.Fatal("store row change did not invalidate review")
	}
}

func TestDomainRecoveryProjection(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const a = "v1:accounts:account:self"
	const full = "v1:deployables:site:web"
	const stamp = "2026-10-08T16:00:00Z"
	site := map[string]any{"id": full, "accountId": a, "createdAt": stamp, "status": "live"}
	domain := map[string]any{"id": "v1:deployables:customDomain:test", "siteId": full, "accountId": a, "status": "issuing", "hostname": "shop.example.test", "failureReason": "issuance_failed", "failureDetail": "excluded", "token": "excluded", "createdAt": stamp, "lastCheckedAt": "2020-01-01T00:00:00Z"}
	manage := true
	r := inventoryReader{can: func(k string) bool { return manage && k == partPrefix+"domains" }, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
		if name == "siteById" {
			return []map[string]any{site}, nil
		}
		return []map[string]any{domain}, nil
	}}
	read := func() string {
		v, err := r.section(context.Background(), a, map[string]any{"siteId": "web", "section": "domains"})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "excluded") {
			t.Fatal("private diagnostics")
		}
		return string(b)
	}
	if got := read(); !strings.Contains(got, "Check the domain worker") || !strings.Contains(got, "retries automatically") {
		t.Fatal("missing recovery advice")
	}
	manage = false
	if got := read(); strings.Contains(got, "worker") || strings.Contains(got, "remove.test") {
		t.Fatal("manager information")
	}
	manage = true
	domain["status"] = "live"
	if strings.Contains(read(), "Check the domain worker") {
		t.Fatal("settled hostname should not require a worker heartbeat")
	}
}

func TestPrivatePreviewRecoveryAdvice(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": account, "kind": "shopify_storefront", "hostname": "web.apps.example", "status": "live", "candidateRef": "blob://sites/web/current/", "binding": map[string]any{"storeId": "private-store"}, "previewBinding": map[string]any{"storeId": "private-store"}}
	permissions := map[string]bool{partPrefix + "preview": true, partPrefix + "store": true}
	r := inventoryReader{preview: true, can: func(k string) bool { return permissions[k] }, read: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
		return []map[string]any{site}, nil
	}}
	visible := func() string {
		v, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "release"})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "private-store") {
			t.Fatal("store id disclosure")
		}
		return string(b)
	}
	if text := visible(); !strings.Contains(text, "15 minutes") || !strings.Contains(text, "same store") {
		t.Fatal("missing recovery guidance")
	}
	permissions[partPrefix+"store"] = false
	if strings.Contains(visible(), "same store") {
		t.Fatal("missing store grant")
	}
	r.preview = false
	if strings.Contains(visible(), "15 minutes") {
		t.Fatal("missing membership")
	}
}

func TestRegistrationRequiresSuccessfulProviderReceipt(t *testing.T) {
	fields := map[string]any{"domain": "sample.myshopify.com"}
	row := map[string]any{"reason": "ok", "shopDomain": "sample.myshopify.com", "storeId": "sample"}
	if !registeredSandboxStore(fields, []map[string]any{row}) {
		t.Fatal("valid result")
	}
	for k, v := range map[string]string{"reason": "store_not_connected", "shopDomain": "other.myshopify.com", "storeId": "other"} {
		old := row[k]
		row[k] = v
		if registeredSandboxStore(fields, []map[string]any{row}) {
			t.Fatal("accepted", k)
		}
		row[k] = old
	}
}
