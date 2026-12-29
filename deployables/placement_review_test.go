package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestGeneratedPackagePlacements(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:project"
	const when = "2026-09-19T17:06:00Z"
	source := map[string]any{"id": pkg, "accountId": account, "createdAt": when}
	makeSite := func(name string) map[string]any {
		return map[string]any{"id": "v1:deployables:site:" + name, "accountId": account, "hostname": name + ".apps.example", "packageId": pkg, "packageDeployableName": name, "kind": "static", "status": "live", "createdAt": when, "settings": map[string]any{"private": "excluded"}}
	}
	web, docs := makeSite("web"), makeSite("docs")
	siblings := []map[string]any{web, docs}
	spec := func(name string) any {
		return map[string]any{"name": name, "kind": "static", "output": "dist", "command": "excluded"}
	}
	report := map[string]any{"ok": true, "deployables": []any{spec("web"), spec("docs")}}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "createdAt": when, "packageId": pkg, "accountId": account, "status": "awaiting_confirm", "report": report, "sourceVersion": "abc"}
	preview, deploy := true, true
	reads := 0
	r := inventoryReader{can: func(c string) bool { return deploy && c == partPrefix+"deploy" || preview && c == partPrefix+"preview" }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{web}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		case "sitesForPackage":
			reads++
			if args["packageId"] != pkg {
				t.Fatal("wrong package")
			}
			return siblings, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	page := func() *operationPage {
		v, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "history", "selection": "run"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	show := func(v *operationPage) string { raw, _ := json.Marshal(v); return string(raw) }
	first := page()
	cmd, ok := first.changes["build"]
	if !ok || !strings.Contains(show(first), "docs.apps.example") || strings.Contains(show(first), "excluded") {
		t.Fatal("incomplete placement review")
	}
	places, ok := cmd.fields["placements"].(map[string]any)
	if !ok || len(places) != 2 || cmd.name != "builtin packageDeploy" || cmd.fields["confirm"] != true {
		t.Fatal("missing fixed plan")
	}
	if _, err := parser.RenderCall(cmd.name, cmd.fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web", "docs"} {
		p := places[name].(map[string]any)
		if p["hostname"] != name+".apps.example" || p["target"] != "candidate" || p["accountId"] != account || p["reviewedSite"] != "v1:deployables:site:"+name+"@"+when || len(p) != 4 {
			t.Fatal("unbounded placement")
		}
	}
	docs["createdAt"] = "2026-09-19T17:09:00Z"
	next := page()
	if next.Revision == first.Revision {
		t.Fatal("sibling revision did not invalidate the review")
	}
	if _, err := next.apply(context.Background(), map[string]any{"operation": "build", "revision": first.Revision}, nil); err == nil {
		t.Fatal("stale review")
	}
	denied := func() {
		v := page()
		if _, ok := v.changes["build"]; ok || strings.Contains(show(v), "docs.apps.example") {
			t.Fatal("partial or unverified plan")
		}
	}
	for key, bad := range map[string]any{"accountId": "elsewhere", "packageId": "another", "status": "archived", "kind": "spa", "id": web["id"], "hostname": "public.example", "createdAt": ""} {
		saved := docs[key]
		docs[key] = bad
		denied()
		docs[key] = saved
	}
	siblings = siblings[:1]
	denied()
	siblings = append(siblings, docs)
	report["deployables"] = []any{spec("web"), spec("docs"), spec("docs")}
	denied()
	report["deployables"] = []any{spec("web"), spec("docs")}
	report["ok"] = false
	denied()
	report["ok"] = true
	run["automatic"] = true
	denied()
	run["automatic"] = false
	report["sourceVersion"] = "different"
	denied()
	report["sourceVersion"] = run["sourceVersion"]
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	denied()
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	before := reads
	preview = false
	denied()
	preview = true
	deploy = false
	denied()
	if reads != before {
		t.Fatal("ungranted placement inventory read")
	}
}

func TestGeneratedStageDoesNotChangeStores(t *testing.T) {
	discoverytest.BothWays(t, testGeneratedStageDoesNotChangeStores)
}

func testGeneratedStageDoesNotChangeStores(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const acct = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	const when = "2026-10-08T16:00:00Z"
	site := map[string]any{"id": "v1:deployables:site:shop", "packageId": pkg, "accountId": acct, "kind": "shopify_storefront", "packageDeployableName": "shop", "createdAt": when, "hostname": "shop.apps.example", "status": "live", "previewBinding": map[string]any{"storeId": "current"}}
	docs := map[string]any{"id": "v1:deployables:site:docs", "packageId": pkg, "accountId": acct, "kind": "static", "packageDeployableName": "docs", "createdAt": when, "hostname": "docs.apps.example", "status": "live"}
	binding := map[string]any{"store": "new.myshopify.com"}
	store := map[string]any{"accountId": acct, "id": "v1:deployables:store:current", "domain": "current.myshopify.com", "storefrontTokenRef": "excluded"}
	plan := map[string]any{"name": "shop", "kind": "shopify_storefront", "testing": map[string]any{"binding": binding}}
	var items []any
	granted := true
	r := inventoryReader{can: func(c string) bool {
		return c == partPrefix+"preview" || c == partPrefix+"deploy" || granted && c == partPrefix+"store"
	}, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{{"id": pkg, "accountId": acct, "createdAt": when}}, nil
		case "packageDeploymentById":
			return []map[string]any{{"id": "v1:deployables:packageDeployment:next", "accountId": acct, "packageId": pkg, "createdAt": when, "status": "awaiting_confirm", "sourceVersion": "abc", "report": map[string]any{"ok": true, "deployables": items}}}, nil
		case "sitesForPackage":
			return []map[string]any{site, docs}, nil
		case "storeById":
			if !granted && discovery.NeedsDataRight() || args["storeId"] != "current" {
				t.Fatal("unexpected store lookup")
			}
			return []map[string]any{store}, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	check := func(allow bool) {
		t.Helper()
		v, err := r.section(context.Background(), acct, map[string]any{"siteId": "shop", "section": "history", "selection": "next"})
		if err != nil {
			t.Fatal(err)
		}
		_, ok := v.changes["build"]
		if ok != allow {
			t.Fatalf("wrong build action for %d sites, wanted %v", len(items), allow)
		}
		data, _ := json.Marshal(v)
		if strings.Contains(string(data), "excluded") || strings.Contains(string(data), "new.myshopify.com") || (!allow && !strings.Contains(string(data), "Store connections")) {
			t.Fatal("unsafe or missing store guidance")
		}
	}
	for _, many := range []bool{false, true} {
		items = []any{plan}
		if many {
			items = append(items, map[string]any{"kind": "static", "name": "docs"})
		}
		binding["store"] = "new.myshopify.com"
		check(false)
		binding["store"] = store["domain"]
		check(true)
		store["accountId"] = "other"
		check(false)
		store["accountId"] = acct
		granted = false
		check(!discovery.NeedsDataRight()) // the store stays, which takes no permission where places decide
		granted = true
		delete(site, "previewBinding")
		check(false)
		site["previewBinding"] = map[string]any{"storeId": "current"}
	}
}
