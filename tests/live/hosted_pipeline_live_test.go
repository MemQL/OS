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
	if _, err = q.Request(ctx, other, status{}, "runPipeline"); err != nil {
		t.Fatal("second deployment", err)
	}
}
