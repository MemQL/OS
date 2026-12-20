package deployables

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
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
