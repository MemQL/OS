package assistantdoor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/work"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// requests stands for the Engine's approvals. A request is there under the id a1,
// a2 and so on. It waits until a test lets the person answer, and it is good for
// one call with its own digest.
type requests struct {
	history *history
	mu      sync.Mutex
	made    []app.ApprovalAsk
	became  map[string]app.ApprovalState
	looks   int
	// asks and look are what happens as a request is made and before it is looked
	// at. nil is what goes well.
	asks error
	look func(r *http.Request, nth int) error
	// given are the requests whose approval was given out, each with the connection
	// it was given to.
	given map[string]any
}

// expires is when every request here ends.
var expires = time.Date(2030, 1, 2, 5, 4, 5, 600, time.FixedZone("", 2*3600))

func (q *requests) Ask(r *http.Request, ask app.ApprovalAsk) (app.PendingApproval, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.history.add("ask")
	if q.asks != nil {
		return app.PendingApproval{}, q.asks
	}
	q.made = append(q.made, ask)
	id := fmt.Sprint("a", len(q.made))
	q.became[id] = app.ApprovalWaiting
	return app.PendingApproval{ID: id, URL: "https://identity.example.test/approve?request=" + id, Expires: expires}, nil
}

func (q *requests) Take(r *http.Request, id, digest string) (app.ApprovalState, error) {
	q.mu.Lock()
	q.looks++
	nth := q.looks
	q.mu.Unlock()
	if q.look != nil {
		if err := q.look(r, nth); err != nil {
			return "", err
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	state, there := q.became[id]
	var at int
	_, _ = fmt.Sscanf(id, "a%d", &at)
	if !there || q.made[at-1].Digest != digest {
		return app.ApprovalEnded, nil
	}
	if state == app.ApprovalApproved {
		q.became[id] = app.ApprovalEnded
		q.given[id] = r.Context().Value(connection{})
	}
	return state, nil
}

// approvedWith is where a request has the approval that it runs with.
type approvedWith struct{}

func (q *requests) With(r *http.Request, id string) *http.Request {
	q.mu.Lock()
	defer q.mu.Unlock()
	if to, there := q.given[id]; !there || to != r.Context().Value(connection{}) {
		id = ""
	}
	return r.WithContext(context.WithValue(r.Context(), approvedWith{}, id))
}

// answers is the person's answer to a request.
func (q *requests) answers(id string, state app.ApprovalState) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.became[id] = state
}

// speaking stands for the Engine as acting does, with the builtin that says what
// a person approves.
type speaking struct {
	*acting
	mu      sync.Mutex
	rows    []map[string]any
	refuses error
	told    []map[string]any // what it was asked with
	with    []string         // each call, and the approval that it ran with
}

func (s *speaking) Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	approval, _ := r.Context().Value(approvedWith{}).(string)
	s.with = append(s.with, strings.TrimSpace(operation+" "+approval))
	if operation != "fleetShareSays" {
		return s.acting.Run(r, operation, args, cursor)
	}
	s.history.add("words")
	s.told = append(s.told, args)
	return app.QueryResult{Rows: s.rows}, s.refuses
}

// shareMark and shareTask are an action that gives somebody access.
var shareMark = discovery.Mark{
	App: "fleet", AppName: "Fleet", Operation: "fleetShare", Subject: "machine", Intent: "share",
	Effect: "Let somebody use this machine.", Shape: "one", RequiresRecord: true, RecordType: "machine",
	Inputs:  map[string]string{"id": discovery.Record, "accountId": discovery.Account, "open": discovery.Fixed, "who": discovery.Person, "hours": discovery.Person},
	Affects: []string{"fleetMachines"},
	Offered: discovery.Offered{Action: &discovery.OfferedAction{Touch: "fleetShareSays"}},
}

func shareTask() discovery.Task {
	return discovery.Task{ID: "fleetShare.share", Operation: "fleetShare", Subject: "machine", Intent: "share",
		Effect: "Let somebody use this machine.", Channel: "builtin", Shape: "one", Confirm: true,
		Inputs: []discovery.Input{
			{Name: "id", Source: discovery.Record, Type: "string", Required: true},
			{Name: "accountId", Source: discovery.Account, Type: "string", Required: true},
			{Name: "open", Source: discovery.Fixed, Type: "bool", Required: true, Value: true},
			{Name: "who", Source: discovery.Person, Type: "string", Required: true},
			{Name: "hours", Source: discovery.Person, Type: "int"},
		}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}}
}

const shareSays = `Let "Ben" <b>use</b> the machine studio.`

// touchDoor is a door that offers a person's machines to read, to pause, and to
// share once the person has approved it.
func touchDoor() (*door, *speaking, *notebook, *requests) {
	d, run, book := actingDoor(machinesTask(), pauseTask(), shareTask())
	says := &speaking{acting: run, rows: []map[string]any{{"says": shareSays, "details": []any{"For 2 hours", "Nothing else"}}}}
	asking := &requests{history: run.history, became: map[string]app.ApprovalState{}, given: map[string]any{}}
	d.marks = append(d.marks, shareMark)
	d.run, d.approvals = says, asking
	return d, says, book, asking
}

// shared is what an assistant sends to share the machine m1, with other values in
// place of these. nil leaves one out.
func shared(other map[string]any) map[string]any {
	in := map[string]any{"task": "fleetShare.share", "request": "Let Ben use the studio machine.", "inputs": map[string]any{"who": "ben", "hours": 2}}
	maps.Copy(in, other)
	return pressed(in)
}

// approvedShare is shared with the first request's approval.
func approvedShare(other map[string]any) map[string]any {
	in := map[string]any{"approval": "a1"}
	maps.Copy(in, other)
	return shared(in)
}

func refusedAs(code, more string) string {
	message, _ := json.Marshal(refusalMessages[code])
	return `{"refused":{"code":"` + code + `","message":` + string(message) + more + `}}`
}

const onRecordAs = `,"work":{"goal":"g1","run":"r1","step":"s1"}`

func TestAnActionWithATouchIsAskedForAndChangesNothing(t *testing.T) {
	d, run, book, asking := touchDoor()
	got := ask(t, d, "run_action", shared(nil))
	says, _ := json.Marshal(shareSays)
	wantAnswer(t, got, `{"value":{"done":false,"approval":{"id":"a1","says":`+string(says)+`,"details":["For 2 hours","Nothing else"],
		"url":"https://identity.example.test/approve?request=a1","expires":"2030-01-02T03:04:05Z"}}}`)
	wantHistory(t, run.history, "words", "ask")
	if len(run.ran) != 0 || len(book.steps) != 0 {
		t.Errorf("ran %+v and recorded %+v", run.ran, book.steps)
	}
	// The words are of the call as it would run.
	composed := map[string]any{"id": "m1", "accountId": "acme", "open": true, "who": "ben", "hours": int64(2)}
	if !reflect.DeepEqual(run.told, []map[string]any{composed}) {
		t.Errorf("the words were asked with %+v, want %+v", run.told, composed)
	}
	want := app.ApprovalAsk{Says: shareSays, Details: []string{"For 2 hours", "Nothing else"}, Subject: "fleet.fleetShare.share"}
	if len(asking.made) != 1 {
		t.Fatalf("made %+v", asking.made)
	}
	want.Digest = asking.made[0].Digest
	if !reflect.DeepEqual(asking.made[0], want) || len(want.Digest) != 64 {
		t.Errorf("asked the person for %+v, want %+v with a digest", asking.made[0], want)
	}

	// An app may have nothing to add.
	run.rows = []map[string]any{{"says": shareSays, "details": []any{}}}
	if got := ask(t, d, "run_action", shared(nil)); !strings.Contains(got, `"id":"a2"`) || !strings.Contains(got, `"details":[]`) {
		t.Errorf("without details, answered %s", got)
	}
}

func TestAnApprovedActionRunsOnce(t *testing.T) {
	d, run, book, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)
	// The words are asked for before the approval is taken, and once more after it.
	wantHistory(t, run.history, "words", "ask", "words", "words", "begin", "run fleetShare", "end done")
	wantEnded(t, book, ending{begun, "done", "", ""})
	if len(run.ran) != 1 {
		t.Fatalf("ran %+v", run.ran)
	}
	for _, told := range run.told {
		if !reflect.DeepEqual(run.ran[0].args, told) {
			t.Errorf("ran %+v, and the words are of %+v", run.ran, told)
		}
	}
	if want := []work.Step{{App: "fleet", Task: "fleetShare.share", Record: "m1"}}; !reflect.DeepEqual(book.steps, want) {
		t.Errorf("recorded %+v, want %+v", book.steps, want)
	}

	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
	if len(run.ran) != 1 {
		t.Errorf("a second call ran %+v", run.ran)
	}
}

// The approval goes with the change and with nothing else. What runs with it may do
// what a person has to approve, so neither a read, nor the words, nor an action that
// needs none has it.
func TestOnlyTheApprovedChangeRunsWithItsApproval(t *testing.T) {
	d, run, _, asking := touchDoor()
	d.tools = append(d.tools, d.readTools()...)
	ran := func(what string, want ...string) {
		t.Helper()
		if !slices.Equal(run.with, want) {
			t.Errorf("%s ran %q, want %q", what, run.with, want)
		}
		run.with = nil
	}
	calling(t.Context(), d, shared(nil))
	ran("asking", "appForMe", "fleetShareSays")
	asking.answers("a1", app.ApprovalDeclined)
	calling(t.Context(), d, approvedShare(nil))
	ran("a call that was declined", "appForMe", "fleetShareSays")
	asking.answers("a1", app.ApprovalApproved)
	wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), pausedAnswer)
	ran("the approved call", "appForMe", "fleetShareSays", "appForMe", "fleetShareSays", "fleetShare a1")

	wantAnswer(t, calling(t.Context(), d, pressed(nil)), pausedAnswer)
	ran("an action without a touch", "appForMe", "fleetPause")
	calling(t.Context(), d, pressed(map[string]any{"approval": "a1"}))
	ran("one that is sent the approval of another", "appForMe")
	ask(t, d, "read_data", map[string]any{"app": "fleet", "task": "fleetMachines.list"})
	ran("a read", "appForMe", "fleetMachines")
	calling(t.Context(), d, approvedShare(nil))
	ran("the same call again", "appForMe", "fleetShareSays")
}

// Two presses with one approval make one change.
func TestTwoCallsWithOneApprovalMakeOneChange(t *testing.T) {
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	both := make(chan struct{})
	asking.look = func(_ *http.Request, nth int) error {
		if nth == 2 {
			close(both)
		}
		<-both
		return nil
	}
	d.recorder = &sharedNotebook{notebook: d.recorder.(*notebook)}
	endpoint := serveDoor(t, d).URL
	answers := make(chan string, 2)
	for range 2 {
		session := connect(t, endpoint, nil, "")
		go func() {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "run_action", Arguments: approvedShare(nil)})
			if err != nil {
				answers <- err.Error()
				return
			}
			answers <- result.Content[0].(*mcp.TextContent).Text
		}()
	}
	got := []string{<-answers, <-answers}
	slices.Sort(got)
	if !strings.Contains(got[0], `"code":"approval_ended"`) || !strings.Contains(got[1], `"done":true`) || len(run.ran) != 1 {
		t.Errorf("answered %q, and ran %+v", got, run.ran)
	}
}

// sharedNotebook is a notebook that several calls write in at once.
type sharedNotebook struct {
	*notebook
	mu sync.Mutex
}

func (n *sharedNotebook) Begin(ctx context.Context, o work.Origin, s work.Step) (work.Ticket, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.notebook.Begin(ctx, o, s)
}

func (n *sharedNotebook) End(ctx context.Context, ticket work.Ticket, status, refusal, errorRef string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.notebook.End(ctx, ticket, status, refusal, errorRef)
}

// What the person read is what runs. An approval that comes with anything else
// runs nothing, and is still there for what it was given for.
func TestAnApprovalRunsOnlyWhatWasApproved(t *testing.T) {
	d, run, _, asking := touchDoor()
	unlend := shareMark
	unlend.Operation = "fleetUnshare"
	taskOfIt := shareTask()
	taskOfIt.ID, taskOfIt.Operation = "fleetUnshare.share", "fleetUnshare"
	d.marks = append(d.marks, unlend)
	run.recorded.answer.App.Tasks = append(run.recorded.answer.App.Tasks, taskOfIt)
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	for name, other := range map[string]map[string]any{
		"another record":        {"record": "m2"},
		"another value":         {"inputs": map[string]any{"who": "eve", "hours": 2}},
		"one more value":        {"inputs": map[string]any{"who": "ben", "hours": 3}},
		"one value less":        {"inputs": map[string]any{"who": "ben"}},
		"another task":          {"task": "fleetUnshare.share"},
		"an id there is not":    {"approval": "a7"},
		"an id with other text": {"approval": "a1x/?"},
	} {
		wantAnswer(t, ask(t, d, "run_action", approvedShare(other)), refusedAs("approval_ended", onRecordAs))
		if len(run.ran) != 0 {
			t.Fatalf("%s: ran %+v", name, run.ran)
		}
	}
	for name, who := range map[string]app.Assistant{
		"another person":  {UserID: "eve", SessionID: "session-one", Label: "helper", Account: "acme"},
		"another account": {UserID: "ana", SessionID: "session-one", Label: "helper", Account: "elsewhere"},
	} {
		d.caller = func(*http.Request) (app.Assistant, bool) { return who, true }
		wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
		if len(run.ran) != 0 {
			t.Fatalf("%s: ran %+v", name, run.ran)
		}
	}
	d.caller = func(*http.Request) (app.Assistant, bool) { return ana, true }
	// The words of the request are the assistant's, and no part of what is done.
	wantAnswer(t, ask(t, d, "run_action", approvedShare(map[string]any{"request": "Go on."})), pausedAnswer)
}

// The digest is the same for the same call and for no other. Parts that run into
// one another would let one call pass for another.
func TestTheDigestIsOfTheWholeCall(t *testing.T) {
	o := offeredTask{App: "fleet", Task: shareTask(), Mark: shareMark, Record: "m1"}
	args := func() map[string]any {
		return map[string]any{"id": "m1", "who": "ben", "hours": int64(2), "list": []any{"a", "b"}}
	}
	says, details := shareSays, []string{"For 2 hours", "Nothing else"}
	of := func(who app.Assistant, o offeredTask, args map[string]any) string {
		t.Helper()
		sum, err := digestOf(who, o, args, says, details)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	first := of(ana, o, args())
	if again := of(ana, o, args()); again != first || len(first) != 64 || strings.ToLower(first) != first {
		t.Errorf("the same call: %q and %q", first, again)
	}
	// Another connection of the same person's is the Engine's to tell apart.
	if again := of(app.Assistant{UserID: "ana", Account: "acme", Label: "other"}, o, args()); again != first {
		t.Error("something that is no part of the call is in its digest")
	}
	seen := map[string]string{first: "the call itself"}
	differs := func(what string, who app.Assistant, change func(*offeredTask, map[string]any)) {
		t.Helper()
		o, args := o, args()
		change(&o, args)
		sum := of(who, o, args)
		if was, there := seen[sum]; there {
			t.Errorf("%s has the digest of %s", what, was)
		}
		seen[sum] = what
	}
	nothing := func(*offeredTask, map[string]any) {}
	differs("another person", app.Assistant{UserID: "eve", Account: "acme"}, nothing)
	differs("another account", app.Assistant{UserID: "ana", Account: "elsewhere"}, nothing)
	differs("a person and account that read the same together", app.Assistant{UserID: "anaacme"}, nothing)
	differs("another app", ana, func(o *offeredTask, _ map[string]any) { o.App = "campaigns" })
	differs("another task", ana, func(o *offeredTask, _ map[string]any) { o.Task.ID = "fleetShare.unshare" })
	differs("another record", ana, func(o *offeredTask, _ map[string]any) { o.Record = "m2" })
	differs("no record", ana, func(o *offeredTask, _ map[string]any) { o.Record = "" })
	differs("another revision of the offer", ana, func(o *offeredTask, _ map[string]any) { o.Revision = "0123456789ab" })
	differs("another value", ana, func(_ *offeredTask, args map[string]any) { args["who"] = "eve" })
	differs("a value of another type", ana, func(_ *offeredTask, args map[string]any) { args["hours"] = "2" })
	differs("one more argument", ana, func(_ *offeredTask, args map[string]any) { args["everyone"] = true })
	differs("one more argument that says no", ana, func(_ *offeredTask, args map[string]any) { args["everyone"] = false })
	differs("one argument less", ana, func(_ *offeredTask, args map[string]any) { delete(args, "hours") })
	differs("a list in another order", ana, func(_ *offeredTask, args map[string]any) { args["list"] = []any{"b", "a"} })
	differs("a list of one", ana, func(_ *offeredTask, args map[string]any) { args["list"] = []any{"a,b"} })
	differs("a value with an argument in it", ana, func(_ *offeredTask, args map[string]any) {
		delete(args, "hours")
		args["who"] = `ben","hours":2`
	})
	for what, read := range map[string]struct {
		says    string
		details []string
	}{
		"other words":             {"Let everybody use it.", details},
		"other details":           {says, []string{"For 2 hours", "It opens 40 apps"}},
		"details in one line":     {says, []string{"For 2 hours Nothing else"}},
		"no details":              {says, []string{}},
		"a detail with the words": {says + " For 2 hours", []string{"Nothing else"}},
	} {
		says, details = read.says, read.details
		differs(what, ana, nothing)
	}

	// Without a digest nothing could be approved, and nothing is.
	if sum, err := digestOf(ana, o, map[string]any{"who": func() {}}, says, details); err == nil {
		t.Errorf("a call that cannot be written has the digest %q", sum)
	}
}

// A number means the same however it was written, and the order in which the
// inputs came says nothing.
func TestAnApprovedCallMayBeWrittenAnotherWay(t *testing.T) {
	d, run, _, asking := touchDoor()
	body := func(arguments string) string {
		_, answered := send(t, serveDoor(t, d).URL, http.MethodPost,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"run_action","arguments":`+arguments+`}}`, nil)
		return answered
	}
	if got := body(`{"app":"fleet","task":"fleetShare.share","record":"m1","request":"Share it.","surface":"page","inputs":{"who":"ben","hours":2}}`); !strings.Contains(got, `a1`) {
		t.Fatal(got)
	}
	asking.answers("a1", app.ApprovalApproved)
	if got := body(`{"approval":"a1","inputs":{"hours":2.0,"who":"b\u0065n"},"surface":"page","request":"Share it.","record":"m1","task":"fleetShare.share","app":"fleet"}`); !strings.Contains(got, `\"done\":true`) || len(run.ran) != 1 {
		t.Errorf("answered %s, and ran %+v", got, run.ran)
	}
}

// Nobody has decided anything while a request waits, so nothing of it is on
// record. What was declined or has ended was asked for and is refused.
func TestWhatIsNotApprovedDoesNotRun(t *testing.T) {
	for _, tc := range []struct {
		state    app.ApprovalState
		code     string
		recorded bool
	}{
		{app.ApprovalWaiting, "waiting", false},
		{app.ApprovalDeclined, "declined", true},
		{app.ApprovalEnded, "approval_ended", true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, run, book, asking := touchDoor()
				calling(t.Context(), d, shared(nil))
				asking.answers("a1", tc.state)
				got := calling(t.Context(), d, approvedShare(nil))
				if tc.recorded {
					wantAnswer(t, got, refusedAs(tc.code, onRecordAs))
					wantHistory(t, run.history, "words", "ask", "words", "begin", "end refused")
					wantEnded(t, book, ending{begun, "refused", tc.code, ""})
				} else {
					wantAnswer(t, got, refusedAs(tc.code, ""))
					wantHistory(t, run.history, "words", "ask", "words")
				}
			})
		})
	}
}

// A state the door does not know is no approval.
func TestAnAnswerTheDoorDoesNotKnowIsNoApproval(t *testing.T) {
	for _, state := range []app.ApprovalState{"", "perhaps"} {
		d, run, _, asking := touchDoor()
		log := &logged{}
		d.logger = slog.New(slog.NewTextHandler(log, nil))
		ask(t, d, "run_action", shared(nil))
		asking.answers("a1", state)
		got := ask(t, d, "run_action", approvedShare(nil))
		if !strings.HasPrefix(got, `{"error":`) {
			t.Errorf("%q: answered %s", state, got)
		}
		wantOnTheLog(t, log.take(), reference.FindString(got), "no state of a request")
		wantHistory(t, run.history, "words", "ask", "words")
	}
}

func TestACallWaitsForThePerson(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, _, asking := touchDoor()
		calling(t.Context(), d, shared(nil))
		start := time.Now()
		wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), refusedAs("waiting", ""))
		if took := time.Since(start); took != 20*time.Second {
			t.Errorf("the call waited %v, want 20 seconds", took)
		}
		if asking.looks != 21 {
			t.Errorf("it looked %d times in 20 seconds", asking.looks)
		}
		// The person touches while the next call waits.
		time.AfterFunc(7*time.Second+time.Millisecond, func() { asking.answers("a1", app.ApprovalApproved) })
		start = time.Now()
		wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), pausedAnswer)
		if took := time.Since(start); took != 8*time.Second {
			t.Errorf("after a touch in the 8th second the answer came after %v", took)
		}
		// However long a call waits, it asks for the words once before.
		wantHistory(t, run.history, "words", "ask", "words", "words", "words", "begin", "run fleetShare", "end done")
	})
}

// A call that has little time left does not spend it on waiting: an approval that
// came then would be used up on a change that has no time to be made.
func TestAWaitLeavesTimeForTheChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, _, asking := touchDoor()
		calling(t.Context(), d, shared(nil))
		slow := time.Duration(0)
		d.run = runnerFunc(func(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
			time.Sleep(slow / 2) // the app is looked up, and then asked for its words
			return run.Run(r, operation, args, cursor)
		})
		for _, tc := range []struct{ lookup, waited time.Duration }{
			{5 * time.Second, 20 * time.Second}, {15 * time.Second, 10 * time.Second}, {30 * time.Second, 0},
		} {
			slow, asking.looks = tc.lookup, 0
			start := time.Now()
			wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), refusedAs("waiting", ""))
			if waited := time.Since(start) - tc.lookup; waited != tc.waited || asking.looks == 0 {
				t.Errorf("after a lookup of %v the call waited %v and looked %d times, want %v", tc.lookup, waited, asking.looks, tc.waited)
			}
		}
	})
}

type runnerFunc func(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error)

func (f runnerFunc) Run(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	return f(r, operation, args, cursor)
}

// Nobody is waiting any longer when the caller has gone. The request stays for
// the next call.
func TestAWaitEndsWithItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, _, asking := touchDoor()
		log := &logged{}
		d.logger = slog.New(slog.NewTextHandler(log, nil))
		calling(t.Context(), d, shared(nil))
		caller, leave := context.WithCancel(t.Context())
		time.AfterFunc(2500*time.Millisecond, leave)
		start := time.Now()
		calling(caller, d, approvedShare(nil))
		if took := time.Since(start); took != 2500*time.Millisecond || asking.looks != 3 {
			t.Errorf("the wait went on for %v, with %d looks", took, asking.looks)
		}
		wantHistory(t, run.history, "words", "ask", "words")
		if said := log.take(); said != "" {
			t.Errorf("the log says %s", said)
		}
		asking.answers("a1", app.ApprovalApproved)
		wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), pausedAnswer)
	})
}

// The person has approved it, and the approval is used up. So it is done, even if
// the page that asked is closed in that moment.
func TestAnApprovedActionGoesOnWithoutItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, run, book, asking := touchDoor()
		calling(t.Context(), d, shared(nil))
		asking.answers("a1", app.ApprovalApproved)
		caller, leave := context.WithCancel(t.Context())
		asking.look = func(r *http.Request, _ int) error {
			leave()
			time.Sleep(time.Second)
			return r.Context().Err()
		}
		// The Engine answers nobody whose call is over.
		d.run = runnerFunc(func(r *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
			if err := r.Context().Err(); err != nil {
				return app.QueryResult{}, err
			}
			return run.Run(r, operation, args, cursor)
		})
		wantAnswer(t, calling(caller, d, approvedShare(nil)), pausedAnswer)
		wantHistory(t, run.history, "words", "ask", "words", "words", "begin", "run fleetShare", "end done")
		wantEnded(t, book, ending{begun, "done", "", ""})
	})
}

// Between the touch and the change a right may be gone. The change is looked up
// once more after the wait, and the Engine asks as it runs.
func TestRightsAreAskedAgainWhenAnApprovedActionRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*speaking)
		code    string
		history []string
	}{
		"the app is not theirs any longer": {func(s *speaking) { s.recorded.err = engineRefused(memql.CodeCapabilityNotHeld, 403) },
			"not_allowed", []string{"begin", "end refused"}},
		"the machine is not theirs any longer": {func(s *speaking) { s.recorded.answer = fleetAnswer([]discovery.Task{machinesTask()}) },
			"not_allowed", []string{"begin", "end refused"}},
		"what is fixed in the task has changed": {func(s *speaking) {
			task := shareTask()
			task.Inputs[2].Value = false
			s.recorded.answer = fleetAnswer([]discovery.Task{task})
		}, "stale_offer", []string{"begin", "end refused"}},
		"the app says something else of the task": {func(s *speaking) {
			task := shareTask()
			task.Effect = "Let everybody use this machine."
			s.recorded.answer = fleetAnswer([]discovery.Task{task})
		}, "stale_offer", []string{"begin", "end refused"}},
		"the app has no words for it any longer": {func(s *speaking) { s.refuses = engineRefused(memql.CodeCapabilityNotHeld, 403) },
			"not_allowed", []string{"words", "begin", "end refused"}},
		"the Engine refuses the call": {func(s *speaking) {
			s.does = func(*http.Request) error { return engineRefused(memql.CodeCapabilityNotHeld, 403) }
		}, "not_allowed", []string{"words", "begin", "run fleetShare", "end refused"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book, asking := touchDoor()
			ask(t, d, "run_action", shared(nil))
			asking.answers("a1", app.ApprovalApproved)
			asking.look = func(*http.Request, int) error { tc.change(run); return nil }
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs(tc.code, onRecordAs))
			wantHistory(t, run.history, append([]string{"words", "ask", "words"}, tc.history...)...)
			wantEnded(t, book, ending{begun, "refused", tc.code, ""})
		})
	}
	// One that is gone before the call leaves the approval where it is.
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	theirs := run.recorded.answer
	run.recorded.answer = fleetAnswer(nil)
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("not_allowed", onRecordAs))
	if asking.looks != 0 {
		t.Errorf("the request was looked at %d times", asking.looks)
	}
	run.recorded.answer = theirs
	// So does one that the app's words refuse.
	run.refuses = engineRefused(memql.CodeCapabilityNotHeld, 403)
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("not_allowed", onRecordAs))
	if asking.looks != 0 {
		t.Errorf("the request was looked at %d times", asking.looks)
	}
	run.refuses = nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)
}

// The same call can come to do something else than the person read: people are put
// into the group that was empty, or a new version of the app does more. The words
// are what tells it, so other words run nothing.
func TestAnApprovalIsForTheWordsThatWereRead(t *testing.T) {
	read := []map[string]any{{"says": shareSays, "details": []any{"For 2 hours", "Nothing else"}}}
	for name, others := range map[string][]map[string]any{
		"another sentence":     {{"says": "Let everybody use it.", "details": []any{"For 2 hours", "Nothing else"}}},
		"another detail":       {{"says": shareSays, "details": []any{"For 2 hours", "It opens 40 apps"}}},
		"one detail more":      {{"says": shareSays, "details": []any{"For 2 hours", "Nothing else", "For good"}}},
		"one detail less":      {{"says": shareSays, "details": []any{"For 2 hours"}}},
		"another order":        {{"says": shareSays, "details": []any{"Nothing else", "For 2 hours"}}},
		"a detail in the says": {{"says": shareSays + " For 2 hours", "details": []any{"Nothing else"}}},
	} {
		t.Run(name, func(t *testing.T) {
			// Before the approval is taken, it stays where it is.
			d, run, book, asking := touchDoor()
			ask(t, d, "run_action", shared(nil))
			asking.answers("a1", app.ApprovalApproved)
			run.rows = others
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
			wantHistory(t, run.history, "words", "ask", "words", "begin", "end refused")
			wantEnded(t, book, ending{begun, "refused", "approval_ended", ""})
			run.rows = read
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)

			// Once it is taken, it is used up. The door has read both then, and says
			// what is the matter.
			d, run, book, asking = touchDoor()
			ask(t, d, "run_action", shared(nil))
			asking.answers("a1", app.ApprovalApproved)
			asking.look = func(*http.Request, int) error { run.rows = others; return nil }
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), hasChanged)
			wantHistory(t, run.history, "words", "ask", "words", "words", "begin", "end refused")
			wantEnded(t, book, ending{begun, "refused", "approval_ended", ""})
			run.rows, asking.look = read, nil
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
			if len(run.ran) != 0 {
				t.Errorf("ran %+v", run.ran)
			}
		})
	}
}

const (
	hasChanged = `{"refused":{"code":"approval_ended","message":"What would happen has changed since you were asked, and nothing was done. Read again before you ask for the change again."` + onRecordAs + `}}`
	notJustNow = `{"refused":{"code":"approval_ended","message":"This could not be done just now, and nothing was changed. Ask for the change again."` + onRecordAs + `}}`
)

// Why the app could not make the change stays: it is the app's own sentence, and
// only what to do next is another once the approval is used up.
func TestAnApprovedChangeIsRefusedInItsAppsOwnWords(t *testing.T) {
	d, run, _, asking := touchDoor()
	mark := shareMark
	mark.Offered.Action = &discovery.OfferedAction{Touch: "fleetShareSays", Refusals: []discovery.OfferedRefusal{
		{Code: "machine_busy", As: discovery.TryAgain, Says: "Others are changing this machine just now."}}}
	d.marks = []discovery.Mark{machinesMark, mark}
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	run.does = func(*http.Request) error { return engineRefused("machine_busy", 400) }
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)),
		`{"refused":{"code":"approval_ended","message":"Others are changing this machine just now. Ask for the change again."`+onRecordAs+`}}`)
}

// An app refuses to word what is so already, such as to put somebody into a group
// they are in. That is how a call finds it whose answer was lost: the change is
// made. It is told so, and not that its inputs are wrong, which the app took when
// the person was asked.
func TestWhatIsMadeAlreadyIsNoMistakeInTheInputs(t *testing.T) {
	already := engineRefused(string(memql.ErrorCodeInvalidArgument), 400)
	d, run, book, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)
	run.refuses, run.history.lines, book.ended = already, nil, nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
	wantHistory(t, run.history, "words", "begin", "end refused")
	wantEnded(t, book, ending{begun, "refused", "approval_ended", ""})

	// Somebody else makes the change while the call waits.
	run.refuses = nil
	ask(t, d, "run_action", shared(nil))
	asking.answers("a2", app.ApprovalApproved)
	asking.look = func(*http.Request, int) error { run.refuses = already; return nil }
	wantAnswer(t, ask(t, d, "run_action", approvedShare(map[string]any{"approval": "a2"})), hasChanged)
	if len(run.ran) != 1 {
		t.Errorf("ran %+v", run.ran)
	}
	// Asked for anew, it is what it is.
	wantAnswer(t, ask(t, d, "run_action", shared(nil)), refusedAs("invalid_input", onRecordAs))
}

// A new version of the app may do something else under the same words. An assistant
// that sends no revision is held to the one the person was asked about.
func TestAnApprovalIsForTheOfferThatWasThere(t *testing.T) {
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	was, task := run.recorded.answer, shareTask()
	task.Effect = "Let everybody use this machine."
	run.recorded.answer = fleetAnswer([]discovery.Task{task})
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
	if len(run.ran) != 0 {
		t.Errorf("ran %+v", run.ran)
	}
	run.recorded.answer = was
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)
}

// When the app cannot be read after the touch, nobody was refused and nothing
// ran. The approval is used up all the same.
func TestAFailureAfterTheTouchChangesNothing(t *testing.T) {
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	asking.look = func(*http.Request, int) error { run.recorded.err = engineRefused("Unknown", 500); return nil }
	if got := ask(t, d, "run_action", approvedShare(nil)); !strings.HasPrefix(got, `{"error":`) {
		t.Errorf("answered %s", got)
	}
	wantHistory(t, run.history, "words", "ask", "words")
	run.recorded.err, asking.look = nil, nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
}

// "Try again shortly" is true of a call whose approval is still there. Once it is
// used up the same call can only hear that it has ended, so the caller is told to
// ask for the change again.
func TestNobodyIsToldToTryAgainWithAnApprovalThatIsUsedUp(t *testing.T) {
	busy := engineRefused("Unavailable", 503)
	for name, tc := range map[string]struct {
		fails   func(*speaking, error)
		history []string
	}{
		"the lookup": {func(s *speaking, err error) { s.recorded.err = err }, []string{"begin", "end refused"}},
		"the words":  {func(s *speaking, err error) { s.refuses = err }, []string{"words", "begin", "end refused"}},
		"the change": {func(s *speaking, err error) { s.does = func(*http.Request) error { return err } }, []string{"words", "begin", "run fleetShare", "end refused"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book, asking := touchDoor()
			ask(t, d, "run_action", shared(nil))
			asking.answers("a1", app.ApprovalApproved)
			asking.look = func(*http.Request, int) error { tc.fails(run, busy); return nil }
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), notJustNow)
			wantHistory(t, run.history, append([]string{"words", "ask", "words"}, tc.history...)...)
			wantEnded(t, book, ending{begun, "refused", "approval_ended", ""})
		})
	}
	// Before that, and for an action without a touch, it is true.
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	run.refuses = busy
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("try_again", `,"retryAfterSeconds":5`+onRecordAs))
	run.refuses, run.does = nil, func(*http.Request) error { return busy }
	wantAnswer(t, ask(t, d, "run_action", pressed(nil)), refusedAs("try_again", `,"retryAfterSeconds":5`+onRecordAs))
	run.does = nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), pausedAnswer)
}

// Words that fail are no refusal, and nothing is on record. The approval stays for as
// long as it was not taken.
func TestWordsThatFailChangeNothing(t *testing.T) {
	broken := engineRefused("Unknown", 500)
	d, run, _, asking := touchDoor()
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	run.refuses = broken
	if got := ask(t, d, "run_action", approvedShare(nil)); !strings.HasPrefix(got, `{"error":`) || asking.looks != 0 {
		t.Errorf("before the approval is taken, answered %s after %d looks", got, asking.looks)
	}
	run.refuses = nil
	asking.look = func(*http.Request, int) error { run.refuses = broken; return nil }
	if got := ask(t, d, "run_action", approvedShare(nil)); !strings.HasPrefix(got, `{"error":`) {
		t.Errorf("after it is taken, answered %s", got)
	}
	wantHistory(t, run.history, "words", "ask", "words", "words", "words")
	run.refuses, asking.look = nil, nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
}

// Nothing runs that is not on record, also when the person has approved it. They
// are asked again.
func TestAnApprovedActionThatCannotBeRecordedDoesNotRun(t *testing.T) {
	d, run, book, asking := touchDoor()
	log := &logged{}
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	ask(t, d, "run_action", shared(nil))
	asking.answers("a1", app.ApprovalApproved)
	book.begins = func(context.Context) error { return errors.New("the store did not answer") }
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)),
		`{"refused":{"code":"approval_ended","message":"This could not be done just now, and nothing was changed. Ask for the change again."}}`)
	if line := log.take(); !strings.Contains(line, "the store did not answer") {
		t.Errorf("logged %s", line)
	}
	wantHistory(t, run.history, "words", "ask", "words", "words", "begin")
	book.begins = nil
	wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), refusedAs("approval_ended", onRecordAs))
	if len(run.ran) != 0 {
		t.Errorf("ran %+v", run.ran)
	}
}

// The builtin with the words refuses what the change would refuse, and then
// nobody is asked for anything.
func TestNoRequestIsMadeForWhatIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		other   map[string]any
		refuses error
		code    string
		more    string
		words   bool
	}{
		"a right they do not hold":    {nil, engineRefused(memql.CodeCapabilityNotHeld, 403), "not_allowed", "", true},
		"a value the app refuses":     {nil, engineRefused(string(memql.ErrorCodeInvalidArgument), 400), "invalid_input", "", true},
		"what only the person may do": {nil, engineRefused(auth.PersonSessionRequired, 403), "needs_confirmation", "", true},
		"an app that is busy":         {nil, engineRefused("Unavailable", 503), "try_again", `,"retryAfterSeconds":5`, true},
		"a value that is missing":     {map[string]any{"inputs": nil}, nil, "invalid_input", `,"inputs":["who"]`, false},
		"a revision it no longer has": {map[string]any{"revision": "0123456789ab"}, nil, "stale_offer", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, book, asking := touchDoor()
			run.refuses = tc.refuses
			wantAnswer(t, ask(t, d, "run_action", shared(tc.other)), refusedAs(tc.code, tc.more+onRecordAs))
			want := []string{"begin", "end refused"}
			if tc.words {
				want = append([]string{"words"}, want...)
			}
			wantHistory(t, run.history, want...)
			wantEnded(t, book, ending{begun, "refused", tc.code, ""})
			if len(asking.made) != 0 || len(run.ran) != 0 {
				t.Errorf("asked the person for %+v, and ran %+v", asking.made, run.ran)
			}
		})
	}
}

// The words refuse what the change would refuse, and in the app's own words as well. A
// person hears why before they are asked for a touch. Once an approval is used up, what
// they hear is true of that: the change is made already, or has to be asked for again.
func TestTheWordsRefuseInTheirAppsOwnWords(t *testing.T) {
	mark := shareMark
	mark.Offered.Action = &discovery.OfferedAction{Touch: "fleetShareSays", Refusals: []discovery.OfferedRefusal{
		{Code: "machine_kept", As: discovery.NeedsPerson, Says: "This machine is kept, so you have to do it yourself, signed in."},
		{Code: "machine_busy", As: discovery.TryAgain, Says: "Others are changing this machine just now."},
		{Code: "name_taken", As: discovery.WrongInput, Says: "Another machine has this name."},
		{Code: "machine_alone", As: discovery.NotPossible, Says: "This is the only machine, so nobody can lend it."},
	}}
	ended, own := refusedAs("approval_ended", onRecordAs), func(code, says, more string) string {
		return `{"refused":{"code":"` + code + `","message":"` + says + `"` + more + onRecordAs + `}}`
	}
	for _, own := range []struct {
		code                 string
		status               int
		asked, before, after string // what is answered to who asks, with an approval, and once that is used up
	}{
		{"machine_kept", 403, own("needs_confirmation", "This machine is kept, so you have to do it yourself, signed in.", ""), "", ""},
		{"machine_busy", 400, own("try_again", "Others are changing this machine just now.", `,"retryAfterSeconds":5`), "",
			own("approval_ended", "Others are changing this machine just now. Ask for the change again.", "")},
		{"name_taken", 400, own("invalid_input", "Another machine has this name.", ""), ended, hasChanged},
		{"machine_alone", 400, own("not_allowed", "This is the only machine, so nobody can lend it.", ""), "", ""},
	} {
		t.Run(own.code, func(t *testing.T) {
			d, run, _, asking := touchDoor()
			d.marks = []discovery.Mark{machinesMark, pauseMark, mark}
			run.refuses = engineRefused(own.code, own.status)
			wantAnswer(t, ask(t, d, "run_action", shared(nil)), own.asked)
			if len(asking.made) != 0 {
				t.Errorf("the person was asked for %+v", asking.made)
			}
			run.refuses = nil
			ask(t, d, "run_action", shared(nil))
			asking.answers("a1", app.ApprovalApproved)
			run.refuses = engineRefused(own.code, own.status)
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), cmp.Or(own.before, own.asked))
			if asking.looks != 0 {
				t.Errorf("the approval was looked at %d times", asking.looks)
			}
			run.refuses, asking.look = nil, func(*http.Request, int) error { run.refuses = engineRefused(own.code, own.status); return nil }
			wantAnswer(t, ask(t, d, "run_action", approvedShare(nil)), cmp.Or(own.after, own.asked))
			if len(run.ran) != 0 {
				t.Errorf("ran %+v", run.ran)
			}
		})
	}
}

// Words that are not what the app promised are put before nobody. What is cut
// off them could be what matters.
func TestNobodyIsAskedToApproveBrokenWords(t *testing.T) {
	line := func(n int) string { return strings.Repeat("é", n) }
	for name, tc := range map[string]struct {
		rows  []map[string]any
		cause string
	}{
		"no words":             {[]map[string]any{{"details": []any{}}}, "says nothing"},
		"blank words":          {[]map[string]any{{"says": " \n", "details": []any{}}}, "says nothing"},
		"301 characters":       {[]map[string]any{{"says": line(301), "details": []any{}}}, "300 characters"},
		"a line of 121":        {[]map[string]any{{"says": "Share it.", "details": []any{line(121)}}}, "120 characters"},
		"61 lines":             {[]map[string]any{{"says": "Share it.", "details": slices.Repeat([]any{"1"}, 61)}}, "60 lines"},
		"words that are none":  {[]map[string]any{{"says": 7}}, "cannot unmarshal"},
		"details that are one": {[]map[string]any{{"says": "Share it.", "details": "one"}}, "cannot unmarshal"},
		"no record":            {[]map[string]any{}, "0 rows"},
		"two records":          {[]map[string]any{{"says": "Share it."}, {"says": "Share it."}}, "2 rows"},
	} {
		t.Run(name, func(t *testing.T) {
			d, run, _, _ := touchDoor()
			run.rows = tc.rows
			log := &logged{}
			d.logger = slog.New(slog.NewTextHandler(log, nil))
			got := ask(t, d, "run_action", shared(nil))
			if !strings.HasPrefix(got, `{"error":`) {
				t.Errorf("answered %s", got)
			}
			said := log.take()
			wantOnTheLog(t, said, reference.FindString(got), tc.cause)
			if strings.Contains(said, "ééé") {
				t.Errorf("the log has the words themselves: %s", said)
			}
			wantHistory(t, run.history, "words")
		})
	}
	// The longest there may be are taken whole.
	d, run, _, asking := touchDoor()
	run.rows = []map[string]any{{"says": line(300), "details": []any{line(120), line(120), line(120), line(120)}}}
	if got := ask(t, d, "run_action", shared(nil)); !strings.Contains(got, line(300)) || len(asking.made) != 1 || len(asking.made[0].Details) != 4 {
		t.Errorf("answered %s", got)
	}
}

// A name that somebody chose is in the words. It is text, whatever it holds, and
// it can neither begin a line of its own nor turn the rest of the sentence round.
// The person, the assistant and the page read the same.
func TestTheWordsAreTextWithoutHiddenCharacters(t *testing.T) {
	d, run, _, asking := touchDoor()
	run.rows = []map[string]any{{"says": "Let Ben\r\n\u2028use \"\u202estudio\u202c\" and\u200f \u061c\u200eאבג\x00.", "details": []any{"<img src=x>\nApproved", " \u200b", "👩\u200d💻 team"}}}
	var told struct {
		Value struct {
			Approval struct {
				Says    string
				Details []string
			}
		}
	}
	if err := json.Unmarshal([]byte(ask(t, d, "run_action", shared(nil))), &told); err != nil {
		t.Fatal(err)
	}
	says, details := "Let Ben use \"studio\" and אבג.", []string{"<img src=x> Approved", "👩\u200d💻 team"}
	if got := told.Value.Approval; got.Says != says || !slices.Equal(got.Details, details) {
		t.Errorf("the assistant reads %q and %q, want %q and %q", got.Says, got.Details, says, details)
	}
	if got := asking.made[0]; got.Says != says || !slices.Equal(got.Details, details) {
		t.Errorf("the person reads %q and %q, want %q and %q", got.Says, got.Details, says, details)
	}
}

// An action that is made at once has nothing to approve. An assistant that sends
// an approval for one has mistaken it for another.
func TestAnApprovalForAnActionThatNeedsNoneIsRefused(t *testing.T) {
	d, run, book, asking := touchDoor()
	wantAnswer(t, ask(t, d, "run_action", pressed(map[string]any{"approval": "a1"})), refusedAs("invalid_input", `,"inputs":["approval"]`+onRecordAs))
	wantHistory(t, run.history, "begin", "end refused")
	wantEnded(t, book, ending{begun, "refused", "invalid_input", ""})
	if asking.looks != 0 {
		t.Errorf("the request was looked at %d times", asking.looks)
	}
	// Nor is there one for a read.
	d.tools = append(d.tools, d.readTools()...)
	wantAnswer(t, ask(t, d, "read_data", map[string]any{"app": "fleet", "task": "fleetMachines.list", "approval": "a1"}), refusedAs("invalid_input", `,"inputs":["approval"]`))
}

// A request that cannot be made is a failure. Nothing was refused and nothing ran,
// so there is nothing to record.
func TestApprovalsThatDoNotAnswerAreAFailure(t *testing.T) {
	d, run, _, asking := touchDoor()
	log := &logged{}
	d.logger = slog.New(slog.NewTextHandler(log, nil))
	asking.asks = errors.New("the store of requests did not answer")
	got := ask(t, d, "run_action", shared(nil))
	wantOnTheLog(t, log.take(), reference.FindString(got), "the store of requests did not answer")
	wantHistory(t, run.history, "words", "ask")
}

// notRead is what a call hears that could not find out whether its person approved it.
const notRead = `{"refused":{"code":"try_again","message":"Whether you approved this could not be read just now, so nothing was changed this time. Try again shortly.","retryAfterSeconds":5}}`

// The Engine cannot say what became of a request while it cannot read what the person may
// do. The request is still there then. So the call looks again, and makes the change as
// soon as it is told of the approval.
func TestAnApprovalThatCannotBeReadIsTakenALittleLater(t *testing.T) {
	for name, unread := range map[string]error{
		"a right":     fmt.Errorf("what the person may do cannot be read: %w", engineRefused("Unavailable", 503)),
		"the request": errors.New("the store did not say what became of it"),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, run, book, asking := touchDoor()
				log := &logged{}
				d.logger = slog.New(slog.NewTextHandler(log, nil))
				calling(t.Context(), d, shared(nil))
				asking.answers("a1", app.ApprovalApproved)
				asking.look = func(_ *http.Request, nth int) error {
					if nth <= 3 {
						return unread
					}
					return nil
				}
				start := time.Now()
				wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), pausedAnswer)
				if took := time.Since(start); took != 3*time.Second || asking.looks != 4 {
					t.Errorf("the change was made after %v and %d looks", took, asking.looks)
				}
				wantHistory(t, run.history, "words", "ask", "words", "words", "begin", "run fleetShare", "end done")
				wantEnded(t, book, ending{begun, "done", "", ""})
				if said := log.take(); said != "" {
					t.Errorf("the log says %s", said)
				}
			})
		})
	}
}

// When it stays so for as long as a call waits, nobody was refused and nothing ran. The
// person hears that, and not that they declined or that it is over, and the same call
// makes the change later. Why is on the log once, and nothing is on record.
func TestAnApprovalThatStaysUnreadIsStillThere(t *testing.T) {
	for name, unread := range map[string]error{
		"a right":     fmt.Errorf("what the person may do cannot be read: %w", engineRefused("Unavailable", 503)),
		"a refusal":   engineRefused(memql.CodeCapabilityNotHeld, 403),
		"the request": errors.New("the store did not say what became of it"),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, run, _, asking := touchDoor()
				log := &logged{}
				d.logger = slog.New(slog.NewTextHandler(log, nil))
				calling(t.Context(), d, shared(nil))
				asking.answers("a1", app.ApprovalApproved)
				asking.look = func(*http.Request, int) error { return unread }
				start := time.Now()
				wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), notRead)
				if took := time.Since(start); took != approvalWait || asking.looks != 21 {
					t.Errorf("answered after %v and %d looks", took, asking.looks)
				}
				if said := log.take(); strings.Count(said, "level=ERROR") != 1 || !strings.Contains(said, unread.Error()) {
					t.Errorf("the log says %s", said)
				}
				wantHistory(t, run.history, "words", "ask", "words")
				asking.look = nil
				wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), pausedAnswer)
				wantHistory(t, run.history, "words", "ask", "words", "words", "words", "begin", "run fleetShare", "end done")
			})
		})
	}
}

// What the last look finds is what the caller hears, whatever could not be read before.
func TestACallHearsWhatItsLastLookFound(t *testing.T) {
	for _, tc := range []struct {
		became app.ApprovalState
		last   int // the look after which nothing can be read, or 0
		want   string
		looks  int
	}{
		{app.ApprovalDeclined, 0, refusedAs("declined", onRecordAs), 2},
		{app.ApprovalEnded, 0, refusedAs("approval_ended", onRecordAs), 2},
		{app.ApprovalWaiting, 0, refusedAs("waiting", ""), 21},
		{app.ApprovalWaiting, 20, notRead, 21},
	} {
		synctest.Test(t, func(t *testing.T) {
			d, run, _, asking := touchDoor()
			d.logger = slog.New(slog.DiscardHandler)
			calling(t.Context(), d, shared(nil))
			asking.answers("a1", tc.became)
			asking.look = func(_ *http.Request, nth int) error {
				if nth == 1 || tc.last > 0 && nth > tc.last {
					return errors.New("the store did not say what became of it")
				}
				return nil
			}
			wantAnswer(t, calling(t.Context(), d, approvedShare(nil)), tc.want)
			if asking.looks != tc.looks || len(run.ran) != 0 {
				t.Errorf("%s: %d looks, ran %+v", tc.became, asking.looks, run.ran)
			}
		})
	}
}

// Where nobody can be asked, what needs a touch is not possible. Nobody is sent to do it
// signed in, because a screen for it need not be there. Everything else is as it was.
func TestWithoutApprovalsAnActionWithATouchIsNotPossible(t *testing.T) {
	d, run, book, _ := touchDoor()
	d.approvals = nil
	notHere := refusedAs("not_allowed", onRecordAs)
	notHere = strings.Replace(notHere, refusalMessages["not_allowed"], "This is not possible here just now.", 1)
	for _, arguments := range []map[string]any{shared(nil), approvedShare(nil)} {
		run.history.lines, book.ended = nil, nil
		wantAnswer(t, ask(t, d, "run_action", arguments), notHere)
		wantHistory(t, run.history, "begin", "end refused")
		wantEnded(t, book, ending{begun, "refused", "not_allowed", ""})
	}
	// Also one that its app did not mark as confirmed.
	task := shareTask()
	task.Confirm = false
	run.recorded.answer = fleetAnswer([]discovery.Task{pauseTask(), task})
	wantAnswer(t, ask(t, d, "run_action", shared(nil)), notHere)
	wantAnswer(t, ask(t, d, "run_action", pressed(nil)), pausedAnswer)
}

// A door starts without approvals, and the log says what is missing where an app
// offers something with a touch.
func TestADoorStartsWithoutApprovals(t *testing.T) {
	there := &app.Approvals{}
	w := &fakeWiring{approvals: there}
	if d, err := newDoor(w); err != nil || d.approvals != approvals(there) {
		t.Errorf("with approvals: %v", err)
	}
	for name, w := range map[string]*fakeWiring{
		"an instance that has none":  {noApprovals: errors.New("no address to approve at")},
		"approvals that are nothing": {},
	} {
		if d, err := newDoor(w); err != nil || d.approvals != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, tc := range []struct {
		marks []discovery.Mark
		says  bool
	}{{[]discovery.Mark{machinesMark, pauseMark}, false}, {[]discovery.Mark{machinesMark, pauseMark, shareMark}, true}} {
		log := &logged{}
		w := &fakeWiring{noApprovals: errors.New("no address to approve at"), logger: slog.New(slog.NewTextHandler(log, nil))}
		if approvalsOf(w, tc.marks) != nil {
			t.Error("there are approvals")
		}
		if said := log.take(); strings.Contains(said, "level=WARN") != tc.says || strings.Contains(said, "no address to approve at") != tc.says {
			t.Errorf("with %d marks the log says %q", len(tc.marks), said)
		}
	}
}

// The words are asked for with the arguments of the call itself. A builtin that
// does not take them, or wants one that may be missing, fails for each call, on a
// node that started without a word.
func TestTheWordsTakeWhatTheActionTakes(t *testing.T) {
	registerThings()
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	field := func(name, kind string, optional bool) *memql.FunctionArgsField {
		return &memql.FunctionArgsField{Name: name, Type: kind, Optional: optional}
	}
	declare := func(name string, fields ...*memql.FunctionArgsField) {
		t.Helper()
		if err := engine.Functions().Upsert(&memql.Function{Name: name, Type: memql.FunctionTypeBuiltin, Enabled: true,
			Origin: "unified:things/builtins.memql:" + name, Executor: "integration.things." + name, BuiltinArgs: &memql.BuiltinArgContract{Fields: fields}}); err != nil {
			t.Fatal(err)
		}
	}
	// said is what the check has to say about the task.
	said := func() (lines []string) {
		for _, line := range strings.Split(fmt.Sprint(CheckInputs(engine)), "\n") {
			if strings.HasPrefix(line, "thingShare.share: ") {
				lines = append(lines, line)
			}
		}
		return lines
	}
	// Nobody sends the last one, because the app does not say where it comes from.
	declare("thingShare", field("id", "string", false), field("who", "string", false), field("note", "string", true), field("unbound", "string", true))
	const lost = `the words of its touch: `
	if got := said(); len(got) != 1 || !strings.Contains(got[0], lost) {
		t.Errorf("with no such builtin the check says %q", got)
	}
	for name, tc := range map[string]struct {
		fields []*memql.FunctionArgsField
		says   string
	}{
		"the same":                    {[]*memql.FunctionArgsField{field("id", "string", false), field("who", "string", false), field("note", "string", true)}, ""},
		"all of them optional":        {[]*memql.FunctionArgsField{field("id", "string", true), field("who", "string", true), field("note", "string", true)}, ""},
		"one it does not take":        {[]*memql.FunctionArgsField{field("id", "string", false), field("note", "string", true)}, `"who"`},
		"one of another type":         {[]*memql.FunctionArgsField{field("id", "string", false), field("who", "[]string", false), field("note", "string", true)}, `"who"`},
		"one that may be missing":     {[]*memql.FunctionArgsField{field("id", "string", false), field("who", "string", false), field("note", "string", false)}, `"note"`},
		"one more that has to come":   {[]*memql.FunctionArgsField{field("id", "string", false), field("who", "string", false), field("note", "string", true), field("why", "string", false)}, `"why"`},
		"one more that need not come": {[]*memql.FunctionArgsField{field("id", "string", false), field("who", "string", false), field("note", "string", true), field("why", "string", true)}, ""},
	} {
		declare("thingShareSays", tc.fields...)
		got := said()
		if tc.says == "" && len(got) != 0 || tc.says != "" && (len(got) != 1 || !strings.Contains(got[0], lost) || !strings.Contains(got[0], tc.says)) {
			t.Errorf("%s: the check says %q, want %q", name, got, tc.says)
		}
	}

	// They run before anybody has approved anything. As a second name of what makes
	// a change they would make it then: the change itself, another task's, or what an
	// app does only in a protected workflow.
	declare("thingShareSays", field("id", "string", false), field("who", "string", false), field("note", "string", true))
	words, err := engine.Functions().Get("thingShareSays")
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"thingShare", "fleetPause", "emailSetConnection"} {
		its, err := engine.Functions().Get(change)
		if err != nil {
			t.Fatal(err)
		}
		words.Executor = its.Executor
		if err := engine.Functions().Upsert(words); err != nil {
			t.Fatal(err)
		}
		if got := said(); len(got) != 1 || !strings.HasSuffix(got[0], lost+"thingShareSays runs what "+change+" runs") {
			t.Errorf("with words that run %s the check says %q", change, got)
		}
	}
}

func TestDescribeAppSaysWhatNeedsATouch(t *testing.T) {
	d, run, _, _ := touchDoor()
	share := `{"task":"fleetShare.share","says":"Let somebody use this machine.","needsRecord":true,"recordType":"machine","touch":true,`
	type held struct{ Title, Why string }
	told := func(record string) (actions map[string]bool, notOffered []held) {
		t.Helper()
		var answer struct {
			Value struct {
				Actions []struct {
					Task  string
					Touch *bool
				}
				NotOffered []held
			}
		}
		got := ask(t, d, "describe_app", map[string]any{"app": "fleet", "record": record})
		if err := json.Unmarshal([]byte(got), &answer); err != nil {
			t.Fatal(err)
		}
		if d.approvals != nil && !strings.Contains(got, share) {
			t.Errorf("answered %s, want %s", got, share)
		}
		actions = map[string]bool{}
		for _, action := range answer.Value.Actions {
			// One that is made at once does not name it.
			if actions[action.Task] = action.Touch != nil; action.Touch != nil && !*action.Touch {
				t.Errorf("%s says that it needs no touch", action.Task)
			}
		}
		return actions, answer.Value.NotOffered
	}
	with := map[string]bool{"fleetPause.pause": false, "fleetShare.share": true}
	if actions, held := told("m1"); !maps.Equal(actions, with) || len(held) != 0 {
		t.Errorf("for a record it is told of %v, and not of %v", actions, held)
	}
	run.recorded.answer = fleetAnswer([]discovery.Task{machinesTask()})
	with["fleetPause.resume"] = false
	if actions, held := told(""); !maps.Equal(actions, with) || len(held) != 0 {
		t.Errorf("without a record it is told of %v, and not of %v", actions, held)
	}

	// Without approvals it is told why it is not open, and nobody is sent elsewhere.
	d.approvals = nil
	alone := []held{{"Share machine", "not possible here just now"}}
	delete(with, "fleetShare.share")
	if actions, held := told(""); !maps.Equal(actions, with) || !slices.Equal(held, alone) {
		t.Errorf("without approvals and a record it is told of %v, and not of %v", actions, held)
	}
	run.recorded.answer = fleetAnswer([]discovery.Task{machinesTask(), pauseTask(), shareTask()})
	delete(with, "fleetPause.resume")
	if actions, held := told("m1"); !maps.Equal(actions, with) || !slices.Equal(held, alone) {
		t.Errorf("without approvals, for a record, it is told of %v, and not of %v", actions, held)
	}
	d.marks, d.run = []discovery.Mark{shareMark}, &recorded{answer: discovery.Answer{Version: 1, Apps: []discovery.Summary{{ID: "fleet", Name: "Fleet"}}}}
	if got := ask(t, d, "list_apps", nil); !strings.Contains(got, `"offered":false`) {
		t.Errorf("an app with nothing open to assistants is listed as %s", got)
	}
	d.approvals = &requests{}
	if got := ask(t, d, "list_apps", nil); !strings.Contains(got, `"offered":true`) {
		t.Errorf("an app with an action to approve is listed as %s", got)
	}
}

// ofTheApps are the marks of the apps that are here. A test can register one of its own
// later on.
var ofTheApps = discovery.Marks()

// A PAGE READS THESE WORDS. One that somebody built on this connector finds in notOffered,
// by its title and its reason, what needs a touch and is not possible just now, and says so
// where the button would be. The answer has nothing else to find it by. Worded another way
// here, the line on that page is gone, and nobody notices. So whoever changes a title or the
// reason changes that page as well.
func TestAPageFindsWhatNeedsATouchByTheseWords(t *testing.T) {
	const why = "not possible here just now"
	titles := map[string]string{
		"fleetLend.share": "Share machine", "fleetRemove.remove": "Remove machine",
		"peopleInvite.invite": "Invite invitation", "peopleSetRole.setRole": "SetRole person", "peopleGroupAdd.add": "Add group",
		"peopleGroupRename.rename": "Rename group", "peopleGroupArchive.archive": "Archive group",
		"teamInvite.invite": "Invite somebody", "teamRoleSave.save": "Save role of the team", "teamRoleReset.reset": "Reset role of the team",
		"teamRoleDelete.delete": "Delete role of the team", "teamPersonRolesSet.set": "Set somebody's roles", "teamPersonPermissionsSet.set": "Set somebody's permissions",
		"teamRemove.remove": "Remove person", "teamKeep.keep": "Keep leaving person", "teamBringBack.bringBack": "BringBack removed person",
	}
	run := &recorded{}
	d := catalogueDoor(run)
	d.marks, d.registered, d.approvals = ofTheApps, registeredApp, nil

	// Every task with a touch of the apps that are here has its title above, and an app
	// that has one has all of its own.
	want, offered := map[string][]string{}, map[string][]discovery.Task{}
	for _, m := range d.marks {
		if touchOf(m) == "" {
			continue
		}
		want[m.App] = nil
		for _, form := range intents(m) {
			task := m.Operation + "." + form.Intent
			if titles[task] == "" {
				t.Errorf("%s needs a touch, and no page knows its title", task)
			}
			// The catalogue names a task about a record only where it is asked about one.
			if !m.RequiresRecord {
				offered[m.App] = append(offered[m.App], discovery.Task{ID: task, Operation: m.Operation, Subject: m.Subject, Intent: form.Intent, Confirm: true})
			}
		}
	}
	if _, there := want["people"]; !there {
		t.Error("nothing of People needs a touch")
	}
	for app := range want {
		for task, title := range titles {
			if strings.HasPrefix(task, app) || app == "people" && strings.HasPrefix(task, "team") {
				want[app] = append(want[app], title)
			}
		}
		run.answer = discovery.Answer{Version: 1, App: &discovery.Description{Summary: discovery.Summary{ID: app}, Tasks: offered[app]}}
		var answer struct {
			Value struct {
				NotOffered []struct{ Title, Why string }
			}
		}
		got := ask(t, d, "describe_app", map[string]any{"app": app})
		if err := json.Unmarshal([]byte(got), &answer); err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, held := range answer.Value.NotOffered {
			if held.Why == why {
				found = append(found, held.Title)
			}
		}
		slices.Sort(found)
		slices.Sort(want[app])
		if !slices.Equal(found, want[app]) {
			t.Errorf("of %s a page finds %q, want %q: %s", app, found, want[app], got)
		}
	}
}

// A mark opens the forms it names and no other, also of a task it lets a person
// approve.
func TestAConfirmedFormThatNoMarkNamesNeedsThePerson(t *testing.T) {
	d, run, _, _ := touchDoor()
	task := shareTask()
	task.ID, task.Intent = "fleetShare.everyone", "everyone"
	run.recorded.answer = fleetAnswer([]discovery.Task{task})
	wantAnswer(t, ask(t, d, "run_action", shared(map[string]any{"task": "fleetShare.everyone"})), refusedAs("needs_confirmation", onRecordAs))
	if got := ask(t, d, "describe_app", map[string]any{"app": "fleet", "record": "m1"}); !strings.Contains(got, `{"title":"Everyone machine","why":"needs you, signed in"}`) {
		t.Errorf("described as %s", got)
	}
}

// Calls that wait hold a connection each. A caller has a few, and one more is
// told at once how it stands, so that it can still find its request approved.
func TestACallerHoldsAFewCallsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, _, _, asking := touchDoor()
		calling(t.Context(), d, shared(nil))
		wait := func(who app.Assistant) (string, time.Duration) {
			start := time.Now()
			ctx, stop := context.WithTimeout(t.Context(), callDeadline)
			defer stop()
			err := d.approved(ctx, httptest.NewRequest(http.MethodPost, "/mcp", nil).WithContext(ctx), who, "a1", asking.made[0].Digest)
			var no *refusal
			if !errors.As(err, &no) {
				return fmt.Sprint(err), time.Since(start)
			}
			return fmt.Sprint(no.Code, " ", no.RetryAfterSeconds), time.Since(start)
		}
		var waiting sync.WaitGroup
		for range heldAtOnce {
			waiting.Go(func() {
				if got, took := wait(ana); got != "waiting 0" || took != approvalWait {
					t.Errorf("a call that may wait: %s after %v", got, took)
				}
			})
		}
		synctest.Wait()
		if got, took := wait(ana); got != "waiting 10" || took != 0 {
			t.Errorf("one call more: %s after %v", got, took)
		}
		other := ana
		other.UserID = "ben"
		waiting.Go(func() {
			if got, took := wait(other); got != "waiting 0" || took != approvalWait {
				t.Errorf("somebody else's call: %s after %v", got, took)
			}
		})
		// One that cannot be told looks once as well, and may come again as late.
		asking.look = func(*http.Request, int) error { return errors.New("the store did not say what became of it") }
		if got, took := wait(ana); got != "try_again 10" || took != 0 {
			t.Errorf("one call more, that cannot be told: %s after %v", got, took)
		}
		asking.look = nil
		waiting.Wait()
		// Each place is given back, and nothing is kept of who had one.
		if got, took := wait(ana); got != "waiting 0" || took != approvalWait || len(d.limits.held) != 0 {
			t.Errorf("afterwards: %s after %v, with %v held", got, took, d.limits.held)
		}
		for range heldAtOnce {
			waiting.Go(func() { wait(ana) })
		}
		synctest.Wait()
		asking.answers("a1", app.ApprovalApproved)
		if got, took := wait(ana); got != "<nil>" || took != 0 {
			t.Errorf("one call more, once it is approved: %s after %v", got, took)
		}
		waiting.Wait()
	})
}
