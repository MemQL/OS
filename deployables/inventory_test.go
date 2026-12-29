package deployables

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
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
	source := map[string]any{"id": pkg, "accountId": account}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "packageId": pkg, "accountId": account, "status": "failed", "error": map[string]any{"code": "deployment_failed", "scope": "publish", "message": "excluded"}, "buildLogTail": "excluded\nexcluded", "startedAt": "2026-01-01T00:00:00Z", "finishedAt": "2026-01-01T00:00:25Z", "report": map[string]any{"ok": true, "deployables": []any{map[string]any{"name": "web", "kind": "static", "command": "excluded", "buildPlan": "excluded", "output": "dist"}}}}
	r := inventoryReader{read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{{"id": "v1:deployables:site:web", "accountId": account, "packageId": pkg, "packageDeployableName": "web", "kind": "static"}}, nil
		case "packageById":
			return []map[string]any{source}, nil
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
	// Only a build by itself that its version did not end is begun again, and only twice. The
	// version of one that ended before it was recorded is the one that the last check found.
	last := fmt.Sprintf("auto-%x", sha256.Sum256([]byte(pkg+"\x00latest\x00"+"3")))
	for _, c := range []struct {
		id, version  string
		automatic    bool
		status, code string
		next         string
	}{
		{"run", "latest", true, "failed", "deployment_interrupted", "begins it again"}, {"run", "latest", true, "abandoned", "deployment_abandoned", "begins it again"},
		{"run", "latest", true, "failed", "deployment_failed", ""}, {"run", "latest", false, "abandoned", "deployment_abandoned", ""},
		{last, "latest", true, "failed", "deployment_interrupted", "None begins by itself"}, {last, "", true, "abandoned", "deployment_abandoned", "None begins by itself"},
		{last, "latest", true, "failed", "deployment_failed", ""},
	} {
		run["id"], run["sourceVersion"], source["latestKnownVersion"] = "v1:deployables:packageDeployment:"+c.id, c.version, "latest"
		run["automatic"], run["status"], run["error"] = c.automatic, c.status, map[string]any{"code": c.code, "scope": "publish"}
		v, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "history", "selection": c.id})
		if err != nil {
			t.Fatal(err)
		}
		next := ""
		for _, fact := range v.Facts {
			if fact.Label == "Next attempt" {
				next = fact.Note
			}
		}
		if (next == "") != (c.next == "") || !strings.Contains(next, c.next) {
			t.Errorf("%s of %q, automatic %v, %s with %s: %q", c.id, c.version, c.automatic, c.status, c.code, next)
		}
		if data, _ := json.Marshal(v); strings.Contains(string(data), "Build and stage") != (c.status == "failed") {
			t.Errorf("%s with %s: %s", c.status, c.code, data)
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
	discoverytest.BothWays(t, testStatisticsScope)
}

func testStatisticsScope(t *testing.T) {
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
			allowed, history := false, auth.PlacesDecide() && grant // told apart only where roles decide
			switch metric {
			case "", "views", "visits", "visitors", "depth", "bounce":
				allowed = true
			case "requests", "errors", "missing", "latency", "bots", "bytes":
				allowed = grant
			case "history-views", "history-requests":
				allowed = history
			}
			if (err == nil) != allowed || allowed && (out["healthAllowed"] != grant || out["historyAllowed"] != history) || !allowed && reads != readBefore {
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

// The account's owner reads its archived history. So does the Instance Owner while
// somebody else owns the organization, and only in the account asked about.
func TestWhoOwnsAnAccountsWebsites(t *testing.T) {
	discoverytest.BothWays(t, testWhoOwnsAnAccountsWebsites)
}

func testWhoOwnsAnAccountsWebsites(t *testing.T) {
	type is struct{ member, owner bool }
	for _, tc := range []struct {
		role string
		want is
	}{
		{"owner", is{true, true}},
		{"organization-owner", is{true, true}},
		{"instance-owner", is{true, true}},
		{"developer", is{true, false}},
		{"viewer", is{true, false}},
	} {
		member, owner := inventoryMember([]memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.role}, {AccountID: "other", Role: "member"}}, "self")
		if got := (is{member, owner}); got != tc.want {
			t.Errorf("%s: %+v", tc.role, got)
		}
		member, owner = inventoryMember([]memql.PersonAccount{{AccountID: "self", Primary: true, Role: tc.role}, {AccountID: "other", Role: "member"}}, "other")
		if got := (is{member, owner}); got != (is{member: true}) {
			t.Errorf("%s in another account: %+v", tc.role, got)
		}
	}
	if member, _ := inventoryMember([]memql.PersonAccount{{AccountID: "self", Role: "owner"}}, "third"); member {
		t.Error("a member of an account they are not in")
	}
}

// What the organization decides for itself is closed to a developer and an admin of
// the instance, also with every right. Whoever owns the instance decides it, and needs
// nobody to name them for the reviews or the sales. In another account they don't by that.
// Anybody else goes by their rights.
func TestWhoDecidesForAnOrganization(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, part := range []string{"MEMQL_PRODUCT_REVIEWS", "MEMQL_GENERATED_CHANGES"} {
		t.Setenv(part, "on")
	}
	t.Setenv("MEMQL_SITE_ACCESS", "[]")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	for role, want := range map[auth.Role]struct{ decides, owns bool }{
		auth.RoleOwner: {true, true}, auth.RoleDeveloper: {}, auth.RoleAdmin: {}, auth.RoleWriter: {decides: true}, "viewer": {decides: true},
	} {
		p := &publisher{engine: discoverytest.Instance(t, role, false, ""), reviewDB: func() *sql.DB { return new(sql.DB) },
			capable: func(context.Context, string, string, string) bool { return true }}
		for _, in := range []string{"self", discoverytest.Client} {
			if in != "self" && want.owns {
				want.decides, want.owns = false, false
			}
			account := "v1:accounts:account:" + in
			site := map[string]any{"status": "live"} // what an assistant's page is told of a website names no account
			ctx := discoverytest.CallIn(role, in, nil)
			r := p.inventoryFor(ctx, account, discoverytest.Person, []memql.PersonAccount{{AccountID: in, Role: "member"}})
			if r.merchant(ctx, account, site) != want.decides || (r.moderator != "") != want.decides || (r.recheckReview != nil) != want.decides || (r.access != nil) != want.decides {
				t.Errorf("%s in %s: applications %v, reviews %q, access codes %v, want %v", role, in, r.merchant(ctx, account, site), r.moderator, r.access != nil, want.decides)
			}
			if r.approves("somebody") != want.owns || r.approves("") != want.owns || r.can(partPrefix+"sales") != want.owns {
				t.Errorf("%s in %s: takes reviews down %v, sees the sales %v, want %v", role, in, r.approves("somebody"), r.can(partPrefix+"sales"), want.owns)
			}
		}
	}
}
