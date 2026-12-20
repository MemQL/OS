package pipelines

import (
	"context"
	"strings"
	"testing"
)

func TestHostedReviewBinding(t *testing.T) {
	const pkg = packageConcept + ":sample"
	const account = accountConcept + ":self"
	const person = "v1:identity:user:author"
	const stamp = "2026-10-08T16:00:01Z"
	sha := strings.Repeat("b", 40)
	image := "local.example/worker@sha256:" + strings.Repeat("7", 64)
	snapshot, _ := snapshotKey(pkg, sha)
	source := map[string]any{"accountId": account, "ownerUserId": person, "id": pkg, "repoUrl": "https://github.com/example/sample", "status": "active", "sourceKind": "repo", "createdAt": stamp}
	review, ok := ReviewSourceTracking(source, person)
	if !ok {
		t.Fatal("invalid fixture")
	}
	stage := map[string]any{"name": "build", "steps": []any{map[string]any{"name": "check", "run": "echo ok"}}}
	manifest := map[string]any{"pipeline": map[string]any{"stages": []any{stage}}}
	report := map[string]any{"sourceVersion": sha, "manifest": manifest}
	run := map[string]any{"accountId": account, "packageId": pkg, "ownerUserId": person, "id": deploymentConcept + ":attempt", "sourceVersion": sha, "snapshotArtifactId": "blob://" + snapshot, "report": report, "createdAt": stamp, "status": "succeeded"}
	target, ok := hostedTarget(review, run, person, image)
	if !ok || target.Steps != 1 || target.Archive != "" || target.Owner != person || target.Revision != sha {
		t.Fatal("eligible source missed")
	}
	for k, v := range map[string]any{"id": "bad", "accountId": account + "2", "packageId": pkg + "2", "ownerUserId": person + "2", "snapshotArtifactId": "blob://other", "status": "awaiting_confirm", "sourceVersion": strings.Repeat("c", 40), "createdAt": nil, "report": nil} {
		before := run[k]
		run[k] = v
		if _, ok := hostedTarget(review, run, person, image); ok {
			t.Errorf("accepted %s mismatch", k)
		}
		run[k] = before
	}
	if _, ok := hostedTarget(review, run, person+"2", image); ok {
		t.Error("wrong caller")
	}
	if _, ok := hostedTarget(review, run, person, "latest"); ok {
		t.Error("mutable worker")
	}
	review.archived = true
	if _, ok := hostedTarget(review, run, person, image); ok {
		t.Error("archived package")
	}
	t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "")
	if v, err := new(Sources).ReviewHosted(context.Background(), review, run); err != nil || v.Fence != "" {
		t.Fatal("must default off")
	}
}
