package pipelines

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestHostedReviewBinding(t *testing.T) {
	discoverytest.BothWays(t, testHostedReviewBinding)
}

func testHostedReviewBinding(t *testing.T) {
	const pkg = packageConcept + ":sample"
	const account = accountConcept + ":self"
	const person = "v1:identity:user:author"
	const stamp = "2026-10-08T16:00:01Z"
	sha := strings.Repeat("b", 40)
	image := "local.example/worker@sha256:" + strings.Repeat("7", 64)
	snapshot, _ := snapshotKey(pkg, sha)
	source := map[string]any{"accountId": account, "ownerUserId": person, "id": pkg, "repoUrl": "https://github.com/example/sample", "status": "active", "sourceKind": "repo", "createdAt": stamp}
	review, ok := ReviewSourceTracking(t.Context(), source, person)
	if !ok {
		t.Fatal("invalid fixture")
	}
	stage := map[string]any{"name": "build", "steps": []any{map[string]any{"name": "check", "run": "echo ok"}}}
	manifest := map[string]any{"pipeline": map[string]any{"stages": []any{stage}}}
	report := map[string]any{"sourceVersion": sha, "manifest": manifest}
	run := map[string]any{"accountId": account, "packageId": pkg, "ownerUserId": person, "id": deploymentConcept + ":attempt", "sourceVersion": sha, "snapshotArtifactId": "blob://" + snapshot, "report": report, "createdAt": stamp, "status": "succeeded"}
	target, ok := hostedTarget(t.Context(), review, run, person, image)
	if !ok || target.Steps != 1 || target.Archive != "" || target.Owner != person || target.Revision != sha {
		t.Fatal("eligible source missed")
	}
	for k, v := range map[string]any{"id": "bad", "accountId": account + "2", "packageId": pkg + "2", "snapshotArtifactId": "blob://other", "status": "awaiting_confirm", "sourceVersion": strings.Repeat("c", 40), "createdAt": nil, "report": nil} {
		before := run[k]
		run[k] = v
		if _, ok := hostedTarget(t.Context(), review, run, person, image); ok {
			t.Errorf("accepted %s mismatch", k)
		}
		run[k] = before
	}
	if _, ok := hostedTarget(t.Context(), review, run, person+"2", image); ok && !auth.PlacesDecide() { // where whoever asks goes by the permission
		t.Error("wrong caller")
	}
	// Whoever looks after the repository runs the pipeline of any run. The job stays with whoever
	// added it: the operator's worker and the notices go by that.
	const boss = "v1:identity:user:boss"
	owner := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: boss, Role: auth.RoleOwner})
	for _, began := range []string{person, boss, "v1:identity:user:somebody"} {
		run["ownerUserId"] = began
		if target, ok := hostedTarget(owner, review, run, boss, image); !ok || target.Owner != person {
			t.Errorf("the Instance Owner and a run that %s began: %v, %q", began, ok, target.Owner)
		}
		if target, ok := hostedTarget(t.Context(), review, run, person, image); !ok || target.Owner != person {
			t.Errorf("whoever added the repository and a run that %s began: %v, %q", began, ok, target.Owner)
		}
		if _, ok := hostedTarget(t.Context(), review, run, "v1:identity:user:somebody", image); ok && !auth.PlacesDecide() {
			t.Errorf("somebody else and a run that %s began", began)
		}
	}
	run["ownerUserId"] = person
	if _, ok := hostedTarget(t.Context(), review, run, person, "latest"); ok {
		t.Error("mutable worker")
	}
	review.archived = true
	if _, ok := hostedTarget(t.Context(), review, run, person, image); ok {
		t.Error("archived package")
	}
	t.Setenv("MEMQL_HOSTED_PIPELINE_IMAGE", "")
	if v, err := new(Sources).ReviewHosted(context.Background(), review, run); err != nil || v.Fence != "" {
		t.Fatal("must default off")
	}
}

func TestHostedSiteRecheck(t *testing.T) {
	const siteID = "v1:deployables:site:sample"
	stamp := time.Now().UTC()
	target := HostedTarget{Account: accountConcept + ":self", Package: packageConcept + ":sample"}
	site := map[string]any{"id": siteID, "accountId": target.Account, "packageId": target.Package, "createdAt": stamp, "status": "active"}
	if !target.currentSite(site, siteID, stamp) {
		t.Fatal("current binding denied")
	}
	for k, v := range map[string]any{"accountId": target.Account + "2", "packageId": target.Package + "2", "id": siteID + "2", "createdAt": stamp.Add(time.Second), "status": "archived"} {
		old := site[k]
		site[k] = v
		if target.currentSite(site, siteID, stamp) {
			t.Errorf("accepted changed site %s", k)
		}
		site[k] = old
	}
}
