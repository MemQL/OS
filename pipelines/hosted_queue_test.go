package pipelines

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

func queueTestTarget() HostedTarget {
	return HostedTarget{
		Account: "v1:accounts:account:self", Package: "v1:deployables:package:docs",
		Owner: "v1:identity:user:creator", Deployment: "v1:deployables:packageDeployment:auto-" + strings.Repeat("1", 64),
		Revision: strings.Repeat("a", 40), Archive: "sha256:" + strings.Repeat("c", 64), Image: "registry.test/pipelines/tool@sha256:" + strings.Repeat("b", 64), Steps: 3,
	}
}

// Invalid inputs must be rejected before a database read or a write.
type queueRefuseConnection struct{ calls int }

func (c *queueRefuseConnection) Connect(context.Context) (driver.Conn, error) {
	c.calls++
	return nil, errors.New("unavailable")
}
func (*queueRefuseConnection) Driver() driver.Driver { return nil }

func TestHostedQueueChecksTargetBeforeAccess(t *testing.T) {
	ctx := context.Background()
	blocker := &queueRefuseConnection{}
	db := sql.OpenDB(blocker)
	defer db.Close()
	queue := HostedQueue{DB: db}
	queued := HostedStatus{Attempt: 1, Version: 1, State: "queued"}
	running := HostedStatus{Attempt: 1, Version: 2, State: "running"}
	target := queueTestTarget()
	for _, size := range []int{1, 64} {
		target.Steps = size
		if !target.valid() {
			t.Fatal("rejected valid target", size)
		}
	}
	invalid := []func(*HostedTarget){
		func(t *HostedTarget) { t.Account = "self" },
		func(t *HostedTarget) { t.Account += ":other" },
		func(t *HostedTarget) { t.Package = "v1:deployables:package:" },
		func(t *HostedTarget) { t.Package += "\n" },
		func(t *HostedTarget) { t.Owner = t.Package },
		func(t *HostedTarget) { t.Owner += " " },
		func(t *HostedTarget) { t.Deployment = t.Package },
		func(t *HostedTarget) { t.Deployment = "v1:deployables:packageDeployment:" + strings.Repeat("a", 129) },
		func(t *HostedTarget) { t.Revision = strings.Repeat("A", 40) },
		func(t *HostedTarget) { t.Revision = "main" },
		func(t *HostedTarget) { t.Image = "registry.test/tool:latest" },
		func(t *HostedTarget) { t.Image += "a" },
		func(t *HostedTarget) { t.Archive = "" },
		func(t *HostedTarget) { t.Archive = strings.Repeat("a", 64) },
		func(t *HostedTarget) { t.Archive = "sha256:" + strings.Repeat("A", 64) },
		func(t *HostedTarget) { t.Steps = 0 },
		func(t *HostedTarget) { t.Steps = 65 },
	}
	for i, breakTarget := range invalid {
		bad := target
		breakTarget(&bad)
		if bad.valid() {
			t.Fatal("accepted invalid target", i)
		}
		if _, err := queue.Latest(ctx, bad); err == nil {
			t.Fatal("allowed read", i)
		}
		if _, err := queue.Request(ctx, bad, HostedStatus{}, "runPipeline"); err == nil {
			t.Fatal("allowed request", i)
		}
		if _, err := queue.Claim(ctx, bad, queued); err == nil {
			t.Fatal("allowed claim", i)
		}
		if _, err := queue.Report(ctx, bad, running, "failed", 0); err == nil {
			t.Fatal("allowed report", i)
		}
	}
	if _, err := queue.Request(ctx, target, running, "rerunPipeline"); err == nil {
		t.Fatal("restarted a running attempt")
	}
	if _, err := queue.Claim(ctx, target, running); err == nil {
		t.Fatal("reclaimed a running attempt")
	}
	if _, err := queue.Report(ctx, target, queued, "running", 1); err == nil {
		t.Fatal("reported progress without claiming")
	}
	if blocker.calls != 0 {
		t.Fatal("invalid request reached database")
	}
	if got, err := queue.Latest(ctx, target); err == nil || got != (HostedStatus{}) || blocker.calls == 0 {
		t.Fatal("database error looked like absent history")
	}
	if _, err := (HostedQueue{}).Request(ctx, target, HostedStatus{}, "runPipeline"); err == nil {
		t.Fatal("accepted request without a database")
	}
}

func TestHostedQueueActions(t *testing.T) {
	tests := []struct {
		status HostedStatus
		want   string
	}{
		{HostedStatus{}, "runPipeline"},
		{HostedStatus{Attempt: 1, Version: 1, State: "queued", Completed: 0}, "cancelPipeline"},
		{HostedStatus{Attempt: 1, Version: 2, State: "running", Completed: 2}, "cancelPipeline"},
		{HostedStatus{Attempt: 1, Version: 3, State: "cancelling", Completed: 2}, ""},
		{HostedStatus{Attempt: 1, Version: 4, State: "cancelled", Completed: 2}, "rerunPipeline"},
		{HostedStatus{Attempt: 2, Version: 7, State: "failed", Completed: 1}, "rerunPipeline"},
		{HostedStatus{Attempt: 3, Version: 8, State: "succeeded", Completed: 2}, "rerunPipeline"},
		{HostedStatus{Attempt: 3, Version: 9, State: "cleanup", Completed: 0}, ""},
		{HostedStatus{Attempt: 3, Version: 10, State: "unknown", Completed: 0}, ""},
		{HostedStatus{Attempt: 1, Version: 0, State: "", Completed: 0}, ""},
		{HostedStatus{Attempt: 0, Version: 1, State: "queued", Completed: 0}, ""},
		{HostedStatus{Attempt: 1, Version: 0, State: "queued", Completed: 0}, ""},
		{HostedStatus{Attempt: 1, Version: 1, State: "queued", Completed: 1}, ""},
		{HostedStatus{Attempt: 1, Version: 1, State: "running", Completed: -1}, ""},
		{HostedStatus{Attempt: 1, Version: 1, State: "failed", Completed: 65}, ""},
		{HostedStatus{Attempt: 1, Version: 1, State: "succeeded", Completed: 0}, ""},
	}
	for _, tc := range tests {
		for _, action := range []string{"runPipeline", "rerunPipeline", "cancelPipeline", "cancel", "claim", "cleanup"} {
			if tc.status.Allows(action) != (tc.want == action) {
				t.Fatalf("unexpected permission for %q on %+v", action, tc.status)
			}
		}
	}
}

func TestHostedQueueWorkerTransitions(t *testing.T) {
	for _, from := range []string{"queued", "running", "cancelling", "cleanup", "failed", "succeeded", "cancelled", "unknown"} {
		current := HostedStatus{Attempt: 1, Version: 2, State: from, Completed: 1}
		if from == "queued" {
			current.Completed = 0
		}
		for _, to := range []string{"queued", "running", "cancelling", "cleanup", "failed", "succeeded", "cancelled", "unknown"} {
			for completed := -1; completed <= 4; completed++ {
				want := false
				switch from {
				case "running":
					switch to {
					case "running":
						want = completed > 1 && completed <= 3
					case "succeeded":
						want = completed == 3
					case "failed", "cleanup", "cancelled":
						want = completed >= 1 && completed <= 3
					}
				case "cancelling":
					want = (to == "cancelled" || to == "cleanup") && completed >= 1 && completed <= 3
				case "cleanup":
					want = (to == "failed" || to == "cancelled") && completed == 1
				}
				if current.permitsReport(to, completed, 3) != want {
					t.Fatalf("unexpected transition %s to %s at %d", from, to, completed)
				}
			}
		}
	}
}

func TestHostedQueueScopedLookup(t *testing.T) {
	ctx := context.Background()
	blocker := &queueRefuseConnection{}
	db := sql.OpenDB(blocker)
	defer db.Close()
	queue := HostedQueue{DB: db}
	target := queueTestTarget()
	if _, _, err := queue.Lookup(ctx, target); err == nil {
		t.Fatal("lookup silently ignored provided digest")
	}
	target.Archive = ""
	for _, id := range []string{"", "app", target.Deployment, target.Package + ":extra"} {
		if _, err := queue.Busy(ctx, id); err == nil {
			t.Fatal("unscoped busy check")
		}
		if _, _, err := queue.Queued(ctx, id, 1); err == nil {
			t.Fatal("unscoped queued lookup")
		}
		invalid := target
		invalid.Package = id
		if _, _, err := queue.Lookup(ctx, invalid); err == nil {
			t.Fatal("unscoped deployment lookup")
		}
	}
	for _, version := range []int64{0, -1} {
		if _, _, err := queue.Queued(ctx, target.Package, version); err == nil {
			t.Fatal("accepted invalid queue version")
		}
	}
	if blocker.calls != 0 {
		t.Fatal("invalid scope reached database")
	}
	if _, err := queue.Busy(ctx, target.Package); err == nil {
		t.Fatal("database failure treated as idle")
	}
	if _, _, err := queue.Queued(ctx, target.Package, 1); err == nil {
		t.Fatal("database failure treated as queued")
	}
	if _, _, err := queue.Lookup(ctx, target); err == nil {
		t.Fatal("database failure treated as no history")
	}
	if blocker.calls != 3 {
		t.Fatal("valid query was refused before database access")
	}
}

func TestHostedFailedStepEligibility(t *testing.T) {
	failed := HostedStatus{Attempt: 2, Version: 44, State: "failed", Completed: 1, FailedStep: 2}
	if !failed.ValidFor(3) || !failed.Allows("rerunFailedPipeline") || !failed.Allows("rerunPipeline") {
		t.Fatal("verified second step failure needs both rerun choices")
	}
	for _, bad := range []HostedStatus{
		{Attempt: 2, Version: 44, State: "failed", Completed: 1},
		{Attempt: 2, Version: 44, State: "failed", FailedStep: 1},
		{Attempt: 2, Version: 44, State: "failed", Completed: 1, FailedStep: 3},
		{Attempt: 2, Version: 44, State: "failed", Completed: 1, FailedStep: 2, Reused: 2},
		{Attempt: 2, Version: 44, State: "cancelled", Completed: 1, FailedStep: 2},
		{Attempt: 2, Version: 44, State: "cleanup", Completed: 1, FailedStep: 2},
	} {
		if bad.Allows("rerunFailedPipeline") {
			t.Fatalf("allowed unverified partial rerun %+v", bad)
		}
	}
	if failed.ValidFor(1) {
		t.Fatal("failed step outside declaration")
	}
	if (HostedStatus{Attempt: 1, Version: 1, State: "queued", Reused: 1}).ValidFor(2) {
		t.Fatal("initial run skipped a step")
	}
	if (HostedStatus{Attempt: 2, Version: 1, State: "queued", Reused: 2}).ValidFor(2) {
		t.Fatal("queued attempt skipped all steps")
	}
}
