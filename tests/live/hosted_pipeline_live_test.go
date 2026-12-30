//go:build live

package live

import (
	"context"
	"database/sql"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/pipelines"
	"github.com/uptrace/bun/driver/pgdriver"
	"os"
	"strings"
	"sync"
	"testing"
)

func hostedTestQueue(t *testing.T) pipelines.HostedQueue {
	t.Helper()
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	t.Cleanup(func() { db.Close() })
	schema, err := os.ReadFile("pipelines/hosted_queue.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	return pipelines.HostedQueue{DB: db}
}

func TestHostedQueueLive(t *testing.T) {
	ctx := context.Background()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "hosted pipeline requests"))
	q := hostedTestQueue(t)
	target := pipelines.HostedTarget{Account: "v1:accounts:account:self", Package: "v1:deployables:package:sample", Owner: "v1:identity:user:author", Deployment: "v1:deployables:packageDeployment:attempt", Revision: strings.Repeat("c", 40), Image: "local.example/worker@sha256:" + strings.Repeat("a", 64), Steps: 2, Archive: "sha256:" + strings.Repeat("b", 64)}
	type status = pipelines.HostedStatus
	compete := func(fn func() (status, error)) status {
		t.Helper()
		results := make(chan status, 6)
		var wg sync.WaitGroup
		for range cap(results) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if out, err := fn(); err == nil {
					results <- out
				}
			}()
		}
		wg.Wait()
		if len(results) != 1 {
			t.Fatalf("expected a single winner, got %d", len(results))
		}
		return <-results
	}
	queued := compete(func() (status, error) { return q.Request(ctx, target, status{}, "runPipeline") })
	other := target
	other.Deployment += "2"
	if _, err := q.Request(ctx, other, status{}, "runPipeline"); err == nil {
		t.Fatal("concurrent package accepted")
	}
	if _, _, err := q.Queued(ctx, other.Package+"2", queued.Version); err == nil {
		t.Fatal("wrong scope")
	}
	if got, st, err := q.Queued(ctx, target.Package, queued.Version); err != nil || got != target || st != queued {
		t.Fatal("wrong operator claim")
	}
	running := compete(func() (status, error) { return q.Claim(ctx, target, queued) })
	if _, err := q.Request(ctx, target, queued, "cancelPipeline"); err == nil {
		t.Fatal("stale cancellation")
	}
	next, err := q.Report(ctx, target, running, "running", 1)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := q.Request(ctx, target, next, "cancelPipeline")
	if err != nil || stop.State != "cancelling" {
		t.Fatal("cancel request")
	}
	if _, err = q.Report(ctx, target, next, "succeeded", 2); err == nil {
		t.Fatal("ignored cancellation")
	}
	blocked, err := q.Report(ctx, target, stop, "cleanup", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.Request(ctx, target, blocked, "rerunPipeline"); err == nil {
		t.Fatal("rerun before cleanup")
	}
	if busy, err := q.Busy(ctx, target.Package); err != nil || !busy {
		t.Fatal("lost active work")
	}
	done, err := q.Report(ctx, target, blocked, "cancelled", 1)
	if err != nil {
		t.Fatal(err)
	}
	again := compete(func() (status, error) { return q.Request(ctx, target, done, "rerunPipeline") })
	if again.Attempt != 2 || again.Completed != 0 {
		t.Fatal("wrong attempt")
	}
	if _, err = q.Claim(ctx, target, queued); err == nil {
		t.Fatal("replayed claim")
	}
	if final, err := q.Request(ctx, target, again, "cancelPipeline"); err != nil || final.State != "cancelled" {
		t.Fatal("queued cancellation")
	}
	if busy, err := q.Busy(ctx, target.Package); err != nil || busy {
		t.Fatal("cancelled work blocks package")
	}
	last, err := q.Request(ctx, other, status{}, "runPipeline")
	if err != nil {
		t.Fatal("second deployment", err)
	}
	// Closing what is queued leaves alone what a worker has claimed.
	if last, err = q.Claim(ctx, other, last); err != nil {
		t.Fatal(err)
	}
	third := other
	third.Package, third.Deployment = other.Package+"3", other.Deployment+"3"
	if _, err = q.Request(ctx, third, status{}, "runPipeline"); err != nil {
		t.Fatal(err)
	}
	if err = q.CloseQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if now, err := q.Latest(ctx, other); err != nil || now != last {
		t.Errorf("the claimed attempt is %+v, %v", now, err)
	}
	if now, err := q.Latest(ctx, third); err != nil || now.State != "cancelled" {
		t.Errorf("the queued attempt is %+v, %v", now, err)
	}
}

func TestHostedFailedStepLive(t *testing.T) {
	ctx := t.Context()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "hosted failed step retry"))
	q := hostedTestQueue(t)
	target := pipelines.HostedTarget{
		Account: "v1:accounts:account:self", Package: "v1:deployables:package:docs",
		Owner: "v1:identity:user:operator", Deployment: "v1:deployables:packageDeployment:analyzed",
		Revision: strings.Repeat("a", 40), Image: "local.example/runner@sha256:" + strings.Repeat("b", 64),
		Archive: "sha256:" + strings.Repeat("c", 64), Steps: 3,
	}
	type status = pipelines.HostedStatus
	must := func(s status, err error) status {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	job := must(q.Request(ctx, target, status{}, "runPipeline"))
	running := must(q.Claim(ctx, target, job))
	first := must(q.Report(ctx, target, running, "running", 1))
	bad := must(q.Report(ctx, target, first, "failed", 1))
	if _, err := q.Request(ctx, target, bad, "rerunFailedPipeline"); err == nil {
		t.Fatal("transport failure marked eligible")
	}
	full := must(q.Request(ctx, target, bad, "rerunPipeline"))
	running = must(q.Claim(ctx, target, full))
	first = must(q.Report(ctx, target, running, "running", 1))
	failed := must(q.ReportStepFailure(ctx, target, first))
	if failed.FailedStep != 2 || !failed.Allows("rerunFailedPipeline") || must(q.Latest(ctx, target)) != failed {
		t.Fatal("lost failure evidence")
	}
	forged := failed
	forged.FailedStep = 0
	if _, err := q.Request(ctx, target, forged, "rerunPipeline"); err == nil {
		t.Fatal("accepted changed failure evidence")
	}
	for _, alter := range []func(*pipelines.HostedTarget){
		func(t *pipelines.HostedTarget) { t.Archive = "sha256:" + strings.Repeat("f", 64) },
		func(t *pipelines.HostedTarget) { t.Image = "local.example/runner@sha256:" + strings.Repeat("d", 64) },
		func(t *pipelines.HostedTarget) { t.Revision = strings.Repeat("f", 40) },
		func(t *pipelines.HostedTarget) { t.Steps = 4 },
	} {
		changed := target
		alter(&changed)
		if _, err := q.Request(ctx, changed, failed, "rerunFailedPipeline"); err == nil {
			t.Fatal("accepted another target")
		}
	}
	retry := must(q.Request(ctx, target, failed, "rerunFailedPipeline"))
	if retry.Attempt != 3 || retry.Completed != 0 || retry.Reused != 1 || retry.FailedStep != 0 {
		t.Fatal("unexpected partial attempt")
	}
	if _, err := q.Request(ctx, target, failed, "rerunFailedPipeline"); err == nil {
		t.Fatal("replayed retry")
	}
	forged = retry
	forged.Reused = 0
	if _, err := q.Claim(ctx, target, forged); err == nil {
		t.Fatal("accepted changed prefix")
	}
	active := must(q.Claim(ctx, target, retry))
	if active.Completed != 1 || active.Reused != 1 {
		t.Fatal("missing confirmed success")
	}
	progress := must(q.Report(ctx, target, active, "running", 2))
	nextFailure := must(q.ReportStepFailure(ctx, target, progress))
	retry = must(q.Request(ctx, target, nextFailure, "rerunFailedPipeline"))
	if retry.Reused != 2 {
		t.Fatal("lost new progress")
	}
	active = must(q.Claim(ctx, target, retry))
	blocked := must(q.Report(ctx, target, active, "cleanup", 2))
	if _, err := q.ReportStepFailure(ctx, target, blocked); err == nil {
		t.Fatal("recorded failure with incomplete cleanup")
	}
	resolved := must(q.Report(ctx, target, blocked, "failed", 2))
	if resolved.Allows("rerunFailedPipeline") {
		t.Fatal("operator recovery granted a retry")
	}
	full = must(q.Request(ctx, target, resolved, "rerunPipeline"))
	if full.Reused != 0 || full.Completed != 0 {
		t.Fatal("full rerun skipped steps")
	}
	active = must(q.Claim(ctx, target, full))
	progress = must(q.Report(ctx, target, active, "running", 1))
	stop := must(q.Request(ctx, target, progress, "cancelPipeline"))
	if _, err := q.ReportStepFailure(ctx, target, progress); err == nil {
		t.Fatal("failure overrode cancellation")
	}
	must(q.Report(ctx, target, stop, "cancelled", 1))
}
