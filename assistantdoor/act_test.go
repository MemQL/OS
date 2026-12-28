package assistantdoor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/work"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// history is what became of an action, in order: what was written of it and
// when it ran. What stands for the Engine and for Work share one.
type history struct {
	mu    sync.Mutex
	lines []string
}

func (h *history) add(line string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = append(h.lines, line)
}

// acting stands for the Engine. It answers the read of the person's catalogue,
// and takes any other operation for the action.
type acting struct {
	recorded
	history *history
	// does is what the action does. nil is one that goes well.
	does func(r *http.Request) error
	ran  []asked
}

func (a *acting) Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	if operation == "appForMe" {
		return a.recorded.Run(r, operation, args, cursor)
	}
	a.history.add("run " + operation)
	a.ran = append(a.ran, asked{operation, cursor, args})
	if a.does != nil {
		if err := a.does(r); err != nil {
			return app.QueryResult{}, err
		}
	}
	if err := r.Context().Err(); err != nil {
		return app.QueryResult{}, fmt.Errorf("not waited for: %w", err)
	}
	return app.QueryResult{Rows: []map[string]any{{"ok": true}}}, nil
}

// notebook stands for Work's recorder. As that one, it writes nothing once its
// context is over.
type notebook struct {
	history *history
	origins []work.Origin
	steps   []work.Step
	ended   []ending
	// begins and ends are what happens to the two writes. nil is one that goes
	// well.
	begins, ends func(ctx context.Context) error
}

// ending is how a step was closed.
type ending struct {
	ticket                    work.Ticket
	status, refusal, errorRef string
}

func (n *notebook) Begin(ctx context.Context, o work.Origin, s work.Step) (work.Ticket, error) {
	n.history.add("begin")
	n.origins, n.steps = append(n.origins, o), append(n.steps, s)
	if n.begins != nil {
		if err := n.begins(ctx); err != nil {
			return work.Ticket{}, err
		}
	}
	return work.Ticket{Goal: "g1", Run: "r1", Step: "s1", Page: o.Surface == "page"}, ctx.Err()
}

func (n *notebook) End(ctx context.Context, ticket work.Ticket, status, refusal, errorRef string) error {
	n.history.add("end " + status)
	n.ended = append(n.ended, ending{ticket, status, refusal, errorRef})
	if n.ends != nil {
		if err := n.ends(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// begun is the ticket the notebook gives for an action asked for in a chat.
var begun = work.Ticket{Goal: "g1", Run: "r1", Step: "s1"}

// actingDoor is a door that offers a person's machines to read and to pause.
// The person has these tasks in Fleet.
func actingDoor(tasks ...discovery.Task) (*door, *acting, *notebook) {
	h := &history{}
	run := &acting{recorded: recorded{answer: fleetAnswer(tasks)}, history: h}
	book := &notebook{history: h}
	d := catalogueDoor(&run.recorded, machinesMark, pauseMark)
	d.run, d.recorder = run, book
	d.tools = append(d.tools, d.actionTools()...)
	return d, run, book
}

// pressed is what an assistant sends to pause the machine m1, with other values
// in place of these. nil leaves one out.
func pressed(other map[string]any) map[string]any {
	in := map[string]any{"app": "fleet", "task": "fleetPause.pause", "record": "m1", "request": "Pause the studio machine.", "surface": "chat"}
	for name, value := range other {
		in[name] = value
		if value == nil {
			delete(in, name)
		}
	}
	return in
}

func wantHistory(t *testing.T, h *history, want ...string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Equal(h.lines, want) {
		t.Errorf("what happened was %q, want %q", h.lines, want)
	}
}

func wantEnded(t *testing.T, book *notebook, want ending) {
	t.Helper()
	if !slices.Equal(book.ended, []ending{want}) {
		t.Errorf("the step ended %+v, want %+v", book.ended, want)
	}
}

// wantOnTheLog wants a cause on a line with a reference, and nothing that was
// sent.
func wantOnTheLog(t *testing.T, said, reference, cause string) {
	t.Helper()
	found := slices.ContainsFunc(strings.Split(said, "\n"), func(line string) bool {
		return strings.Contains(line, "level=ERROR") && strings.Contains(line, reference) && strings.Contains(line, cause)
	})
	if reference == "" || !found || strings.Contains(said, secret) {
		t.Errorf("want %q under the reference %q and nothing that was sent, got\n%s", cause, reference, said)
	}
}

// pausedAnswer is the answer to what pressed sends.
const pausedAnswer = `{"value":{"done":true,"work":{"goal":"g1","run":"r1","step":"s1"},"changed":["fleetMachines.list"]}}`

func TestRunActionWritesTheStepBeforeItRuns(t *testing.T) {
	d, run, book := actingDoor(machinesTask(), pauseTask())
	wantAnswer(t, ask(t, d, "run_action", pressed(nil)), pausedAnswer)
	wantHistory(t, run.history, "begin", "run fleetPause", "end done")
	wantEnded(t, book, ending{begun, "done", "", ""})
}

// The Engine sizes an answer once the call has run, so an action whose answer
// it could not send has made its change, and is told as done. Nothing of the
// answer is told either way.
func TestAnActionWhoseAnswerIsTooLargeIsDone(t *testing.T) {
	d, run, book := actingDoor(pauseTask())
	run.does = func(*http.Request) error { return engineRefused("RESULT_TOO_LARGE", 500) }
	wantAnswer(t, ask(t, d, "run_action", pressed(nil)), pausedAnswer)
	wantHistory(t, run.history, "begin", "run fleetPause", "end done")
	wantEnded(t, book, ending{begun, "done", "", ""})
}

// Nothing runs that is not on record, and whoever asked for it is told that nothing was
// done. A refusal is told all the same, without the work it is not in: what they asked for
// is refused whether or not it could be kept that they did. When the database is away, the
// catalogue and the record commonly fail together, and then too nothing was done.
func TestRunActionDoesNotRunWhenTheStepCannotBeWritten(t *testing.T) {
	for name, tc := range map[string]struct {
		task, want string
		catalogue  error
	}{
		"an action": {task: "fleetPause.pause",
			want: `{"refused":{"code":"try_again","message":"This could not be done just now, and nothing was changed. Try again shortly.","retryAfterSeconds":5}}`},
		"a refusal": {task: "fleetRename.rename",
			want: `{"refused":{"code":"not_offered","message":"This is not open to assistants."}}`},
		"a catalogue that cannot be read either": {task: "fleetPause.pause", catalogue: engineRefused("Unavailable", 503),
			want: `{"refused":{"code":"try_again","message":"This cannot be done just now. Try again shortly.","retryAfterSeconds":5}}`},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book := actingDoor(pauseTask(), renameTask())
			run.recorded.err = tc.catalogue
			book.begins = func(context.Context) error { return errors.New("the store did not answer") }
			log := &logged{}
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"task": tc.task, "record": secret, "request": secret})), tc.want)
			wantHistory(t, run.history, "begin")
			if line := log.take(); !strings.Contains(line, "the store did not answer") || strings.Contains(line, secret) {
				t.Errorf("logged %s", line)
			}
		})
	}
}

// Each input of the call comes from where its app says. What is fixed is in the
// person's catalogue, read for the record that was sent, and the account is the
// connection's.
func TestRunActionTakesFixedInputsFromThePersonsCatalogue(t *testing.T) {
	task := pauseTask()
	task.Inputs = append(task.Inputs, discovery.Input{Name: "accountId", Source: discovery.Account, Type: "string", Required: true})
	d, run, book := actingDoor(task)
	wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"recordType": "group", "inputs": map[string]any{"note": "repair"}})), pausedAnswer)
	wantSent(t, &run.recorded, asked{operation: "appForMe", args: map[string]any{"app": "fleet", "recordId": "m1", "recordType": "group"}})
	if want := []asked{{operation: "fleetPause", args: map[string]any{"id": "m1", "paused": true, "note": "repair", "accountId": "acme"}}}; !reflect.DeepEqual(run.ran, want) {
		t.Errorf("ran %+v, want %+v", run.ran, want)
	}

	d, run, book = actingDoor(pauseTask())
	wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"inputs": map[string]any{"paused": false}})),
		`{"refused":{"code":"invalid_input","message":"Some of what was sent is missing or wrong.","inputs":["paused"],"work":{"goal":"g1","run":"r1","step":"s1"}}}`)
	wantHistory(t, run.history, "begin", "end refused")
	wantEnded(t, book, ending{begun, "refused", "invalid_input", ""})
}

// Whatever is refused was asked for, and is on the person's record with its
// code. That holds for an app and for a task that are not there.
func TestRunActionRefusalsAreRecorded(t *testing.T) {
	for _, tc := range []struct {
		name string
		// catalogue is why the person's own answer cannot be had, and call what
		// the Engine says of the action.
		catalogue, call error
		other           map[string]any
		code            string
		step            work.Step
		seconds         int
	}{
		{name: "a task that is not open", other: map[string]any{"task": "fleetRename.rename"},
			code: "not_offered", step: work.Step{App: "fleet", Task: "fleetRename.rename", Record: "m1"}},
		{name: "a task the person has to confirm", other: map[string]any{"task": "fleetRevoke.revoke"},
			code: "needs_confirmation", step: work.Step{App: "fleet", Task: "fleetRevoke.revoke", Record: "m1"}},
		{name: "an action that has turned into its other form", other: map[string]any{"task": "fleetPause.resume"},
			code: "stale_offer", step: work.Step{App: "fleet", Task: "fleetPause.resume", Record: "m1"}},
		{name: "a revision it no longer has", other: map[string]any{"revision": "0123456789ab"},
			code: "stale_offer", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}},
		{name: "an app the person does not have", catalogue: engineRefused(memql.CodeCapabilityNotHeld, 403),
			code: "not_allowed", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}},
		{name: "a catalogue that cannot be read just now", catalogue: engineRefused("Unavailable", 503),
			code: "try_again", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}, seconds: 5},
		{name: "an app that is not there", other: map[string]any{"app": "nothing"},
			code: "not_offered", step: work.Step{App: "nothing", Task: "fleetPause.pause", Record: "m1"}},
		{name: "a task that is not there", other: map[string]any{"task": "nothing"},
			code: "not_offered", step: work.Step{App: "fleet", Task: "nothing", Record: "m1"}},
		{name: "a right the person does not hold", call: engineRefused(memql.CodeCapabilityNotHeld, 403),
			code: "not_allowed", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}},
		{name: "a call that only the person may make", call: engineRefused(auth.PersonSessionRequired, 403),
			code: "needs_confirmation", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}},
		{name: "a value the handler does not take", call: engineRefused(string(memql.ErrorCodeInvalidArgument), 400),
			code: "invalid_input", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}},
		{name: "a call that did not run", call: engineRefused("Unavailable", 503),
			code: "try_again", step: work.Step{App: "fleet", Task: "fleetPause.pause", Record: "m1"}, seconds: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, run, book := actingDoor(machinesTask(), pauseTask(), renameTask(), revokeTask())
			run.recorded.err = tc.catalogue
			run.does = func(*http.Request) error { return tc.call }
			want := map[string]any{"code": tc.code, "message": refusalMessages[tc.code], "work": map[string]any{"goal": "g1", "run": "r1", "step": "s1"}}
			if tc.seconds > 0 {
				want["retryAfterSeconds"] = tc.seconds
			}
			data, _ := json.Marshal(map[string]any{"refused": want})
			wantAnswer(t, ask(t, d, "run_action", pressed(tc.other)), string(data))
			if tc.call == nil {
				wantHistory(t, run.history, "begin", "end refused")
			} else {
				wantHistory(t, run.history, "begin", "run fleetPause", "end refused")
			}
			if !reflect.DeepEqual(book.steps, []work.Step{tc.step}) {
				t.Errorf("recorded %+v, want %+v", book.steps, tc.step)
			}
			wantEnded(t, book, ending{begun, "refused", tc.code, ""})
		})
	}
}

// An app can refuse by a code of its own, and its mark says as what and why. The person
// is told that sentence. A status that does not say that nothing was changed stays a
// failure, and a code that the mark does not name is told as any other.
func TestAnActionIsRefusedInItsAppsOwnWords(t *testing.T) {
	kept := discovery.OfferedRefusal{Code: "machine_kept", As: discovery.NeedsPerson, Says: "This machine is kept, so you have to do it yourself, signed in."}
	busy := discovery.OfferedRefusal{Code: "machine_busy", As: discovery.TryAgain, Says: "Others are changing this machine just now."}
	taken := discovery.OfferedRefusal{Code: "name_taken", As: discovery.WrongInput, Says: "Another machine has this name."}
	alone := discovery.OfferedRefusal{Code: "machine_alone", As: discovery.NotPossible, Says: "This is the only machine, so nobody can pause it."}
	const work = `,"work":{"goal":"g1","run":"r1","step":"s1"}}}`
	for name, tc := range map[string]struct {
		code   string
		status int
		want   string
	}{
		"what only the person does": {kept.Code, 403, `{"refused":{"code":"needs_confirmation","message":"` + kept.Says + `"` + work},
		"what can be tried again":   {busy.Code, 400, `{"refused":{"code":"try_again","message":"` + busy.Says + `","retryAfterSeconds":5` + work},
		"a value that will not do":  {taken.Code, 400, `{"refused":{"code":"invalid_input","message":"` + taken.Says + `"` + work},
		"what nobody can do here":   {alone.Code, 400, `{"refused":{"code":"not_allowed","message":"` + alone.Says + `"` + work},
		"a code nobody named":       {"machine_odd", 400, `{"refused":{"code":"invalid_input","message":"` + refusalMessages["invalid_input"] + `"` + work},
		"what may have been done":   {kept.Code, 500, ""},
	} {
		d, run, _ := actingDoor(pauseTask())
		run.does = func(*http.Request) error { return engineRefused(tc.code, tc.status) }
		mark := pauseMark
		mark.Offered.Action = &discovery.OfferedAction{Intents: mark.Offered.Action.Intents, Refusals: []discovery.OfferedRefusal{kept, busy, taken, alone}}
		d.marks = []discovery.Mark{machinesMark, mark}
		said := ask(t, d, "run_action", pressed(nil))
		if tc.want == "" {
			if !strings.Contains(said, engineReference) {
				t.Errorf("%s: %s", name, said)
			}
			continue
		}
		wantAnswer(t, said, tc.want)
	}
}

// What cannot be right, whoever sends it, is refused by name before anything is
// read or written. Whatever Work would not take is among it.
func TestRunActionWritesNothingForABadEnvelope(t *testing.T) {
	for name, tc := range map[string]struct {
		other map[string]any
		wrong []string
	}{
		"no request":                          {map[string]any{"request": nil}, []string{"request"}},
		"an empty request":                    {map[string]any{"request": ""}, []string{"request"}},
		"a request of spaces":                 {map[string]any{"request": " \t\n\u00a0"}, []string{"request"}},
		"a request of 2,001 characters":       {map[string]any{"request": strings.Repeat("é", 2001)}, []string{"request"}},
		"a request with a NUL in it":          {map[string]any{"request": "Pause\x00it."}, []string{"request"}},
		"no surface":                          {map[string]any{"surface": nil}, []string{"surface"}},
		"a surface there is not":              {map[string]any{"surface": "email"}, []string{"surface"}},
		"a surface in another case":           {map[string]any{"surface": "Chat"}, []string{"surface"}},
		"a task of 101 characters":            {map[string]any{"task": strings.Repeat("t", 101)}, []string{"task"}},
		"a task that is no name":              {map[string]any{"task": "fleetPause(pause)"}, []string{"task"}},
		"a task on two lines":                 {map[string]any{"task": "fleetPause.pause\n"}, []string{"task"}},
		"a task that opens with a dot":        {map[string]any{"task": ".pause"}, []string{"task"}},
		"an app of 101 characters":            {map[string]any{"app": strings.Repeat("a", 101)}, []string{"app"}},
		"an app that is no name":              {map[string]any{"app": secret}, []string{"app"}},
		"an empty app":                        {map[string]any{"app": ""}, []string{"app"}},
		"a record of 129 bytes":               {map[string]any{"record": strings.Repeat("m", 129)}, []string{"record"}},
		"a record with a space":               {map[string]any{"record": "m1 " + secret}, []string{"record"}},
		"a record with a control character":   {map[string]any{"record": "m1\x07"}, []string{"record"}},
		"an approval of 129 bytes":            {map[string]any{"approval": strings.Repeat("a", 129)}, []string{"approval"}},
		"an approval with a space":            {map[string]any{"approval": "a1 " + secret}, []string{"approval"}},
		"whom it is for":                      {map[string]any{"person": "ben"}, []string{"person"}},
		"everything that is wrong, all named": {map[string]any{"app": "", "task": "", "record": " ", "request": "", "surface": ""}, []string{"app", "record", "request", "surface", "task"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book := actingDoor(pauseTask())
			data, _ := json.Marshal(map[string]any{"refused": map[string]any{"code": "invalid_input", "message": refusalMessages["invalid_input"], "inputs": tc.wrong}})
			wantAnswer(t, ask(t, d, "run_action", pressed(tc.other)), string(data))
			wantHistory(t, run.history)
			if len(run.sent) != 0 || len(book.steps) != 0 {
				t.Errorf("asked for %+v and recorded %+v", run.sent, book.steps)
			}
		})
	}

	// Of an action over the limit nothing is read.
	d, run, book := actingDoor(pauseTask())
	d.limits = newLimiter(newStopped().read)
	session := connect(t, serveDoor(t, d).URL, nil, "")
	var got string
	for range 11 {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_action", Arguments: pressed(nil)})
		if err != nil {
			t.Fatal(err)
		}
		got = result.Content[0].(*mcp.TextContent).Text
	}
	if !strings.Contains(got, `"code":"try_again"`) || strings.Contains(got, `"work"`) || len(book.steps) != 10 || len(run.ran) != 10 {
		t.Errorf("the 11th action at once: %s, with %d steps and %d runs", got, len(book.steps), len(run.ran))
	}
}

// The longest of what may be sent is taken as it is, by the door and by Work.
// What Work alone refused would be a failure, and name no input.
func TestRunActionTakesTheLongestRequestAndNames(t *testing.T) {
	d, run, book := actingDoor()
	request, name, record := strings.Repeat("é", 2000), "a"+strings.Repeat(".Z", 49)+"9", strings.Repeat("é", 64)
	got := ask(t, d, "run_action", pressed(map[string]any{"app": name, "task": name, "record": record, "request": request}))
	if !strings.Contains(got, `"code":"not_offered"`) {
		t.Errorf("answered %s", got)
	}
	wantHistory(t, run.history, "begin", "end refused")
	if len(book.steps) != 1 || book.steps[0] != (work.Step{App: name, Task: name, Record: record}) || book.origins[0].Statement != request {
		t.Fatalf("recorded %+v of %+v", book.steps, book.origins)
	}
	if err := refusedByWork(book.origins[0], book.steps[0]); err != nil {
		t.Errorf("Work would refuse it: %v", err)
	}
	// Of the same step with one character more it says no.
	longer := book.origins[0]
	longer.Statement += "é"
	if err := refusedByWork(longer, book.steps[0]); err == nil || !strings.Contains(err.Error(), "request is longer") {
		t.Errorf("of a request of 2,001 characters Work says %v", err)
	}
}

// refusedByWork is why Work's recorder would not take a step, or nil. This one
// has neither a clock nor a store. It looks at a step before it needs them, so
// one it takes ends in the panic of what is missing. Any other panic is no
// answer.
func refusedByWork(o work.Origin, s work.Step) (err error) {
	defer func() {
		lost := recover()
		if fault, ok := lost.(runtime.Error); lost != nil && (!ok || !strings.Contains(fault.Error(), "nil pointer")) {
			panic(lost)
		}
	}()
	_, err = new(work.Recorder).Begin(context.Background(), o, s)
	return err
}

// A step that failed names the failure by the reference the assistant was
// given, so that whoever reads either finds it on the log.
func TestAFailedActionLeavesAFailedStepWithItsReference(t *testing.T) {
	for name, tc := range map[string]struct {
		does   func(*http.Request) error
		engine bool   // the reference is the Engine's
		cause  string // what the door writes on the log, when the Engine did not
	}{
		"a call that failed":               {func(*http.Request) error { return engineRefused("Internal", 500) }, true, ""},
		"a call whose answer was lost":     {func(*http.Request) error { return engineRefused("Unknown", 500) }, true, ""},
		"a connection that ended":          {func(*http.Request) error { return engineRefused("session_revoked", 401) }, true, ""},
		"a failure without a reference":    {func(*http.Request) error { return &app.QueryRefusal{Code: "Internal", Status: 500} }, false, ""},
		"a call the Engine would not take": {func(*http.Request) error { return errors.New("no such argument") }, false, "no such argument"},
		"a call that panics":               {func(*http.Request) error { panic("lost its way") }, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book := actingDoor(pauseTask())
			run.does = tc.does
			log := &logged{}
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			got := ask(t, d, "run_action", pressed(map[string]any{"record": secret, "request": secret}))
			wantHistory(t, run.history, "begin", "run fleetPause", "end failed")
			id := reference.FindString(got)
			if !strings.HasPrefix(got, `{"error":`) || id == "" || (id == engineReference) != tc.engine {
				t.Fatalf("answered %s", got)
			}
			wantEnded(t, book, ending{begun, "failed", "", id})
			wantOnTheLog(t, log.take(), id, tc.cause)
		})
	}
}

// connection stands for what the Engine keeps on a request: whose it is.
type connection struct{}

// calling is one call of run_action, with nothing in between, by a caller who
// is there as long as ctx is.
func calling(ctx context.Context, d *door, arguments map[string]any) string {
	data, _ := json.Marshal(arguments)
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil).WithContext(context.WithValue(ctx, connection{}, "ana's"))
	result := answer(ctx, d.logger, func(ctx context.Context) (any, error) {
		return d.actionTools()[0].inTime(ctx, d, r, ana, data)
	})
	return result.Content[0].(*mcp.TextContent).Text
}

// left is how long a context has.
func left(ctx context.Context) time.Duration {
	end, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	return time.Until(end)
}

// An action that is cut off by its deadline may have been carried out, so
// nobody is told to try again. Its step is closed all the same, in a time of
// its own, and whoever reads it later is told what failed can mean.
func TestAnActionPastItsDeadlineIsAFailureNotATryAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, book := actingDoor(pauseTask())
		run.does = func(r *http.Request) error { <-r.Context().Done(); return nil }
		var toClose time.Duration
		book.ends = func(ctx context.Context) error { toClose = left(ctx); return nil }
		start := time.Now()
		got := calling(t.Context(), d, pressed(nil))
		if took := time.Since(start); took != callDeadline {
			t.Errorf("the action was waited for %v", took)
		}
		if !strings.HasPrefix(got, `{"error":`) {
			t.Errorf("answered %s", got)
		}
		wantHistory(t, run.history, "begin", "run fleetPause", "end failed")
		wantEnded(t, book, ending{begun, "failed", "", reference.FindString(got)})
		if toClose != 10*time.Second {
			t.Errorf("the step had %v to be closed in", toClose)
		}
	})
	offeredtest.Says(t, "workOne.read", "runs", "failed (errorRef; may still have been done)")
}

// What was refused changed nothing, however late that was said. So it is told and
// kept as the refusal it is. That is unlike a read, where a late refusal may only
// say that a right could not be read any longer.
func TestAnActionRefusedPastItsDeadlineIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, book := actingDoor(pauseTask())
		run.does = func(r *http.Request) error {
			<-r.Context().Done()
			return engineRefused(memql.CodeCapabilityNotHeld, http.StatusForbidden)
		}
		wantAnswer(t, calling(t.Context(), d, pressed(nil)), `{"refused":{"code":"not_allowed","message":"`+refusalMessages["not_allowed"]+`",
			"work":{"goal":"g1","run":"r1","step":"s1"}}}`)
		wantHistory(t, run.history, "begin", "run fleetPause", "end refused")
		wantEnded(t, book, ending{begun, "refused", "not_allowed", ""})
	})
}

// What stands in front of an instance commonly ends an answer of which no byte
// has come for a minute. Also an action that uses all its time, and whose step
// then uses all of its own, is answered by the door before that.
func TestAnActionIsAnsweredWithinAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, book := actingDoor(pauseTask())
		run.does = func(r *http.Request) error { <-r.Context().Done(); return nil }
		book.ends = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		start := time.Now()
		if got := calling(t.Context(), d, pressed(nil)); reference.FindString(got) == "" {
			t.Errorf("answered %s", got)
		}
		if took := time.Since(start); took >= time.Minute {
			t.Errorf("the answer came after %v", took)
		}
	})
}

// Somebody presses a button and closes the page. From the moment the step is
// begun that changes nothing: what was asked for is done, in the time it had,
// and the record says so.
func TestAnActionGoesOnWithoutItsCaller(t *testing.T) {
	for _, moment := range []string{"while its step is written", "while it runs", "while its step is closed"} {
		t.Run("gone "+moment, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, run, book := actingDoor(machinesTask(), pauseTask())
				caller, leave := context.WithCancel(t.Context())
				defer leave()
				// at is a second later, and what is going on has that long left.
				at := func(now string, ctx context.Context, has time.Duration) error {
					time.Sleep(time.Second)
					if now == moment {
						leave()
					}
					if ctx.Err() != nil || left(ctx) != has {
						t.Errorf("%s: %v, with %v left", now, ctx.Err(), left(ctx))
					}
					return nil
				}
				book.begins = func(ctx context.Context) error { return at("while its step is written", ctx, callDeadline-time.Second) }
				run.does = func(r *http.Request) error {
					if whose := r.Context().Value(connection{}); whose != "ana's" {
						t.Errorf("the call is made over the connection %v", whose)
					}
					return at("while it runs", r.Context(), callDeadline-2*time.Second)
				}
				book.ends = func(ctx context.Context) error { return at("while its step is closed", ctx, 9*time.Second) }
				wantAnswer(t, calling(caller, d, pressed(nil)), pausedAnswer)
				wantHistory(t, run.history, "begin", "run fleetPause", "end done")
			})
		})
	}
}

// The same over a connection, which the caller closes while the action runs.
// The call is still made as the assistant the request was let in for.
func TestAnActionIsCarriedOutWhenTheConnectionBreaks(t *testing.T) {
	d, run, book := actingDoor(machinesTask(), pauseTask())
	log := &logged{}
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	caller, hangUp := context.WithCancel(t.Context())
	defer hangUp()
	gone, finished := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		context.AfterFunc(r.Context(), func() { close(gone) })
		claims := &verifier.VerifiedClaims{UserId: "ana", Class: verifier.ClassAssistant}
		d.handler().ServeHTTP(w, r.WithContext(verifier.AttachToContext(r.Context(), claims)))
	}))
	t.Cleanup(srv.Close)
	run.does = func(r *http.Request) error {
		hangUp()
		select {
		case <-gone:
		case <-r.Context().Done():
			return r.Context().Err()
		}
		if who, ok := app.AssistantFrom(r.Context()); !ok || who.UserID != "ana" {
			return errors.New("the request did not come in at the door")
		}
		return nil
	}
	arguments, _ := json.Marshal(pressed(nil))
	req, err := http.NewRequestWithContext(caller, http.MethodPost, srv.URL,
		strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"run_action","arguments":`+string(arguments)+`}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if res, err := http.DefaultClient.Do(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller did not hang up: %v, %v", res, err)
	}
	<-finished
	wantHistory(t, run.history, "begin", "run fleetPause", "end done")
	wantEnded(t, book, ending{begun, "done", "", ""})
	// A closed page is nothing to look into.
	if said := log.take(); said != "" {
		t.Errorf("the log says %s", said)
	}
}

// What became of the action is what the assistant is told, whether or not its
// record could be closed. That it could not is on the log, with the step and how
// it should have ended. The step may be closed all the same: Work writes the run
// and the goal after it.
func TestAFailedClosingWriteStillSaysDone(t *testing.T) {
	for name, tc := range map[string]struct {
		call error
		want string
	}{
		"done":    {nil, pausedAnswer},
		"refused": {engineRefused(memql.CodeCapabilityNotHeld, 403), `{"refused":{"code":"not_allowed","message":"Your role or this record does not allow this.","work":{"goal":"g1","run":"r1","step":"s1"}}}`},
		"failed":  {engineRefused("Internal", 500), `{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + engineReference + `"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book := actingDoor(machinesTask(), pauseTask())
			run.does = func(*http.Request) error { return tc.call }
			book.ends = func(context.Context) error { return errors.New("the store did not answer") }
			log := &logged{}
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"record": secret, "request": secret})), tc.want)
			wantHistory(t, run.history, "begin", "run fleetPause", "end "+name)
			said := log.take()
			wantOnTheLog(t, said, reference.FindString(said), "step=s1 status="+name+` cause="the store did not answer"`)
			wantOnTheLog(t, said, reference.FindString(said), "the record of an assistant's action could not be closed completely")
		})
	}
}

// Whom the work is for, in which account and through which assistant comes from
// the connection. No input can say otherwise (TestRunActionAloneIsListedAsAChange
// has them all), and what is sent in inputs is not recorded.
func TestWorkNamesTheVerifiedAssistant(t *testing.T) {
	d, _, book := actingDoor(pauseTask())
	ask(t, d, "run_action", pressed(map[string]any{"surface": "page", "goal": "g0", "run": "r0", "inputs": map[string]any{"note": "repair"}}))
	if want := []work.Origin{{Person: "ana", Account: "acme", Client: "helper", Surface: "page",
		Statement: "Pause the studio machine.", Goal: "g0", Run: "r0"}}; !reflect.DeepEqual(book.origins, want) {
		t.Errorf("recorded for %+v, want %+v", book.origins, want)
	}
	if want := []work.Step{{App: "fleet", Task: "fleetPause.pause", Record: "m1"}}; !reflect.DeepEqual(book.steps, want) {
		t.Errorf("recorded %+v, want %+v", book.steps, want)
	}
	wantEnded(t, book, ending{work.Ticket{Goal: "g1", Run: "r1", Step: "s1", Page: true}, "done", "", ""})
}

// abreast stands for the Engine and for Work while two people act at the same
// moment. What it is asked for one of them waits until it is asked for the other
// too, so whatever the door kept of a call beside the call itself would be the
// other's by the time it is used.
type abreast struct {
	other chan struct{}
	mu    sync.Mutex
	// ran is what was called, and ended how a step was closed, by whose it is.
	ran, ended map[string][]string
}

// whose names a record and everything that says for whom something is done to it.
func whose(person, account, assistant string, record any) string {
	return fmt.Sprintf("%s in %s through %s: %v", person, account, assistant, record)
}

func (a *abreast) wait(ctx context.Context) error {
	select {
	case a.other <- struct{}{}:
	case <-a.other:
	case <-ctx.Done():
	}
	return ctx.Err()
}

func (a *abreast) keep(in map[string][]string, whose, what string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	in[whose] = append(in[whose], what)
}

func (a *abreast) Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	if err := a.wait(r.Context()); err != nil {
		return app.QueryResult{}, err
	}
	if operation == "appForMe" {
		return (&recorded{answer: fleetAnswer([]discovery.Task{pauseTask(), renameTask()})}).Run(r, operation, args, cursor)
	}
	who, _ := app.AssistantFrom(r.Context())
	a.keep(a.ran, whose(who.UserID, who.Account, who.Label, args["id"]), operation)
	return app.QueryResult{Rows: []map[string]any{{"ok": true}}}, nil
}

// Begin gives a ticket that says what it was told.
func (a *abreast) Begin(ctx context.Context, o work.Origin, s work.Step) (work.Ticket, error) {
	return work.Ticket{Goal: o.Statement, Run: s.Task, Step: whose(o.Person, o.Account, o.Client, s.Record)}, a.wait(ctx)
}

func (a *abreast) End(ctx context.Context, ticket work.Ticket, status, refusal, _ string) error {
	err := a.wait(ctx)
	a.keep(a.ended, ticket.Step, strings.TrimSpace(status+" "+refusal))
	return err
}

// Two people act at the same moment, in two accounts and through two
// assistants. Each action runs over the connection it came in on, is on record
// for that person, and is answered with the ids of its own step.
func TestTwoCallersAtOnceActOnlyForThemselves(t *testing.T) {
	both := &abreast{other: make(chan struct{}), ran: map[string][]string{}, ended: map[string][]string{}}
	d := catalogueDoor(&recorded{}, machinesMark, pauseMark)
	d.run, d.recorder, d.tools = both, both, d.actionTools()
	d.deadline = 10 * time.Second // one who is left alone waits no longer
	d.caller = func(r *http.Request) (app.Assistant, bool) { return app.AssistantFrom(r.Context()) }
	people := map[string]*verifier.VerifiedClaims{
		"Ana": {Class: verifier.ClassAssistant, UserId: "ana", Account: "acme", Assistant: "helper"},
		"Ben": {Class: verifier.ClassAssistant, UserId: "ben", Account: "elsewhere", Assistant: "other"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := people[r.Header.Get("X-Test-Person")]
		d.handler().ServeHTTP(w, r.WithContext(verifier.AttachToContext(r.Context(), who)))
	}))
	t.Cleanup(srv.Close)
	sessions := map[string]*mcp.ClientSession{}
	for name := range people {
		sessions[name] = connect(t, srv.URL, &http.Client{Transport: personHeader{name}}, "")
	}

	ran, ended := map[string][]string{}, map[string][]string{}
	var wg sync.WaitGroup
	for name, who := range people {
		theirs := func(record string) string { return whose(who.UserId, who.Account, who.Assistant, record) }
		first, second := who.UserId+"-1", who.UserId+"-2"
		ran[theirs(first)] = []string{"fleetPause"}
		ended[theirs(first)], ended[theirs(second)] = []string{"done"}, []string{"refused not_offered"}
		wg.Go(func() {
			for _, call := range []struct{ task, record, begins string }{
				{"fleetPause.pause", first, `{"value":{"done":true,`},
				{"fleetRename.rename", second, `{"refused":{"code":"not_offered",`},
			} {
				result, err := sessions[name].CallTool(t.Context(), &mcp.CallToolParams{Name: "run_action",
					Arguments: pressed(map[string]any{"task": call.task, "record": call.record, "request": "About " + call.record})})
				if err != nil {
					t.Errorf("%s: %v", name, err)
					return
				}
				got := result.Content[0].(*mcp.TextContent).Text
				record := fmt.Sprintf(`"work":{"goal":"About %s","run":"%s","step":"%s"}`, call.record, call.task, theirs(call.record))
				if !strings.HasPrefix(got, call.begins) || !strings.Contains(got, record) {
					t.Errorf("%s was answered %s, want %s… with %s", name, got, call.begins, record)
				}
			}
		})
	}
	wg.Wait()
	if !reflect.DeepEqual(both.ran, ran) || !reflect.DeepEqual(both.ended, ended) {
		t.Errorf("ran %v and recorded %v, want %v and %v", both.ran, both.ended, ran, ended)
	}
}

// changed holds the reads to ask again: those an assistant may use, of what the
// action affects.
func TestRunActionSaysWhatChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		affects []string
		want    string
	}{
		"a read that is open": {[]string{"fleetMachines"}, `["fleetMachines.list"]`},
		"none that is":        {[]string{"fleetNotOffered"}, `[]`},
		"nothing":             {nil, `[]`},
	} {
		t.Run(name, func(t *testing.T) {
			d, _, _ := actingDoor(pauseTask())
			mark := pauseMark
			mark.Affects = tc.affects
			d.marks = []discovery.Mark{machinesMark, mark}
			if got := ask(t, d, "run_action", pressed(nil)); !strings.HasSuffix(got, `"changed":`+tc.want+`}}`) {
				t.Errorf("answered %s", got)
			}
		})
	}
}

func TestAReadIsNotAnAction(t *testing.T) {
	d, run, book := actingDoor(machinesTask(), pauseTask())
	wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"task": "fleetMachines.list", "record": nil})),
		`{"refused":{"code":"invalid_input","message":"Some of what was sent is missing or wrong.","inputs":["task"],"work":{"goal":"g1","run":"r1","step":"s1"}}}`)
	wantHistory(t, run.history, "begin", "end refused")
	if want := []work.Step{{App: "fleet", Task: "fleetMachines.list"}}; !reflect.DeepEqual(book.steps, want) {
		t.Errorf("recorded %+v, want %+v", book.steps, want)
	}
}

// When the door cannot tell whether the action is the person's, it has refused
// nothing and nothing ran. That is a failure, and no part of their record.
func TestAFailureBeforeTheStepWritesNothing(t *testing.T) {
	unknown := pauseTask()
	unknown.Inputs[2].Type = "colour"
	for name, tc := range map[string]struct {
		catalogue error
		task      discovery.Task
		cause     string
	}{
		"a catalogue that cannot be read":          {engineRefused("Unknown", 500), pauseTask(), ""},
		"an input the door cannot hold a value to": {nil, unknown, "colour"},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, _ := actingDoor(tc.task)
			run.recorded.err = tc.catalogue
			log := &logged{}
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			got := ask(t, d, "run_action", pressed(map[string]any{"request": secret, "inputs": map[string]any{"note": secret}}))
			if !strings.HasPrefix(got, `{"error":`) {
				t.Errorf("answered %s", got)
			}
			wantOnTheLog(t, log.take(), reference.FindString(got), tc.cause)
			wantHistory(t, run.history)
		})
	}
}

// An instance offers no action it could not put on record: without Work the
// door stops the node.
func TestADoorWithoutWorkStopsTheNode(t *testing.T) {
	with := func(plugin memql.IntegrationProvider) *fakeWiring {
		return &fakeWiring{path: "/mcp", on: true, plugins: map[string]memql.IntegrationProvider{"work": plugin}}
	}
	for name, plugin := range map[string]memql.IntegrationProvider{"no Work": nil, "another plug-in under its name": otherPlugin{}} {
		w := with(plugin)
		if err := mount(w); err == nil || !strings.Contains(err.Error(), "Work") || len(w.routes) != 0 {
			t.Errorf("%s: error %v, routes %v", name, err, w.routes)
		}
	}
	there := &work.Recorder{}
	if d, err := newDoor(with(there)); err != nil || d.recorder != recorder(there) {
		t.Errorf("with Work: %v", err)
	}
}

// A client may ask the person before it uses a tool that changes something. Of
// the door's tools run_action is the one.
func TestRunActionAloneIsListedAsAChange(t *testing.T) {
	var changing []string
	for _, tool := range mountedTools(t) {
		if notes := tool.Annotations; notes == nil || !notes.ReadOnlyHint || notes.DestructiveHint != nil {
			schema, _ := json.Marshal(tool.InputSchema)
			hints, _ := json.Marshal(notes)
			changing = append(changing, fmt.Sprintf("%s | %s | %s | %s | %s", tool.Name, tool.Title, tool.Description, schema, hints))
		}
	}
	text := `{"type":"string"}`
	want := "run_action | Run an action | Carries out one action task from describe_app as the person, and records it as their work. " +
		"Use it only when the person asked for the change. Pass their words in request. " +
		`An action with "touch" is not carried out by the first call. That one answers with an "approval": show the person what it "says" and its whole "url", ` +
		`where they approve with their passkey. Once they say they are done, call again with the same inputs and its "id" as "approval". ` +
		"While that is refused as waiting, call again. After declined or approval_ended, ask for a new approval only if the person wants it. " +
		"An approval that ended may have been used already: read again before you ask for the change again. " +
		`In a page, show a change as made only on "done": true, and waiting as waiting. | ` +
		`{"additionalProperties":false,"properties":{"app":` + text + `,"approval":` + text + `,"goal":` + text + `,"inputs":{"additionalProperties":true,"type":"object"},"record":` + text +
		`,"recordType":` + text + `,"request":` + text + `,"revision":` + text + `,"run":` + text + `,"surface":` + text + `,"task":` + text +
		`},"required":["app","task","request","surface"],"type":"object"} | ` +
		`{"destructiveHint":true,"idempotentHint":false,"readOnlyHint":false}`
	if !slices.Equal(changing, []string{want}) {
		t.Errorf("listed as a change\n%s\nwant\n%s", strings.Join(changing, "\n"), want)
	}
}
