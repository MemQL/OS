package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestStaleAnalysisRecovery(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const acct = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	const when = "2026-10-08T16:00:00Z"
	const later = "2026-10-08T16:00:01Z"
	a, b, c := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	site := map[string]any{"id": "v1:deployables:site:web", "packageId": pkg, "accountId": acct, "kind": "static", "packageDeployableName": "web", "createdAt": when, "hostname": "web.apps.example", "status": "live"}
	source := map[string]any{"id": pkg, "accountId": acct, "createdAt": later, "sourceKind": "repo", "status": "active", "autoDeploy": true, "latestKnownVersion": b, "repoUrl": "private-repository", "credentialId": "not-displayed"}
	run := map[string]any{"id": "v1:deployables:packageDeployment:analysis", "packageId": pkg, "accountId": acct, "createdAt": when, "automatic": true, "status": "awaiting_confirm", "sourceVersion": a, "snapshotArtifactId": "blob://packages/snapshots/" + pkg + "/" + a + ".tar.gz", "report": map[string]any{"sourceVersion": a, "ok": true, "deployables": []any{map[string]any{"name": "web", "kind": "static"}}}}
	grants := map[string]bool{partPrefix + "deploy": true, partPrefix + "preview": true, "app:pipelines/repositories": true}
	r := inventoryReader{can: func(key string) bool { return grants[key] }, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById", "packageDeployments":
			return []map[string]any{run}, nil
		}
		t.Fatal("unexpected recovery read", name)
		return nil, nil
	}}
	ctx := context.Background()
	page := func(section string) *operationPage {
		t.Helper()
		args := map[string]any{"siteId": "web", "section": section}
		if section == "history" {
			args["selection"] = "analysis"
		}
		v, err := r.section(ctx, acct, args)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	available := func(v *operationPage, name string) bool { _, ok := v.changes[name]; return ok }
	review := page("history")
	if len(review.Records) != 1 || !available(review, "discardAnalysis") || available(review, "build") {
		t.Fatal("need a separate discard action for the stale analysis")
	}
	for _, text := range []string{a, b, "automatic", "No build", "history"} {
		if !strings.Contains(review.Records[0].Note, text) {
			t.Errorf("missing review detail %s", text)
		}
	}
	raw, _ := json.Marshal(review)
	for _, private := range []string{"private-repository", "not-displayed", "blob://"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("private details in review")
		}
	}
	blocked := page("source")
	raw, _ = json.Marshal(blocked)
	if available(blocked, "analyze") || !strings.Contains(string(raw), "Versions and builds") || !strings.Contains(string(raw), a) {
		t.Fatal("no guidance for a pending run")
	}
	apply := map[string]any{"operation": "discardAnalysis", "revision": review.Revision}
	for _, key := range []string{"field", "entry", "edits"} {
		input := maps.Clone(apply)
		input[key] = "extra"
		if _, err := review.apply(ctx, input, nil); err == nil {
			t.Fatal("discard accepts extra input", key)
		}
	}
	for _, change := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "latestKnownVersion", c}, {source, "autoDeploy", false}, {source, "createdAt", "2026-10-08T16:00:03Z"}, {run, "createdAt", "2026-10-08T16:00:00.1Z"},
	} {
		before := change.row[change.key]
		change.row[change.key] = change.value
		updated := page("history")
		if !available(updated, "discardAnalysis") || updated.Revision == review.Revision {
			t.Fatal("missing new review", change.key)
		}
		if _, err := updated.apply(ctx, apply, nil); err == nil {
			t.Fatal("accepted stale approval", change.key)
		}
		change.row[change.key] = before
	}
	for _, change := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "latestKnownVersion", a}, {source, "latestKnownVersion", ""}, {source, "latestKnownVersion", "invalid"}, {source, "createdAt", when}, {source, "status", "archived"}, {source, "sourceKind", "local"}, {site, "status", "archived"}, {run, "status", "building"}, {run, "status", "cancelled"}, {run, "status", "succeeded"}, {run, "sourceVersion", c}, {run, "snapshotArtifactId", ""},
	} {
		before := change.row[change.key]
		change.row[change.key] = change.value
		if available(page("history"), "discardAnalysis") {
			t.Fatal("unsafe discard option", change.key)
		}
		change.row[change.key] = before
	}
	for _, key := range []string{partPrefix + "deploy", "app:pipelines/repositories"} {
		grants[key] = false
		if available(page("history"), "discardAnalysis") {
			t.Fatal("missing authorization", key)
		}
		grants[key] = true
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if available(page("history"), "discardAnalysis") {
		t.Fatal("disabled action still available")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	source["latestKnownVersion"] = a
	if !available(page("history"), "build") {
		t.Fatal("current revision must retain staging")
	}
	source["latestKnownVersion"] = b
	for _, state := range []string{"failed", "abandoned", "refused", "cancelled"} {
		run["status"] = state
		v := page("source")
		if !available(v, "analyze") || !strings.Contains(v.Records[0].Note, "new attempt") || v.changes["analyze"].fields["confirm"] != nil || len(v.changes["analyze"].fields) != 1 {
			t.Fatal("retry must analyze without staging", state)
		}
	}
}

func TestCancelOwnManualAnalysis(t *testing.T) {
	discoverytest.BothWays(t, testCancelOwnManualAnalysis)
}

func testCancelOwnManualAnalysis(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const account = "v1:accounts:account:self"
	const pkg = "v1:deployables:package:sample"
	const user = "v1:identity:user:operator"
	const at = "2026-10-08T16:00:00Z"
	const later = "2026-10-08T16:00:01Z"
	commit := strings.Repeat("a", 40)
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleDeveloper})
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": account, "packageId": pkg, "packageDeployableName": "web", "kind": "static", "status": "live", "hostname": "web.apps.example", "createdAt": at}
	source := map[string]any{
		"id": pkg, "accountId": account, "ownerUserId": user, "sourceKind": "repo", "status": "active", "autoDeploy": false, "createdAt": later,
		"repoUrl": "https://github.com/example/sample.git", "repoRef": "main", "credentialId": "private-input", "latestKnownVersion": commit,
	}
	run := map[string]any{
		"id": "v1:deployables:packageDeployment:manual", "accountId": account, "packageId": pkg, "ownerUserId": user, "requestedBy": user,
		"status": "awaiting_confirm", "automatic": false, "createdAt": at, "sourceVersion": commit, "snapshotArtifactId": "blob://packages/snapshots/" + pkg + "/" + commit + ".tar.gz",
		"report": map[string]any{"sourceVersion": commit, "ok": true, "deployables": []any{map[string]any{"name": "web", "kind": "static"}}},
	}
	grants := map[string]bool{partPrefix + "deploy": true, partPrefix + "preview": true, "app:pipelines/repositories": true}
	r := inventoryReader{pipelineReader: true, can: func(k string) bool { return grants[k] }, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeploymentById":
			return []map[string]any{run}, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	page := func(ctx context.Context) *operationPage {
		t.Helper()
		p, err := r.section(ctx, account, map[string]any{"siteId": "web", "section": "history", "selection": "manual"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const op = "cancelAnalysis"
	available := func(p *operationPage) bool { _, ok := p.changes[op]; return ok }
	p := page(ctx)
	if !available(p) || len(p.Records) != 2 || p.changes["build"].name == "" {
		t.Fatal("offer cancellation alongside ordinary staging")
	}
	for _, entry := range p.Records {
		if entry.ID == op && (!strings.Contains(entry.Note, commit) || !strings.Contains(entry.Note, "history") || !strings.Contains(entry.Note, "package")) {
			t.Fatal("missing review details")
		}
	}
	raw, _ := json.Marshal(p)
	for _, private := range []string{"https://", user, "private-input", "blob://"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("private details leaked")
		}
	}
	grants[partPrefix+"preview"] = false
	if !available(page(ctx)) {
		t.Fatal("cancelling an analysis must not require staging")
	}
	grants[partPrefix+"preview"] = true
	for _, key := range []string{"field", "entry", "edits"} {
		if _, err := p.apply(ctx, map[string]any{"operation": op, "revision": p.Revision, key: "extra"}, nil); err != memql.ErrInvalidArgument {
			t.Fatal("accepted extra input", key, err)
		}
	}
	for _, row := range []map[string]any{site, source, run} {
		old := row["createdAt"]
		row["createdAt"] = "2026-10-08T16:00:00.5Z"
		if changed := page(ctx); !available(changed) || changed.Revision == p.Revision {
			t.Fatal("changed row did not invalidate approval")
		}
		row["createdAt"] = old
	}
	source["createdAt"] = at
	waiting := page(ctx)
	if available(waiting) || !strings.Contains(fmt.Sprint(waiting.Facts), "Check upstream revision") {
		t.Fatal("require a later upstream observation and show how to get one")
	}
	source["createdAt"] = later
	// Whoever added the repository cancels what waits on it, whoever began it.
	run["ownerUserId"], run["requestedBy"] = "v1:identity:user:somebody", "v1:identity:user:somebody"
	if !available(page(ctx)) {
		t.Error("what somebody else began waits for them alone")
	}
	run["ownerUserId"], run["requestedBy"] = user, user
	for _, change := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "autoDeploy", true}, {source, "autoDeploy", nil}, {source, "status", "archived"}, {source, "latestKnownVersion", ""}, {source, "latestKnownVersion", strings.Repeat("b", 40)},
		{site, "status", "archived"}, {site, "status", "unknown"},
		{run, "automatic", true}, {run, "automatic", nil}, {run, "status", "building"}, {run, "status", "cancelled"}, {run, "snapshotArtifactId", ""}, {run, "report", nil},
	} {
		old := change.row[change.key]
		change.row[change.key] = change.value
		if available(page(ctx)) {
			t.Errorf("unsafe cancellation with %s=%v", change.key, change.value)
		}
		change.row[change.key] = old
	}
	// Where places decide, whoever may build ends what was begun by hand, whoever added the
	// repository.
	byRole := discovery.NeedsDataRight()
	source["ownerUserId"] = "other"
	if available(page(ctx)) == byRole {
		t.Error("somebody else's repository")
	}
	source["ownerUserId"] = user
	for key, asked := range map[string]bool{partPrefix + "deploy": true, "app:pipelines/repositories": byRole} {
		grants[key] = false
		if available(page(ctx)) == asked {
			t.Error("missing permission", key)
		}
		grants[key] = true
	}
	if available(page(context.Background())) {
		t.Fatal("no person session")
	}
	r.pipelineReader = false
	if available(page(ctx)) == byRole {
		t.Fatal("missing Pipelines read")
	}
	r.pipelineReader = true
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if available(page(ctx)) {
		t.Fatal("changes disabled")
	}
}
