package pipelines

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type dispatchQueue struct {
	*workerQueue
	stale bool
}

func (q dispatchQueue) Queued(ctx context.Context, pkg string, version int64) (HostedTarget, HostedStatus, error) {
	if err := ctx.Err(); err != nil || pkg != q.target.Package || version != q.status.Version || q.status.State != "queued" {
		return HostedTarget{}, HostedStatus{}, workerFault
	}
	s := q.status
	if q.stale {
		s.Version++
	}
	return q.target, s, nil
}

func dispatchFixture(t *testing.T) (HostedDispatcher, dispatchQueue, *runRecords) {
	t.Helper()
	archive := runnerArchive(t, pipelineBlock)
	q := dispatchQueue{workerQueue: workerFixture(archive)}
	r := testRunner(t)
	r.Context, r.Kubeconfig = "", ""
	records, err := openRecords(r.Records)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(records.close)
	return HostedDispatcher{Runner: r, Account: q.target.Account, Owner: q.target.Owner, Package: q.target.Package, Control: noCluster(t), Read: func(_ context.Context, target HostedTarget) ([]byte, error) {
		if target != q.target {
			t.Fatal("read outside reviewed target")
		}
		return archive, nil
	}}, q, records
}

func TestHostedDispatchRequiresDedicatedPrivateDirectory(t *testing.T) {
	d, _, records := dispatchFixture(t)
	if !records.lockWorker() {
		t.Fatal("worker did not lock its record volume")
	}
	blocker := &queueRefuseConnection{}
	db := sql.OpenDB(blocker)
	defer db.Close()
	d.Queue = HostedQueue{DB: db}
	if started, _ := d.Dispatch(t.Context()); started || blocker.calls != 0 {
		t.Fatal("second worker reached the queue")
	}
	records.close()
	for _, bad := range []func(*HostedDispatcher){
		func(d *HostedDispatcher) { d.Runner.Namespace = "default" },
		func(d *HostedDispatcher) { d.Runner.Image = "unpinned" },
		func(d *HostedDispatcher) { d.Account = "self" },
		func(d *HostedDispatcher) { d.Owner = d.Account },
		func(d *HostedDispatcher) { d.Package = "*" },
		func(d *HostedDispatcher) { d.Read = nil },
		func(d *HostedDispatcher) { d.Control = nil },
		func(d *HostedDispatcher) { d.Runner.Records = "." },
	} {
		invalid := d
		bad(&invalid)
		if started, err := invalid.Dispatch(t.Context()); started || err == nil || blocker.calls != 0 {
			t.Fatal("invalid worker reached queue")
		}
	}
	if started, err := d.Dispatch(t.Context()); err == nil || started || blocker.calls == 0 || strings.Contains(err.Error(), "private-issue") {
		t.Fatal("missing queue was not handled safely")
	}
}

func TestHostedDispatchRefusesScopeAndStaleSelection(t *testing.T) {
	for _, mode := range []string{"account", "owner", "package", "image", "stale", "digest", "read", "cancelled", "confirmation"} {
		t.Run(mode, func(t *testing.T) {
			d, q, records := dispatchFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d.Read = func(_ context.Context, _ HostedTarget) ([]byte, error) {
				switch mode {
				case "digest":
					return []byte("bad"), nil
				case "read":
					return nil, workerFault
				}
				t.Fatal("read without exact authorization")
				return nil, nil
			}
			switch mode {
			case "account":
				d.Account += "2"
			case "owner":
				d.Owner += "2"
			case "package":
				d.Package += "2"
			case "image":
				d.Runner.Image = strings.Replace(d.Runner.Image, "pipeline", "other", 1)
			case "stale":
				q.stale = true
			case "cancelled":
				cancel()
			}
			s := q.status
			err := d.process(ctx, records, q, q.target, s, mode == "confirmation")
			if err == nil || strings.Contains(err.Error(), "private-issue") || q.status != s {
				t.Fatal("claimed or leaked a refused request")
			}
			if files, err := os.ReadDir(d.Runner.Records); err != nil || len(files) > 0 {
				t.Fatal("created run without claim")
			}
		})
	}
}

func TestHostedDispatchPersistsBeforeCreatingResources(t *testing.T) {
	d, q, records := dispatchFixture(t)
	var id string
	var jobs, inputs, deletes int
	d.Control = func(_ context.Context, data []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "create -f":
			var obj struct {
				Kind     string
				Metadata struct{ Labels map[string]string }
			}
			if err := json.Unmarshal(data, &obj); err != nil {
				t.Fatal(err)
			}
			id = obj.Metadata.Labels["memql.io/pipeline-run"]
			run := loadRun(t, d.Runner, id)
			if run.Deployment != q.target.Deployment || run.Attempt != q.status.Attempt || !run.CleanupPending || q.status.State != "running" {
				t.Fatal("missing recovery record")
			}
			if obj.Kind == "Secret" {
				if !run.Steps[inputs].InputPending || run.Steps[inputs].UID != "job-uid" {
					t.Fatal("input creation not fenced")
				}
				inputs++
				return []byte("secret-uid"), nil
			}
			jobs++
			return []byte("job-uid"), nil
		case "get job":
			if loadRun(t, d.Runner, id).Steps[jobs-1].InputPending {
				t.Fatal("confirmed input marked uncertain")
			}
			return []byte(`{"metadata":{"uid":"job-uid"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), nil
		case "get jobs,secrets":
			return nil, nil
		}
		if args[0] != "delete" || !strings.Contains(string(data), `"uid":"job-uid"`) {
			t.Fatal("unsafe delete")
		}
		deletes++
		return nil, nil
	}
	if err := d.process(t.Context(), records, q, q.target, q.status, false); err != nil {
		t.Fatal(err)
	}
	if q.status.State != "succeeded" || jobs != 2 || inputs != 2 || deletes != 2 {
		t.Fatal("incomplete dispatch")
	}
	if err := d.process(t.Context(), records, q, q.target, q.status, false); err == nil || jobs != 2 {
		t.Fatal("replayed a completed attempt")
	}
}

// Simulate a process exit at a cluster boundary. No final state or cleanup
// arrives, so only the durable private record can identify this claim.
func interruptDispatch(t *testing.T, d HostedDispatcher, q dispatchQueue, records *runRecords, at string) string {
	t.Helper()
	var id string
	d.Control = func(_ context.Context, data []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			if at == "start" {
				panic("stop")
			}
			return []byte(denyPolicy), nil
		case "create -f":
			var obj struct {
				Kind     string
				Metadata struct{ Labels map[string]string }
			}
			if err := json.Unmarshal(data, &obj); err != nil {
				t.Fatal(err)
			}
			id = obj.Metadata.Labels["memql.io/pipeline-run"]
			if at == obj.Kind {
				panic("stop")
			}
			return []byte("job-uid"), nil
		case "get job":
			panic("stop")
		}
		t.Fatal("unexpected call")
		return nil, nil
	}
	func() {
		defer func() {
			if recover() != "stop" {
				t.Fatal("missing crash")
			}
		}()
		_ = d.process(t.Context(), records, q, q.target, q.status, false)
	}()
	if q.status.State != "running" {
		t.Fatal("interrupted attempt released")
	}
	return id
}

func TestHostedRecoveryUsesOnlyVerifiedRecord(t *testing.T) {
	for _, mode := range []string{"start", "running", "cancelling", "cleanup", "missing", "linked", "otherJob", "otherAttempt", "otherNamespace", "missingSteps", "missingIdentity", "stale", "Job", "Secret", "deleteFailed", "notEmpty"} {
		t.Run(mode, func(t *testing.T) {
			d, q, records := dispatchFixture(t)
			id := interruptDispatch(t, d, q, records, mode)
			path := filepath.Join(d.Runner.Records, id+".json")
			switch mode {
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "linked":
				if err := os.Rename(path, path+".other"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path+".other", path); err != nil {
					t.Fatal(err)
				}
			case "otherJob", "otherAttempt", "otherNamespace", "missingSteps", "missingIdentity":
				run := loadRun(t, d.Runner, id)
				switch mode {
				case "missingSteps":
					run.Steps = nil
					run.CleanupPending = false
				case "missingIdentity":
					run.Steps[0].Job = ""
					run.Steps[0].UID = ""
				case "otherJob":
					run.Steps[0].Job = "other"
				case "otherAttempt":
					run.Attempt++
				case "otherNamespace":
					run.Namespace = "default"
				}
				if err := records.save(&run); err != nil {
					t.Fatal(err)
				}
			case "cleanup", "cancelling":
				q.status.State = mode
			}
			selected := q.status
			if mode == "stale" {
				selected.Version--
			}
			d.Read = func(context.Context, HostedTarget) ([]byte, error) { t.Fatal("recovery read archive"); return nil, nil }
			deletes, empty := 0, 0
			d.Control = func(_ context.Context, data []byte, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "get jobs,secrets":
					if !strings.Contains(strings.Join(args, " "), "memql.io/pipeline-run=run-") {
						t.Fatal("unscoped list")
					}
					empty++
					if mode == "notEmpty" {
						return []byte("job/present"), nil
					}
					return nil, nil
				case "get jobs":
					return []byte("job/present"), nil
				}
				if args[0] != "delete" || !strings.HasSuffix(args[1], "/"+id+"-00") || !strings.Contains(string(data), `"uid":"job-uid"`) {
					t.Fatal("unexpected recovery action")
				}
				deletes++
				if mode == "deleteFailed" {
					return nil, workerFault
				}
				return nil, nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			err := d.process(ctx, records, q, q.target, selected, false)
			switch mode {
			case "running", "start", "cleanup", "cancelling":
				want := "failed"
				if mode == "cancelling" {
					want = "cancelled"
				}
				if err != nil || q.status.State != want || mode != "start" && deletes != 1 {
					t.Fatalf("did not recover safely %v %v", q.status, err)
				}
				if mode != "start" && (empty == 0 || loadRun(t, d.Runner, id).CleanupPending) {
					t.Fatal("incomplete cleanup")
				}
			case "Secret", "Job", "deleteFailed", "notEmpty":
				if err == nil || q.status.State != "cleanup" && q.status.State != "running" || mode == "Job" && deletes > 0 || mode == "Secret" && deletes != 1 {
					t.Fatalf("released uncertainty %v, deletes=%d", q.status, deletes)
				}
			default:
				if err == nil || deletes != 0 || empty != 0 || q.status.State != "running" {
					t.Fatal("unverified recovery")
				}
			}
		})
	}
}

func TestHostedRecoveryUncertainCreateRequiresExplicitStableAbsence(t *testing.T) {
	d, q, records := dispatchFixture(t)
	id := interruptDispatch(t, d, q, records, "Job")
	q.status.State = "cleanup"
	var reads int
	d.Control = func(_ context.Context, _ []byte, args ...string) ([]byte, error) {
		if args[0] != "get" {
			t.Fatal("unknown UID must never be deleted")
		}
		switch args[1] {
		case "jobs":
			if args[2] != id+"-00" {
				t.Fatal("wrong job")
			}
		case "jobs,secrets":
			reads++
			if reads == 2 {
				return nil, errors.New("unavailable")
			}
		default:
			t.Fatal(fmt.Sprint(args))
		}
		return nil, nil
	}
	if err := d.process(t.Context(), records, q, q.target, q.status, true); err == nil || q.status.State != "cleanup" || reads != 2 {
		t.Fatal("accepted a single absence check")
	}
	if err := d.process(t.Context(), records, q, q.target, q.status, true); err != nil || q.status.State != "failed" || reads != 4 {
		t.Fatal("could not close verified interruption")
	}
}

func TestHostedDispatchShutdownCleansBeforeClosing(t *testing.T) {
	d, q, records := dispatchFixture(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var checked bool
	d.Control = func(call context.Context, data []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "create -f":
			return []byte("known-uid"), nil
		case "get job":
			stop()
			return nil, call.Err()
		case "get jobs,secrets":
			if call.Err() != nil || q.status.State != "running" {
				t.Fatal("cleanup stopped or released too soon")
			}
			checked = true
			return nil, nil
		}
		if args[0] != "delete" || call.Err() != nil || !strings.Contains(string(data), `"uid":"known-uid"`) {
			t.Fatal("skipped UID-fenced deletion")
		}
		return nil, nil
	}
	if err := d.process(ctx, records, q, q.target, q.status, false); !errors.Is(err, context.Canceled) || !checked || q.status.State != "cancelled" {
		t.Fatal("shutdown failed to drain and acknowledge cancellation")
	}
}

func TestHostedDispatchBeforeAnyMarkerStaysBlocked(t *testing.T) {
	d, q, records := dispatchFixture(t)
	q.status.State = "running"
	if err := d.process(t.Context(), records, q, q.target, q.status, false); err == nil || q.status.State != "running" {
		t.Fatal("missing record treated as a clean shutdown")
	}
	if err := d.process(t.Context(), records, q, q.target, q.status, true); err == nil || q.status.State != "running" {
		t.Fatal("override without a private record")
	}
}

func TestDispatchLockCannotFollowLinks(t *testing.T) {
	d, _, r := dispatchFixture(t)
	if err := os.Symlink("other", filepath.Join(d.Runner.Records, ".dispatch.lock")); err != nil {
		t.Fatal(err)
	}
	if r.lockWorker() {
		t.Error("accepted substituted lock file")
	}
}
