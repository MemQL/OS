//go:build p3

package pipelines

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStandaloneJobs runs the operator command as a separate process.
// Results must outlive that process and the worker pods it created.
func TestStandaloneJobs(t *testing.T) {
	records := privateRecords(t)
	kube := os.Getenv("KUBECONFIG")
	cluster := os.Getenv("P3_CONTEXT")
	namespace := os.Getenv("P3_NAMESPACE")
	image := os.Getenv("P3_JOB_IMAGE")
	cli := os.Getenv("P3_CLI")
	if !strings.HasPrefix(cluster, "k3d-p3-") || !strings.HasPrefix(namespace, "jobs-") || !filepath.IsAbs(kube) || !filepath.IsAbs(cli) {
		t.Fatal("use make test-p3 for the local cluster")
	}
	t.Run("cleanup cannot delete a different UID", func(t *testing.T) {
		r := Runner{Kubeconfig: kube, Context: cluster, Namespace: namespace, Image: image, Records: records}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		id := "run-" + strings.ToLower(rand.Text())
		run := &PipelineRun{Namespace: namespace, Image: image, ID: id, Steps: []StepResult{{Job: id + "-00"}}}
		step := &run.Steps[0]
		job := buildJob(run, stepPlan{limit: time.Minute}, 0, projectedInputs(step.Job, []byte("fixture")))
		job["spec"].(resource)["suspend"] = true
		uid, err := createResource(ctx, r.kubectl, job)
		if err != nil {
			t.Fatal(err)
		}
		step.UID = "different"
		if err := cleanupJobs(ctx, r.kubectl, run); err == nil {
			t.Fatal("cleanup accepted wrong job identity")
		}
		current, err := r.kubectl(ctx, nil, "get", "job", step.Job, "-o", "jsonpath={.metadata.uid}")
		if err != nil || string(current) != uid {
			t.Fatal("cleanup removed the wrong Job")
		}
		step.UID = uid
		if err := cleanupJobs(ctx, r.kubectl, run); err != nil {
			t.Fatal(err)
		}
	})
	block := strings.Replace(pipelineBlock, "test -s package.txt", `|
            test -s package.txt
            test -s payload
            test "$(id -u)" = 10001
            test ! -e /var/run/secrets/kubernetes.io/serviceaccount/token
            test ! -e /var/run/docker.sock
            test -z "`+"$"+`{PRIVATE_MARKER-}"
            touch /workspace/scratch`, 1)
	block = strings.Replace(block, "printf private-output", `|
            test ! -e /workspace/scratch
            grep -q sample package.txt
            echo private-output`, 1)
	for _, tc := range []struct{ name, block, expect string }{
		{"declared steps", block, "succeeded"},
		{"step failure", strings.Replace(block, "test -s package.txt", "exit 23", 1), "failed"},
		{"no pipeline", "", "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// More than one Secret part, so the test also exercises ordering.
			payload := make([]byte, 700<<10)
			if _, err := rand.Read(payload); err != nil {
				t.Fatal(err)
			}
			archive := repositoryArchive(t, map[string]string{
				"repo/memql-package.yaml":            "formatVersion: 1\nname: test-project\n" + tc.block,
				"repo/deploy/k8s/kustomization.yaml": "resources: []\n",
				"repo/package.txt":                   "sample", "repo/payload": string(payload),
			})
			input := filepath.Join(t.TempDir(), "repository.tgz")
			if err := os.WriteFile(input, archive, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), cli, "--archive", input, "--records", records, "--namespace", namespace, "--context", cluster, "--kubeconfig", kube, "--image", image)
			cmd.Env = append(os.Environ(), "PRIVATE_MARKER=marker")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			if (err == nil) != (tc.expect == "succeeded") || strings.Contains(stdout.String()+stderr.String(), "private-output") {
				t.Fatalf("expected %s, got %v %s", tc.expect, err, stderr.String())
			}
			if tc.expect == "refused" {
				if !strings.Contains(stderr.String(), ErrNoPipeline.Error()) || stdout.Len() != 0 {
					t.Fatal("missing explicit no-pipeline refusal")
				}
				return
			}
			var result struct{ ID, Status string }
			if json.Unmarshal(stdout.Bytes(), &result) != nil || result.Status != tc.expect {
				t.Fatal("wrong CLI result")
			}
			saved := loadRun(t, Runner{Records: records}, result.ID)
			if saved.CleanupPending || saved.Status != tc.expect || len(saved.Steps) != 2 || saved.Steps[0].UID == "" || saved.Steps[0].Status != tc.expect {
				t.Fatalf("bad run %+v", saved)
			}
			if tc.expect == "failed" && (saved.Steps[1].Status != "skipped" || saved.Steps[1].UID != "") {
				t.Fatal("ran a dependent step after failure")
			}
			if tc.expect == "succeeded" && (saved.Steps[1].Status != "succeeded" || saved.Steps[1].UID == "" || saved.Steps[1].UID == saved.Steps[0].UID) {
				t.Fatal("expected two distinct completed Jobs")
			}
			t.Logf("run %s: %s, %s", result.ID, saved.Steps[0].Status, saved.Steps[1].Status)
		})
	}
	files, err := os.ReadDir(records)
	if err != nil || len(files) != 2 {
		t.Fatal("expected exactly two independent run records")
	}
}
