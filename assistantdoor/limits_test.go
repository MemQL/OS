package assistantdoor

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stopped is a clock that only the test moves.
type stopped struct {
	mu  sync.Mutex
	now time.Time
}

func newStopped() *stopped { return &stopped{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *stopped) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stopped) move(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

// passing asks n times and says how many calls were let through.
func passing(l *limiter, n int, person, assistant, tool string) (passed int) {
	for range n {
		if ok, _, _ := l.take(person, assistant, tool); ok {
			passed++
		}
	}
	return passed
}

func TestLimits(t *testing.T) {
	clock := newStopped()
	l := newLimiter(clock.read)
	if n := passing(l, 60, "ana", "helper", "list_apps"); n != 60 {
		t.Fatalf("%d of 60 calls at once passed", n)
	}
	// One allowance is for all tools.
	ok, retry, _ := l.take("ana", "helper", "describe_app")
	if ok || retry < 1 {
		t.Errorf("the 61st call: passed %t, again in %d seconds", ok, retry)
	}
	if n := passing(l, 60, "ben", "helper", "list_apps"); n != 60 {
		t.Errorf("another person had %d calls", n)
	}
	if n := passing(l, 60, "ana", "other", "list_apps"); n != 60 {
		t.Errorf("the same person through another assistant had %d calls", n)
	}
	passed := 0
	for range 600 {
		clock.move(100 * time.Millisecond)
		passed += passing(l, 2, "ana", "helper", "list_apps")
	}
	if passed != 240 {
		t.Errorf("%d calls passed over the next minute, want 240", passed)
	}
	// What was refused cost nothing, and waiting saves up no more than 60.
	clock.move(time.Hour)
	if n := passing(l, 100, "ana", "helper", "list_apps"); n != 60 {
		t.Errorf("after an hour, %d calls at once passed", n)
	}
}

func TestAnActionHasATighterLimit(t *testing.T) {
	clock := newStopped()
	l := newLimiter(clock.read)
	if n := passing(l, 10, "ana", "helper", "run_action"); n != 10 {
		t.Fatalf("%d of 10 actions at once passed", n)
	}
	if ok, retry, _ := l.take("ana", "helper", "run_action"); ok || retry != 2 {
		t.Errorf("the 11th action: passed %t, again in %d seconds", ok, retry)
	}
	// The actions counted against all tools too, and those refused did not.
	if n := passing(l, 100, "ana", "helper", "list_apps"); n != 50 {
		t.Errorf("%d other calls passed after 10 actions, want 50", n)
	}
	passed := 0
	for range 600 {
		clock.move(100 * time.Millisecond)
		passed += passing(l, 1, "ana", "helper", "run_action")
	}
	if passed != 30 {
		t.Errorf("%d actions passed over the next minute, want 30", passed)
	}
}

func TestAnActionRefusedForAllToolsUsesNothingOfItsOwn(t *testing.T) {
	clock := newStopped()
	l := newLimiter(clock.read)
	passing(l, 60, "ana", "helper", "list_apps")
	if n := passing(l, 20, "ana", "helper", "run_action"); n != 0 {
		t.Fatalf("%d actions passed with nothing left", n)
	}
	clock.move(15 * time.Second)
	if n := passing(l, 100, "ana", "helper", "run_action"); n != 10 {
		t.Errorf("%d of 10 actions at once passed after the refusals", n)
	}
}

func TestAnIdleCallerIsForgotten(t *testing.T) {
	clock := newStopped()
	l := newLimiter(clock.read)
	for i := range 1000 {
		passing(l, 1, fmt.Sprint("person-", i), "helper", "run_action")
	}
	if n := len(l.callers); n != 1000 {
		t.Fatalf("%d entries for 1000 callers", n)
	}
	clock.move(2 * time.Minute)
	passing(l, 1, "ana", "helper", "list_apps")
	if n := len(l.callers); n != 1 {
		t.Errorf("%d entries after the others had long been idle", n)
	}
}

func TestTheLimiterCountsRightWhenManyAsk(t *testing.T) {
	clock := newStopped()
	l := newLimiter(clock.read)
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { passed.Add(int32(passing(l, 20, "ana", "helper", "list_apps"))) })
	}
	wg.Wait()
	if n := passed.Load(); n != 60 {
		t.Errorf("%d of 400 calls passed", n)
	}
}

// reading gives the door a tool of this name that only reads, as the door's own
// reads are.
func reading(d *door, name string, op func(context.Context, *http.Request) (any, error)) {
	d.tools = append(d.tools, newTool(mcp.Tool{Name: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, r *http.Request, _ app.Assistant, _ struct{}) (any, error) {
			return op(ctx, r)
		}))
}

func TestALimitedCallIsRefusedBeforeAnythingRuns(t *testing.T) {
	run := &fakeRunner{}
	d := testDoor(run)
	clock := newStopped()
	d.limits = newLimiter(clock.read)
	var log bytes.Buffer
	d.logger = slog.New(slog.NewTextHandler(&log, nil))
	reading(d, "read_data", func(_ context.Context, r *http.Request) (any, error) {
		_, err := d.run.Run(r, "", nil, "")
		return "read", err
	})
	session := connect(t, serveDoor(t, d).URL, nil, "")
	for i := range 60 {
		if got := callText(t, session, "read_data"); got != `{"value":"read"}` {
			t.Fatalf("call %d answered %s", i+1, got)
		}
	}
	const refused = `{"refused":{"code":"try_again","message":"This cannot be done just now. Try again shortly.","retryAfterSeconds":1}}`
	for range 3 {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_data"})
		if err != nil {
			t.Fatal(err)
		}
		if got := result.Content[0].(*mcp.TextContent).Text; got != refused || !result.IsError {
			t.Errorf("over the limit, answered %s", got)
		}
	}
	// Nothing of a refused call is read.
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_data", Arguments: map[string]any{secret: secret}})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Content[0].(*mcp.TextContent).Text; got != refused {
		t.Errorf("with arguments, answered %s", got)
	}
	if n := run.calls.Load(); n != 60 {
		t.Errorf("the runner saw %d calls", n)
	}
	// One line for a stretch of refusals, and another for the next stretch.
	const line = "holding a caller to its limit"
	if n := strings.Count(log.String(), line); n != 1 {
		t.Errorf("%d lines for one stretch:\n%s", n, log.String())
	}
	clock.move(time.Second)
	for range 10 {
		callText(t, session, "read_data")
	}
	if n := strings.Count(log.String(), line); n != 1 {
		t.Errorf("%d lines while the caller kept at it:\n%s", n, log.String())
	}
	clock.move(time.Minute)
	for range 62 {
		callText(t, session, "read_data")
	}
	if n := strings.Count(log.String(), line); n != 2 {
		t.Errorf("%d lines after a second stretch:\n%s", n, log.String())
	}
	if !strings.Contains(log.String(), "level=INFO") || strings.Contains(log.String(), secret) {
		t.Errorf("the log:\n%s", log.String())
	}
}

// Whoever runs the node finds on its log what came late. The caller is told
// nothing of it.
func TestAReadPastItsDeadlineSaysTryAgain(t *testing.T) {
	d := testDoor(&recorded{})
	d.deadline = 50 * time.Millisecond
	d.run = silent{}
	log := &logged{}
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	reading(d, "read_data", func(_ context.Context, r *http.Request) (any, error) { return d.run.Run(r, "", nil, "") })
	reading(d, "read_slowly", func(ctx context.Context, _ *http.Request) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	reading(d, "refused_late", func(ctx context.Context, _ *http.Request) (any, error) {
		<-ctx.Done()
		return nil, refuse("not_allowed")
	})
	reading(d, "failed_late", func(ctx context.Context, _ *http.Request) (any, error) {
		<-ctx.Done()
		return nil, engineRefused("Unknown", 500)
	})
	// What a call that changes something came to is not known by then, so it
	// is not told to try again.
	offer(d, "change", func(r *http.Request, _ app.Assistant) (any, error) { return d.run.Run(r, "", nil, "") })
	session := connect(t, serveDoor(t, d).URL, nil, "")
	const again = `{"refused":{"code":"try_again","message":"This cannot be done just now. Try again shortly.","retryAfterSeconds":5}}`
	for tool, late := range map[string]string{
		"read_data": "deadline exceeded", "read_slowly": "deadline exceeded", "refused_late": "not_allowed", "failed_late": engineReference,
	} {
		if got := callText(t, session, tool); got != again {
			t.Errorf("%s answered %s", tool, got)
		}
		if said := log.take(); !strings.Contains(said, "tool="+tool) || !strings.Contains(said, late) {
			t.Errorf("the log says of %s, which came to %q:\n%s", tool, late, said)
		}
	}
	if got := callText(t, session, "change"); !strings.Contains(got, `"error"`) || reference.FindString(got) == "" {
		t.Errorf("a late change answered %s", got)
	}
}

// A tool hands what kept it from its answer to refusalOf, before anybody looks
// at the time. A call whose time was up is no refusal there, so the door's own
// reads say to try again, and a tool that changes something does not.
func TestRefusalOfLeavesALateCallAsItIs(t *testing.T) {
	d := catalogueDoor(&recorded{}, machinesMark)
	d.run, d.deadline = silent{}, 50*time.Millisecond
	d.tools = append(d.tools, d.brandTools()...)
	d.tools = append(d.tools, newTool(mcp.Tool{Name: "change"},
		func(ctx context.Context, r *http.Request, _ app.Assistant, _ struct{}) (any, error) {
			_, err := d.run.Run(r, "", nil, "")
			return nil, refusalOf(ctx, err)
		}))
	for tool, arguments := range map[string]map[string]any{"list_apps": nil, "describe_app": {"app": "fleet"}, "get_brand": nil} {
		if got := ask(t, d, tool, arguments); !strings.Contains(got, `"code":"try_again"`) || !strings.Contains(got, `"retryAfterSeconds":5`) {
			t.Errorf("a late %s answered %s", tool, got)
		}
	}
	if got := ask(t, d, "change", nil); !strings.Contains(got, `"error"`) || strings.Contains(got, "try_again") || reference.FindString(got) == "" {
		t.Errorf("a late change answered %s", got)
	}
}

// A read that answered is answered, however late it was.
func TestALateReadThatSucceededKeepsItsAnswer(t *testing.T) {
	d := testDoor(&fakeRunner{})
	d.deadline = 50 * time.Millisecond
	reading(d, "read_late", func(ctx context.Context, _ *http.Request) (any, error) {
		<-ctx.Done()
		return "late", nil
	})
	if got := callText(t, connect(t, serveDoor(t, d).URL, nil, ""), "read_late"); got != `{"value":"late"}` {
		t.Errorf("answered %s", got)
	}
}

// silent is a runner that never answers: it waits as long as its request has.
type silent struct{}

func (silent) Run(r *http.Request, _ string, _ map[string]any, _ string) (app.QueryResult, error) {
	<-r.Context().Done()
	return app.QueryResult{}, fmt.Errorf("not waited for: %w", r.Context().Err())
}
