package pipelines

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

const sign = "heartbeatPackageDeployment"

// samplePackage is the source of these runs.
var samplePackage = map[string]any{"id": packageConcept + ":p1", "accountId": "a1", "ownerUserId": "v1:identity:user:u1", "sourceKind": "repo", "status": "active",
	"repoUrl": "https://github.com/example/sample", "createdAt": "2026-01-02T03:04:05Z"}

// oneRun is an engine that knows one run of a source, and what was written on it.
type oneRun struct {
	mu     sync.Mutex
	status string
	wrote  []string
	// meanwhile is the status that somebody else gives the run right after it is read. The
	// version that was read is outdated then, and the Engine refuses a write on it.
	meanwhile string
	outdated  bool
}

var runCall = regexp.MustCompile(`^(\w+) (\w+)\((?:.*\bstatus: "(\w+)")?`)

func (e *oneRun) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	asked := runCall.FindStringSubmatch(call)
	if asked == nil {
		return nil, errors.New("not a call: " + call)
	}
	if asked[2] == "packageById" {
		return memql.NewResultWithOutput([]map[string]any{samplePackage}), nil
	}
	if asked[1] == "query" {
		if e.status == "" || asked[2] != "packageDeploymentById" && asked[2] != "packageDeployments" {
			return nil, nil
		}
		read := memql.NewResultWithOutput([]map[string]any{{"id": deploymentConcept + ":r1", "status": e.status, "createdAt": "2026-01-02T03:04:05Z"}})
		if e.meanwhile != "" {
			e.status, e.outdated = e.meanwhile, true
		}
		return read, nil
	}
	if e.outdated && memql.HasRowVersionFence(ctx, deploymentConcept, deploymentConcept+":r1") {
		return nil, memql.ErrRowVersionChanged
	}
	e.wrote = append(e.wrote, asked[2])
	if e.status = asked[3]; asked[2] == "openPackageDeployment" || asked[2] == sign {
		e.status = "analyzing"
	}
	return nil, nil
}

func (e *oneRun) written() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.wrote)
}

func (e *oneRun) signs() (n int) {
	for _, name := range e.written() {
		if name == sign {
			n++
		}
	}
	return n
}

// waitForSigns waits until the run has said n more times that it is alive.
func (e *oneRun) waitForSigns(t *testing.T, n int) {
	t.Helper()
	for want, late := e.signs()+n, time.After(10*time.Second); e.signs() < want; time.Sleep(time.Millisecond) {
		select {
		case <-late:
			t.Errorf("the run does not say that it is alive: %v", e.written())
			return
		default:
		}
	}
}

// quiet checks that nothing more is written on the run.
func (e *oneRun) quiet(t *testing.T) {
	t.Helper()
	before := e.written()
	time.Sleep(20 * aliveEvery)
	if now := e.written(); !slices.Equal(now, before) {
		t.Errorf("the run goes on being written: %v after %v", now[len(before):], before)
	}
}

// slowRun runs a source for a person, without a wait between the signs of life. GitHub answers
// when it wants to, and with nothing of use.
func slowRun(t *testing.T, engine *oneRun, github func(*http.Request)) error {
	t.Helper()
	t.Setenv(hostedImage, "")
	between := aliveEvery
	aliveEvery = 2 * time.Millisecond
	t.Cleanup(func() { aliveEvery = between })
	noQueue := sql.OpenDB(freeLocks{})
	t.Cleanup(func() { noQueue.Close() })
	s := &Sources{engine: engine, logger: slog.New(slog.DiscardHandler), hostedDB: func() *sql.DB { return noQueue }, client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		github(r)
		return nil, errors.New("no answer")
	})}}
	person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:u1", Role: auth.RoleOwner})
	_, err := s.run(person, samplePackage, "", false, nil, nil, nil)
	return err
}

// However long a run takes, it says all the while that it is alive, and nothing any more once it
// has ended.
func TestARunSaysThatItIsAliveUntilItEnds(t *testing.T) {
	engine := &oneRun{}
	if err := slowRun(t, engine, func(*http.Request) { engine.waitForSigns(t, 5) }); err == nil {
		t.Error("the run ended well without a source")
	}
	if wrote := engine.written(); wrote[0] != "openPackageDeployment" || wrote[len(wrote)-1] != "closePackageDeployment" || engine.signs() != len(wrote)-2 {
		t.Errorf("the run wrote %v", wrote)
	}
	engine.quiet(t)
}

// A run that somebody else has closed ends its work and writes nothing more.
func TestTheWorkOnAClosedRunEnds(t *testing.T) {
	engine := &oneRun{}
	var before []string
	err := slowRun(t, engine, func(r *http.Request) {
		engine.waitForSigns(t, 1)
		engine.mu.Lock()
		engine.status, before = "abandoned", slices.Clone(engine.wrote)
		engine.mu.Unlock()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("the work goes on")
		}
	})
	if !errors.Is(err, errRunClosed) {
		t.Errorf("the run ended with %v", err)
	}
	if now := engine.written(); !slices.Equal(now, before) {
		t.Errorf("the closed run was written: %v after %v", now[len(before):], before)
	}
	engine.quiet(t)
}

// A run can be closed between the moment it is read and the write that follows. It stays closed.
func TestARunIsWrittenAsItWasRead(t *testing.T) {
	for what, write := range map[string]func(context.Context, *openRun) error{
		"a sign of life": func(ctx context.Context, run *openRun) error { return run.alive(ctx) },
		"the next stage": func(ctx context.Context, run *openRun) error {
			run.silence = func() {}
			_, err := Run{open: run, source: samplePackage}.Publishing(ctx)
			return err
		},
		"the end": func(ctx context.Context, run *openRun) error {
			return run.close(ctx, map[string]any{"deploymentId": run.id, "status": "succeeded"})
		},
	} {
		engine := &oneRun{status: "building", meanwhile: "abandoned"}
		run := &openRun{s: &Sources{engine: engine, logger: slog.New(slog.DiscardHandler)}, id: deploymentConcept + ":r1"}
		if err := write(context.Background(), run); !memql.IsRowVersionChanged(err) || engine.status != "abandoned" || len(engine.wrote) != 0 {
			t.Errorf("%s: %v, and the closed run is %s after %v", what, err, engine.status, engine.wrote)
		}
	}
}

// The poll closes a run as it was read, too. One that says in that moment that it is alive stays
// open, and counts as one that is worked on.
func TestARunThatIsHeardOfAfterAllStaysOpen(t *testing.T) {
	for _, c := range []struct {
		meanwhile, status string
		busy              bool
	}{{"", "abandoned", false}, {"building", "building", true}} {
		engine := &oneRun{status: "building", meanwhile: c.meanwhile}
		busy, err := (&Sources{engine: engine, logger: slog.New(slog.DiscardHandler)}).closeAbandoned(context.Background(), packageConcept+":p1")
		if err != nil || busy != c.busy || engine.status != c.status || (len(engine.wrote) == 0) != c.busy {
			t.Errorf("the run is %s after %v, worked on: %v, %v, want it %s", engine.status, engine.wrote, busy, err, c.status)
		}
	}
}

// The websites of a run are written on its record as it stands when it says that it is
// publishing, so from then on nothing else is written on it.
func TestARunThatPublishesStandsStill(t *testing.T) {
	engine := &oneRun{status: "building"}
	between := aliveEvery
	aliveEvery = 2 * time.Millisecond
	t.Cleanup(func() { aliveEvery = between })
	run := &openRun{s: &Sources{engine: engine, logger: slog.New(slog.DiscardHandler)}, id: deploymentConcept + ":r1"}
	ctx, over := run.works(context.Background())
	defer over()
	engine.waitForSigns(t, 2)
	ctx, err := Run{open: run, source: samplePackage}.Publishing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if wrote := engine.written(); wrote[len(wrote)-1] != "advancePackageDeployment" || engine.status != "publishing" {
		t.Errorf("the run is %s after %v", engine.status, wrote)
	}
	if !memql.HasRowVersionFence(ctx, deploymentConcept, run.id) {
		t.Error("the websites are not written on the run's record")
	}
	engine.quiet(t)
	if ctx.Err() != nil {
		t.Error("the work ended with the signs of life")
	}
}

// A version is begun again by itself when its node was lost or it was interrupted, and only then,
// and not for ever.
func TestAnAutomaticRunIsBegunAgainAfterItsNodeWasLost(t *testing.T) {
	const pid, version = packageConcept + ":p1", "a"
	var runs []map[string]any
	seen := map[string]bool{}
	for attempt := 1; attempt <= automaticAttempts; attempt++ {
		id, there := automaticRun(pid, version, runs)
		if there != nil || seen[id] {
			t.Fatalf("attempt %d is not begun: %s, %v", attempt, id, there)
		}
		seen[id] = true
		run := map[string]any{"id": id, "error": map[string]any{"code": "deployment_failed"}}
		runs = append([]map[string]any{run}, runs...)
		for _, status := range []string{"analyzing", "awaiting_confirm", "building", "publishing", "succeeded", "failed", "refused", "cancelled"} {
			run["status"] = status
			if got, there := automaticRun(pid, version, runs); got != id || value(there, "status") != status {
				t.Errorf("beside the attempt %d, which is %s, there is %s, %v", attempt, status, got, there)
			}
		}
		if run["status"] = "abandoned"; attempt == automaticAttempts-1 {
			run["status"], run["error"] = "failed", map[string]any{"code": "deployment_interrupted"}
		}
	}
	if id, there := automaticRun(pid, version, runs); value(there, "status") != "abandoned" {
		t.Errorf("after %d lost attempts another is begun: %s", automaticAttempts, id)
	}
	for _, other := range [][2]string{{pid, "b"}, {packageConcept + ":p2", version}} {
		if id, there := automaticRun(other[0], other[1], runs); there != nil || seen[id] {
			t.Errorf("version %s of %s is taken for the one that was lost", other[1], other[0])
		}
	}
}
