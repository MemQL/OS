package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sync/atomic"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// jobs.go -- the commands of a job, one after the other, each in a workbench of its own.

// jobEnd is what the instance hears at the end of a job.
type jobEnd struct {
	Attempt int             `json:"attempt"`
	Done    []contract.Done `json:"done,omitempty"`
	Failure string          `json:"failure,omitempty"`
}

// spare is what is kept of a job's time to tell how it ended.
const spare = 10 * time.Second

func (j job) plain() bool {
	left := time.Until(j.Deadline)
	return ticket.MatchString(j.Ticket) && j.Attempt == 1 && j.Model == "" && j.Job.Plain() && j.Heartbeat >= 1 && j.Heartbeat <= 600 && left > 0 && left <= (contract.MaxJobSeconds+60)*time.Second
}

func (c *Client) do(ctx context.Context, key string, j job) error {
	var at atomic.Int64
	path := "jobs/" + j.Ticket + "/"
	// What ran does not run again, so its end is worth some more tries.
	return c.attend(ctx, key, j, path, "done", 6,
		func() any { return map[string]any{"attempt": j.Attempt, "step": at.Load()} },
		func(ctx context.Context) any {
			end := jobEnd{Attempt: j.Attempt}
			files, err := c.files(ctx, path+"files", key, j)
			for i, step := range j.Job.Steps {
				if err != nil {
					break
				}
				at.Store(int64(i))
				limit := time.Until(j.Deadline) - spare
				if own := time.Duration(step.Seconds) * time.Second; own > 0 {
					limit = min(limit, own)
				}
				done := contract.Done{State: contract.TimedOut}
				if limit >= time.Second {
					done, err = c.Bench(ctx, files, step, limit)
				}
				end.Done = append(end.Done, done)
				if done.State != contract.Passed {
					break
				}
			}
			if err != nil {
				if ctx.Err() == nil && c.Report != nil {
					c.Report(contract.StepWorkbench, err)
				}
				return jobEnd{Attempt: j.Attempt, Failure: "workbench_failed"}
			}
			return end
		})
}

// files are those of the job, as whoever asked for it sent them.
func (c *Client) files(ctx context.Context, path, key string, j job) ([]byte, error) {
	if j.Job.Files == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := c.send(ctx, path, key, map[string]any{"attempt": j.Attempt}, 1<<10)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	files, err := io.ReadAll(io.LimitReader(res.Body, j.Job.Files+1))
	if err != nil {
		return nil, ErrOffline
	}
	if sum := sha256.Sum256(files); int64(len(files)) != j.Job.Files || hex.EncodeToString(sum[:]) != j.Job.Sum {
		return nil, errProtocol
	}
	return files, nil
}
