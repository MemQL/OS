package assistantdoor

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/internal/licensetest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// asked is one operation the door ran.
type asked struct {
	operation, cursor string
	args              map[string]any
}

// recorded answers every operation with one catalogue answer, or one error.
type recorded struct {
	answer discovery.Answer
	rows   []map[string]any // in place of the answer's one row
	err    error
	sent   []asked
}

func (f *recorded) Run(_ *http.Request, operation string, args map[string]any, cursor string) (app.QueryResult, error) {
	f.sent = append(f.sent, asked{operation, cursor, args})
	if f.err != nil {
		return app.QueryResult{}, f.err
	}
	if f.rows != nil {
		return app.QueryResult{Rows: f.rows}, nil
	}
	data, err := json.Marshal(f.answer)
	if err != nil {
		return app.QueryResult{}, err
	}
	var row map[string]any
	if err := json.Unmarshal(data, &row); err != nil {
		return app.QueryResult{}, err
	}
	return app.QueryResult{Rows: []map[string]any{row}}, nil
}

const fleetPurpose = "Inspect machines and manage your own."

var machinesMark = discovery.Mark{
	App: "fleet", AppName: "Fleet", Operation: "fleetMachines", Subject: "machine", Intent: "list",
	Effect: "List machines visible in the current account.", Shape: "many", Inputs: map[string]string{},
	Offered: discovery.Offered{Read: &discovery.OfferedRead{Rows: "machines", Key: "agent.ID",
		Fields: []discovery.OfferedField{{Name: "name", Says: "What it is called."}, {Name: "online", Says: "Whether it is \"in touch\"."}}}},
}

// machinesFields is what describe_app tells of that mark's values.
const machinesFields = `[{"name":"name","says":"What it is called."},{"name":"online","says":"Whether it is \"in touch\"."}]`

// pauseMark and recordMark are offers of tasks that need a record, made up
// for these tests.
var pauseMark = discovery.Mark{
	App: "fleet", AppName: "Fleet", Operation: "fleetPause", Subject: "machine", Intent: "pause",
	Effect: "Stop assigning work to this machine.", Shape: "one", RequiresRecord: true, RecordType: "machine",
	Inputs:  map[string]string{"id": discovery.Record, "paused": discovery.Fixed, "note": discovery.Person},
	Affects: []string{"fleetMachines", "fleetNotOffered"},
	Offered: discovery.Offered{Action: &discovery.OfferedAction{Intents: []discovery.OfferedIntent{
		{Intent: "resume", Effect: "Allow this machine to receive work again."}}}},
}

var recordMark = discovery.Mark{
	App: "fleet", AppName: "Fleet", Operation: "fleetMachine", Subject: "machine", Intent: "read",
	Effect: "Read this machine.", Shape: "one", RequiresRecord: true, RecordType: "machine",
	Inputs: map[string]string{"id": discovery.Record},
	Offered: discovery.Offered{Read: &discovery.OfferedRead{Fields: []discovery.OfferedField{{Name: "name", Says: "What it is called."}},
		Next: "next", After: "after", ReadAgainSeconds: 300}},
}

func machinesTask() discovery.Task {
	return discovery.Task{ID: "fleetMachines.list", Operation: "fleetMachines", Subject: "machine", Intent: "list",
		Effect: "List machines visible in the current account.", Channel: "builtin", Shape: "many",
		Inputs: []discovery.Input{}, Outputs: []string{"machines"}}
}

func pauseTask() discovery.Task {
	return discovery.Task{ID: "fleetPause.pause", Operation: "fleetPause", Subject: "machine", Intent: "pause",
		Effect: "Stop assigning work to this machine.", Channel: "builtin", Shape: "one",
		Inputs: []discovery.Input{
			{Name: "id", Source: discovery.Record, Type: "string", Required: true},
			{Name: "paused", Source: discovery.Fixed, Type: "bool", Required: true, Value: true},
			{Name: "note", Source: discovery.Person, Type: "string", Choices: []any{"repair", "move"}, Description: "Why."},
		}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines", "fleetNotOffered"}}
}

func renameTask() discovery.Task {
	return discovery.Task{ID: "fleetRename.rename", Operation: "fleetRename", Subject: "machine", Intent: "rename",
		Effect: "Change a machine's name.", Channel: "builtin", Shape: "one", Confirm: false,
		Inputs:  []discovery.Input{{Name: "label", Source: discovery.Person, Type: "string"}},
		Outputs: []string{"ok"}}
}

func fleetAnswer(tasks []discovery.Task, workflows ...discovery.Workflow) discovery.Answer {
	return discovery.Answer{Version: 1, App: &discovery.Description{
		Summary:    discovery.Summary{ID: "fleet", Name: "Fleet", Purpose: fleetPurpose, Resource: "app:fleet"},
		RecordType: "machine", Tasks: tasks, Workflows: workflows,
	}}
}

// catalogueDoor is a door with its tools, whose apps have these offers.
func catalogueDoor(run *recorded, marks ...discovery.Mark) *door {
	d := testDoor(run)
	d.marks = marks
	d.registered = func(id string) (string, bool) {
		recordType, ok := map[string]string{"fleet": "machine", "campaigns": "campaign", "notes": ""}[id]
		return recordType, ok
	}
	d.tools = d.catalogueTools()
	return d
}

func ask(t *testing.T, d *door, tool string, arguments map[string]any) string {
	t.Helper()
	result, err := connect(t, serveDoor(t, d).URL, nil, "").CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	return result.Content[0].(*mcp.TextContent).Text
}

func wantAnswer(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("the wanted answer: %v", err)
	}
	if json.Unmarshal([]byte(got), &a) != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("answered %s\nwant %s", got, want)
	}
}

func wantSent(t *testing.T, run *recorded, want ...asked) {
	t.Helper()
	if !reflect.DeepEqual(run.sent, want) {
		t.Errorf("asked for %+v, want %+v", run.sent, want)
	}
}

func TestListApps(t *testing.T) {
	run := &recorded{answer: discovery.Answer{Version: 1, Apps: []discovery.Summary{
		{ID: "campaigns", Name: "Campaigns", Purpose: "Write to people."},
		{ID: "fleet", Name: "Fleet", Purpose: fleetPurpose},
	}}}
	d := catalogueDoor(run, machinesMark)
	d.caller = func(*http.Request) (app.Assistant, bool) {
		return app.Assistant{Name: "Ana Pérez", AccountName: "Acme", Label: "helper", UserID: "u", SessionID: "s", Account: "a"}, true
	}
	wantAnswer(t, ask(t, d, "list_apps", nil), `{"value":{"person":"Ana Pérez","account":"Acme","assistant":"helper","apps":[
		{"app":"campaigns","name":"Campaigns","purpose":"Write to people.","offered":false},
		{"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.","offered":true}]}}`)
	wantSent(t, run, asked{operation: "myApps"})

	run.answer.Apps = nil
	wantAnswer(t, ask(t, d, "list_apps", nil), `{"value":{"person":"Ana Pérez","account":"Acme","assistant":"helper","apps":[]}}`)
}

func TestDescribeAppWithoutARecord(t *testing.T) {
	run := &recorded{answer: fleetAnswer([]discovery.Task{machinesTask(), renameTask()})}
	wantAnswer(t, ask(t, catalogueDoor(run, machinesMark), "describe_app", map[string]any{"app": "fleet"}), `{"value":{
		"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.",
		"reads":[{"task":"fleetMachines.list","says":"List machines visible in the current account.","shape":"many",
			"inputs":[],"fields":`+machinesFields+`,
			"needsRecord":false,"paged":false,"readAgainSeconds":30,"revision":"`+revision(machinesTask(), machinesMark)+`"}],
		"actions":[],
		"notOffered":[{"title":"Rename machine","why":"not open to assistants"}]}}`)
	wantSent(t, run, asked{operation: "appForMe", args: map[string]any{"app": "fleet"}})

	// What needs a record is told from the mark, once for each intent, and
	// with nothing to hold a later call to.
	run.sent = nil
	another := recordMark
	another.App = "campaigns"
	wantAnswer(t, ask(t, catalogueDoor(run, pauseMark, recordMark, another), "describe_app", map[string]any{"app": "fleet"}), `{"value":{
		"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.",
		"reads":[{"task":"fleetMachine.read","says":"Read this machine.","shape":"one","inputs":[],"fields":[{"name":"name","says":"What it is called."}],
			"needsRecord":true,"recordType":"machine","paged":true,"readAgainSeconds":300}],
		"actions":[
			{"task":"fleetPause.pause","says":"Stop assigning work to this machine.","needsRecord":true,"recordType":"machine","inputs":[],"changes":[]},
			{"task":"fleetPause.resume","says":"Allow this machine to receive work again.","needsRecord":true,"recordType":"machine","inputs":[],"changes":[]}],
		"notOffered":[{"title":"List machine","why":"not open to assistants"},{"title":"Rename machine","why":"not open to assistants"}]}}`)
}

// Of the tasks that need a record only those are told that the answer has for the person, where
// it says which they are.
func TestDescribeAppGoesByThePersonWithoutARecord(t *testing.T) {
	d := catalogueDoor(&recorded{}, machinesMark, pauseMark)
	for _, c := range []struct {
		with []string
		told bool
	}{{nil, true}, {[]string{}, false}, {[]string{pauseMark.Operation}, true}} {
		a := fleetAnswer([]discovery.Task{machinesTask()}).App
		a.WithRecord = c.with
		if told := len(d.describe(a, false).Actions) > 0; told != c.told {
			t.Errorf("with %v the pause is told: %v", c.with, told)
		}
	}
}

func TestDescribeAppWithARecord(t *testing.T) {
	run := &recorded{answer: fleetAnswer([]discovery.Task{machinesTask(), pauseTask()})}
	// Another app has a read of an operation that the action affects. It is no
	// change of this app's.
	elsewhere := machinesMark
	elsewhere.App, elsewhere.Intent = "campaigns", "everywhere"
	got := ask(t, catalogueDoor(run, machinesMark, elsewhere, pauseMark, recordMark), "describe_app", map[string]any{"app": "fleet", "record": "m1"})
	// The read the person may not run on this record is not told from its mark.
	wantAnswer(t, got, `{"value":{
		"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.",
		"reads":[{"task":"fleetMachines.list","says":"List machines visible in the current account.","shape":"many",
			"inputs":[],"fields":`+machinesFields+`,
			"needsRecord":false,"paged":false,"readAgainSeconds":30,"revision":"`+revision(machinesTask(), machinesMark)+`"}],
		"actions":[{"task":"fleetPause.pause","says":"Stop assigning work to this machine.","needsRecord":true,"recordType":"machine",
			"inputs":[{"name":"note","type":"string","required":false,"choices":["repair","move"],"says":"Why."}],
			"changes":["fleetMachines.list"],"revision":"`+revision(pauseTask(), pauseMark)+`"}],
		"notOffered":[]}}`)
	wantSent(t, run, asked{operation: "appForMe", args: map[string]any{"app": "fleet", "recordId": "m1", "recordType": "machine"}})

	// A record type that is given is the one asked for.
	run.sent = nil
	ask(t, catalogueDoor(run), "describe_app", map[string]any{"app": "fleet", "record": "g1", "recordType": "group"})
	wantSent(t, run, asked{operation: "appForMe", args: map[string]any{"app": "fleet", "recordId": "g1", "recordType": "group"}})
}

func TestNotOfferedShowsTitlesOnly(t *testing.T) {
	confirm := discovery.Task{ID: "fleetRevoke.revoke", Operation: "fleetRevoke", Subject: "machine", Intent: "revoke",
		Effect: "Disconnect your machine.", Confirm: true,
		Inputs: []discovery.Input{{Name: "serial", Source: discovery.Person, Type: "string"}}}
	// Confirmed by the person elsewhere, so it is that whatever a mark says.
	confirmedMark := discovery.Mark{App: "fleet", Operation: "fleetRevoke", Intent: "revoke",
		Offered: discovery.Offered{Action: &discovery.OfferedAction{}}}
	labelled := renameTask()
	labelled.Label = "Give it another name"
	// An intent that the mark does not name was reviewed by nobody.
	unreviewed := pauseTask()
	unreviewed.ID, unreviewed.Intent = "fleetPause.drain", "drain"
	run := &recorded{answer: fleetAnswer([]discovery.Task{confirm, labelled, unreviewed, unreviewed},
		discovery.Workflow{ID: "fleet.pair", Title: "Pair a machine with a one-use code"},
		discovery.Workflow{ID: "fleet.share", Title: "Choose who may use this machine"})}
	got := ask(t, catalogueDoor(run, pauseMark, confirmedMark), "describe_app", map[string]any{"app": "fleet", "record": "m1"})
	wantAnswer(t, got, `{"value":{"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.",
		"reads":[],"actions":[],"notOffered":[
			{"title":"Revoke machine","why":"needs you, signed in"},
			{"title":"Give it another name","why":"not open to assistants"},
			{"title":"Drain machine","why":"not open to assistants"},
			{"title":"Pair a machine with a one-use code","why":"needs you, signed in"},
			{"title":"Choose who may use this machine","why":"needs you, signed in"}]}}`)
	for _, hidden := range []string{"fleetRevoke", "fleetRename", "fleetPause", "fleet.pair", "serial", "label", "Disconnect"} {
		if strings.Contains(got, hidden) {
			t.Errorf("the answer holds %q: %s", hidden, got)
		}
	}
}

func TestDescribeAppRefusals(t *testing.T) {
	refused := func(code string, inputs string) string {
		return `{"refused":{"code":"` + code + `","message":"` + refusalMessages[code] + `"` + inputs + `}}`
	}
	engineSays := func(code string, status int) error {
		return &app.QueryRefusal{Code: code, Status: status, Reference: engineReference}
	}
	failed := `{"error":{"message":"Something went wrong. Contact an administrator with this reference.","error_id":"` + engineReference + `"}}`
	fleet := map[string]any{"app": "fleet"}
	record := map[string]any{"app": "fleet", "record": "m1"}
	for _, tc := range []struct {
		name      string
		run       recorded
		arguments map[string]any
		want      string
		calls     int
	}{
		{"no such app", recorded{}, map[string]any{"app": "nothing"}, refused("not_offered", ""), 0},
		{"a role that does not allow it", recorded{err: engineSays(memql.CodeCapabilityNotHeld, 403)}, fleet, refused("not_allowed", ""), 1},
		{"an app that the instance does not have", recorded{err: engineSays("not_licensed", 400)}, fleet, strings.Replace(refused("not_allowed", ""), refusalMessages["not_allowed"], notThere, 1), 1},
		{"a record in such an app", recorded{err: engineSays("not_licensed", 400)}, record, strings.Replace(refused("not_allowed", ""), refusalMessages["not_allowed"], notThere, 1), 1},
		{"an answer with no app", recorded{answer: discovery.Answer{Version: 1}}, fleet, refused("not_allowed", ""), 1},
		{"a record that is too long", recorded{}, map[string]any{"app": "fleet", "record": strings.Repeat("m", 129)}, refused("invalid_input", `,"inputs":["record"]`), 0},
		{"a record type with no record", recorded{}, map[string]any{"app": "fleet", "recordType": "machine"}, refused("invalid_input", `,"inputs":["record"]`), 0},
		{"a record type that is no name", recorded{}, map[string]any{"app": "fleet", "record": "m1", "recordType": "a b"}, refused("invalid_input", `,"inputs":["recordType"]`), 0},
		{"a record in an app that has none", recorded{}, map[string]any{"app": "notes", "record": "n1"}, refused("invalid_input", `,"inputs":["record"]`), 0},
		{"a record the read cannot take", recorded{err: engineSays(string(memql.ErrorCodeInvalidArgument), 400)}, record, refused("invalid_input", `,"inputs":["record"]`), 1},
		{"a record type the read cannot take", recorded{err: engineSays(string(memql.ErrorCodeInvalidArgument), 400)}, map[string]any{"app": "fleet", "record": "m1", "recordType": "boat"},
			refused("invalid_input", `,"inputs":["record","recordType"]`), 1},
		{"a read that is not installed", recorded{err: engineSays(string(memql.ErrorCodeUnknownFunction), 400)}, record, failed, 1},
		{"a wrong call of the door's own", recorded{err: engineSays(string(memql.ErrorCodeInvalidArgument), 400)}, fleet, failed, 1},
		{"a read that failed", recorded{err: engineSays("Unknown", 500)}, fleet, failed, 1},
		// A record that was sent does not make these the record's fault.
		{"a role that does not allow it, with a record", recorded{err: engineSays(memql.CodeCapabilityNotHeld, 403)}, record, refused("not_allowed", ""), 1},
		{"a read that failed, with a record", recorded{err: engineSays("Unknown", 500)}, record, failed, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := tc.run
			if got := ask(t, catalogueDoor(&run), "describe_app", tc.arguments); got != tc.want {
				t.Errorf("answered %s, want %s", got, tc.want)
			}
			if len(run.sent) != tc.calls {
				t.Errorf("asked for %+v", run.sent)
			}
		})
	}
	t.Run("an app that the instance has had", func(t *testing.T) {
		licensetest.Names(t, "fleet").Change()
		got := ask(t, catalogueDoor(&recorded{err: engineSays("not_licensed", 400)}), "describe_app", fleet)
		if got != strings.Replace(refused("not_allowed", ""), refusalMessages["not_allowed"], noLongerThere, 1) {
			t.Errorf("answered %s", got)
		}
	})
	t.Run("list_apps for a role that does not allow it", func(t *testing.T) {
		got := ask(t, catalogueDoor(&recorded{err: engineSays(memql.CodeCapabilityNotHeld, 403)}), "list_apps", nil)
		if got != refused("not_allowed", "") {
			t.Errorf("answered %s", got)
		}
	})
}

// What goes wrong that the Engine did not write down is written down here,
// under the reference the answer gives.
func TestACatalogueThatCannotBeReadIsOnTheLog(t *testing.T) {
	for name, tc := range map[string]struct {
		run   recorded
		cause string
	}{
		"no answer":           {recorded{err: errors.New("the line broke")}, "the line broke"},
		"no row":              {recorded{rows: []map[string]any{}}, "no one row"},
		"a row of another":    {recorded{rows: []map[string]any{{"name": "x"}}}, "not a catalogue answer"},
		"an answer misshapen": {recorded{rows: []map[string]any{{"version": 1, "apps": "x"}}}, "cannot unmarshal"},
	} {
		for tool, arguments := range map[string]map[string]any{"list_apps": nil, "describe_app": {"app": "fleet", "record": "private-record"}} {
			t.Run(name+", "+tool, func(t *testing.T) {
				run := tc.run
				log := &logged{}
				d := catalogueDoor(&run)
				d.logger = slog.New(slog.NewTextHandler(log, nil))
				got := ask(t, d, tool, arguments)
				id, said := reference.FindString(got), log.take()
				if id == "" || !strings.Contains(got, "Something went wrong.") {
					t.Fatalf("answered %s", got)
				}
				var found bool
				for _, line := range strings.Split(said, "\n") {
					found = found || strings.Contains(line, id) && strings.Contains(line, tc.cause)
				}
				if !found || strings.Contains(said, "private-record") {
					t.Errorf("want %q under %s and nothing sent, got %s", tc.cause, id, said)
				}
			})
		}
	}
}

func TestARevisionFollowsTheTask(t *testing.T) {
	first := revision(pauseTask(), pauseMark)
	if len(first) != 12 || strings.Trim(first, "0123456789abcdef") != "" {
		t.Fatalf("revision %q", first)
	}
	if again := revision(pauseTask(), pauseMark); again != first {
		t.Errorf("the same offer has two revisions, %s and %s", first, again)
	}
	fixed := pauseTask()
	fixed.Inputs[1].Value = false
	if revision(fixed, pauseMark) == first {
		t.Error("another fixed value has the same revision")
	}
	wider := pauseMark
	wider.Affects = []string{"fleetMachines"}
	if revision(pauseTask(), wider) == first {
		t.Error("another mark has the same revision")
	}
	shown := machinesMark
	read := *shown.Offered.Read
	read.Fields = append([]discovery.OfferedField{{Name: "owner", Says: "Whose it is."}}, read.Fields...)
	shown.Offered = discovery.Offered{Read: &read}
	if revision(machinesTask(), shown) == revision(machinesTask(), machinesMark) {
		t.Error("another field in the mark has the same revision")
	}
	read.Fields = slices.Clone(machinesMark.Offered.Read.Fields)
	read.Fields[1].Says = "Whether it is switched on."
	if revision(machinesTask(), shown) == revision(machinesTask(), machinesMark) {
		t.Error("a field that means something else has the same revision")
	}
}

// mountedTools are the tools of the door a node mounts, as a client lists them.
func mountedTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	wiring := &fakeWiring{path: "/mcp", on: true}
	if err := mount(wiring); err != nil {
		t.Fatal(err)
	}
	mounted := wiring.routes[0].Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := &verifier.VerifiedClaims{UserId: "ana", Class: verifier.ClassAssistant}
		mounted.ServeHTTP(w, r.WithContext(verifier.AttachToContext(r.Context(), claims)))
	}))
	t.Cleanup(srv.Close)
	listed, err := connect(t, srv.URL, nil, "").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return listed.Tools
}

// Four that only read, and the one that changes something.
func TestTheFiveToolsAreListed(t *testing.T) {
	tools := mountedTools(t)
	if len(tools) != 5 {
		t.Errorf("%d tools are listed", len(tools))
	}
	var got []string
	for _, tool := range tools {
		// TestRunActionAloneIsListedAsAChange has this one.
		if tool.Name == "run_action" {
			continue
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked as one that only reads", tool.Name)
		}
		schema, _ := json.Marshal(tool.InputSchema)
		got = append(got, fmt.Sprintf("%s | %s | %s | %s", tool.Name, tool.Title, tool.Description, schema))
	}
	want := []string{
		"describe_app | Describe an app | Describes one app: what you can read, what you can change, and what the person must do themselves. " +
			`An action with "touch" is one the person approves with their passkey. ` +
			"Pass a record to learn what can be done with that record. Use only the task names it returns. | " +
			`{"additionalProperties":false,"properties":{"app":{"type":"string"},"record":{"type":"string"},"recordType":{"type":"string"}},"required":["app"],"type":"object"}`,
		"get_brand | Get the company's brand | Returns the name, colours and mark of the person's company, for pages you build. " +
			"A mark is {mediaType, data}: data is the file in standard base64, and mediaType is image/svg+xml, image/png or image/webp. " +
			"It is an uploaded file: put it into an <img> as a data: address, never into the page as markup. | " +
			`{"additionalProperties":false,"type":"object"}`,
		"list_apps | List apps | Lists the apps you can work in for the person who connected you, " +
			"and whether anything in each is open to assistants. Call this first. | " +
			`{"additionalProperties":false,"type":"object"}`,
		"read_data | Read data | Runs one read task from describe_app as the person. Returns rows of safe fields, " +
			`"next" when there is another page, which you pass as "after" to get it, and how soon to read again. ` +
			`When "cut" is true, not everything fitted. | ` +
			`{"additionalProperties":false,"properties":{"after":{"type":"string"},"app":{"type":"string"},` +
			`"inputs":{"additionalProperties":true,"type":"object"},"record":{"type":"string"},"recordType":{"type":"string"},` +
			`"revision":{"type":"string"},"task":{"type":"string"}},"required":["app","task"],"type":"object"}`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("listed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The door knows an app by what it registered, whatever a caller may use.
func TestTheDoorKnowsTheAppsThatRegistered(t *testing.T) {
	if recordType, ok := registeredApp("identity"); !ok || recordType != "" {
		t.Errorf("identity: %q, %v", recordType, ok)
	}
	if _, ok := registeredApp("nothing"); ok {
		t.Error("an app nobody registered")
	}
}

// A second intent of an offered action is offered as the first is, on the task
// the answer has for it.
func TestASecondIntentIsOffered(t *testing.T) {
	resume := pauseTask()
	resume.ID, resume.Intent, resume.Effect = "fleetPause.resume", "resume", "Allow this machine to receive work again."
	run := &recorded{answer: fleetAnswer([]discovery.Task{resume})}
	wantAnswer(t, ask(t, catalogueDoor(run, pauseMark), "describe_app", map[string]any{"app": "fleet", "record": "m1"}), `{"value":{
		"app":"fleet","name":"Fleet","purpose":"Inspect machines and manage your own.","reads":[],
		"actions":[{"task":"fleetPause.resume","says":"Allow this machine to receive work again.","needsRecord":true,"recordType":"machine",
			"inputs":[{"name":"note","type":"string","required":false,"choices":["repair","move"],"says":"Why."}],
			"changes":[],"revision":"`+revision(resume, pauseMark)+`"}],
		"notOffered":[]}}`)
}

// No mark is on a task the person confirms, and it is theirs to do all the same.
func TestATaskToConfirmNeedsThePerson(t *testing.T) {
	confirm := renameTask()
	confirm.Confirm = true
	run := &recorded{answer: fleetAnswer([]discovery.Task{confirm})}
	got := ask(t, catalogueDoor(run), "describe_app", map[string]any{"app": "fleet"})
	if !strings.Contains(got, `"notOffered":[{"title":"Rename machine","why":"needs you, signed in"}]`) {
		t.Errorf("answered %s", got)
	}
}

// Only a mark of the app that is asked about opens one of its tasks, though
// another app has an operation of that name.
func TestAMarkOpensItsOwnAppsTaskOnly(t *testing.T) {
	elsewhere := machinesMark
	elsewhere.App = "campaigns"
	read := *elsewhere.Offered.Read
	read.Fields = []discovery.OfferedField{{Name: "address", Says: "Where it is."}}
	elsewhere.Offered = discovery.Offered{Read: &read}
	run := &recorded{answer: fleetAnswer([]discovery.Task{machinesTask()})}
	got := ask(t, catalogueDoor(run, elsewhere, machinesMark), "describe_app", map[string]any{"app": "fleet"})
	if !strings.Contains(got, `"fields":[{"name":"name",`) || strings.Contains(got, "address") {
		t.Errorf("answered %s", got)
	}
	got = ask(t, catalogueDoor(run, elsewhere), "describe_app", map[string]any{"app": "fleet"})
	if !strings.Contains(got, `"reads":[]`) || !strings.Contains(got, `{"title":"List machine","why":"not open to assistants"}`) {
		t.Errorf("answered %s", got)
	}
}

// registerThings registers, once for the whole run, an app that takes records
// and offers a read, and an action that a person approves.
var registerThings = sync.OnceFunc(func() {
	discovery.Register(discovery.App{ID: "things", Domain: "things", Name: "Things", Purpose: "Keep things.", Resource: "app:things",
		RecordType: "thing", Tasks: []discovery.Binding{{Channel: "builtin", Operation: "thingList", Subject: "thing", Intent: "list",
			Effect: "List things.", Shape: "many", Offered: &discovery.Offered{Read: &discovery.OfferedRead{Fields: []discovery.OfferedField{{Name: "label", Says: "What it is called."}}}}},
			{Channel: "builtin", Operation: "thingShare", Subject: "thing", Intent: "share", Effect: "Share a thing.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs:  map[string]string{"id": discovery.Record, "who": discovery.Person, "note": discovery.Person},
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "thingShareSays"}}}}})
})

func TestTheDoorKnowsWhatKindOfRecordAnAppTakes(t *testing.T) {
	registerThings()
	if recordType, ok := registeredApp("things"); !ok || recordType != "thing" {
		t.Errorf("things: %q, %v", recordType, ok)
	}
}

// The door a node mounts asks to have its own reads run and what is marked, and
// nothing else. It runs its calls with what it is given for that, and knows the
// marks.
func TestTheDoorIsMadeWithWhatTheAppsMarked(t *testing.T) {
	registerThings()
	w := &fakeWiring{}
	d, err := newDoor(w)
	if err != nil {
		t.Fatal(err)
	}
	// Its own two reads, and whatever any app of this program marked.
	want := []string{"appForMe", "myApps"}
	for _, m := range discovery.Marks() {
		want = append(want, m.Operation)
		if m.Offered.Action != nil && m.Offered.Action.Touch != "" {
			want = append(want, m.Offered.Action.Touch)
		}
	}
	slices.Sort(want)
	if want = slices.Compact(want); !slices.Equal(w.named, want) {
		t.Errorf("the door asked for %q, want %q", w.named, want)
	}
	if d.run != runner(&w.calls) {
		t.Errorf("the door runs its calls with %#v", d.run)
	}
	if !reflect.DeepEqual(d.marks, discovery.Marks()) || !slices.ContainsFunc(d.marks, func(m discovery.Mark) bool { return m.Operation == "thingList" }) {
		t.Errorf("the door has the marks %+v", d.marks)
	}
	if recordType, ok := d.registered("things"); !ok || recordType != "thing" || len(d.tools) != 5 {
		t.Errorf("things: %q, %v; %d tools", recordType, ok, len(d.tools))
	}
}

// longestDescription is what an app may tell of itself, in bytes. An assistant
// keeps it in mind for as long as its conversation lasts.
const longestDescription = 8000

// longerDescriptions are the apps that tell more, each with its reason. Whoever sees to the team does
// all of it through an agent provider: every change of a role, of what somebody may do and of who is
// there has a check, and says what it comes to. They read the log there too.
var longerDescriptions = map[string]int{"people": 21000}

// Of each value that any app of a node offers, an assistant is told what it is,
// also when it names a record.
func TestEveryValueOfEveryAppIsExplained(t *testing.T) {
	registerThings()
	apps := map[string][]discovery.Mark{}
	for _, m := range discovery.Marks() {
		apps[m.App] = append(apps[m.App], m)
	}
	if len(apps) < 4 {
		t.Fatalf("only %d apps offer something", len(apps))
	}
	for id, marks := range apps {
		explained := map[string][]discovery.OfferedField{}
		// Without a record the person's catalogue has no task that needs one.
		all, withoutRecord := theirTasks(marks...), theirTasks(marks...)
		withoutRecord.App.Tasks = nil
		for _, m := range marks {
			if m.Offered.Read != nil {
				explained[m.Operation+"."+m.Intent] = m.Offered.Read.Fields
			}
			if !m.RequiresRecord {
				withoutRecord.App.Tasks = append(withoutRecord.App.Tasks, taskOf(m))
			}
		}
		for record, theirs := range map[string]discovery.Answer{"": withoutRecord, "r1": all} {
			if discovery.RecordType(id) == "" && record != "" {
				continue // it takes none
			}
			t.Run(strings.TrimSpace(id+" "+record), func(t *testing.T) {
				d := catalogueDoor(&recorded{answer: theirs}, marks...)
				d.registered = registeredApp
				d.approvals = &requests{} // without them no task with a touch is offered
				got := ask(t, d, "describe_app", map[string]any{"app": id, "record": record})
				var told struct {
					Value struct {
						Reads []struct {
							Task   string
							Fields []discovery.OfferedField
						}
					}
				}
				if err := json.Unmarshal([]byte(got), &told); err != nil {
					t.Fatal(err, got)
				}
				reads := map[string][]discovery.OfferedField{}
				for _, read := range told.Value.Reads {
					reads[read.Task] = read.Fields
				}
				if len(told.Value.Reads) != len(explained) || !reflect.DeepEqual(reads, explained) {
					t.Errorf("it is told %v, want %v", reads, explained)
				}
				if most := cmp.Or(longerDescriptions[id], longestDescription); len(got) >= most {
					t.Errorf("it is told %d bytes, want less than %d", len(got), most)
				}
			})
		}
	}
}

// A record id is measured in bytes, and may have 128.
func TestARecordIsAtMost128Bytes(t *testing.T) {
	for name, tc := range map[string]struct {
		record string
		asked  bool
	}{
		"128 bytes":                {strings.Repeat("m", 128), true},
		"129 bytes":                {strings.Repeat("m", 129), false},
		"64 characters, 128 bytes": {strings.Repeat("é", 64), true},
		"65 characters, 130 bytes": {strings.Repeat("é", 65), false},
	} {
		run := &recorded{answer: fleetAnswer(nil)}
		got := ask(t, catalogueDoor(run), "describe_app", map[string]any{"app": "fleet", "record": tc.record})
		if (len(run.sent) == 1) != tc.asked || strings.Contains(got, "invalid_input") == tc.asked {
			t.Errorf("%s: asked %d times, answered %s", name, len(run.sent), got)
		}
	}
}
