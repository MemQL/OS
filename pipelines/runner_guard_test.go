package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunnerRefusesSharedRunDirectories(t *testing.T) {
	for _, mode := range []os.FileMode{0777, 0750, 0707} {
		r := testRunner(t)
		if err := os.Chmod(r.Records, mode); err != nil {
			t.Fatal(err)
		}
		contacted := false
		run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(context.Context, []byte, ...string) ([]byte, error) {
			contacted = true
			return nil, errors.New("no cluster")
		})
		if contacted || err == nil || run != nil {
			t.Errorf("records mode %o reached the cluster", mode)
		}
	}
}

func TestRunnerKeepsTheOpenedRecordDirectory(t *testing.T) {
	r := testRunner(t)
	old := r.Records
	anchored := old + "-moved"
	moved := false
	run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, _ []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "create -f":
			if !moved {
				if err := os.Rename(old, anchored); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(old, 0700); err != nil {
					t.Fatal(err)
				}
				moved = true
			}
			return []byte("uid"), nil
		case "get job":
			return []byte(`{"metadata":{"uid":"uid"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), nil
		}
		return nil, nil
	})
	if err != nil || run == nil {
		t.Fatalf("run lost its directory: %v", err)
	}
	if entries, err := os.ReadDir(old); err != nil || len(entries) != 0 {
		t.Fatal("wrote records into a substituted directory")
	}
	r.Records = anchored
	if got := loadRun(t, r, run.ID); got.Status != "succeeded" {
		t.Fatal("lost the original record")
	}
}

func TestRunnerRejectsSymlinkForRecordDirectory(t *testing.T) {
	r := testRunner(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(r.Records, link); err != nil {
		t.Fatal(err)
	}
	r.Records = link
	if _, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), noCluster(t)); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestRunnerDeletesOnlyTheConfirmedJobUID(t *testing.T) {
	r := testRunner(t)
	var job string
	var removed int
	run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, input []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "create -f":
			var obj struct {
				Kind     string
				Metadata struct{ Name string }
			}
			if err := json.Unmarshal(input, &obj); err != nil {
				t.Fatal(err)
			}
			if obj.Kind == "Job" {
				job = obj.Metadata.Name
				return []byte("original"), nil
			}
			return []byte("source"), nil
		case "get job":
			return []byte(`{"metadata":{"uid":"replacement"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), nil
		case "get jobs":
			return []byte("job/" + job), nil
		}
		if args[0] == "delete" {
			removed++
			var options struct {
				Kind, PropagationPolicy string
				Preconditions           struct{ UID string }
			}
			if strings.Join(args, " ") != "delete --raw=/apis/batch/v1/namespaces/"+r.Namespace+"/jobs/"+job+" -f -" || json.Unmarshal(input, &options) != nil || options.Kind != "DeleteOptions" || options.PropagationPolicy != "Foreground" || options.Preconditions.UID != "original" {
				t.Fatal("cleanup was not fenced by the original Job UID")
			}
			return nil, errors.New("private-issue")
		}
		return nil, nil
	})
	if err == nil || run == nil || removed != 1 || run.Status != "failed" || !strings.Contains(err.Error(), "cleanup") {
		t.Fatalf("lost cleanup failure %v", err)
	}
	b, err := os.ReadFile(filepath.Join(r.Records, run.ID+".json"))
	if err != nil || !strings.Contains(string(b), `"cleanupPending":true`) || strings.Contains(string(b), "private-issue") {
		t.Fatal("missing durable cleanup warning")
	}
}

func TestRunnerStopsIfIsolationIsLostDuringAStep(t *testing.T) {
	for _, phase := range []string{"before source", "while running", "at completion"} {
		t.Run(phase, func(t *testing.T) {
			r := testRunner(t)
			lost := false
			jobs, secrets, checks := 0, 0, 0
			run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, input []byte, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "get networkpolicies":
					if lost {
						return []byte(`{"items":[]}`), nil
					}
					return []byte(denyPolicy), nil
				case "create -f":
					var obj struct{ Kind string }
					if err := json.Unmarshal(input, &obj); err != nil {
						t.Fatal(err)
					}
					if obj.Kind == "Job" {
						jobs++
						lost = phase == "before source"
					} else {
						secrets++
					}
					return []byte("uid"), nil
				case "get job":
					checks++
					lost = true
					if phase == "while running" && checks == 1 {
						return []byte(`{"metadata":{"uid":"uid"}}`), nil
					}
					return []byte(`{"metadata":{"uid":"uid"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), nil
				}
				return nil, nil
			})
			if err == nil || run == nil || run.Status != "failed" || run.Steps[0].Status != "failed" || jobs != 1 || checks > 1 || phase == "before source" && secrets != 0 {
				t.Fatalf("continued despite lost isolation: jobs=%d checks=%d secrets=%d err=%v", jobs, checks, secrets, err)
			}
		})
	}
}

func TestRunnerCleanupAttemptsEveryConfirmedJob(t *testing.T) {
	run := &PipelineRun{Namespace: "jobs", ID: "run-test", Steps: []StepResult{
		{Job: "run-test-00", UID: "original-a"},
		{Job: "run-test-01", UID: "original-b"},
	}}
	deletes := 0
	err := cleanupJobs(t.Context(), func(_ context.Context, _ []byte, args ...string) ([]byte, error) {
		if args[0] == "delete" {
			deletes++
			if deletes == 1 {
				return nil, errors.New("earlier name reused")
			}
		}
		if args[0] == "get" && args[1] == "jobs" {
			return []byte("job/run-test-00"), nil
		}
		return nil, nil
	}, run)
	if err == nil || deletes != 2 {
		t.Fatalf("cleanup stopped after %d Job(s) with %v", deletes, err)
	}
}
