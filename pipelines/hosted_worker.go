package pipelines

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"
)

// HostedStore compares the entire prior status on every write. Latest can
// run concurrently with progress reports so cancellation can interrupt a Job.
type HostedStore interface {
	Latest(context.Context, HostedTarget) (HostedStatus, error)
	Claim(context.Context, HostedTarget, HostedStatus) (HostedStatus, error)
	Report(context.Context, HostedTarget, HostedStatus, string, int) (HostedStatus, error)
}

var hostedUnavailable = errors.New("pipeline attempt unavailable or changed")

// RunHosted runs exactly one reviewed attempt. The operator supplies the
// archive, cluster context, pinned worker and private record directory.
// The shared store only sees counts and state, never commands or logs.
func (r Runner) RunHosted(ctx context.Context, q HostedStore, t HostedTarget, expected HostedStatus, archive []byte) error {
	return r.runHosted(ctx, q, t, expected, archive, r.kubectl, time.Second)
}

func (r Runner) runHosted(ctx context.Context, q HostedStore, t HostedTarget, expected HostedStatus, archive []byte, control kubeCall, poll time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if q == nil || !t.valid() || t.Image != r.Image || len(archive) == 0 || len(archive) > PipelineArchiveLimit || t.Archive != fmt.Sprintf("sha256:%x", sha256.Sum256(archive)) {
		return invalidPipeline
	}
	if expected.State != "queued" || !expected.ValidFor(t.Steps) {
		return hostedUnavailable
	}
	active, err := q.Claim(ctx, t, expected)
	if err != nil || !workerTransition(expected, active, "running", expected.Reused) {
		return hostedUnavailable
	}

	work, cancel := context.WithCancel(ctx)
	defer cancel()
	watch, stop := context.WithCancel(work)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-ticker.C:
				read, release := context.WithTimeout(watch, 10*time.Second)
				status, err := q.Latest(read, t)
				release()
				if watch.Err() != nil {
					return
				}
				if err != nil || status.Attempt != expected.Attempt || status.State != "running" {
					cancel()
					return
				}
			}
		}
	}()

	completed := expected.Reused
	check := func(total, n int) error {
		if total != t.Steps {
			return invalidPipeline
		}
		completed = n
		report, release := context.WithTimeout(work, 10*time.Second)
		defer release()
		if n == expected.Reused {
			// Cancellation may have arrived during archive qualification.
			current, err := q.Latest(report, t)
			if err != nil || current != active {
				return hostedUnavailable
			}
			return nil
		}
		next, err := q.Report(report, t, active, "running", n)
		if err != nil || !workerTransition(active, next, "running", n) {
			return hostedUnavailable
		}
		active = next
		return nil
	}
	run, runErr := r.executeTracked(work, archive, control, check, t.Deployment, expected.Attempt, expected.Reused)
	stop()
	<-done

	// The runner cleans up using its own bounded context. A lost control
	// connection is a failure. A requested stop is acknowledged only after
	// cleanup, and an uncertain Job always leaves the attempt blocked.
	state := "failed"
	if run != nil && run.CleanupPending {
		state = "cleanup"
	} else if ctx.Err() != nil {
		state = "cancelled"
	} else if runErr == nil && work.Err() == nil && completed == t.Steps {
		state = "succeeded"
	}
	final, release := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer release()
	// A generic failure or a cleanup acknowledgement must never license a
	// skipped prefix. Only a positively observed failed Job qualifies.
	var next HostedStatus
	reporter, ok := q.(interface {
		ReportStepFailure(context.Context, HostedTarget, HostedStatus) (HostedStatus, error)
	})
	if ok && state == "failed" && runErr == workloadFailed && work.Err() == nil &&
		run != nil && !run.CleanupPending && completed == active.Completed && completed < t.Steps &&
		len(run.Steps) == t.Steps && run.Steps[completed].Status == "failed" {
		next, err = reporter.ReportStepFailure(final, t, active)
	} else {
		next, err = q.Report(final, t, active, state, completed)
	}
	if err != nil {
		// A cancellation may have won the last compare-and-swap. Only that
		// transition admits a new acknowledgement. Never retry the work.
		current, readErr := q.Latest(final, t)
		if readErr != nil || !workerTransition(active, current, "cancelling", active.Completed) {
			return hostedUnavailable
		}
		active = current
		if state != "cleanup" {
			state = "cancelled"
		}
		next, err = q.Report(final, t, active, state, completed)
	}
	if err != nil || !workerTransition(active, next, state, completed) {
		return hostedUnavailable
	}
	switch state {
	case "succeeded":
		return nil
	case "cancelled":
		return context.Canceled
	case "cleanup":
		return errors.New("pipeline cleanup incomplete")
	default:
		return runFailed
	}
}

func workerTransition(before, after HostedStatus, state string, n int) bool {
	return after.Attempt == before.Attempt && after.Reused == before.Reused && after.Version > before.Version && after.State == state && after.Completed == n
}
