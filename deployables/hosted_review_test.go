package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

func TestGeneratedHostedPipeline(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg = "v1:deployables:package:demo"
	const acct = "v1:accounts:account:self"
	const user = "v1:identity:user:source-owner"
	const at = "2026-12-08T09:00:00Z"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleDeveloper})
	site := map[string]any{"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example", "packageId": pkg, "accountId": acct, "createdAt": at}
	source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": user, "accountId": acct, "createdAt": at, "repoUrl": "https://github.com/example/sample.git"}
	revision := strings.Repeat("a", 40)
	stage := map[string]any{"name": "private-stage", "steps": []any{map[string]any{"run": "private-command"}, map[string]any{"image": "private-image"}}}
	report := map[string]any{"sourceVersion": revision, "manifest": map[string]any{"pipeline": map[string]any{"stages": []any{stage}}}}
	run := map[string]any{"id": "v1:deployables:packageDeployment:latest", "packageId": pkg, "accountId": acct, "createdAt": at, "sourceVersion": revision, "report": report, "status": "succeeded"}
	runs := []map[string]any{run, {"id": "older", "packageId": pkg, "accountId": acct, "status": "succeeded"}}
	grants := map[string]bool{partPrefix + "deploy": true, "app:pipelines/repositories": true}
	review := pipelines.HostedReview{Revision: revision, Steps: 2, Fence: "private-fence"}
	var unavailable error
	calls := 0
	r := inventoryReader{pipelineReader: true, can: func(key string) bool { return grants[key] }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "packageDeployments":
			return runs, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}, hosted: func(_ context.Context, s pipelines.SourceTracking, latest map[string]any) (pipelines.HostedReview, error) {
		calls++
		if s.Repository() != "example/sample" || latest["id"] != run["id"] {
			t.Fatal("wrong hosted scope")
		}
		return review, unavailable
	}}
	read := func() (*operationPage, error) {
		return r.section(ctx, acct, map[string]any{"siteId": "web", "section": "tracking"})
	}
	page := func() *operationPage {
		t.Helper()
		v, err := read()
		if err != nil {
			t.Fatal(err)
		}
		for key, cmd := range v.changes {
			if !reviewedSectionAction(v, "", key, cmd) || changeEffects[key] == "" {
				t.Errorf("tracking action absent from discovery: %s", key)
			}
			if reviewedSectionAction(&operationPage{Section: "history"}, "", key, cmd) {
				t.Errorf("cross-section action: %s", key)
			}
		}
		raw, err := json.Marshal(v)
		if err != nil || strings.Contains(string(raw), "private-") {
			t.Fatal("private hosted details escaped")
		}
		return v
	}
	has := func(v *operationPage, op string) bool { _, ok := v.changes[op]; return ok }
	for _, tc := range []struct {
		state, op, label string
		archive          bool
	}{
		{"", "runPipeline", "Run pipeline", true},
		{"queued", "cancelPipeline", "Queued", false},
		{"running", "cancelPipeline", "Running", false},
		{"cancelling", "", "Cancellation requested", false},
		{"cleanup", "", "Cleanup", false},
		{"succeeded", "rerunPipeline", "Succeeded", true},
		{"failed", "rerunPipeline", "Failed", true},
		{"cancelled", "rerunPipeline", "Cancelled", true},
	} {
		if tc.state != "" {
			review.Status = pipelines.HostedStatus{State: tc.state, Attempt: 7, Version: 3}
			if tc.state == "running" {
				review.Status.Completed = 1
			}
			if tc.state == "succeeded" {
				review.Status.Completed = 2
			}
		}
		v := page()
		got := fmt.Sprint(v.Facts, v.Records)
		if !has(v, "checkSource") || has(v, "archiveSource") != tc.archive || !strings.Contains(got, tc.label) {
			t.Fatalf("wrong hosted status %q: %s", tc.state, got)
		}
		if tc.state == "running" && !strings.Contains(got, "1 of 2") {
			t.Fatal("missing progress")
		}
		for _, op := range []string{"runPipeline", "rerunPipeline", "cancelPipeline", "rerunFailedPipeline"} {
			if has(v, op) != (tc.op == op) {
				t.Fatal("unexpected hosted action", tc.state, op)
			}
		}
		if tc.op == "" {
			continue
		}
		action, ok := v.changes[tc.op].fields["hosted"].(pipelines.HostedReview)
		if !ok || action.Fence != review.Fence || action.Status != review.Status {
			t.Fatal("missing private review")
		}
		for _, entry := range v.Records {
			if entry.ID == tc.op && (!strings.Contains(entry.Note, revision) || (tc.op == "cancelPipeline" && !strings.Contains(entry.Note, "7")) || (tc.op != "cancelPipeline" && !strings.Contains(entry.Note, "operator"))) {
				t.Fatal("missing effect", tc.op)
			}
		}
		args := map[string]any{"revision": v.Revision, "operation": tc.op, "entry": "another-revision"}
		if _, err := v.apply(ctx, args, nil); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Fatal("client-supplied operands allowed")
		}
		delete(args, "entry")
		review.Fence += "x"
		changed := page()
		if changed.Revision == v.Revision {
			t.Fatal("stale review after hosted version change")
		}
		if _, err := changed.apply(ctx, args, nil); !errors.Is(err, inventoryDenied) {
			t.Fatal("stale confirmation accepted")
		}
	}
	previous := review
	review.Status = pipelines.HostedStatus{Attempt: 2, Version: 4, State: "failed", Completed: 1, FailedStep: 2}
	failed := page()
	if !has(failed, "rerunFailedPipeline") || !has(failed, "rerunPipeline") || !strings.Contains(fmt.Sprint(failed.Facts), "Step 2 failed") {
		t.Fatal("missing failed-step action or full rerun")
	}
	for _, op := range failed.Records {
		if op.ID == "rerunFailedPipeline" && (!strings.Contains(op.Note, revision) || !strings.Contains(op.Note, "step 2") || !strings.Contains(op.Note, "skipped")) {
			t.Fatal("operator needs exact retry scope")
		}
	}
	review.PreviousImage = true
	if v := page(); has(v, "rerunFailedPipeline") || has(v, "rerunPipeline") {
		t.Fatal("accepted stale image")
	}
	review.PreviousImage = false
	review.Status.FailedStep = 1
	review.Status.Completed = 0
	if v := page(); has(v, "rerunFailedPipeline") || !has(v, "rerunPipeline") {
		t.Fatal("duplicate full runs for first failed step")
	}
	review.Status = pipelines.HostedStatus{Attempt: 3, Version: 6, State: "queued", Reused: 1}
	if v := page(); !has(v, "cancelPipeline") || !strings.Contains(fmt.Sprint(v.Facts), "step 2") {
		t.Fatal("missing resume scope")
	}
	review = previous
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if v := page(); len(v.Records) > 0 || !strings.Contains(fmt.Sprint(v.Facts), "Cancelled") {
		t.Fatal("read-only hosted status")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	review = pipelines.HostedReview{}
	if v := page(); !has(v, "archiveSource") || !has(v, "checkSource") || len(v.Records) != 2 || strings.Contains(fmt.Sprint(v.Facts), "Hosted pipeline") {
		t.Fatal("disabled hosting changed tracking")
	}
	for _, bad := range []pipelines.HostedReview{
		{Fence: "private-fence", Revision: "private-revision", Steps: 2},
		{Fence: "private-fence", Revision: strings.Repeat("b", 40), Steps: 2},
		{Fence: "private-fence", Revision: revision, Steps: 1},
		{Fence: "private-fence", Revision: revision, Steps: 2, Status: pipelines.HostedStatus{State: "private-state", Attempt: 1, Version: 1}},
		{Fence: "private-fence", Revision: revision, Steps: 2, Status: pipelines.HostedStatus{State: "running", Attempt: 1, Version: 1, Completed: 3}},
		{},
	} {
		review = bad
		if review.Fence == "" {
			unavailable = errors.New("private-error")
		}
		if v := page(); !has(v, "checkSource") || len(v.Records) != 1 || !strings.Contains(fmt.Sprint(v.Facts), "unavailable") {
			t.Fatal("unverified hosted state allowed")
		}
	}
	before := calls
	for grant := range grants {
		grants[grant] = false
		if _, err := read(); err == nil {
			t.Fatal("missing grant", grant)
		}
		grants[grant] = true
	}
	source["ownerUserId"] = "other"
	if _, err := read(); err == nil {
		t.Fatal("non-owner tracking")
	}
	source["ownerUserId"] = user
	source["status"] = "archived"
	if v := page(); !has(v, "restoreSource") || len(v.Records) != 1 {
		t.Fatal("archived source action")
	}
	source["status"] = "active"
	runs = nil
	page()
	if calls != before {
		t.Fatal("consulted hosted pipeline without authority or analysis")
	}
}
