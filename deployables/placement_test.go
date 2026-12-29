package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestGeneratedPlacementCreation(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	const user = "v1:identity:user:operator"
	const at = "2026-10-08T16:00:00Z"
	commit := strings.Repeat("a", 40)
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleDeveloper})
	source := map[string]any{"id": pkg, "accountId": account, "ownerUserId": user, "sourceKind": "repo", "status": "active", "autoDeploy": false, "createdAt": at, "repoUrl": "https://github.com/example/sample.git", "repoRef": "main", "credentialId": "private-input"}
	plans := []any{map[string]any{"name": "store", "kind": "shopify_storefront", "deployment": map[string]any{"slug": "market"}, "testing": map[string]any{"binding": map[string]any{"store": "private-input"}}}, map[string]any{"name": "web", "kind": "static"}}
	run := map[string]any{"id": "v1:deployables:packageDeployment:manual", "accountId": account, "packageId": pkg, "ownerUserId": user, "requestedBy": user, "status": "awaiting_confirm", "automatic": false, "createdAt": at, "sourceVersion": commit, "snapshotArtifactId": "blob://packages/snapshots/" + pkg + "/" + commit + ".tar.gz", "report": map[string]any{"sourceVersion": commit, "ok": true, "deployables": plans}}
	var runs, existing []map[string]any
	grants := map[string]bool{partPrefix + "deploy": true, partPrefix + "preview": true, "app:pipelines/repositories": true}
	r := inventoryReader{canCreate: true, canRead: true, pipelineReader: true, preview: true, can: func(k string) bool { return grants[k] }, read: func(ctx context.Context, n string, args map[string]any) ([]map[string]any, error) {
		switch n {
		case "placementSources":
			if !auth.OriginFromContext(ctx).IsInternal() || args["accountId"] != account {
				t.Fatal("list scope")
			}
			return []map[string]any{source}, nil
		case "packageById":
			if args["packageId"] != pkg {
				t.Fatal("source scope")
			}
			return []map[string]any{source}, nil
		case "packageDeployments":
			return runs, nil
		case "sitesForPackage":
			return existing, nil
		case "sourceRegistrationConnections":
			return nil, nil
		}
		t.Fatal(n)
		return nil, nil
	}}
	inv, err := r.placement(ctx, account, map[string]any{})
	if err != nil || len(inv.Records) != 1 || inv.Records[0].ID != "sample" {
		t.Fatal("cannot start with empty inventory", err)
	}
	args := map[string]any{"selection": "sample"}
	detail := func() *operationPage {
		v, err := r.placement(ctx, account, args)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if detail().changes["analyze"].name != "builtin packageDeploy" {
		t.Fatal("missing analysis")
	}
	runs = []map[string]any{run}
	page := detail()
	if page.changes["checkSource"].fields["tracking"] == nil {
		t.Fatal("missing check before cancellation")
	}
	raw, _ := json.Marshal(page)
	if strings.Contains(string(raw), "private-input") || !strings.Contains(string(raw), "market.apps.example") {
		t.Fatal("unsafe or incomplete review")
	}
	if page.changes["build"].name != "builtin packageDeploy" || page.changes["place.1"].name != "builtin packageDeploy" {
		t.Fatal("missing placement choice")
	}
	cmd := page.changes["place.1"]
	if _, err := parser.RenderCall(cmd.name, cmd.fields); err != nil {
		t.Fatal(err)
	}
	places := cmd.fields["placements"].(map[string]any)
	if places["web"].(map[string]any)["skip"] != true {
		t.Fatal("sibling not skipped")
	}
	allow := func(a, part string) bool { return a == account && grants[partPrefix+part] }
	targets := []packages.DeployableReport{{Name: "store", Kind: packages.KindStorefront}, {Name: "web", Kind: packages.KindStatic}}
	stages, err := prepareStages(pkg, account, siteDomain(), false, targets, places, nil, allow)
	if err != nil || len(stages) != 2 || stages[0].placeServingStore || !stages[0].reviewed || !stages[1].skip {
		t.Fatal("unsafe sandbox placement", err)
	}
	existing = []map[string]any{{"id": "v1:deployables:site:store", "accountId": account, "packageId": pkg, "packageDeployableName": "store", "kind": "shopify_storefront", "hostname": "market.apps.example", "createdAt": at, "status": "live"}}
	if _, err := prepareStages(pkg, account, siteDomain(), false, targets, places, existing, allow); err == nil {
		t.Fatal("overwrote existing placement")
	}
	next := detail()
	if next.Revision == page.Revision || next.changes["build"].fields["placements"].(map[string]any)["store"].(map[string]any)["skip"] != true {
		t.Fatal("existing sibling not isolated")
	}
	if _, err := next.apply(ctx, map[string]any{"operation": "build", "revision": page.Revision}, nil); err == nil {
		t.Fatal("stale placement allowed")
	}
	// Whoever added the repository places what waits on it, whoever began it.
	run["ownerUserId"], run["requestedBy"] = "v1:identity:user:somebody", "v1:identity:user:somebody"
	if v, err := r.placement(ctx, account, args); err != nil || v.changes["build"].name == "" {
		t.Error("what somebody else began waits for them alone", err)
	}
	run["ownerUserId"], run["requestedBy"] = user, user
	for _, bad := range []struct {
		row map[string]any
		key string
		val any
	}{
		{source, "status", "archived"}, {source, "accountId", "other"}, {source, "ownerUserId", "other"}, {source, "autoDeploy", true}, {run, "automatic", true}, {run, "accountId", "other"}, {run, "snapshotArtifactId", "wrong"}, {existing[0], "accountId", "other"},
	} {
		old := bad.row[bad.key]
		bad.row[bad.key] = bad.val
		if v, err := r.placement(ctx, account, args); err == nil && v.changes["build"].name != "" {
			t.Fatal("accepted", bad.key)
		}
		bad.row[bad.key] = old
	}
	for g := range grants {
		grants[g] = false
		if _, err := r.placement(ctx, account, args); err == nil {
			t.Fatal("missing grant", g)
		}
		grants[g] = true
	}
	r.preview = false
	if _, err := r.placement(ctx, account, args); err == nil {
		t.Fatal("not a sandbox member")
	}
}

func TestRecoverPrivateCandidate(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	const at = "2026-10-08T16:00:00Z"
	id := "v1:deployables:site:web"
	source := map[string]any{"id": pkg, "accountId": account, "status": "active", "createdAt": at}
	site := map[string]any{"id": id, "accountId": account, "packageId": pkg, "packageDeployableName": "web", "kind": "static", "status": "live", "hostname": "web.apps.example", "createdAt": at, "bundleRef": "blob://sites/web/v2/"}
	out := map[string]any{"name": "web", "siteId": id, "candidateRef": "blob://sites/web/v1/"}
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "accountId": account, "packageId": pkg, "status": "succeeded", "createdAt": at, "deployables": []any{out}}
	grants := map[string]bool{partPrefix + "preview": true, partPrefix + "deploy": true}
	r := inventoryReader{preview: true, can: func(k string) bool { return grants[k] }, read: func(_ context.Context, n string, _ map[string]any) ([]map[string]any, error) {
		switch n {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		}
		t.Fatal(n)
		return nil, nil
	}}
	read := func(section string) *operationPage {
		args := map[string]any{"section": section, "siteId": "web"}
		if section == "history" {
			args["selection"] = "run"
		}
		v, err := r.section(context.Background(), account, args)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := read("release")
	check := func(cmd operation, ref any) {
		if cmd.name != "mutation setSiteCandidate" || cmd.fields["siteId"] != id || cmd.fields["candidateRef"] != ref || len(cmd.fields) != 2 {
			t.Fatal("missing or unsafe recovery")
		}
	}
	check(v.changes["recoverSandbox"], site["bundleRef"])
	check(read("history").changes["recoverBuild"], out["candidateRef"])
	site["candidateRef"] = site["bundleRef"]
	if x := read("release"); x.Revision == v.Revision || x.changes["recoverSandbox"].name != "" {
		t.Fatal("candidate repeated")
	}
	for _, bad := range []struct {
		row map[string]any
		key string
		val any
	}{
		{out, "siteId", "web"}, {out, "name", "wrong"}, {out, "refusal", map[string]any{}}, {out, "candidateRef", "blob://sites/other/v1/"}, {site, "hostname", "web.unrelated.test"}, {site, "status", "archived"}, {run, "status", "failed"},
	} {
		old := bad.row[bad.key]
		bad.row[bad.key] = bad.val
		if read("history").changes["recoverBuild"].name != "" {
			t.Fatal("unsafe recovery", bad.key)
		}
		bad.row[bad.key] = old
	}
	delete(site, "candidateRef")
	grants[partPrefix+"preview"] = false
	if read("release").changes["recoverSandbox"].name != "" {
		t.Fatal("missing grant")
	}
	grants[partPrefix+"preview"] = true
	r.preview = false
	if read("release").changes["recoverSandbox"].name != "" {
		t.Fatal("missing sandbox access")
	}
}

func TestRecoverChecksImmutableEntryBeforeReplacingCandidate(t *testing.T) {
	ctx := context.Background()
	present := false
	reads := 0
	p := publisher{readBundle: func(_ context.Context, key string, limit int64) ([]byte, error) {
		reads++
		if key != "sites/web/v9/index.html" || limit != packages.DefaultMaxFileBytes {
			t.Fatal("wrong recovery read")
		}
		if !present {
			return nil, inventoryDenied
		}
		return []byte("site"), nil
	}}
	cmd := operation{id: "v1:deployables:site:web", fields: map[string]any{"candidateRef": "blob://sites/web/v9/"}}
	if cmd.recoverable(ctx, &p) {
		t.Fatal("missing bundle")
	}
	present = true
	if !cmd.recoverable(ctx, &p) {
		t.Fatal("verified bundle unavailable")
	}
	cmd.fields["candidateRef"] = "blob://sites/other/v9/"
	if cmd.recoverable(ctx, &p) || reads != 2 {
		t.Fatal("foreign bundle read")
	}
}
