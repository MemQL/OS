package pipelines

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// A node that works on a run says once every aliveEvery that the run is alive. A run of which
// nothing was heard for abandonedAfter has lost its node, and the poll closes it.
//
// The steps of a run do not tell the two apart: each app may be built for a quarter of an hour,
// and there is no limit on how many a source has. A run that is alive is silent for a minute and
// the time of a write, and for longer only while the database does not answer or while its
// websites are written at the end (Run.Publishing), each within 15 seconds.
var (
	aliveEvery     = time.Minute
	abandonedAfter = 20 * time.Minute
)

// automaticAttempts is how often a version is begun by itself. One whose node was lost each time,
// or that was interrupted each time, waits for a person, or for the next change.
const automaticAttempts = 3

// What a failed run says of why it failed. An automatic run was interrupted when something else
// than its version ended it before all of its websites were written: a right that was missing or could
// not be read, a change to the source or a website, a build node that was busy although it was free at
// the beginning.
const (
	deploymentFailed      = "deployment_failed"
	deploymentInterrupted = "deployment_interrupted"
)

// FailedPhase is the phase in which a run failed, and empty for a run that did not fail.
func FailedPhase(run map[string]any) string {
	failure, _ := run["error"].(map[string]any)
	switch value(failure, "code") {
	case deploymentFailed, deploymentInterrupted:
		if value(run, "status") == "failed" {
			return value(failure, "scope")
		}
	}
	return ""
}

// BeginsAgain is whether the version of an automatic run is begun by itself once more: the node of
// the run was lost, or the run was interrupted.
func BeginsAgain(run map[string]any) bool {
	failure, _ := run["error"].(map[string]any)
	return value(run, "status") == "abandoned" || value(run, "status") == "failed" && value(failure, "code") == deploymentInterrupted
}

// errRunClosed ends the work on a run that somebody else has closed.
var errRunClosed = errors.New("deployment_closed")

// underWay is whether a node works on the run, or did when it was last heard of.
func underWay(run map[string]any) bool {
	switch value(run, "status") {
	case "analyzing", "building", "publishing":
		return true
	}
	return false
}

// openRun is a run that this node works on. Until it is closed nobody else writes on it. So its
// writes are made one after the other, each on the version that was read right before, and a run
// that comes back after it was closed writes nothing.
type openRun struct {
	s       *Sources
	id      string
	writing sync.Mutex
	// silence ends the signs of life. When it returns, none is on its way.
	silence func()
}

// works gives the signs of life until over is called. The run's work is done on the context it
// returns, which ends once the run turns out to be closed.
func (r *openRun) works(ctx context.Context) (work context.Context, over func()) {
	work, end := context.WithCancel(ctx)
	signs, stop := context.WithCancel(work)
	stopped := make(chan struct{})
	r.silence = func() { stop(); <-stopped }
	go func() {
		defer close(stopped)
		every := time.NewTicker(aliveEvery)
		defer every.Stop()
		for {
			select {
			case <-signs.Done():
				return
			case <-every.C:
			}
			if err := r.alive(ctx); errors.Is(err, errRunClosed) {
				end()
				return
			} else if err != nil {
				r.s.logger.Warn("a deployment could not say that it is alive", "deployment", r.id, "error", err)
			}
		}
	}()
	return work, func() { r.silence(); end() }
}

// alive is not cut off with the run's work: whoever writes next has to know whether it was written.
func (r *openRun) alive(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	server, err := asPipeline(ctx)
	if err != nil {
		return err
	}
	return r.write(server, "heartbeatPackageDeployment", map[string]any{"deploymentId": r.id, "heartbeatAt": now()})
}

func (r *openRun) write(ctx context.Context, name string, args map[string]any) error {
	r.writing.Lock()
	defer r.writing.Unlock()
	at, err := r.version(ctx)
	if err != nil {
		return err
	}
	return r.s.write(memql.ContextWithRowVersionFence(auth.ContextWithInternalOrigin(ctx), deploymentConcept, r.id, at), name, args)
}

// version is the run as it was last written. It is read in the server's own name: its person may
// have lost the account meanwhile.
func (r *openRun) version(ctx context.Context) (time.Time, error) {
	server, err := asPipeline(ctx)
	if err != nil {
		return time.Time{}, err
	}
	run, err := r.s.one(server, "packageDeploymentById", map[string]any{"deploymentId": r.id})
	if err != nil {
		return time.Time{}, err
	}
	if !underWay(run) && value(run, "status") != "awaiting_confirm" {
		return time.Time{}, errRunClosed
	}
	return packageVersion(run), nil
}

// close writes what the run came to, in the server's own name: its person may have lost the
// account meanwhile, and a run left open keeps its source from being deployed again.
func (r *openRun) close(ctx context.Context, outcome map[string]any) error {
	server, err := asPipeline(ctx)
	if err != nil {
		return err
	}
	return r.write(server, "closePackageDeployment", outcome)
}

func asPipeline(ctx context.Context) (context.Context, error) {
	instance, err := memql.ContextAsInstance(ctx, "system:pipelines:run")
	if err != nil {
		return nil, err
	}
	return auth.ContextWithInternalOrigin(instance), nil
}

// Publishing looks at the source again after the builds, and marks the run as publishing. Its
// websites are written with the context it returns. From here on the run gives no more signs of
// life, so that its record stands still, and each of those writes is made on that record and on the
// source as it is now: once the run is closed or the source is changed, none goes through.
func (r Run) Publishing(ctx context.Context) (context.Context, error) {
	r.open.silence()
	ctx, source, err := r.open.s.lookAgain(ctx, r.source, r.Automatic)
	if err != nil {
		return nil, err
	}
	if ctx, err = sourceFence(ctx, source); err != nil {
		return nil, err
	}
	if err := r.open.write(ctx, "advancePackageDeployment", map[string]any{"deploymentId": r.open.id, "status": "publishing"}); err != nil {
		return nil, err
	}
	at, err := r.open.version(ctx)
	if err != nil {
		return nil, err
	}
	return memql.ContextWithRowVersionFence(ctx, deploymentConcept, r.open.id, at), nil
}

// closeAbandoned closes the runs of a source whose node is gone, and says whether there is one
// that is still worked on. A run that waits for its confirmation has no node.
//
// A run is closed on the version that was read. So of two nodes that look at once one closes it,
// and a run that says at this moment that it is alive stays open.
func (s *Sources) closeAbandoned(ctx context.Context, pid string) (busy bool, err error) {
	query, err := parser.RenderCall("query packageDeployments", map[string]any{"packageId": pid})
	if err != nil {
		return false, err
	}
	// The first page is enough: it begins with the newest, and nothing is begun beside a run that
	// is under way.
	page, err := s.engine.Execute(memql.ContextWithFreshRead(ctx), query)
	if err != nil || page == nil {
		return false, err
	}
	server, err := asPipeline(ctx)
	if err != nil {
		return false, err
	}
	for _, run := range memql.MaterializeRows(page.OutputPayload()) {
		if !underWay(run) {
			continue
		}
		id, stage, heard := value(run, "id"), value(run, "status"), packageVersion(run)
		if time.Since(heard) < abandonedAfter {
			busy = true
			continue
		}
		err := s.write(memql.ContextWithRowVersionFence(server, deploymentConcept, id, heard), "closePackageDeployment", map[string]any{
			"deploymentId": id, "status": "abandoned", "finishedAt": now(), "error": map[string]any{"code": "deployment_abandoned", "scope": stage,
				"message": fmt.Sprintf("The node that ran this attempt gave no sign of life for %d minutes, so the attempt was closed. Every website still serves what it served.", int(abandonedAfter.Minutes()))}})
		if memql.IsRowVersionChanged(err) {
			busy = true
			continue
		}
		if err != nil {
			return false, err
		}
		s.logger.Warn("closed a deployment whose node is gone", "package", pid, "deployment", id, "stage", stage)
	}
	return busy, nil
}

// automaticID is the id of a run that began by itself. Each attempt at a version has its own.
func automaticID(pid, version string, attempt int) string {
	key := pid + "\x00" + version
	if attempt > 1 {
		key += "\x00" + strconv.Itoa(attempt)
	}
	return fmt.Sprintf("%s:auto-%x", deploymentConcept, sha256.Sum256([]byte(key)))
}

// LastAttempt is whether this run of a source was the last that began by itself for its version. One
// that ended before its version was recorded began for the version that the last check found.
func LastAttempt(source, run map[string]any) bool {
	version := cmp.Or(value(run, "sourceVersion"), value(source, "latestKnownVersion"))
	return same(value(run, "id"), automaticID(canonical(packageConcept, value(source, "id")), version, automaticAttempts))
}

// automaticRun is the run that publishes a version of a source by itself, out of the source's
// runs. When there is none yet it is the id to begin it with. After a run whose node was lost or
// that was interrupted there is another.
func automaticRun(pid, version string, runs []map[string]any) (id string, run map[string]any) {
	for attempt := 1; ; attempt++ {
		id = automaticID(pid, version, attempt)
		at := slices.IndexFunc(runs, func(run map[string]any) bool { return same(value(run, "id"), id) })
		if at < 0 {
			return id, nil
		}
		if !BeginsAgain(runs[at]) || attempt == automaticAttempts {
			return id, runs[at]
		}
	}
}
