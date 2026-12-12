package pipelines

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const runnerImage = "registry.example.test/pipeline@sha256:123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"

const pipelineBlock = `pipeline:
  stages:
    - name: test
      steps:
        - name: unit
          run: test -s package.txt
    - name: build
      needs: [test]
      steps:
        - name: compile
          run: printf private-output
          timeout: 2m
`

func runnerArchive(t *testing.T, block string) []byte {
	return repositoryArchive(t, map[string]string{
		"src/memql-package.yaml":            "formatVersion: 1\nname: test-project\n" + block,
		"src/deploy/k8s/kustomization.yaml": "resources: []\n",
		"src/package.txt":                   "sample",
	})
}

func privateRecords(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(t.TempDir(), "records-")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func testRunner(t *testing.T) Runner {
	return Runner{Namespace: "isolated-jobs", Image: runnerImage, Records: privateRecords(t), Kubeconfig: "/private/config", Context: "local"}
}

func loadRun(t *testing.T, runner Runner, id string) PipelineRun {
	t.Helper()
	file := filepath.Join(runner.Records, id+".json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"private-output", "private-issue", "/private/config", "test -s package.txt"} {
		if strings.Contains(string(data), bad) {
			t.Fatal("run record leaked a command or private error")
		}
	}
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("record must be private")
	}
	var run PipelineRun
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	return run
}

// The worker can already disappear when a step begins. The independent
// record must exist first and retain the previous outcome at every handoff.
func TestRunDurableBeforeDispatch(t *testing.T) {
	r := testRunner(t)
	archive := runnerArchive(t, pipelineBlock)
	for _, tc := range []struct {
		mode, status, first, second string
		count                       int
	}{
		{"pass", "succeeded", "succeeded", "succeeded", 2},
		{"failure", "failed", "failed", "skipped", 1},
		{"cancel", "cancelled", "cancelled", "skipped", 1},
		{"cleanup", "failed", "succeeded", "succeeded", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := func(ctx context.Context, input []byte, args ...string) ([]byte, error) {
				switch args[0] + " " + args[1] {
				case "get jobs,secrets":
					return nil, nil
				case "get jobs":
					return []byte("job/original"), nil
				case "get networkpolicies":
					return []byte(denyPolicy), nil
				case "create -f":
					var obj struct {
						Kind     string
						Metadata struct {
							Name   string
							Labels map[string]string
						}
					}
					if err := json.Unmarshal(input, &obj); err != nil {
						t.Fatal(err)
					}
					if obj.Kind == "Secret" {
						return []byte("source-uid"), nil
					}
					if obj.Kind != "Job" {
						t.Fatal(obj.Kind)
					}
					id := obj.Metadata.Labels["memql.io/pipeline-run"]
					got := loadRun(t, r, id)
					if got.Status != "running" || got.Steps[calls].Status != "running" || got.Steps[calls].Job != obj.Metadata.Name || calls > 0 && got.Steps[calls-1].Status != "succeeded" {
						t.Fatalf("dispatch without record: %+v", got)
					}
					calls++
					if tc.mode == "cancel" {
						cancel()
						return nil, ctx.Err()
					}
					return []byte("job-uid"), nil
				case "get job":
					outcome := "Complete"
					if tc.mode == "failure" {
						outcome = "Failed"
					}
					return []byte(fmt.Sprintf(`{"metadata":{"uid":"job-uid"},"status":{"conditions":[{"type":"%s","status":"True","message":"private-issue"}]}}`, outcome)), nil
				default:
					if args[0] != "delete" {
						t.Fatalf("unexpected call %v", args)
					}
					if ctx.Err() != nil {
						t.Fatal("cleanup inherited cancellation")
					}
					if tc.mode == "cleanup" {
						return nil, errors.New("private-issue")
					}
					return nil, nil
				}
			}
			result, err := r.execute(ctx, archive, client)
			if (err == nil) != (tc.mode == "pass") || strings.Contains(fmt.Sprint(err), "private-issue") {
				t.Fatalf("%s returned %v", tc.mode, err)
			}
			if result == nil {
				t.Fatal("missing record")
			}
			saved := loadRun(t, r, result.ID)
			if saved.Status != tc.status || saved.Source != fmt.Sprintf("sha256:%x", sha256.Sum256(archive)) || saved.Image != r.Image || saved.Namespace != r.Namespace || saved.ID != result.ID || saved.Finished.IsZero() || saved.Started.After(saved.Finished) {
				t.Fatalf("wrong record %+v", saved)
			}
			if len(saved.Steps) != 2 || saved.Steps[0].Status != tc.first || saved.Steps[1].Status != tc.second || calls != tc.count {
				t.Fatalf("steps %+v, jobs %d", saved.Steps, calls)
			}
			if tc.mode != "cancel" && saved.Steps[0].UID != "job-uid" {
				t.Fatal("missing Job UID")
			}
		})
	}
	entries, err := os.ReadDir(r.Records)
	if err != nil || len(entries) != 4 {
		t.Fatal("rerunning the same input replaced a previous run")
	}
}

func TestRunnerValidatesEverythingBeforeDispatch(t *testing.T) {
	r := testRunner(t)
	for name, block := range map[string]string{
		"absent":          "",
		"empty stages":    "pipeline: {stages: []}",
		"empty step":      "pipeline: {stages: [{name: test, steps: []}]}",
		"invalid step":    strings.Replace(pipelineBlock, "printf private-output", "''", 1),
		"duplicate stage": strings.Replace(pipelineBlock, "name: build", "name: test", 1),
		"duplicate step":  strings.Replace(pipelineBlock, "name: unit", "name: unit\n          run: true\n        - name: unit", 1),
		"forward need":    strings.Replace(pipelineBlock, "name: test", "name: test\n      needs: [build]", 1),
		"unknown need":    strings.Replace(pipelineBlock, "[test]", "[missing]", 1),
		"token":           strings.Replace(pipelineBlock, "timeout: 2m", "githubReadToken: true", 1),
		"secret":          strings.Replace(pipelineBlock, "timeout: 2m", "secrets: [private]", 1),
		"image":           strings.Replace(pipelineBlock, "timeout: 2m", "image: untrusted:latest", 1),
		"timeout":         strings.Replace(pipelineBlock, "timeout: 2m", "timeout: 12h", 1),
		"bad timeout":     strings.Replace(pipelineBlock, "timeout: 2m", "timeout: unknown", 1),
		"conditional":     strings.Replace(pipelineBlock, "name: build", "name: build\n      on: [push]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := r.execute(t.Context(), runnerArchive(t, block), noCluster(t))
			if got != nil || err == nil || strings.Contains(err.Error(), "private-output") {
				t.Fatalf("%s accepted or leaked content", name)
			}
			if name == "absent" && !errors.Is(err, ErrNoPipeline) {
				t.Errorf("wrong absence refusal: %v", err)
			}
		})
	}
	raw := runnerArchive(t, pipelineBlock)
	for _, change := range []func(*Runner){
		func(r *Runner) { r.Image = "image:latest" },
		func(r *Runner) { r.Namespace = "default" },
		func(r *Runner) { r.Namespace = "kube-system" },
		func(r *Runner) { r.Namespace = "other/namespace" },
		func(r *Runner) { r.Kubeconfig = "" },
		func(r *Runner) { r.Context = "" },
		func(r *Runner) { r.Records = "" },
		func(r *Runner) { r.Records = filepath.Join(r.Records, "absent") },
	} {
		altered := r
		change(&altered)
		if _, err := altered.execute(t.Context(), raw, noCluster(t)); err == nil {
			t.Error("accepted incomplete runner settings")
		}
	}
	files, _ := os.ReadDir(r.Records)
	if len(files) != 0 {
		t.Fatal("refused plans dispatched work")
	}
}

func noCluster(t *testing.T) func(context.Context, []byte, ...string) ([]byte, error) {
	return func(context.Context, []byte, ...string) ([]byte, error) {
		t.Fatal("unexpected cluster activity")
		return nil, nil
	}
}

const denyPolicy = `{"items":[{"spec":{"podSelector":{},"policyTypes":["Ingress","Egress"]}}]}`

func TestRunnerNeedsDenyAll(t *testing.T) {
	for _, policies := range []string{
		`{"items":[]}`,
		`{"items":[{"spec":{"podSelector":{},"policyTypes":["Ingress"]}}]}`,
		strings.Replace(denyPolicy, `"podSelector":{}`, `"podSelector":{"matchLabels":{"one":"two"}}`, 1),
		strings.Replace(denyPolicy, `"podSelector":{}`, `"podSelector":{},"egress":[{}]`, 1),
		strings.Replace(denyPolicy, `"items":[`, `"items":[{},`, 1),
	} {
		r := testRunner(t)
		_, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, _ []byte, args ...string) ([]byte, error) {
			if args[0] != "get" || args[1] != "networkpolicies" {
				t.Fatal("job or source created without isolation")
			}
			return []byte(policies), nil
		})
		if err == nil {
			t.Fatal("accepted insufficient network policy")
		}
	}
}

func TestRunnerJobIsolation(t *testing.T) {
	r := testRunner(t)
	var job string
	var secrets []string
	checked := 0
	_, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, raw []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get jobs,secrets":
			return nil, nil
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "get job":
			if len(secrets) != 1 || !strings.Contains(job, secrets[0]) {
				t.Fatal("source not mounted")
			}
			secrets = nil
			return []byte(`{"metadata":{"uid":"job-id"},"status":{"conditions":[{"status":"True","type":"Complete"}]}}`), nil
		case "create -f":
			var item struct {
				Kind, APIVersion string
				Metadata         struct{ Name, Namespace string }
				Immutable        bool
				Spec             struct {
					ActiveDeadlineSeconds   int
					BackoffLimit            *int
					TTLSecondsAfterFinished int
					Template                struct {
						Spec struct {
							AutomountServiceAccountToken, EnableServiceLinks *bool
							RestartPolicy                                    string
							SecurityContext                                  struct {
								RunAsUser      int
								RunAsNonRoot   bool
								SeccompProfile struct{ Type string }
							}
							Containers []struct {
								Image, ImagePullPolicy string
								Resources              struct{ Limits map[string]string }
								SecurityContext        struct {
									AllowPrivilegeEscalation *bool
									ReadOnlyRootFilesystem   bool
									Capabilities             struct{ Drop []string }
								}
							}
						}
					}
				}
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				t.Fatal(err)
			}
			if item.Metadata.Namespace != r.Namespace {
				t.Fatal("wrong namespace")
			}
			if item.Kind == "Secret" {
				if !item.Immutable {
					t.Fatal("source was mutable")
				}
				secrets = append(secrets, item.Metadata.Name)
				return []byte("source-id"), nil
			}
			if item.APIVersion != "batch/v1" || item.Kind != "Job" || item.Spec.BackoffLimit == nil || *item.Spec.BackoffLimit != 0 || item.Spec.TTLSecondsAfterFinished <= 0 {
				t.Fatal("expected one bounded Job per step")
			}
			if item.Spec.ActiveDeadlineSeconds != []int{1200, 120}[checked] {
				t.Fatal("step timeout lost")
			}
			pod := item.Spec.Template.Spec
			if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken || pod.EnableServiceLinks == nil || *pod.EnableServiceLinks || pod.RestartPolicy != "Never" || !pod.SecurityContext.RunAsNonRoot || pod.SecurityContext.RunAsUser == 0 || pod.SecurityContext.SeccompProfile.Type != "RuntimeDefault" || len(pod.Containers) != 1 {
				t.Fatal("insecure pod")
			}
			c := pod.Containers[0]
			if c.Image != runnerImage || c.ImagePullPolicy != "Never" || c.SecurityContext.AllowPrivilegeEscalation == nil || *c.SecurityContext.AllowPrivilegeEscalation || !c.SecurityContext.ReadOnlyRootFilesystem || fmt.Sprint(c.SecurityContext.Capabilities.Drop) != "[ALL]" || c.Resources.Limits["memory"] == "" || c.Resources.Limits["cpu"] == "" {
				t.Fatal("insecure container")
			}
			for _, bad := range []string{"hostPath", "hostNetwork", "hostPID", "hostIPC", "docker.sock", "private-output", "test -s package.txt", "envFrom", "privileged"} {
				if strings.Contains(string(raw), bad) {
					t.Fatal("unexpected " + bad)
				}
			}
			job = string(raw)
			checked++
			return []byte("job-id"), nil
		default:
			if args[0] != "delete" {
				t.Fatal("unexpected command")
			}
			return nil, nil
		}
	})
	if err != nil || checked != 2 {
		t.Fatalf("checked %d, %v", checked, err)
	}
}

func TestRunnerRefusesUnverifiedOutcome(t *testing.T) {
	for _, status := range []string{
		`{"metadata":{"uid":"replaced"},"status":{"conditions":[{"status":"True","type":"Complete"}]}}`,
		`{"metadata":{"uid":"job-id"},"status":{"conditions":[{"status":"True","type":"Complete"},{"status":"True","type":"Failed"}]}}`,
		`{"status":{"succeeded":1}}`, `{}}`,
	} {
		r := testRunner(t)
		jobs := 0
		result, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, raw []byte, args ...string) ([]byte, error) {
			switch args[0] + " " + args[1] {
			case "get networkpolicies":
				return []byte(denyPolicy), nil
			case "get job":
				return []byte(status), nil
			case "create -f":
				if !strings.Contains(string(raw), `"kind":"Secret"`) && strings.Contains(string(raw), `"kind":"Job"`) {
					jobs++
				}
				return []byte("job-id"), nil
			default:
				return nil, nil
			}
		})
		if err == nil || jobs != 1 || result.Status != "failed" || result.Steps[1].Status != "skipped" {
			t.Fatalf("unverified outcome %+v %v", result, err)
		}
	}
}

func TestRunnerStopsWhenIsolationChanges(t *testing.T) {
	r := testRunner(t)
	var jobs int
	// Keep isolation for the entire first step, then withdraw it between steps.
	completed, verified := false, false
	run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, data []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			if !completed || !verified {
				verified = completed
				return []byte(denyPolicy), nil
			}
			return []byte(`{"items":[]}`), nil
		case "create -f":
			if strings.Contains(string(data), `"kind":"Job"`) && !strings.Contains(string(data), `"kind":"Secret"`) {
				jobs++
			}
			return []byte("job-id"), nil
		case "get job":
			completed = true
			return []byte(`{"metadata":{"uid":"job-id"},"status":{"conditions":[{"status":"True","type":"Complete"}]}}`), nil
		default:
			return nil, nil
		}
	})
	if err == nil || jobs != 1 || run.Status != "failed" || run.Steps[0].Status != "succeeded" || run.Steps[1].Status != "skipped" {
		t.Fatalf("continued with revoked isolation: %+v %v", run, err)
	}
}

func TestRunnerLeavesNoUnownedSourceOnAbruptExit(t *testing.T) {
	r := testRunner(t)
	var job, uid string
	var secrets int
	_, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, data []byte, args ...string) ([]byte, error) {
		switch args[0] + " " + args[1] {
		case "get networkpolicies":
			return []byte(denyPolicy), nil
		case "create -f":
			var resource struct {
				Kind     string
				Metadata struct {
					Name            string
					OwnerReferences []struct{ APIVersion, Kind, Name, UID string }
				}
			}
			if err := json.Unmarshal(data, &resource); err != nil {
				t.Fatal(err)
			}
			if resource.Kind == "Job" {
				job = resource.Metadata.Name
				uid = "uid-" + job
				return []byte(uid), nil
			}
			owners := resource.Metadata.OwnerReferences
			if job == "" || len(owners) != 1 || owners[0].UID != uid || owners[0].Kind != "Job" || owners[0].APIVersion != "batch/v1" || owners[0].Name != job {
				t.Fatal("source not covered by the Job's expiry")
			}
			secrets++
			return []byte("source-id"), nil
		case "get job":
			return []byte(fmt.Sprintf(`{"metadata":{"uid":"%s"},"status":{"conditions":[{"status":"True","type":"Complete"}]}}`, uid)), nil
		default:
			return nil, nil
		}
	})
	if err != nil || secrets != 2 {
		t.Fatalf("expected one input per Job, got %d, err %v", secrets, err)
	}
}

func TestRunnerRequiresQualifiedSourceForEachAttempt(t *testing.T) {
	r := testRunner(t)
	valid := runnerArchive(t, pipelineBlock)
	if _, _, err := preparePipeline(valid, "first", runnerImage); err != nil {
		t.Fatal(err)
	}
	for name, archive := range map[string][]byte{
		"invalid archive": []byte("not an archive"),
		"removed instance": repositoryArchive(t, map[string]string{
			"repo/memql-package.yaml": "formatVersion: 1\nname: demo\n" + pipelineBlock,
			"repo/package.txt":        "sample",
		}),
		"repository metadata": repositoryArchive(t, map[string]string{
			"repo/memql-package.yaml":            "formatVersion: 1\nname: demo\n" + pipelineBlock,
			"repo/deploy/k8s/kustomization.yaml": "resources: []\n",
			"repo/.git/config":                   "private-issue",
		}),
		"missing deployable": repositoryArchive(t, map[string]string{
			"repo/memql-package.yaml":            "formatVersion: 1\nname: demo\ndeployables: [{name: web, path: missing, kind: static}]\n" + pipelineBlock,
			"repo/deploy/k8s/kustomization.yaml": "resources: []\n",
		}),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := r.execute(t.Context(), archive, noCluster(t))
			if res != nil || err == nil || strings.Contains(err.Error(), "private-issue") {
				t.Fatal("invalid source accepted or contents exposed")
			}
		})
	}
}

func TestRunnerJobNotRetriedOnUncertainCreation(t *testing.T) {
	r := testRunner(t)
	calls := 0
	deleted := false
	run, err := r.execute(t.Context(), runnerArchive(t, pipelineBlock), func(_ context.Context, input []byte, args ...string) ([]byte, error) {
		switch args[0] {
		case "get":
			return []byte(denyPolicy), nil
		case "create":
			calls++
			return nil, errors.New("uncertain private-issue")
		case "delete":
			deleted = true
			return nil, nil
		default:
			t.Fatalf("unexpected %s", args[0])
			return nil, nil
		}
	})
	if calls != 1 || deleted || err == nil || strings.Contains(err.Error(), "private-issue") {
		t.Fatalf("uncertain submission %d %v %v", calls, deleted, err)
	}
	got := loadRun(t, r, run.ID)
	if !got.CleanupPending || got.Status != "failed" || got.Steps[0].UID != "" || got.Steps[0].Status != "failed" || got.Steps[1].Status != "skipped" {
		t.Fatal("uncertain creation reported success")
	}
}
