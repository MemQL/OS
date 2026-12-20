package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGeneratedPromotionReview(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const siteID = "v1:deployables:site:shop"
	const pkg = "v1:deployables:package:web"
	const stamp = "2026-12-04T08:00:00Z"
	const current = "blob://sites/shop/old-version/"
	const staged = "blob://sites/shop/new-version/"
	site := map[string]any{
		"id": siteID, "accountId": account, "hostname": "shop.apps.example", "createdAt": stamp,
		"status": "live", "kind": "static", "packageId": pkg, "packageDeployableName": "web",
		"bundleRef": current, "candidateRef": staged,
	}
	domain := map[string]any{
		"id": "v1:deployables:customDomain:shop", "accountId": account, "siteId": siteID,
		"hostname": "shop.example.test", "status": "live", "createdAt": stamp, "token": "private-detail",
	}
	run := func(id, ref string) map[string]any {
		return map[string]any{
			"id": "v1:deployables:packageDeployment:" + id, "accountId": account, "packageId": pkg, "createdAt": stamp,
			"status": "succeeded", "deployables": []any{map[string]any{"name": "web", "siteId": siteID, "candidateRef": ref}},
			"buildLogTail": "private-detail",
		}
	}
	next, prior := run("next", staged), run("previous", current)
	store := map[string]any{"id": "v1:deployables:store:store", "accountId": account, "domain": "sample.myshopify.com", "isDevelopment": true, "storefrontTokenRef": "SHOPIFY_STORE_STOREFRONT_TOKEN", "createdAt": stamp}
	grants := map[string]bool{partPrefix + "publish": true}
	reads := 0
	r := inventoryReader{can: func(name string) bool { return grants[name] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "customDomainsForSite":
			if args["siteId"] != siteID {
				t.Fatal("wrong site")
			}
			reads++
			return []map[string]any{domain}, nil
		case "packageDeployments":
			if args["packageId"] != pkg {
				t.Fatal("wrong package")
			}
			reads++
			return []map[string]any{next, prior}, nil
		case "storeById":
			if !grants[partPrefix+"store"] || args["storeId"] != "store" {
				t.Fatal("store read without grant")
			}
			return []map[string]any{store}, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	view := func(allowed bool) (*operationPage, string) {
		t.Helper()
		p, err := r.section(context.Background(), account, map[string]any{"siteId": "shop", "section": "release"})
		if err != nil {
			t.Fatal(err)
		}
		_, ok := p.changes["promote"]
		if ok != allowed {
			t.Fatalf("wanted promote=%v, got facts %v", allowed, p.Facts)
		}
		data, _ := json.Marshal(p)
		for _, secret := range []string{"private-detail", "blob://", "v1:deployables:", "STOREFRONT_TOKEN"} {
			if strings.Contains(string(data), secret) {
				t.Fatal("private information in preflight")
			}
		}
		return p, string(data)
	}
	first, txt := view(true)
	var note string
	for _, record := range first.Records {
		if record.ID == "promote" {
			note = record.Note
		}
	}
	for _, detail := range []string{"shop.apps.example", "shop.example.test", "old-version", "new-version", "immediately", "sandbox", "stage", "Versions and builds"} {
		if !strings.Contains(note, detail) {
			t.Fatal("missing confirmation detail", detail)
		}
	}
	if !strings.Contains(txt, "Ready for review") || first.changes["promote"].fields["candidateRef"] != staged {
		t.Fatal("review did not identify the candidate")
	}
	for _, tc := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{site, "candidateRef", "blob://sites/shop/newer-version/"}, {site, "bundleRef", "blob://sites/shop/different-version/"},
		{domain, "hostname", "new.example.test"}, {domain, "status", "removed"}, {next, "createdAt", "2026-12-04T08:00:01Z"},
	} {
		old := tc.row[tc.key]
		tc.row[tc.key] = tc.value
		p, _ := view(true)
		if p.Revision == first.Revision {
			t.Fatal("approval must expire after change", tc.key)
		}
		if _, err := p.apply(context.Background(), map[string]any{"operation": "promote", "revision": first.Revision}, nil); err == nil {
			t.Fatal("accepted old approval")
		}
		tc.row[tc.key] = old
	}
	for _, tc := range []struct {
		row    map[string]any
		key    string
		value  any
		remedy string
	}{
		{site, "status", "archived", "archived"}, {site, "packageDeployableName", "", "package"}, {site, "candidateRef", "", "stage"},
		{site, "candidateRef", current, "already"}, {site, "candidateRef", "blob://sites/other/release/", "candidate"},
		{site, "hostname", "invalid.example.test", "hostname"}, {next, "status", "building", "Versions and builds"},
		{next, "status", "awaiting_confirm", "Versions and builds"}, {next, "accountId", "other", "verify"},
		{domain, "accountId", "other", "verify"}, {domain, "siteId", "other", "verify"},
	} {
		old := tc.row[tc.key]
		tc.row[tc.key] = tc.value
		_, txt := view(false)
		if !strings.Contains(txt, tc.remedy) {
			t.Fatal("missing reason", tc.key, tc.remedy)
		}
		if tc.value == "other" && tc.row["hostname"] != nil && strings.Contains(txt, "shop.example.test") {
			t.Fatal("cross-account disclosure")
		}
		tc.row[tc.key] = old
	}
	next["status"] = "failed"
	_, failed := view(true)
	if !strings.Contains(failed, "latest attempt failed") || !strings.Contains(failed, "Verify the candidate") {
		t.Fatal("unverified candidate after partial staging")
	}
	next["status"] = "succeeded"
	prior["status"] = "failed"
	changed, _ := view(true)
	if changed.Revision == first.Revision {
		t.Fatal("changing recovery evidence must invalidate review")
	}
	prior["status"] = "succeeded"
	site["status"] = "draft"
	site["bundleRef"] = ""
	_, txt = view(true)
	if !strings.Contains(txt, "Go live") || !strings.Contains(txt, "no previous") || strings.Contains(txt, "immediately") {
		t.Fatal("wrong draft or first publication advice")
	}
	site["status"] = "disabled"
	site["bundleRef"] = current
	prior["status"] = "failed"
	_, txt = view(true)
	if !strings.Contains(txt, "Go live") || !strings.Contains(txt, "verify a recovery") {
		t.Fatal("missing recovery caveat")
	}
	before := reads
	grants[partPrefix+"publish"] = false
	_, txt = view(false)
	if reads != before || !strings.Contains(txt, "publish access") {
		t.Fatal("missing grant")
	}
	grants[partPrefix+"publish"] = true
	site["kind"] = "shopify_storefront"
	site["binding"] = map[string]any{"storeId": "store"}
	_, txt = view(true)
	if strings.Contains(txt, "sample.myshopify.com") {
		t.Fatal("ungranted store name")
	}
	grants[partPrefix+"store"] = true
	_, txt = view(true)
	if !strings.Contains(txt, "Development store") || !strings.Contains(txt, "Store connections") {
		t.Fatal("missing development store warning")
	}
	store["accountId"] = "other"
	_, txt = view(false)
	if strings.Contains(txt, "sample.myshopify.com") {
		t.Fatal("cross-account store disclosure")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	view(false)
}
