package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestReadOnlyInventory(t *testing.T) {
	ctx := context.Background()
	const account = "v1:accounts:account:self"
	rows := []map[string]any{}
	for i := 0; i < 51; i++ {
		rows = append(rows, map[string]any{"accountId": account, "id": fmt.Sprintf("v1:deployables:site:s%d", i), "hostname": fmt.Sprintf("site%02d.example.test", i), "settings": "private", "status": "live"})
	}
	p := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "sitesInAccount":
			return rows, nil
		case "siteById":
			return rows[:1], nil
		case "customDomainsForSite":
			return []map[string]any{{"accountId": "self", "siteId": args["siteId"], "hostname": "shop.example.test", "status": "live"}, {"accountId": "other", "siteId": args["siteId"], "hostname": "other.example.test", "status": "live"}}, nil
		}
		t.Fatalf("unexpected read %s", name)
		return nil, nil
	}}
	page, err := p.list(ctx, account, "")
	if err != nil || len(page.Records) != 50 || page.Next != "site49.example.test" {
		t.Fatalf("inventory %v %v", page, err)
	}
	data, _ := json.Marshal(page)
	if strings.Contains(string(data), "private") {
		t.Fatal("settings in result")
	}
	rows[0]["bundleRef"] = "blob://sites/s0/release/"
	details, err := p.one(ctx, account, "s0", "")
	if err != nil || details["production"] != "release" || details["domains"] != "shop.example.test" {
		t.Fatalf("%v %v", details, err)
	}
	if _, err := p.one(ctx, account, "s1", ""); err == nil {
		t.Fatal("wrong record")
	}
	rows[0]["accountId"] = "v1:accounts:account:other"
	if _, err := p.list(ctx, account, ""); err == nil {
		t.Fatal("other account")
	}
	if _, err := p.one(ctx, account, "s0", "requests"); err == nil {
		t.Fatal("other account statistics")
	}
}

func TestStoreViewRequiresSameAccountAndNoSecretReferences(t *testing.T) {
	const account = "v1:accounts:account:self"
	owner := "self"
	r := inventoryReader{can: func(s string) bool { return s == partPrefix+"store" }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		if name == "siteById" {
			return []map[string]any{{"id": "v1:deployables:site:web", "accountId": account, "binding": map[string]any{"storeId": "store"}}}, nil
		}
		return []map[string]any{{"id": "v1:deployables:store:store", "accountId": owner, "domain": "store.example", "storefrontTokenRef": "excluded"}}, nil
	}}
	args := map[string]any{"section": "stores", "siteId": "web"}
	v, err := r.section(context.Background(), account, args)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	if strings.Contains(string(data), "excluded") || !strings.Contains(string(data), "store.example") {
		t.Fatal("wrong projection")
	}
	owner = "other"
	if _, err := r.section(context.Background(), account, args); err == nil {
		t.Fatal("other account")
	}
}

func TestDomainActionsAndHistoryPages(t *testing.T) {
	const a = "v1:accounts:account:self"
	const site = "v1:deployables:site:one"
	const pkg = "v1:deployables:package:example"
	const stamp = "2026-11-21T00:00:00Z"
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	row := map[string]any{"accountId": a, "id": site, "packageId": pkg, "createdAt": stamp, "status": "live"}
	d := map[string]any{"accountId": a, "id": "v1:deployables:customDomain:abc", "siteId": site, "hostname": "public.example.test", "status": "live", "createdAt": stamp}
	r := inventoryReader{read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{row}, nil
		case "packageById":
			return []map[string]any{{"accountId": a, "id": pkg, "createdAt": stamp}}, nil
		case "customDomainsForSite":
			return []map[string]any{d}, nil
		}
		return nil, inventoryDenied
	}}
	args := map[string]any{"siteId": "one", "section": "domains"}
	ctx := context.Background()
	v, err := r.section(ctx, a, args)
	if err != nil || len(v.Records) != 0 {
		t.Fatal("unexpected grant")
	}
	r.can = func(s string) bool { return s == partPrefix+"domains" }
	v, err = r.section(ctx, a, args)
	if err != nil || len(v.Records) != 2 {
		t.Fatal("missing domain actions")
	}
	d["accountId"] = "other"
	if _, err = r.section(ctx, a, args); err == nil {
		t.Fatal("other domain")
	}
	args["section"] = "history"
	args["after"] = "last"
	r.history = func(ctx context.Context, id, after string) ([]map[string]any, string, error) {
		if after != "last" || id != pkg {
			t.Fatal("cursor")
		}
		return []map[string]any{{"accountId": a, "id": "v1:deployables:packageDeployment:older", "packageId": id}}, "older", nil
	}
	v, err = r.section(ctx, a, args)
	if err != nil || v.Next != "older" || len(v.Records) != 1 {
		t.Fatal("missing page")
	}
}

func TestBuildDiagnostics(t *testing.T) {
	const account = "v1:accounts:account:demo"
	const pkg = "v1:deployables:package:project"
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "packageId": pkg, "accountId": account, "status": "failed", "error": map[string]any{"code": "deployment_failed", "scope": "publish", "message": "excluded"}, "buildLogTail": "excluded\nexcluded", "startedAt": "2026-01-01T00:00:00Z", "finishedAt": "2026-01-01T00:00:25Z", "report": map[string]any{"ok": true, "deployables": []any{map[string]any{"name": "web", "kind": "static", "command": "excluded", "buildPlan": "excluded", "output": "dist"}}}}
	r := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{{"id": "v1:deployables:site:web", "accountId": account, "packageId": pkg, "packageDeployableName": "web", "kind": "static"}}, nil
		case "packageById":
			return []map[string]any{{"id": pkg, "accountId": account}}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		}
		return nil, inventoryDenied
	}}
	for _, grant := range []bool{false, true} {
		r.can = func(s string) bool { return grant && s == partPrefix+"deploy" }
		latest, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "buildSettings"})
		if !grant && err == nil {
			t.Fatal("ungranted latest plan")
		}
		if grant {
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(latest)
			if strings.Contains(string(raw), "excluded") || !strings.Contains(string(raw), "dist") || len(latest.Records) > 0 {
				t.Fatal("expected read-only current plan")
			}
		}
		v, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "history", "selection": "run"})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(v)
		if strings.Contains(string(data), "excluded") || !strings.Contains(string(data), "25s") || strings.Contains(string(data), "2 lines") != grant || strings.Contains(string(data), "Build and stage") != grant {
			t.Fatal("wrong diagnostics or unsafe build output")
		}
	}
}

func TestGeneratedDiagnostics(t *testing.T) {
	t.Setenv("MEMQL_CUSTOM_DOMAIN_EDGE_HOST", "edge.example.test")
	const a = "v1:accounts:account:self"
	const full = "v1:deployables:site:web"
	const pkg = "v1:deployables:package:source"
	site := map[string]any{"id": full, "accountId": a, "packageId": pkg, "kind": "static", "bundleRef": "blob://sites/web/v1/", "candidateRef": "blob://sites/web/v2/", "settings": map[string]any{"color": "excluded", "extra": true}, "sandboxSettings": map[string]any{"color": "different"}}
	domain := map[string]any{"id": "v1:deployables:customDomain:foo", "hostname": "www.example.test", "siteId": full, "accountId": a, "token": "excluded", "failureDetail": "excluded", "status": "verifying", "failureReason": "dns_not_pointing", "lastCheckedAt": "2025-04-01T00:00:00Z"}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "packageId": pkg, "accountId": a, "status": "building", "sourceVersion": "old", "buildLogTail": "excluded"}
	r := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "customDomainsForSite":
			return []map[string]any{domain}, nil
		case "packageById":
			return []map[string]any{{"id": pkg, "accountId": a, "latestKnownVersion": "new", "deployedVersion": "old"}}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		}
		return nil, inventoryDenied
	}}
	read := func(section string) string {
		args := map[string]any{"siteId": "web", "section": section}
		if section == "history" {
			args["selection"] = "run"
		}
		v, err := r.section(context.Background(), a, args)
		if err != nil {
			t.Fatal(section, err)
		}
		data, _ := json.Marshal(v)
		if strings.Contains(string(data), "excluded") {
			t.Fatal("private details in diagnostics")
		}
		return string(data)
	}
	if strings.Contains(read("domains"), "edge.example.test") || strings.Contains(read("domains"), "os-deploy") || strings.Contains(read("history"), "Upstream revision") {
		t.Fatal("restricted diagnostic")
	}
	r.can = func(string) bool { return true }
	// The page never holds the ownership value: it names the command that shows it.
	for _, x := range []string{"_memql-verify.www.example.test", "CNAME", "edge.example.test", "01 Apr 2025", "Check the routing", "os-deploy domain --id foo "} {
		if !strings.Contains(read("domains"), x) {
			t.Fatal(x)
		}
	}
	domain["failureReason"] = "excluded"
	read("domains")
	domain["status"] = "live"
	domain["issuedAt"] = "2025-04-02T10:00:00Z"
	delete(domain, "failureReason")
	if data := read("domains"); !strings.Contains(data, "02 Apr 2025") || strings.Contains(data, "CNAME") || strings.Contains(data, "os-deploy") {
		t.Fatal("live certificate history")
	}
	if data := read("history"); !strings.Contains(data, `"watch":true`) || !strings.Contains(data, "Upstream revision") || !strings.Contains(data, "Different") {
		t.Fatal("build progress")
	}
	run["status"] = "awaiting_confirm"
	if data := read("history"); strings.Contains(data, `"watch":true`) || !strings.Contains(data, "Review the saved") {
		t.Fatal("pending confirmation")
	}
	if !strings.Contains(read("release"), "Different versions") || !strings.Contains(read("settings"), "1 production only") || !strings.Contains(read("source"), "Different revisions") {
		t.Fatal("comparison")
	}
}

func TestStatisticsScope(t *testing.T) {
	const account = "v1:accounts:account:self"
	grant := false
	reads := 0
	r := inventoryReader{can: func(part string) bool { return grant && part == "app:deployables/health" },
		read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
			if name == "siteById" {
				return []map[string]any{{"accountId": account, "id": "v1:deployables:site:web"}}, nil
			}
			return nil, nil
		}, health: func(_ context.Context, _, _, _, _ string) (map[string]any, error) {
			reads++
			return map[string]any{"coverage": "ok"}, nil
		}}
	for _, granted := range []bool{false, true, false} {
		grant = granted
		for _, metric := range []string{"", "views", "visitors", "visits", "bounce", "depth", "requests", "errors", "missing", "latency", "bots", "bytes", "history-views", "history-requests", "history-history-views", "unknown"} {
			readBefore := reads
			out, err := r.one(context.Background(), account, "web", metric)
			allowed := false
			switch metric {
			case "", "views", "visits", "visitors", "depth", "bounce":
				allowed = true
			case "requests", "errors", "missing", "latency", "bots", "bytes":
				allowed = grant
			}
			if (err == nil) != allowed || allowed && (out["healthAllowed"] != grant || out["historyAllowed"] != false) || !allowed && reads != readBefore {
				t.Fatal("incorrect report access", metric, grant)
			}
		}
	}
}

func TestStoreReportsRequireSalesAndBinding(t *testing.T) {
	const acct = "v1:accounts:account:self"
	s := map[string]any{"id": "v1:deployables:site:web", "kind": "shopify_storefront", "accountId": acct, "binding": map[string]any{"storeId": "one"}}
	granted := false
	r := inventoryReader{can: func(resource string) bool { return granted && resource == partPrefix+"sales" }, read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
		if name == "siteById" {
			return []map[string]any{s}, nil
		}
		return nil, nil
	}}
	check := func(count int) {
		t.Helper()
		out, err := r.one(context.Background(), acct, "web", "")
		places, _ := out["reportPlacements"].([]string)
		if err != nil || len(places) != count {
			t.Fatalf("placements %v want %d, error %v", places, count, err)
		}
	}
	check(0)
	granted = true
	check(0) // No reporting provider.
	r.canReport = func(_ context.Context, account, site, placement string) bool {
		return account == acct && site == "web" && (placement == "production" || placement == "sandbox")
	}
	check(1)
	s["previewBinding"] = map[string]any{"storeId": "two"}
	check(2)
	granted = false
	check(0)
	granted = true
	s["kind"] = "static"
	check(0)
}

// The account's owner reads its archived history. While somebody else owns the
// organization, the Instance Owner is known apart, and only in the account
// asked about.
func TestWhoOwnsAnAccountsWebsites(t *testing.T) {
	type is struct{ member, owner, instanceOwner bool }
	for _, tc := range []struct {
		role string
		want is
	}{
		{"owner", is{true, true, false}},
		{"organization-owner", is{true, true, false}},
		{"instance-owner", is{true, false, true}},
		{"developer", is{true, false, false}},
		{"viewer", is{true, false, false}},
	} {
		member, owner, instanceOwner := inventoryMember([]memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.role}, {AccountID: "other", Role: "member"}}, "self")
		if got := (is{member, owner, instanceOwner}); got != tc.want {
			t.Errorf("%s: %+v", tc.role, got)
		}
		member, owner, instanceOwner = inventoryMember([]memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.role}, {AccountID: "other", Role: "member"}}, "other")
		if got := (is{member, owner, instanceOwner}); got != (is{member: true}) {
			t.Errorf("%s in another account: %+v", tc.role, got)
		}
	}
	if member, _, _ := inventoryMember([]memql.PersonAccount{{AccountID: "self", Role: "owner"}}, "third"); member {
		t.Error("a member of an account they are not in")
	}
}

// The reader built for an account, for a list or for one record, knows the
// Instance Owner from the memberships it is given.
func TestTheReaderOfAnAccountKnowsTheInstanceOwner(t *testing.T) {
	p := &publisher{capable: func(context.Context, string, string, string) bool { return true }}
	for role, want := range map[string]bool{"instance-owner": true, "owner": false, "developer": false} {
		r := p.inventoryFor(context.Background(), "v1:accounts:account:self", "person", []memql.PersonAccount{{AccountID: "self", Role: role}})
		if r.instanceOwner != want {
			t.Errorf("%s: instanceOwner %v", role, r.instanceOwner)
		}
		if r.owner != (role == "owner") {
			t.Errorf("%s: owner %v", role, r.owner)
		}
	}
}
