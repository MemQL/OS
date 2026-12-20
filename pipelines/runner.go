package pipelines

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/packages"
)

// Runner is deliberately separate from Deployables. A local operator selects
// an isolated cluster context, a preloaded image and a private record directory.
type Runner struct {
	Kubeconfig, Context, Namespace, Image, Records string
	automatic                                      *dispatchedRun
}

// PipelineRun is the durable result of one attempt, including the exact source
// bytes and worker image by digest. It never stores command text or Job logs.
type PipelineRun struct {
	// Only the private record links an attempt to its cluster objects.
	Deployment     string `json:"deployment,omitempty"`
	Attempt        int64  `json:"attempt,omitempty"`
	uncertainInput bool
	ID             string       `json:"id"`
	Source         string       `json:"source"`
	Image          string       `json:"image"`
	Namespace      string       `json:"namespace"`
	Status         string       `json:"status"`
	Started        time.Time    `json:"started"`
	Finished       time.Time    `json:"finished,omitzero"`
	Steps          []StepResult `json:"steps"`
	CleanupPending bool         `json:"cleanupPending,omitempty"`
}

type StepResult struct {
	Stage        string `json:"stage"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Job          string `json:"job,omitempty"`
	UID          string `json:"uid,omitempty"`
	InputPending bool   `json:"inputPending,omitempty"`
}

var (
	ErrNoPipeline   = errors.New("source has no pipeline block")
	invalidPipeline = errors.New("invalid or unsupported standalone pipeline")
	recordFailed    = errors.New("could not persist pipeline run")
	runFailed       = errors.New("pipeline job failed")
	pipelineName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	jobNamespace    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	jobImage        = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[a-f0-9]{64}$`)
)

type stepPlan struct {
	stage, name, command string
	limit                time.Duration
}

// The package reader already rejected unknown wire fields. Accept only the
// subset that can run faithfully in isolation. In particular, never drop a
// condition, credential request, or image override and silently run anyway.
func compileSteps(m *packages.Manifest, image string) ([]stepPlan, error) {
	if m.Pipeline == nil {
		return nil, ErrNoPipeline
	}
	var spec struct {
		Inputs []string
		Image  string
		Stages []struct {
			Name  string
			Needs []string
			Steps []struct{ Name, Run, Timeout, Image string }
		}
	}
	raw, err := json.Marshal(m.Pipeline)
	if err != nil {
		return nil, invalidPipeline
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&spec) != nil || len(spec.Stages) == 0 || spec.Image != "" && spec.Image != image {
		return nil, invalidPipeline
	}
	var out []stepPlan
	earlier := map[string]bool{}
	total := 0
	for _, stage := range spec.Stages {
		if !pipelineName.MatchString(stage.Name) || earlier[stage.Name] || len(stage.Steps) == 0 {
			return nil, invalidPipeline
		}
		for _, need := range stage.Needs {
			if !earlier[need] {
				return nil, invalidPipeline
			}
		}
		earlier[stage.Name] = true
		seen := map[string]bool{}
		for _, step := range stage.Steps {
			total += len(step.Run)
			if !pipelineName.MatchString(step.Name) || seen[step.Name] ||
				strings.TrimSpace(step.Run) == "" || strings.ContainsRune(step.Run, 0) ||
				step.Image != "" && step.Image != image || len(out) >= 64 || total > 128<<10 {
				return nil, invalidPipeline
			}
			seen[step.Name] = true
			timeout := 20 * time.Minute
			if step.Timeout != "" {
				timeout, err = time.ParseDuration(step.Timeout)
				if err != nil || timeout < time.Minute || timeout > 6*time.Hour || timeout%time.Second != 0 {
					return nil, invalidPipeline
				}
			}
			out = append(out, stepPlan{stage.Name, step.Name, step.Run, timeout})
		}
	}
	return out, nil
}

// Run qualifies an immutable repository archive on every invocation.
// No cluster receives source bytes before the complete plan is accepted.
func (r Runner) Run(ctx context.Context, archive []byte) (*PipelineRun, error) {
	return r.execute(ctx, archive, r.kubectl)
}

func (r Runner) execute(ctx context.Context, archive []byte, control kubeCall) (*PipelineRun, error) {
	return r.executeTracked(ctx, archive, control, nil, "", 0, 0)
}

// Check the qualified plan before cluster access, then publish progress
// only after the corresponding local completion record is durable.
type progressCheck func(total, completed int) error

func (r Runner) executeTracked(ctx context.Context, archive []byte, control kubeCall, check progressCheck, deployment string, attempt int64, reused int) (*PipelineRun, error) {
	if !r.isolatedTarget() {
		return nil, invalidPipeline
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	source := fmt.Sprintf("sha256:%x", sha256.Sum256(archive))
	run := &PipelineRun{Deployment: deployment, Attempt: attempt,
		ID: "run-" + strings.ToLower(rand.Text()), Source: source, Image: r.Image, Namespace: r.Namespace,
		Status: "running", Started: time.Now().UTC(),
	}
	var records *runRecords
	if r.automatic != nil {
		// Save a marker before archive qualification or any cluster access.
		// Only the dispatcher can supply a locked record directory and
		// namespace-bound control instead of a local kubectl configuration.
		records, run.ID = r.automatic.records, r.automatic.id
		marker := *run
		marker.Steps = make([]StepResult, r.automatic.steps)
		for i := range marker.Steps {
			marker.Steps[i].Status = "pending"
		}
		if err := records.save(&marker); err != nil {
			return nil, err
		}
	} else {
		if !filepath.IsAbs(r.Kubeconfig) || r.Context == "" {
			return nil, errors.New("expected explicit cluster context and absolute config path")
		}
		var err error
		records, err = openRecords(r.Records)
		if err != nil {
			return nil, errors.New("expected a private record directory owned by this operator")
		}
		defer records.close()
	}
	plan, bundle, err := preparePipeline(archive, source, r.Image)
	if err != nil {
		return nil, err
	}
	if reused < 0 || reused >= len(plan) || (reused > 0 && (attempt < 2 || check == nil || deployment == "")) {
		return nil, invalidPipeline
	}
	if check != nil {
		if err := check(len(plan), reused); err != nil {
			return nil, err
		}
	}
	if err := requireIsolation(ctx, control); err != nil {
		return nil, err
	}

	for i, step := range plan {
		status := "pending"
		if i < reused {
			status = "reused"
		}
		run.Steps = append(run.Steps, StepResult{Stage: step.stage, Name: step.name, Status: status})
	}
	if err := records.save(run); err != nil {
		return nil, err
	}

	err = dispatch(ctx, control, records, run, plan, bundle, check)
	cleanup, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	cleanupErr := cleanupJobs(cleanup, control, run)
	run.CleanupPending = cleanupErr != nil
	if cleanupErr != nil {
		err = cleanupErr
	}
	run.Status = "succeeded"
	if err != nil {
		run.Status = "failed"
	}
	if ctx.Err() != nil {
		run.Status = "cancelled"
		if cleanupErr == nil {
			err = ctx.Err()
		}
	}
	for i := range run.Steps {
		switch run.Steps[i].Status {
		case "pending":
			run.Steps[i].Status = "skipped"
		case "running":
			run.Steps[i].Status = run.Status
		}
	}
	run.Finished = time.Now().UTC()
	if e := records.save(run); e != nil {
		run.Status = "failed"
		return run, errors.Join(err, e)
	}
	return run, err
}

func dispatch(ctx context.Context, control kubeCall, records *runRecords, run *PipelineRun, plan []stepPlan, bundle []byte, check progressCheck) error {
	for i, step := range plan {
		// Steps never share a workspace. A reused result contributes no
		// files, command, or Job to this attempt.
		if run.Steps[i].Status == "reused" {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i > 0 {
			if err := requireIsolation(ctx, control); err != nil {
				return err
			}
		}
		result := &run.Steps[i]
		result.Status = "running"
		run.CleanupPending = true
		result.Job = fmt.Sprintf("%s-%02d", run.ID, i)
		if err := records.save(run); err != nil {
			result.Job = "" // The Job was never submitted.
			return err
		}
		inputs := projectedInputs(result.Job, bundle)
		job := buildJob(run, step, i, inputs)
		uid, err := createResource(ctx, control, job)
		if err != nil {
			return err
		}
		result.UID = uid
		result.InputPending = true
		if err := records.save(run); err != nil {
			return err
		}
		if err := uploadSource(ctx, control, run, i, step.command, bundle); err != nil {
			return err
		}
		result.InputPending = false
		if err := records.save(run); err != nil {
			return err
		}
		if err := waitJob(ctx, control, *result, step.limit); err != nil {
			return err
		}
		result.Status = "succeeded"
		if err := records.save(run); err != nil {
			return err
		}
		if check != nil {
			if err := check(len(plan), i+1); err != nil {
				return err
			}
		}
	}
	return nil
}
