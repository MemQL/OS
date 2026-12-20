package pipelines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"
)

func recoverable(state string) bool {
	return state == "running" || state == "cancelling" || state == "cleanup"
}

func (a *dispatchedRun) fresh() bool {
	_, err := a.records.root.Lstat(a.id + ".json")
	return errors.Is(err, os.ErrNotExist)
}

// Only read the exact record produced by this dispatcher. Standalone runs,
// missing volumes, linked files and partial or unrelated records require
// separate operator investigation and cannot authorize any cluster action.
func (a *dispatchedRun) load(t HostedTarget, s HostedStatus, namespace string) (*PipelineRun, error) {
	name := a.id + ".json"
	root := a.records.root
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm() != 0600 || !ownedRecords(before) {
		return nil, recordFailed
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, recordFailed
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) {
		return nil, recordFailed
	}
	const limit = 128 << 10
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	var run PipelineRun
	if err != nil || len(data) > limit || json.Unmarshal(data, &run) != nil ||
		run.ID != a.id || run.Deployment != t.Deployment || run.Attempt != s.Attempt || run.Source != t.Archive ||
		run.Image != t.Image || run.Namespace != namespace || run.Started.IsZero() ||
		len(run.Steps) != t.Steps {
		return nil, recordFailed
	}
	for i, step := range run.Steps {
		switch step.Status {
		case "pending", "reused", "skipped":
			if step.Job != "" || step.UID != "" || step.InputPending {
				return nil, recordFailed
			}
			continue
		case "running", "failed", "cancelled", "succeeded":
		default:
			return nil, recordFailed
		}
		if step.Job != fmt.Sprintf("%s-%02d", run.ID, i) || step.UID != "" && !hostedID.MatchString(step.UID) {
			return nil, recordFailed
		}
	}
	return &run, nil
}

// The worker never resumes an interrupted command or infers success. The
// exact status is checked before touching resources and again by Report.
func (d HostedDispatcher) recoverAttempt(ctx context.Context, q HostedStore, t HostedTarget, s HostedStatus, a *dispatchedRun, confirm bool) error {
	current, err := q.Latest(ctx, t)
	if err != nil || current != s {
		return hostedUnavailable
	}
	run, err := a.load(t, s, d.Runner.Namespace)
	if err != nil {
		return err
	}
	state := "failed"
	if s.State == "cancelling" || run.Status == "cancelled" {
		state = "cancelled"
	}
	cleanup, stop := context.WithTimeout(ctx, time.Minute)
	err = verifyInterrupted(cleanup, d.Control, run, confirm)
	stop()
	run.Status = state
	run.CleanupPending = err != nil
	if err != nil {
		state = "cleanup"
	} else {
		run.Finished = time.Now().UTC()
		for i := range run.Steps {
			step := &run.Steps[i]
			switch step.Status {
			case "pending":
				step.Status = "skipped"
			case "running":
				step.Status = state
			}
		}
	}
	if a.records.save(run) != nil {
		return recordFailed
	}
	if state != s.State {
		next, reportErr := q.Report(ctx, t, s, state, s.Completed)
		if reportErr != nil || !workerTransition(s, next, state, s.Completed) {
			return hostedUnavailable
		}
	}
	if err != nil {
		return errors.New("pipeline cleanup incomplete")
	}
	return nil
}

func verifyInterrupted(ctx context.Context, control kubeCall, run *PipelineRun, confirm bool) error {
	work := *run
	work.Steps = slices.Clone(run.Steps)
	for i, step := range work.Steps {
		if step.InputPending && !confirm {
			work.uncertainInput = true
		}
		if confirm && step.Job != "" && step.UID == "" {
			// Never synthesize a UID or adopt a namesake Job. Verify the name
			// independently as well as checking the run label below.
			work.Steps[i].Job = ""
		}
	}
	if err := cleanupJobs(ctx, control, &work); err != nil {
		return err
	}
	if !confirm {
		return nil
	}
	if !missingUnknownJobs(ctx, control, run) {
		return hostedUnavailable
	}
	// This check supplements the operator's independent confirmation. No
	// elapsed time on its own can prove an in-flight create has settled.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
	}
	left, err := control(ctx, nil, "get", "jobs,secrets", "-l", "memql.io/pipeline-run="+run.ID, "-o", "name")
	if err != nil || len(bytes.TrimSpace(left)) != 0 || !missingUnknownJobs(ctx, control, run) {
		return hostedUnavailable
	}
	return nil
}

func missingUnknownJobs(ctx context.Context, control kubeCall, run *PipelineRun) bool {
	for _, step := range run.Steps {
		if step.Job != "" && step.UID == "" {
			raw, err := control(ctx, nil, "get", "jobs", step.Job, "--ignore-not-found", "-o", "name")
			if err != nil || len(bytes.TrimSpace(raw)) != 0 {
				return false
			}
		}
	}
	return true
}
