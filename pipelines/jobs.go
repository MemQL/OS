package pipelines

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/packages"
)

// PipelineArchiveLimit bounds the full immutable archive. Large repositories
// must select individual files. The projected Job payload remains bounded.
const PipelineArchiveLimit = 64 << 20
const projectedLimit = 16 << 20

var errSource = errors.New("invalid or oversized pipeline source archive")

func preparePipeline(archive []byte, version, image string) ([]stepPlan, []byte, error) {
	if len(archive) > PipelineArchiveLimit {
		return nil, nil, errSource
	}
	tree, err := snapshotTree(archive, packages.Limits{MaxSourceBytes: 128 << 20})
	if err != nil {
		return nil, nil, errSource
	}
	defer tree.Close()
	report, err := analyzeProject(tree, version)
	if err != nil {
		return nil, nil, err
	}
	plan, err := compileSteps(report.Manifest, image)
	if err != nil {
		return nil, nil, err
	}

	inputs := report.Manifest.Pipeline.Inputs
	if len(inputs) > 256 || len(inputs) == 0 && len(archive) > projectedLimit {
		return nil, nil, errSource
	}
	wanted := make(map[string]bool, len(inputs))
	for _, name := range inputs {
		if !fs.ValidPath(name) || name == "." || len(name) > 1024 || strings.ContainsAny(name, "\\\x00\r\n") || wanted[name] {
			return nil, nil, errSource
		}
		wanted[name] = true
	}
	// Never pass the caller's archive to tar inside a Job. Repack only the
	// regular files that the project check saw, without links or git metadata.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	err = fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return errSource
		}
		if d.IsDir() {
			return nil
		}
		if len(inputs) != 0 {
			if !wanted[name] {
				return nil
			}
			delete(wanted, name)
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || buf.Len() > projectedLimit {
			return errSource
		}
		hdr := &tar.Header{Name: name, Size: info.Size(), Mode: int64(info.Mode().Perm()), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		file, err := tree.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(tw, file)
		return err
	})
	if err != nil || len(wanted) != 0 || tw.Close() != nil || gz.Close() != nil || buf.Len() > projectedLimit {
		return nil, nil, errSource
	}
	return plan, buf.Bytes(), nil
}

type kubeCall func(context.Context, []byte, ...string) ([]byte, error)

func (r Runner) kubectl(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	opts := []string{"--kubeconfig=" + r.Kubeconfig, "--context=" + r.Context, "--namespace=" + r.Namespace, "--request-timeout=30s"}
	cmd := exec.CommandContext(ctx, "kubectl", append(opts, args...)...)
	cmd.Stdin = bytes.NewReader(input)
	return cmd.Output()
}

// Kubernetes adds allowances across policies. Require exactly one policy,
// matching every pod in a dedicated namespace and allowing no traffic.
func requireIsolation(ctx context.Context, control kubeCall) error {
	var policies struct {
		Items []struct {
			Spec struct {
				PodSelector     map[string]any
				PolicyTypes     []string
				Ingress, Egress []json.RawMessage
			}
		}
	}
	refuse := errors.New("pipeline namespace requires an enforced deny-all ingress and egress policy")
	raw, err := control(ctx, nil, "get", "networkpolicies", "-o", "json")
	if err != nil || json.Unmarshal(raw, &policies) != nil || len(policies.Items) != 1 {
		return refuse
	}
	p := policies.Items[0].Spec
	if p.PodSelector == nil || len(p.PodSelector) != 0 || len(p.Ingress) != 0 || len(p.Egress) != 0 || !slices.Contains(p.PolicyTypes, "Ingress") || !slices.Contains(p.PolicyTypes, "Egress") {
		return refuse
	}
	return nil
}

type resource map[string]any

func metadata(run *PipelineRun, name string) resource {
	return resource{"name": name, "namespace": run.Namespace, "labels": resource{"memql.io/pipeline-run": run.ID}}
}

func createResource(ctx context.Context, control kubeCall, obj resource) (string, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		return "", runFailed
	}
	result, err := control(ctx, data, "create", "-f", "-", "-o", "jsonpath={.metadata.uid}")
	uid := strings.TrimSpace(string(result))
	if err != nil || uid == "" {
		return "", runFailed
	}
	return uid, nil
}

const partSize = 512 << 10

func inputName(job string, index int) string { return fmt.Sprintf("%s-source-%02d", job, index) }

func projectedInputs(job string, bundle []byte) []resource {
	var inputs []resource
	for range slices.Chunk(bundle, partSize) {
		inputs = append(inputs, resource{"secret": resource{"name": inputName(job, len(inputs))}})
	}
	return inputs
}

// Required Secret projections keep the pod from starting until every part
// arrives. Create the Job first so even the very first source part is owned
// by a bounded, expiring Job if the operator dies. Commands travel as files,
// without shell or Kubernetes interpolation on the way to the worker.
func uploadSource(ctx context.Context, control kubeCall, run *PipelineRun, index int, command string, bundle []byte) error {
	step := run.Steps[index]
	owner := resource{"apiVersion": "batch/v1", "kind": "Job", "name": step.Job, "uid": step.UID}
	part := 0
	for chunk := range slices.Chunk(bundle, partSize) {
		if err := requireIsolation(ctx, control); err != nil {
			return err
		}
		meta := metadata(run, inputName(step.Job, part))
		meta["ownerReferences"] = []resource{owner}
		data := map[string][]byte{fmt.Sprintf("part-%02d", part): chunk}
		if part == 0 {
			data[fmt.Sprintf("step-%02d", index)] = []byte(command)
		}
		secret := resource{"apiVersion": "v1", "kind": "Secret", "metadata": meta, "immutable": true, "type": "Opaque", "data": data}
		if _, err := createResource(ctx, control, secret); err != nil {
			// A timed-out input can materialize after the first empty list.
			// Delete known Jobs but leave cleanup for operator verification.
			run.uncertainInput = true
			return err
		}
		part++
	}
	return nil
}

func buildJob(run *PipelineRun, step stepPlan, index int, inputs []resource) resource {
	name := run.Steps[index].Job
	container := resource{
		"name": "step", "image": run.Image, "imagePullPolicy": "Never", "workingDir": "/workspace",
		"command": []string{"/bin/sh", "-ec", fmt.Sprintf("umask 077\nexport HOME=/tmp\ncat /source/part-* | tar -xzf -\nexec /bin/sh -eu /source/step-%02d", index)},
		"securityContext": resource{
			"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
			"capabilities": resource{"drop": []string{"ALL"}},
		},
		"resources": resource{
			"requests": resource{"cpu": "100m", "memory": "128Mi"},
			"limits":   resource{"cpu": "2", "memory": "1Gi", "ephemeral-storage": "2Gi"},
		},
		"volumeMounts": []resource{
			{"name": "source", "mountPath": "/source", "readOnly": true},
			{"name": "workspace", "mountPath": "/workspace"},
			{"name": "tmp", "mountPath": "/tmp"},
		},
	}
	pod := resource{
		"automountServiceAccountToken": false, "enableServiceLinks": false,
		"restartPolicy": "Never", "terminationGracePeriodSeconds": 5,
		"securityContext": resource{
			"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "fsGroup": 10001,
			"seccompProfile": resource{"type": "RuntimeDefault"},
		},
		"containers": []resource{container},
		"volumes": []resource{
			{"name": "source", "projected": resource{"sources": inputs, "defaultMode": 0440}},
			{"name": "workspace", "emptyDir": resource{"sizeLimit": "1Gi"}},
			{"name": "tmp", "emptyDir": resource{"sizeLimit": "256Mi"}},
		},
	}
	return resource{
		"apiVersion": "batch/v1", "kind": "Job", "metadata": metadata(run, name),
		"spec": resource{
			"backoffLimit": 0, "activeDeadlineSeconds": int64(step.limit / time.Second),
			"ttlSecondsAfterFinished": 600,
			"template":                resource{"spec": pod},
		},
	}
}

// Only this exact error signals an observed terminal workload failure.
// Wrapping it with a record or cleanup failure makes a retry ineligible.
var workloadFailed = fmt.Errorf("%w: workload failed", runFailed)

func waitJob(ctx context.Context, control kubeCall, step StepResult, limit time.Duration) error {
	wait, cancel := context.WithTimeout(ctx, limit+time.Minute)
	defer cancel()
	for {
		raw, err := control(wait, nil, "get", "job", step.Job, "-o", "json")
		var job struct {
			Metadata struct{ UID string }
			Status   struct {
				Conditions []struct{ Type, Status, Reason string }
			}
		}
		if err != nil || json.Unmarshal(raw, &job) != nil || job.Metadata.UID != step.UID {
			return runFailed
		}
		// A policy may be withdrawn while the worker runs. Check each poll,
		// including the one reporting completion, before accepting the result.
		if err := requireIsolation(wait, control); err != nil {
			return err
		}
		complete, failed, target := false, false, false
		for _, c := range job.Status.Conditions {
			if c.Status != "True" {
				continue
			}
			switch c.Type {
			case "Failed":
				if c.Reason != "" && c.Reason != "BackoffLimitExceeded" {
					return runFailed
				}
				failed = true
			case "FailureTarget":
				target = true
			case "Complete":
				complete = true
			}
		}
		if failed && !complete {
			return workloadFailed
		}
		// FailureTarget precedes Pod termination. Only Failed confirms a retryable exit.
		if failed || (target && complete) {
			return runFailed
		}
		if complete {
			return nil
		}
		select {
		case <-wait.Done():
			return runFailed
		case <-time.After(time.Second):
		}
	}
}

// Delete only exact Jobs created by this run. The API enforces the original
// UID in the DELETE, even if the name was reused between polling and cleanup.
// Expiring Jobs own their source Secrets. Labels only verify disappearance.
func cleanupJobs(ctx context.Context, control kubeCall, run *PipelineRun) error {
	incomplete := errors.New("pipeline cleanup incomplete")
	pending := run.uncertainInput
	for _, step := range run.Steps {
		if step.Job == "" {
			continue
		}
		if step.UID == "" {
			// The server may have accepted a timed-out create. No source
			// was uploaded. The Job deadline and TTL still apply.
			pending = true
			continue
		}
		options, err := json.Marshal(resource{
			"apiVersion": "v1", "kind": "DeleteOptions", "propagationPolicy": "Foreground",
			"preconditions": resource{"uid": step.UID},
		})
		if err != nil {
			return incomplete
		}
		path := "/apis/batch/v1/namespaces/" + run.Namespace + "/jobs/" + step.Job
		if _, err = control(ctx, options, "delete", "--raw="+path, "-f", "-"); err != nil {
			// The TTL of an earlier step may already have elapsed.
			left, readErr := control(ctx, nil, "get", "jobs", step.Job, "--ignore-not-found", "-o", "name")
			if readErr != nil || len(bytes.TrimSpace(left)) != 0 {
				pending = true
			}
		}
	}
	if pending {
		return incomplete
	}
	for {
		left, err := control(ctx, nil, "get", "jobs,secrets", "-l", "memql.io/pipeline-run="+run.ID, "-o", "name")
		if err != nil {
			return incomplete
		}
		if len(bytes.TrimSpace(left)) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return incomplete
		case <-time.After(250 * time.Millisecond):
		}
	}
}
