package pipelines

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func workerTarget(archive []byte) HostedTarget {
	return HostedTarget{Account: "v1:accounts:account:self", Package: "v1:deployables:package:sample", Owner: "v1:identity:user:operator", Deployment: "v1:deployables:packageDeployment:sample-run", Revision: strings.Repeat("a", 40), Archive: fmt.Sprintf("sha256:%x", sha256.Sum256(archive)), Image: runnerImage, Steps: 2}
}

type workerQueue struct {
	mu       sync.Mutex
	target   HostedTarget
	status   HostedStatus
	reports  []string
	mode     string
	failPoll bool
}

func workerFixture(archive []byte) *workerQueue {
	return &workerQueue{target: workerTarget(archive), status: HostedStatus{Attempt: 7, Version: 11, State: "queued"}}
}

var workerFault = errors.New("private-issue")

func (q *workerQueue) Latest(ctx context.Context, t HostedTarget) (HostedStatus, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ctx.Err() != nil || q.target != t {
		return HostedStatus{}, workerFault
	}
	if q.failPoll {
		q.failPoll = false
		return HostedStatus{}, workerFault
	}
	return q.status, nil
}
func (q *workerQueue) Claim(ctx context.Context, t HostedTarget, s HostedStatus) (HostedStatus, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ctx.Err() != nil || q.target != t || q.status != s || s.State != "queued" {
		return HostedStatus{}, workerFault
	}
	q.status.State = "running"
	q.status.Version++
	if q.mode == "badClaim" {
		q.status.Attempt++
	}
	return q.status, nil
}
func (q *workerQueue) Report(ctx context.Context, t HostedTarget, s HostedStatus, state string, n int) (HostedStatus, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ctx.Err() != nil || q.target != t || q.status != s || n < s.Completed || n > t.Steps {
		return HostedStatus{}, workerFault
	}
	if q.mode == "progressFailure" && state == "running" {
		return HostedStatus{}, workerFault
	}
	if q.mode == "lateCancel" && state == "succeeded" {
		q.status.State = "cancelling"
		q.status.Version++
		return HostedStatus{}, workerFault
	}
	if s.State == "cancelling" && state != "cancelled" && state != "cleanup" {
		return HostedStatus{}, workerFault
	}
	if q.mode == "lostFinal" && state == "succeeded" {
		return HostedStatus{}, workerFault
	}
	q.status.State = state
	q.status.Completed = n
	q.status.Version++
	q.reports = append(q.reports, fmt.Sprintf("%s:%d", state, n))
	return q.status, nil
}

func TestHostedWorkerRefusesInvalidOrDuplicateWork(t *testing.T) {
	r := testRunner(t)
	archive := runnerArchive(t, pipelineBlock)
	for _, test := range []string{"duplicate", "stale", "malformed", "digest", "image", "otherPlan", "wrongClaim", "cancelledContext", "otherAttempt"} {
		t.Run(test, func(t *testing.T) {
			q := workerFixture(archive)
			target, expected := q.target, q.status
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch test {
			case "duplicate":
				q.status.State = "running"
			case "stale":
				expected.Version--
			case "otherAttempt":
				expected.Attempt--
			case "malformed":
				target.Revision = "bad"
				q.target = target
			case "digest":
				target.Archive = "sha256:" + strings.Repeat("a", 64)
				q.target = target
			case "image":
				target.Image = strings.Replace(target.Image, "pipeline", "different", 1)
				q.target = target
			case "otherPlan":
				target.Steps = 1
				q.target = target
			case "wrongClaim":
				q.mode = "badClaim"
			case "cancelledContext":
				cancel()
			}
			err := r.runHosted(ctx, q, target, expected, archive, noCluster(t), time.Millisecond)
			if err == nil || strings.Contains(err.Error(), "private-issue") {
				t.Fatal("unexpected acceptance or leaked adapter error")
			}
			if (test == "digest" || test == "image" || test == "malformed") && q.status != expected {
				t.Fatal("wrong source claimed work")
			}
			if test == "otherPlan" {
				if q.status.State != "failed" || q.status.Completed != 0 {
					t.Fatal("invalid plan must stop the claimed attempt")
				}
			} else if len(q.reports) != 0 {
				t.Fatal("reported for an invalid or stale claim")
			}
			if files, err := os.ReadDir(r.Records); err != nil || len(files) != 0 {
				t.Fatal("refused work created a run")
			}
		})
	}
}

func TestHostedWorkerLifecycle(t *testing.T) {
	archive := runnerArchive(t, pipelineBlock)
	for _, tc := range []struct {
		mode    string
		jobs    int
		reports []string
	}{
		{"success", 2, []string{"running:1", "running:2", "succeeded:2"}},
		{"failure", 1, []string{"failed:0"}},
		{"progressFailure", 1, []string{"failed:1"}},
		{"cancel", 1, []string{"cancelled:0"}},
		{"interrupted", 1, []string{"cancelled:0"}},
		{"pollFailure", 1, []string{"failed:0"}},
		{"cleanup", 1, []string{"cleanup:0"}},
		{"unknownCreate", 1, []string{"cleanup:0"}},
		{"unknownInput", 1, []string{"cleanup:0"}},
		{"lateCancel", 2, []string{"running:1", "running:2", "cancelled:2"}},
		{"lostFinal", 2, []string{"running:1", "running:2"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			runner := testRunner(t)
			q := workerFixture(archive)
			q.mode = tc.mode
			expected := q.status
			ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
			defer stop()
			work, interrupt := context.WithCancel(ctx)
			defer interrupt()
			var jobs, deleted int
			var empty bool
			var runID string
			control := func(ctx context.Context, data []byte, args ...string) ([]byte, error) {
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
					if obj.Kind == "Secret" {
						if tc.mode == "unknownInput" {
							return nil, workerFault
						}
						return []byte("secret-uid"), nil
					}
					runID = obj.Metadata.Labels["memql.io/pipeline-run"]
					saved := loadRun(t, runner, runID)
					if saved.Deployment != q.target.Deployment || saved.Attempt != expected.Attempt {
						t.Fatal("missing private recovery link")
					}
					status, err := q.Latest(ctx, q.target)
					if err != nil || status.State != "running" || status.Completed != jobs || !saved.CleanupPending {
						t.Fatal("job dispatched before claim, progress or durable intent")
					}
					jobs++
					if tc.mode == "unknownCreate" {
						return nil, workerFault
					}
					return []byte("job-uid"), nil
				case "get job":
					switch tc.mode {
					case "failure":
						return []byte(`{"metadata":{"uid":"job-uid"},"status":{"conditions":[{"type":"Failed","status":"True"}]}}`), nil
					case "interrupted":
						interrupt()
						return nil, ctx.Err()
					case "cancel", "cleanup", "pollFailure":
						q.mu.Lock()
						if tc.mode == "pollFailure" {
							q.failPoll = true
						} else {
							q.status.State = "cancelling"
							q.status.Version++
						}
						q.mu.Unlock()
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return []byte(`{"metadata":{"uid":"job-uid"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), nil
				case "get jobs":
					return []byte("job/left"), nil
				case "get jobs,secrets":
					s, e := q.Latest(ctx, q.target)
					if e != nil || s.State != "running" && s.State != "cancelling" {
						t.Fatal("terminal status before cleanup")
					}
					empty = true
					return nil, nil
				default:
					if args[0] != "delete" || ctx.Err() != nil {
						t.Fatal("cleanup missing or cancelled")
					}
					deleted++
					if tc.mode == "cleanup" {
						return nil, workerFault
					}
					return nil, nil
				}
			}
			err := runner.runHosted(work, q, q.target, expected, archive, control, 2*time.Millisecond)
			if ctx.Err() != nil {
				t.Fatal("did not interrupt the active job promptly")
			}
			if (err == nil) != (tc.mode == "success") || strings.Contains(fmt.Sprint(err), "private-issue") {
				t.Fatal("wrong outcome or private error")
			}
			if (tc.mode == "interrupted" || tc.mode == "cancel" || tc.mode == "lateCancel") && !errors.Is(err, context.Canceled) {
				t.Fatal("cancel not acknowledged")
			}
			if jobs != tc.jobs || !slices.Equal(q.reports, tc.reports) {
				t.Fatalf("jobs=%d reports=%v", jobs, q.reports)
			}
			pending := tc.mode == "cleanup" || tc.mode == "unknownCreate" || tc.mode == "unknownInput"
			if tc.mode == "unknownInput" && deleted != 1 {
				t.Fatal("no cleanup of known job")
			}
			if pending == empty || !pending && deleted != jobs || loadRun(t, runner, runID).CleanupPending != pending {
				t.Fatal("unverified cleanup")
			}
			if err := runner.runHosted(ctx, q, q.target, expected, archive, noCluster(t), time.Millisecond); err == nil {
				t.Fatal("reclaimed attempt")
			}
		})
	}
}
