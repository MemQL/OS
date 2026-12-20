package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

func TestGeneratedRepositoryTracking(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg = "v1:deployables:package:demo"
	const acct = "v1:accounts:account:self"
	const user = "v1:identity:user:source-owner"
	const at = "2026-12-08T09:00:00Z"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	site := map[string]any{
		"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example",
		"packageId": pkg, "accountId": acct, "createdAt": at,
	}
	source := map[string]any{
		"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": user, "accountId": acct, "createdAt": at,
		"repoUrl": "https://github.com/example/sample.git", "repoRef": "main", "credentialId": "hidden", "autoDeploy": false,
	}
	run := map[string]any{
		"id": "v1:deployables:packageDeployment:a", "accountId": acct, "packageId": pkg, "createdAt": at, "status": "succeeded",
		"report": map[string]any{"manifest": map[string]any{"pipeline": map[string]any{"stages": []any{map[string]any{"name": "static", "steps": []any{map[string]any{"run": "never display this"}}}}}}},
	}
	runs := []map[string]any{run}
	grants := map[string]bool{partPrefix + "deploy": true, "app:pipelines/repositories": true}
	r := inventoryReader{pipelineReader: true, can: func(key string) bool { return grants[key] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeployments":
			return runs, nil
		case "customDomainsForSite":
			return nil, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	read := func(section string) (*operationPage, error) {
		return r.section(ctx, acct, map[string]any{"siteId": "web", "section": section})
	}
	details, err := r.one(ctx, acct, "web", "")
	if err != nil || !strings.Contains(strings.Join(details["sections"].([]string), " "), "tracking") {
		t.Fatal("missing tracking section", err)
	}
	r.pipelineReader = false
	if _, err := read("tracking"); err == nil {
		t.Fatal("missing Pipelines read grant")
	}
	r.pipelineReader = true
	v, err := read("tracking")
	if err != nil {
		t.Fatal("missing authorized source tracking", err)
	}
	available := func(v *operationPage, name string) bool { _, ok := v.changes[name]; return ok }
	if !available(v, "checkSource") || !available(v, "archiveSource") || available(v, "automation") {
		t.Fatal("wrong tracking actions")
	}
	raw, _ := json.Marshal(v)
	for _, private := range []string{"hidden", "never display this", user, "https://"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("unsafe tracking detail")
		}
	}
	for _, required := range []string{"example/sample", "main", "all websites", "1 stage", "1 step"} {
		if !strings.Contains(string(raw), required) {
			t.Fatal("missing review detail", required)
		}
	}
	apply := map[string]any{"operation": "archiveSource", "revision": v.Revision}
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"repoUrl", "https://github.com/example/changed"}, {"repoRef", "other"}, {"createdAt", "2026-12-08T09:00:01Z"}, {"autoDeploy", true},
	} {
		old := source[tc.key]
		source[tc.key] = tc.value
		changed, err := read("tracking")
		if err != nil || changed.Revision == v.Revision {
			t.Fatal("stale tracking approval", tc.key)
		}
		if _, err := changed.apply(ctx, apply, nil); err == nil {
			t.Fatal("changed source accepted")
		}
		if tc.key == "autoDeploy" && available(changed, "archiveSource") {
			t.Fatal("automatic package archivable")
		}
		source[tc.key] = old
	}
	run["status"] = "awaiting_confirm"
	if waiting, err := read("tracking"); err != nil || available(waiting, "archiveSource") || !available(waiting, "checkSource") {
		t.Fatal("pending run could be stranded")
	}
	run["status"] = "succeeded"
	source["status"] = "archived"
	if paused, err := read("tracking"); err != nil || len(paused.Records) != 1 || !available(paused, "restoreSource") {
		t.Fatal("expected explicit resume only")
	}
	if paused, err := read("source"); err != nil || len(paused.Records) != 0 {
		t.Fatal("paused package offers analysis or automation")
	}
	source["status"] = "active"
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if readonly, err := read("tracking"); err != nil || len(readonly.Records) > 0 || !strings.Contains(fmt.Sprint(readonly.Facts), "Stage 1") {
		t.Fatal("read-only tracking must keep the inspection and hide actions")
	}
	runs = nil
	if empty, err := read("tracking"); err != nil || !strings.Contains(fmt.Sprint(empty.Facts), "No package analysis yet") {
		t.Fatal("missing analysis guidance")
	}
	runs = []map[string]any{run}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	for key := range grants {
		grants[key] = false
		if _, err := read("tracking"); err == nil {
			t.Fatal("missing grant", key)
		}
		grants[key] = true
	}
	for _, tc := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{source, "ownerUserId", "other"}, {source, "accountId", "other"}, {source, "repoUrl", "https://invalid.example"}, {run, "accountId", "other"}, {site, "status", "archived"},
	} {
		old := tc.row[tc.key]
		tc.row[tc.key] = tc.value
		if _, err := read("tracking"); err == nil {
			t.Fatal("unsafe tracking access", tc.key)
		}
		tc.row[tc.key] = old
	}
}

func TestPipelineDeclarationInspection(t *testing.T) {
	revision := strings.Repeat("a", 40)
	first := map[string]any{"name": "private-first", "steps": []any{
		map[string]any{"name": "private-check", "run": "private-command", "timeout": "2m", "image": "private-image", "secrets": []any{"private-key"}},
		map[string]any{"name": "private-upload", "artifacts": []any{"private-path"}},
	}}
	second := map[string]any{"name": "private-second", "needs": []any{"private-first"}, "channel": "private-channel", "steps": []any{map[string]any{"timeout": "90s"}}}
	manifest := map[string]any{"pipeline": map[string]any{"stages": []any{first, second}}}
	report := map[string]any{"manifest": manifest, "sourceVersion": revision}
	run := map[string]any{"sourceVersion": revision, "report": report, "status": "failed", "error": map[string]any{"code": "deployment_failed", "scope": "publish", "message": "private-issue"}, "buildLogTail": "private-log"}
	view := func() string {
		t.Helper()
		v := &operationPage{}
		v.pipelineDeclaration(run)
		if len(v.Records)+len(v.Links)+len(v.changes) != 0 || v.Watch {
			t.Fatal("inspection offered an action")
		}
		raw, _ := json.Marshal(v.Facts)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("private metadata escaped")
		}
		return string(raw)
	}
	facts := view()
	for _, text := range []string{"2 stages and 3 steps", "Stage 1", "Stage 2", "Requires stage 1", "Step 1 timeout 2m", "Step 1 timeout 1m30s", revision, "Package failure", "Build and stage", "Job results"} {
		if !strings.Contains(facts, text) {
			t.Errorf("missing %s", text)
		}
	}
	run["error"] = map[string]any{"code": "private-code", "scope": "private-scope"}
	if facts = view(); !strings.Contains(facts, "Phase unavailable") {
		t.Fatal("unknown failure phase is not safe to display")
	}
	run["status"] = "succeeded"
	if facts = view(); strings.Contains(facts, "Package failure") || strings.Contains(facts, "Build and stage") {
		t.Fatal("stale failure projected")
	}
	run["sourceVersion"] = "private-revision"
	if facts = view(); strings.Contains(facts, "Stage 1") || !strings.Contains(facts, "unavailable") {
		t.Fatal("mismatched revision")
	}
	run["sourceVersion"] = revision
	manifest["pipeline"] = false
	if facts = view(); !strings.Contains(facts, "unavailable") || strings.Contains(facts, "No pipeline declared") {
		t.Fatal("malformed declaration shown as missing")
	}
	delete(manifest, "pipeline")
	if !strings.Contains(view(), "No pipeline declared") {
		t.Fatal("missing declaration")
	}
	delete(report, "manifest")
	if !strings.Contains(view(), "No saved manifest") {
		t.Fatal("missing report")
	}
}

func TestTrackingInspectionBounded(t *testing.T) {
	makeRun := func(n, count int) map[string]any {
		stages := make([]any, n)
		for i := range stages {
			steps := make([]any, count)
			for j := range steps {
				steps[j] = map[string]any{"timeout": "6h"}
			}
			needs := make([]any, i)
			for j := range needs {
				needs[j] = fmt.Sprintf("stage-%d", j)
			}
			stages[i] = map[string]any{"name": fmt.Sprintf("stage-%d", i), "steps": steps, "needs": needs}
		}
		return map[string]any{"report": map[string]any{"manifest": map[string]any{"pipeline": map[string]any{"stages": stages}}}}
	}
	for _, size := range [][2]int{{64, 1}, {1, 64}, {65, 1}, {1, 65}, {7, 10}} {
		v := &operationPage{}
		v.pipelineDeclaration(makeRun(size[0], size[1]))
		if len(v.Facts) > 80 {
			t.Fatal("tracking facts exceed the generated section budget")
		}
		for _, fact := range v.Facts {
			if len(fact.Note) > 240 {
				t.Fatal("unbounded note")
			}
		}
		text := fmt.Sprint(v.Facts)
		if size[0]*size[1] > 64 {
			if strings.Contains(text, "Stage 1") || !strings.Contains(text, "unavailable") {
				t.Fatal("oversized report shown as complete")
			}
		} else if !strings.Contains(text, "64 steps") {
			t.Fatal("missing bounded inspection")
		}
	}
}
