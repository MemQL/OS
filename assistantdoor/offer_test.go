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
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// sitesMark and sitesTask are a read with inputs of the connection's, of the
// next page's and of the assistant's own.
var sitesMark = discovery.Mark{
	App: "deployables", AppName: "Deployables", Operation: "deployableInventory", Subject: "website", Intent: "list", Shape: "page",
	Inputs: map[string]string{"accountId": discovery.Account, "after": discovery.Cursor, "metric": discovery.Person},
	Offered: discovery.Offered{Read: &discovery.OfferedRead{Rows: "records", Key: "id",
		Fields: []discovery.OfferedField{{Name: "label", Says: "What it is called."}, {Name: "note", Says: "Where it is."}},
		Next:   "next", After: "after"}},
}

func sitesTask() discovery.Task {
	return discovery.Task{ID: "deployableInventory.list", Operation: "deployableInventory", Subject: "website", Intent: "list",
		Effect: "List websites.", Channel: "builtin", Shape: "page",
		Inputs: []discovery.Input{
			{Name: "accountId", Source: discovery.Account, Type: "string", Required: true},
			{Name: "after", Source: discovery.Cursor, Type: "string"},
			{Name: "metric", Source: discovery.Person, Type: "string", Choices: []any{"visitors", "visits", "views"}},
		}, Outputs: []string{"records", "next"}}
}

// healthMark and healthTask are a read of one record. The mark has no types and
// no choices, and does not say that the read has more than one page.
var healthMark = discovery.Mark{
	App: "deployables", AppName: "Deployables", Operation: "deployableHealth", Subject: "website reports", Intent: "read", Shape: "one",
	RequiresRecord: true, RecordType: "website",
	Inputs:  map[string]string{"accountId": discovery.Account, "siteId": discovery.Record, "metric": discovery.Person, "after": discovery.Cursor},
	Offered: discovery.Offered{Read: &discovery.OfferedRead{Fields: []discovery.OfferedField{{Name: "summary", Says: "How it does."}}, ReadAgainSeconds: 300}},
}

func healthTask(metrics ...any) discovery.Task {
	return discovery.Task{ID: "deployableHealth.read", Operation: "deployableHealth", Subject: "website reports", Intent: "read",
		Effect: "Read visitor statistics for one website.", Channel: "builtin", Shape: "one",
		Inputs: []discovery.Input{
			{Name: "accountId", Source: discovery.Account, Type: "string", Required: true},
			{Name: "siteId", Source: discovery.Record, Type: "string", Required: true},
			{Name: "metric", Source: discovery.Person, Type: "string", Required: true, Choices: metrics},
			{Name: "after", Source: discovery.Cursor, Type: "string"},
		}, Outputs: []string{"summary"}}
}

func resumeTask() discovery.Task {
	t := pauseTask()
	t.ID, t.Intent, t.Effect = "fleetPause.resume", "resume", "Allow this machine to receive work again."
	t.Inputs[1].Value = false
	return t
}

func revokeTask() discovery.Task {
	return discovery.Task{ID: "fleetRevoke.revoke", Operation: "fleetRevoke", Subject: "machine", Intent: "revoke",
		Effect: "Disconnect your machine.", Channel: "builtin", Shape: "one", Confirm: true,
		Inputs: []discovery.Input{{Name: "id", Source: discovery.Record, Type: "string", Required: true}}, Outputs: []string{"ok"}}
}

// sought is what find is asked for.
type sought struct{ app, task, record, recordType, revision string }

func seek(t *testing.T, d *door, s sought) (offeredTask, error) {
	t.Helper()
	return d.find(t.Context(), httptest.NewRequest(http.MethodPost, "/mcp", nil), s.app, s.task, s.record, s.recordType, s.revision)
}

func engineRefused(code string, status int) error {
	return &app.QueryRefusal{Code: code, Status: status, Reference: engineReference}
}

func TestFindFollowsTheRules(t *testing.T) {
	marks := []discovery.Mark{machinesMark, pauseMark, recordMark}
	theirs := recorded{answer: fleetAnswer([]discovery.Task{machinesTask(), pauseTask(), renameTask(), revokeTask()})}
	stop := pauseTask()
	stop.ID, stop.Intent = "fleetPause.stop", "stop"
	paused := offeredTask{App: "fleet", Task: pauseTask(), Mark: pauseMark, Record: "m1", Revision: revision(pauseTask(), pauseMark)}
	machines := offeredTask{App: "fleet", Task: machinesTask(), Mark: machinesMark, Revision: revision(machinesTask(), machinesMark)}
	for _, tc := range []struct {
		name  string
		run   recorded
		s     sought
		want  offeredTask
		err   error
		reads int
	}{
		{"an app nobody registered", theirs, sought{app: "nothing", task: "fleetPause.pause", record: "m1"}, offeredTask{}, refuse("not_offered"), 0},
		{"an app the person's role does not allow", recorded{err: engineRefused(memql.CodeCapabilityNotHeld, 403)},
			sought{app: "fleet", task: "fleetPause.pause", record: "m1"}, offeredTask{}, refuse("not_allowed"), 1},
		{"a record that cannot be one, in an app that is not theirs", recorded{err: engineRefused(memql.CodeCapabilityNotHeld, 403)},
			sought{app: "fleet", task: "fleetPause.pause", record: strings.Repeat("m", 129)}, offeredTask{}, refuse("invalid_input", "record"), 0},
		{"an app that is not in the person's catalogue", recorded{answer: discovery.Answer{Version: 1}},
			sought{app: "fleet", task: "fleetPause.pause", record: "m1"}, offeredTask{}, refuse("not_allowed"), 1},
		{"a task that needs a record, without one", theirs, sought{app: "fleet", task: "fleetMachine.read"}, offeredTask{}, refuse("invalid_input", "record"), 1},
		{"an action in its other form, without a record", theirs, sought{app: "fleet", task: "fleetPause.resume"}, offeredTask{}, refuse("invalid_input", "record"), 1},
		{"a task the person has to confirm", theirs, sought{app: "fleet", task: "fleetRevoke.revoke", record: "m1"}, offeredTask{}, refuse("needs_confirmation"), 1},
		{"a task of theirs that is not open", theirs, sought{app: "fleet", task: "fleetRename.rename", record: "m1"}, offeredTask{}, refuse("not_offered"), 1},
		{"a form of an open action that no mark names", recorded{answer: fleetAnswer([]discovery.Task{stop})},
			sought{app: "fleet", task: "fleetPause.stop", record: "m1"}, offeredTask{}, refuse("not_offered"), 1},
		{"a read that is open", theirs, sought{app: "fleet", task: "fleetMachines.list"}, machines, nil, 1},
		{"an action that is open", theirs, sought{app: "fleet", task: "fleetPause.pause", record: "m1"}, paused, nil, 1},
		{"a task that is not there and not open", theirs, sought{app: "fleet", task: "fleetShare.share", record: "m1"}, offeredTask{}, refuse("not_offered"), 1},
		{"an action that has turned into its other form", theirs, sought{app: "fleet", task: "fleetPause.resume", record: "m1"}, offeredTask{}, refuse("stale_offer"), 1},
		{"a form there never was, of an action that is open", theirs, sought{app: "fleet", task: "fleetPause.repaint", record: "m1"}, offeredTask{}, refuse("stale_offer"), 1},
		{"an open task that is not theirs", theirs, sought{app: "fleet", task: "fleetMachine.read", record: "m1"}, offeredTask{}, refuse("not_allowed"), 1},
		{"a form there never was, of an open task that is not theirs", theirs, sought{app: "fleet", task: "fleetMachine.repaint", record: "m1"}, offeredTask{}, refuse("not_allowed"), 1},
		{"the revision it has now", theirs, sought{app: "fleet", task: "fleetPause.pause", record: "m1", revision: paused.Revision}, paused, nil, 1},
		{"a revision it no longer has", theirs, sought{app: "fleet", task: "fleetPause.pause", record: "m1", revision: "0123456789ab"}, offeredTask{}, refuse("stale_offer"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := tc.run
			got, err := seek(t, catalogueDoor(&run, marks...), tc.s)
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(err, tc.err) {
				t.Errorf("found %+v, %+v\nwant %+v, %+v", got, err, tc.want, tc.err)
			}
			if len(run.sent) != tc.reads {
				t.Errorf("asked for %+v", run.sent)
			}
		})
	}

	// Two marks may share an operation, and only the task's own says whether
	// it needs a record.
	list := recordMark
	list.Intent, list.RequiresRecord, list.RecordType = "default", false, ""
	d := catalogueDoor(&recorded{answer: fleetAnswer(nil)}, list, recordMark)
	if _, err := seek(t, d, sought{app: "fleet", task: "fleetMachine.read"}); !reflect.DeepEqual(err, refuse("invalid_input", "record")) {
		t.Errorf("the one that needs a record: %v", err)
	}
	if _, err := seek(t, d, sought{app: "fleet", task: "fleetMachine.default"}); !reflect.DeepEqual(err, refuse("not_allowed")) {
		t.Errorf("the one that needs none: %v", err)
	}
}

// Requests that differ in what the person cannot see are refused alike.
func TestFindTellsNothingThePersonCannotSee(t *testing.T) {
	marks := []discovery.Mark{machinesMark, pauseMark, recordMark}
	// What is open goes by the operation, whatever follows its name.
	open := []string{"fleetMachines.list", "fleetPause.pause", "fleetPause.resume", "fleetPause.stop", "fleetPause"}
	closed := []string{"fleetRename.rename", "fleetRevoke.revoke", "fleetShare.share", "fleet.pair", "nothing", ""}
	for _, tc := range []struct {
		name  string
		run   recorded
		tasks []string
		want  error
	}{
		// Not one task of an app that is not theirs is told from another, or
		// from none.
		{"in an app that is not theirs", recorded{err: engineRefused(memql.CodeCapabilityNotHeld, 403)}, append(open, closed...), refuse("not_allowed")},
		// The catalogue leaves the same out for a record of somebody else's
		// and for one that is not there.
		{"an open task on a record that is not theirs", recorded{answer: fleetAnswer(nil)}, open, refuse("not_allowed")},
		{"a task that is not open, whether there is one or not", recorded{answer: fleetAnswer([]discovery.Task{machinesTask()})}, closed, refuse("not_offered")},
	} {
		for _, task := range tc.tasks {
			for _, revision := range []string{"", "0123456789ab"} {
				run := tc.run
				if _, err := seek(t, catalogueDoor(&run, marks...), sought{app: "fleet", task: task, record: "m2", revision: revision}); !reflect.DeepEqual(err, tc.want) {
					t.Errorf("%s: %q with the revision %q: %v, want %v", tc.name, task, revision, err, tc.want)
				}
			}
		}
	}
	// A mark of another app opens nothing here.
	another := recordMark
	another.App = "campaigns"
	if _, err := seek(t, catalogueDoor(&recorded{answer: fleetAnswer(nil)}, another), sought{app: "fleet", task: "fleetMachine.read", record: "m1"}); !reflect.DeepEqual(err, refuse("not_offered")) {
		t.Errorf("a task open in another app: %v", err)
	}
}

// What an app or a record is refused for, it is refused for in both places.
func TestFindRefusesAnAppAndARecordAsDescribeAppDoes(t *testing.T) {
	misfit := recorded{err: engineRefused(string(memql.ErrorCodeInvalidArgument), 400)}
	for name, tc := range map[string]struct {
		run  recorded
		s    sought
		want error
	}{
		"no such app":                        {recorded{}, sought{app: "nothing"}, refuse("not_offered")},
		"a role that does not allow it":      {recorded{err: engineRefused(memql.CodeCapabilityNotHeld, 403)}, sought{app: "fleet"}, refuse("not_allowed")},
		"another app's answer":               {recorded{answer: fleetAnswer(nil)}, sought{app: "campaigns"}, refuse("not_allowed")},
		"a record that is too long":          {recorded{}, sought{app: "fleet", record: strings.Repeat("m", 129)}, refuse("invalid_input", "record")},
		"a record type with no record":       {recorded{}, sought{app: "fleet", recordType: "machine"}, refuse("invalid_input", "record")},
		"a record type that is no name":      {recorded{}, sought{app: "fleet", record: "m1", recordType: "a b"}, refuse("invalid_input", "recordType")},
		"a record in an app that has none":   {recorded{}, sought{app: "notes", record: "n1"}, refuse("invalid_input", "record")},
		"a record the read cannot take":      {misfit, sought{app: "fleet", record: "m1"}, refuse("invalid_input", "record")},
		"a record type the read cannot take": {misfit, sought{app: "fleet", record: "m1", recordType: "boat"}, refuse("invalid_input", "record", "recordType")},
		"a wrong call of the door's own":     {misfit, sought{app: "fleet"}, misfit.err},
	} {
		t.Run(name, func(t *testing.T) {
			finding, describing := tc.run, tc.run
			tc.s.task = "fleetMachines.list"
			if _, err := seek(t, catalogueDoor(&finding, machinesMark), tc.s); !reflect.DeepEqual(err, tc.want) {
				t.Errorf("find: %v, want %v", err, tc.want)
			}
			_, err := catalogueDoor(&describing, machinesMark).describeApp(t.Context(), httptest.NewRequest(http.MethodPost, "/mcp", nil), ana,
				describeInputs{App: tc.s.app, Record: tc.s.record, RecordType: tc.s.recordType})
			if !reflect.DeepEqual(err, tc.want) {
				t.Errorf("describe_app: %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(finding.sent, describing.sent) {
				t.Errorf("find asked for %+v, describe_app for %+v", finding.sent, describing.sent)
			}
		})
	}
}

// What keeps find from an answer is on the log, under the reference the
// assistant is given, and without what was sent.
func TestWhatFindCannotTellIsOnTheLog(t *testing.T) {
	another := pauseTask()
	another.Inputs[1].Value = false
	for name, tc := range map[string]struct {
		run   recorded
		cause string
	}{
		"a catalogue that cannot be read": {recorded{err: errors.New("the line broke")}, "the line broke"},
		// Either could be the one that was meant, and they do different things.
		"two tasks under one id": {recorded{answer: fleetAnswer([]discovery.Task{pauseTask(), another})}, "fleetPause.pause"},
	} {
		t.Run(name, func(t *testing.T) {
			log, run := &logged{}, tc.run
			d := catalogueDoor(&run, pauseMark)
			text, failed := answered(t, slog.New(slog.NewTextHandler(log, nil)), func(ctx context.Context) (any, error) {
				o, err := d.find(ctx, httptest.NewRequest(http.MethodPost, "/mcp", nil), "fleet", "fleetPause.pause", secret, "", "")
				return o, err
			})
			id, said := reference.FindString(text), log.take()
			if !failed || id == "" {
				t.Fatalf("answered %s", text)
			}
			var found bool
			for _, line := range strings.Split(said, "\n") {
				found = found || strings.Contains(line, id) && strings.Contains(line, tc.cause)
			}
			if !found || strings.Contains(said, secret) {
				t.Errorf("want %q under %s and nothing sent, got %s", tc.cause, id, said)
			}
		})
	}
}

// What a task that needs a record takes is known from the person's answer for
// that record, and from nothing else. This mark names a metric; only the answer
// says that it is required, and which two this person has.
func TestARecordsTaskIsHeldToTheAnswerForThatRecord(t *testing.T) {
	answer := discovery.Answer{Version: 1, App: &discovery.Description{
		Summary: discovery.Summary{ID: "deployables", Name: "Deployables"}, RecordType: "website",
		Tasks: []discovery.Task{sitesTask(), healthTask("visitors", "visits")}}}
	run := &recorded{answer: answer}
	d := catalogueDoor(run, sitesMark, healthMark)
	d.registered = func(string) (string, bool) { return "website", true }
	o, err := seek(t, d, sought{app: "deployables", task: "deployableHealth.read", record: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	wantSent(t, run, asked{"appForMe", "", map[string]any{"app": "deployables", "recordId": "s1", "recordType": "website"}})
	for name, tc := range map[string]struct {
		inputs, want map[string]any
		err          error
	}{
		"one of them":            {map[string]any{"metric": "visits"}, map[string]any{"accountId": "a1", "siteId": "s1", "metric": "visits"}, nil},
		"none":                   {nil, nil, refuse("invalid_input", "metric")},
		"one that is not theirs": {map[string]any{"metric": "requests"}, nil, refuse("invalid_input", "metric")},
		"another website":        {map[string]any{"metric": "visits", "siteId": "s2"}, nil, refuse("invalid_input", "siteId")},
	} {
		args, err := compose(o, "a1", "", tc.inputs)
		if !reflect.DeepEqual(args, tc.want) || !reflect.DeepEqual(err, tc.err) {
			t.Errorf("%s: %v, %v, want %v, %v", name, args, err, tc.want, tc.err)
		}
	}
	// The same answer has a task that takes no record. Asked for with one, it
	// is found, and its call is refused.
	o, err = seek(t, d, sought{app: "deployables", task: "deployableInventory.list", record: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if args, err := compose(o, "a1", "", nil); args != nil || !reflect.DeepEqual(err, refuse("invalid_input", "record")) {
		t.Errorf("a record for the list: %v, %v", args, err)
	}
}

func TestComposeFillsEachInputFromItsSource(t *testing.T) {
	plainPause := pauseTask()
	plainPause.Inputs = plainPause.Inputs[:2]
	for _, tc := range []struct {
		name           string
		o              offeredTask
		account, after string
		inputs         map[string]any
		want           map[string]any
	}{
		{"nothing to fill", offeredTask{Task: machinesTask(), Mark: machinesMark}, "a1", "", nil, map[string]any{}},
		{"the account, the next page and the assistant's own", offeredTask{Task: sitesTask(), Mark: sitesMark}, "a1", "c2",
			map[string]any{"metric": "visits"}, map[string]any{"accountId": "a1", "after": "c2", "metric": "visits"}},
		{"the first page, with nothing of the assistant's", offeredTask{Task: sitesTask(), Mark: sitesMark}, "a1", "",
			map[string]any{}, map[string]any{"accountId": "a1"}},
		{"the record and a fixed value", offeredTask{Task: plainPause, Mark: pauseMark, Record: "m1"}, "a1", "", nil, map[string]any{"id": "m1", "paused": true}},
		{"a fixed value that is false", offeredTask{Task: resumeTask(), Mark: pauseMark, Record: "m1"}, "a1", "",
			map[string]any{"note": "move"}, map[string]any{"id": "m1", "paused": false, "note": "move"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := compose(tc.o, tc.account, tc.after, tc.inputs)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("composed %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

// formed is an offer of a made-up task with these inputs, which takes no
// record and has one page. They come out of JSON, as the person's answer does.
func formed(inputs ...discovery.Input) offeredTask {
	var read []discovery.Input
	data, err := json.Marshal(inputs)
	if err == nil {
		err = json.Unmarshal(data, &read)
	}
	if err != nil {
		panic(err)
	}
	return offeredTask{App: "notes",
		Task: discovery.Task{ID: "noteList.list", Operation: "noteList", Intent: "list", Inputs: read},
		Mark: discovery.Mark{App: "notes", Operation: "noteList", Intent: "list", Offered: discovery.Offered{Read: &discovery.OfferedRead{
			Fields: []discovery.OfferedField{{Name: "name", Says: "What it is called."}}}}}}
}

func bound(n float64) *float64 { return &n }

// Each type an input can have, with a value that fits and what it comes to in
// the call.
func TestComposeTakesEachTypeAnInputCanHave(t *testing.T) {
	for name, tc := range map[string]struct {
		in         discovery.Input
		sent, want any
	}{
		"a text":                      {discovery.Input{Type: "string", MaxLength: 3, Pattern: "^é+$"}, "ééé", "ééé"},
		"an empty text":               {discovery.Input{Type: "string"}, "", ""},
		"a choice":                    {discovery.Input{Type: "enum", Choices: []any{"up", "down"}}, "down", "down"},
		"a yes":                       {discovery.Input{Type: "bool"}, true, true},
		"a no":                        {discovery.Input{Type: "boolean", Choices: []any{false}}, false, false},
		"a whole number":              {discovery.Input{Type: "int", Minimum: bound(5), Maximum: bound(5)}, json.Number("5"), int64(5)},
		"a whole number, spelled out": {discovery.Input{Type: "integer"}, json.Number("-7"), int64(-7)},
		"a number":                    {discovery.Input{Type: "number", Minimum: bound(-0.5)}, json.Number("-0.5"), -0.5},
		"a number that is whole":      {discovery.Input{Type: "float"}, json.Number("2"), int64(2)},
		"a number with a fraction":    {discovery.Input{Type: "float"}, json.Number("0.25"), 0.25},
		"one of a few whole numbers":  {discovery.Input{Type: "int", Choices: []any{1, 20}}, json.Number("2e1"), int64(20)},
		"one of a few numbers":        {discovery.Input{Type: "number", Choices: []any{0.5, 1}}, json.Number("0.50"), 0.5},
		"a number at both its bounds": {discovery.Input{Type: "number", Minimum: bound(0.1), Maximum: bound(0.1)}, json.Number("0.1"), 0.1},
		"a large number at its bound": {discovery.Input{Type: "int", Maximum: bound(1 << 53)}, json.Number("9007199254740992"), int64(1 << 53)},
		"a time":                      {discovery.Input{Type: "datetime"}, "2026-12-21T23:15:06.5+02:00", "2026-12-21T23:15:06.5+02:00"},
		"a time by its format":        {discovery.Input{Type: "string", Format: "date-time"}, "2026-12-21T23:15:06Z", "2026-12-21T23:15:06Z"},
		"a list of texts":             {discovery.Input{Type: "[]string", Choices: []any{"a", "b"}}, []any{"b", "a"}, []any{"b", "a"}},
		"a list of numbers":           {discovery.Input{Type: "[]int", Choices: []any{1, 200}}, []any{json.Number("1"), json.Number("2e2")}, []any{int64(1), int64(200)}},
		"an empty list":               {discovery.Input{Type: "[]string"}, []any{}, []any{}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.in.Name, tc.in.Source, tc.in.Required = "x", discovery.Person, true
			got, err := compose(formed(tc.in), "a1", "", map[string]any{"x": tc.sent})
			if err != nil || !reflect.DeepEqual(got, map[string]any{"x": tc.want}) {
				t.Errorf("composed %#v, %v, want %#v", got, err, tc.want)
			}
		})
	}
}

func TestComposeRefusesWhatTheTaskDidNotDeclare(t *testing.T) {
	own := func(in discovery.Input) offeredTask {
		in.Name, in.Source = "x", discovery.Person
		return formed(in)
	}
	text := discovery.Input{Type: "string"}
	pause := offeredTask{Task: pauseTask(), Mark: pauseMark}
	numbered := pauseTask()
	numbered.Inputs[0].Pattern = "^m[0-9]+$"
	required := discovery.Input{Name: "metric", Source: discovery.Person, Type: "string", Required: true}
	many := map[string]any{"x": true}
	for _, name := range []string{"n01", "n02", "n03", "n04", "n05", "n06", "n07", "n08", "n09", "n10", "n11"} {
		many[name] = secret
	}
	for _, tc := range []struct {
		name          string
		o             offeredTask
		record, after string
		inputs        map[string]any
		want          []string
	}{
		{"a name the task does not have", own(text), "", "", map[string]any{"colour": secret}, []string{"colour"}},
		{"a name that is no name", own(text), "", "", map[string]any{secret + " and more": secret}, nil},
		{"the account, which is the connection's", offeredTask{Task: sitesTask(), Mark: sitesMark}, "", "", map[string]any{"accountId": secret}, []string{"accountId"}},
		{"the account the connection has", offeredTask{Task: sitesTask(), Mark: sitesMark}, "", "", map[string]any{"accountId": "a1"}, []string{"accountId"}},
		{"the next page among the inputs", offeredTask{Task: sitesTask(), Mark: sitesMark}, "", "c2", map[string]any{"after": "c2"}, []string{"after"}},
		{"the record among the inputs", pause, "m1", "", map[string]any{"id": "m1"}, []string{"id"}},
		{"another value for a fixed one", pause, "m1", "", map[string]any{"paused": false}, []string{"paused"}},
		{"the fixed value itself", pause, "m1", "", map[string]any{"paused": true}, []string{"paused"}},
		{"a missing input", formed(required), "", "", nil, []string{"metric"}},
		{"nothing in place of a value", formed(required), "", "", map[string]any{"metric": nil}, []string{"metric"}},
		{"nothing for one that may be left out", own(text), "", "", map[string]any{"x": nil}, []string{"x"}},
		{"a missing record", pause, "", "", nil, []string{"record"}},
		{"a record its input does not take", offeredTask{Task: numbered, Mark: pauseMark}, secret, "", nil, []string{"record"}},
		{"a record for a task that takes none", own(text), secret, "", nil, []string{"record"}},
		{"a next page of a task that has one", own(text), "", secret, nil, []string{"after"}},
		{"a next page the mark says nothing of", offeredTask{Task: healthTask(), Mark: healthMark}, "s1", secret, map[string]any{"metric": "visits"}, []string{"after"}},
		{"one name in two places", own(text), secret, secret, map[string]any{"after": secret, "record": secret}, []string{"after", "record"}},
		{"a text with a character that broke on the way", own(text), "", "", map[string]any{"x": secret + "\uFFFD"}, []string{"x"}},
		{"a number for a text", own(text), "", "", map[string]any{"x": json.Number("7355608")}, []string{"x"}},
		{"a list for a text", own(text), "", "", map[string]any{"x": []any{secret}}, []string{"x"}},
		{"an object for a text", own(text), "", "", map[string]any{"x": map[string]any{secret: secret}}, []string{"x"}},
		{"a text for a yes or no", own(discovery.Input{Type: "bool"}), "", "", map[string]any{"x": "true"}, []string{"x"}},
		{"a number for a yes or no", own(discovery.Input{Type: "boolean"}), "", "", map[string]any{"x": json.Number("1")}, []string{"x"}},
		{"a text where no is the only choice", own(discovery.Input{Type: "bool", Choices: []any{false}}), "", "", map[string]any{"x": secret}, []string{"x"}},
		{"a text for a number", own(discovery.Input{Type: "int"}), "", "", map[string]any{"x": "7355608"}, []string{"x"}},
		{"a part of a whole number", own(discovery.Input{Type: "integer"}), "", "", map[string]any{"x": json.Number("7355.608")}, []string{"x"}},
		{"a text for a list", own(discovery.Input{Type: "[]string"}), "", "", map[string]any{"x": secret}, []string{"x"}},
		{"a list with a number among its texts", own(discovery.Input{Type: "[]string"}), "", "", map[string]any{"x": []any{secret, json.Number("7355608")}}, []string{"x"}},
		{"a list with nothing in it for a value", own(discovery.Input{Type: "[]int"}), "", "", map[string]any{"x": []any{nil}}, []string{"x"}},
		{"none of the choices", own(discovery.Input{Type: "string", Choices: []any{"up"}}), "", "", map[string]any{"x": secret}, []string{"x"}},
		{"a list with none of the choices", own(discovery.Input{Type: "[]string", Choices: []any{"up"}}), "", "", map[string]any{"x": []any{"up", secret}}, []string{"x"}},
		{"a text that is too long", own(discovery.Input{Type: "string", MaxLength: 2}), "", "", map[string]any{"x": secret}, []string{"x"}},
		{"a number that is too small", own(discovery.Input{Type: "int", Minimum: bound(7355609)}), "", "", map[string]any{"x": json.Number("7355608")}, []string{"x"}},
		{"a number that is too large", own(discovery.Input{Type: "number", Maximum: bound(1)}), "", "", map[string]any{"x": json.Number("7355.608")}, []string{"x"}},
		{"a whole number just above the largest", own(discovery.Input{Type: "int", Maximum: bound(1 << 53)}), "", "", map[string]any{"x": json.Number("9007199254740993")}, []string{"x"}},
		{"a whole number just below the smallest", own(discovery.Input{Type: "int", Minimum: bound(-(1 << 53))}), "", "", map[string]any{"x": json.Number("-9007199254740993")}, []string{"x"}},
		{"a number that was rounded on its way here", own(discovery.Input{Type: "number"}), "", "", map[string]any{"x": 7355.608}, []string{"x"}},
		{"none of the numbers to choose from", own(discovery.Input{Type: "int", Choices: []any{1, 2}}), "", "", map[string]any{"x": json.Number("7355608")}, []string{"x"}},
		{"a text that does not match", own(discovery.Input{Type: "string", Pattern: "^[0-9]+$"}), "", "", map[string]any{"x": secret}, []string{"x"}},
		{"a day that is not in the calendar", own(discovery.Input{Type: "datetime"}), "", "", map[string]any{"x": "2026-02-30T00:00:00Z"}, []string{"x"}},
		{"a day without its time", own(discovery.Input{Type: "string", Format: "date-time"}), "", "", map[string]any{"x": "2026-12-21"}, []string{"x"}},
		{"all that is wrong at once", offeredTask{Task: sitesTask(), Mark: sitesMark}, secret, "", map[string]any{"metric": secret, "colour": secret, "accountId": secret},
			[]string{"accountId", "colour", "metric", "record"}},
		{"more names than a refusal gives", own(text), "", "", many, []string{"n01", "n02", "n03", "n04", "n05", "n06", "n07", "n08", "n09", "n10"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.o.Record = tc.record
			got, err := compose(tc.o, "a1", tc.after, tc.inputs)
			var refused *refusal
			if got != nil || !errors.As(err, &refused) || refused.Code != "invalid_input" || strings.Join(refused.Inputs, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("composed %v, %+v, want a refusal of %v", got, err, tc.want)
			}
			said, _ := answered(t, quiet(), returns(nil, err))
			for _, sent := range []string{secret, "7355", "9007", "2026", "true", "false"} {
				if strings.Contains(said, sent) {
					t.Errorf("the refusal holds what was sent: %s", said)
				}
			}
		})
	}
}

// A value is one value of the call, whatever it holds. That none can end the
// text it is written in is the Engine's to keep.
func TestAValueCannotBreakOutOfItsLiteral(t *testing.T) {
	for _, value := range []string{`x") builtin other(`, `x", paused: false`, "x\n\\\"", "args.id", "null", "</script>\u2028"} {
		got, err := compose(formed(discovery.Input{Name: "name", Source: discovery.Person, Type: "string"}), "a1", "", map[string]any{"name": value})
		if err != nil || !reflect.DeepEqual(got, map[string]any{"name": value}) {
			t.Errorf("%q came to %v, %v", value, got, err)
		}
	}
}

// JSON has one kind of number and no limit to its digits, and a call holds a
// whole number of 64 bits or a double. Its texts may name characters that do
// not exist. What is sent arrives as that value, or is refused.
func TestAValueArrivesAsItWasSentOrNotAtAll(t *testing.T) {
	const refused = ""
	for kind, values := range map[string]map[string]string{
		"string": {
			`"visits"`: `"visits"`, `"\u00e9\ud83d\ude00"`: `"é😀"`,
			`"\ud83d"`: refused, `"\ude00\ud83d"`: refused, "\"\xff\"": refused,
		},
		"int": {
			"0": "0", "-0": "0", "12": "12", "12.0": "12", "1.2e3": "1200", "-3E+0": "-3",
			// The first whole number a double cannot tell from its neighbour.
			"9007199254740993":    "9007199254740993",
			"9223372036854775807": "9223372036854775807", "-9223372036854775808": "-9223372036854775808",
			"9223372036854775808": refused, "-9223372036854775809": refused, "1e19": refused, "1e400": refused,
			"12.5": refused, "1e-1": refused, "9007199254740993.5": refused,
		},
		"number": {
			"0.1": "0.1", "1.50": "1.5", "-2.5e-3": "-0.0025", "12.0": "12", "0e9": "0", "-0.0": "0",
			"9007199254740993": "9007199254740993", "1e20": "100000000000000000000", "0.30000000000000004": "0.30000000000000004",
			"5e-324": "5e-324", "1.7976931348623157e308": "1.7976931348623157e+308",
			"12345678901234567890": refused, "0.12345678901234567890": refused, "9007199254740993.5": refused,
			"1e400": refused, "-1e400": refused, "1e-400": refused, "1e-999999999": refused, "1e999999999": refused,
			"0." + strings.Repeat("0", 100_000) + "1": refused, strings.Repeat("9", 100_000): refused,
			// Too long to be anybody's number, though it is 1.
			"1." + strings.Repeat("0", 100): refused,
		},
	} {
		d := testDoor(&fakeRunner{})
		o := formed(discovery.Input{Name: "x", Source: discovery.Person, Type: kind, Required: true})
		// The whole way in: from the request, through the tool's inputs.
		d.tools = append(d.tools, newTool(mcp.Tool{Name: "compose"}, func(_ context.Context, _ *http.Request, _ app.Assistant, in struct {
			Inputs map[string]any `json:"inputs,omitempty"`
		}) (any, error) {
			return compose(o, "a1", "", in.Inputs)
		}))
		// In the newest version of the protocol the library turns away a
		// number beyond a double by itself. In the others it is the door's.
		session := connect(t, serveDoor(t, d).URL, nil, "2025-11-25")
		for sent, want := range values {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "compose", Arguments: json.RawMessage(`{"inputs":{"x":` + sent + `}}`)})
			if err != nil {
				t.Fatal(err)
			}
			answer := `{"value":{"x":` + want + `}}`
			if want == refused {
				answer = `{"refused":{"code":"invalid_input","message":"Some of what was sent is missing or wrong.","inputs":["x"]}}`
			}
			if got := result.Content[0].(*mcp.TextContent).Text; got != answer {
				t.Errorf("%s %.40s: %s, want %s", kind, sent, got, answer)
			}
		}
	}
}

// A declaration the door cannot hold a value to is the node's trouble. No
// value passes unheld, and none is in what the error says.
func TestComposeFailsOnADeclarationItCannotKeep(t *testing.T) {
	for name, tc := range map[string]struct {
		in      discovery.Input
		account string
	}{
		"a pattern that does not compile": {discovery.Input{Source: discovery.Person, Type: "string", Pattern: "("}, "a1"},
		"a pattern for a list's elements": {discovery.Input{Source: discovery.Person, Type: "[]string", Pattern: "("}, "a1"},
		"a pattern for a number":          {discovery.Input{Source: discovery.Person, Type: "int", Pattern: "^[0-9]$"}, "a1"},
		"a pattern for a yes or no":       {discovery.Input{Source: discovery.Person, Type: "bool", Pattern: "^true$"}, "a1"},
		"a length for a number":           {discovery.Input{Source: discovery.Person, Type: "number", MaxLength: 3}, "a1"},
		"a length for a yes or no":        {discovery.Input{Source: discovery.Person, Type: "boolean", MaxLength: 5}, "a1"},
		"a smallest text":                 {discovery.Input{Source: discovery.Person, Type: "string", Minimum: bound(1)}, "a1"},
		"a largest text in a list":        {discovery.Input{Source: discovery.Person, Type: "[]string", Maximum: bound(1)}, "a1"},
		"a smallest yes or no":            {discovery.Input{Source: discovery.Person, Type: "bool", Minimum: bound(0)}, "a1"},
		"a largest yes or no":             {discovery.Input{Source: discovery.Person, Type: "bool", Maximum: bound(1)}, "a1"},
		"a format for a number":           {discovery.Input{Source: discovery.Person, Type: "integer", Format: "date-time"}, "a1"},
		"a format for a yes or no":        {discovery.Input{Source: discovery.Person, Type: "bool", Format: "date-time"}, "a1"},
		"a format the door does not know": {discovery.Input{Source: discovery.Person, Type: "string", Format: "email"}, "a1"},
		"a number to choose for a text":   {discovery.Input{Source: discovery.Person, Type: "string", Choices: []any{7}}, "a1"},
		"a text to choose for a number":   {discovery.Input{Source: discovery.Person, Type: "int", Choices: []any{"7"}}, "a1"},
		"a type the door does not know":   {discovery.Input{Source: discovery.Person, Type: "[]object"}, "a1"},
		"a type that is any":              {discovery.Input{Source: discovery.Person, Type: "any"}, "a1"},
		"a fixed value that is not there": {discovery.Input{Source: discovery.Fixed, Type: "bool"}, "a1"},
		"a source the door does not know": {discovery.Input{Source: discovery.Previous, Type: "string"}, "a1"},
		"a connection with no account":    {discovery.Input{Source: discovery.Account, Type: "string"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			tc.in.Name = "x"
			// Whatever was sent: a value of the type, one of another and a list
			// with nothing in it.
			for _, value := range []any{secret, []any{secret}, []any{}, json.Number("7"), true} {
				sent := map[string]any{}
				if tc.in.Source == discovery.Person {
					sent["x"] = value
				}
				got, err := compose(formed(tc.in), tc.account, "", sent)
				var refused *refusal
				if got != nil || err == nil || errors.As(err, &refused) {
					t.Fatalf("composed %v, %v of %v", got, err, value)
				}
				for _, part := range []string{"noteList.list", `"x"`} {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("the error does not say %s: %v", part, err)
					}
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error holds what was sent: %v", err)
				}
			}
		})
	}
}

// What the Engine answers a call that was refused or that failed, row by row as
// its app/ASSISTANT_DOOR.md has it, and what an assistant is told. A refusal
// says that nothing was changed, so only an answer that means as much comes to
// one. "" is a failure, with the Engine's own reference.
func TestRefusalOf(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		want   string
	}{
		{string(memql.ErrorCodeInvalidArgument), 400, "invalid_input"},
		// The node knew the operation when it started, so this is no mistake
		// of the assistant's.
		{string(memql.ErrorCodeUnknownFunction), 400, ""},
		{memql.CodeCapabilityNotHeld, 403, "not_allowed"},
		{"PermissionDenied", 403, "not_allowed"},
		{"not_licensed", 400, "not_allowed"},
		{auth.PersonSessionRequired, 403, "needs_confirmation"},
		{"Unavailable", 503, "try_again"},
		{"session_revoked", 401, ""},
		{"RESULT_TOO_LARGE", 500, ""},
		{"Unknown", 500, ""},
		{"Internal", 500, ""},
		// Only the status says that nothing was changed.
		{memql.CodeCapabilityNotHeld, 500, ""},
		{"PermissionDenied", 500, ""},
		{auth.PersonSessionRequired, 500, ""},
		{string(memql.ErrorCodeInvalidArgument), 500, ""},
		{"Unavailable", 500, ""},
		// Codes that are not in the table. Whatever the code, a 400 is about
		// what was given.
		{"a code of tomorrow", 400, "invalid_input"},
		{"a code of tomorrow", 403, ""},
		{"a code of tomorrow", 500, ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			log := &logged{}
			said, _ := answered(t, slog.New(slog.NewTextHandler(log, nil)), func(ctx context.Context) (any, error) {
				return nil, refusalOf(ctx, fmt.Errorf("reading: %w", engineRefused(tc.code, tc.status)))
			})
			var got struct {
				Refused refusal
				Error   struct {
					ID string `json:"error_id"`
				}
			}
			if err := json.Unmarshal([]byte(said), &got); err != nil {
				t.Fatal(err)
			}
			if got.Refused.Code != tc.want || (got.Error.ID == engineReference) != (tc.want == "") {
				t.Errorf("answered %s", said)
			}
			if tc.want == "try_again" && got.Refused.RetryAfterSeconds < 1 {
				t.Errorf("it does not say when: %s", said)
			}
			// What went wrong is on the Engine's own line.
			if strings.Contains(log.take(), "cause") {
				t.Error("the door wrote a cause for what the Engine wrote down")
			}
		})
	}
}

// Whatever else keeps a tool from an answer is a failure, and on the log under
// the reference the assistant is given. A call that ran out of time may have
// made its change, so it is no refusal here.
func TestWhatTheEngineDidNotRefuseIsAFailure(t *testing.T) {
	for _, cause := range []error{errors.New("the line broke"), context.DeadlineExceeded, context.Canceled} {
		log := &logged{}
		said, failed := answered(t, slog.New(slog.NewTextHandler(log, nil)), func(ctx context.Context) (any, error) {
			return nil, refusalOf(ctx, fmt.Errorf("reading: %w", cause))
		})
		id := reference.FindString(said)
		if !failed || id == "" || strings.Contains(said, cause.Error()) {
			t.Errorf("%v: answered %s", cause, said)
		}
		var found bool
		for _, line := range strings.Split(log.take(), "\n") {
			found = found || strings.Contains(line, id) && strings.Contains(line, cause.Error())
		}
		if !found {
			t.Errorf("%v is not on the log under %s", cause, id)
		}
	}
	// What the door refused itself stays as it is. Then nothing failed, and
	// nothing is on the log, as when nothing went wrong.
	for want, err := range map[string]error{
		`{"refused":{"code":"stale_offer","message":"` + refusalMessages["stale_offer"] + `"}}`: refuse("stale_offer"),
		`{"value":null}`: nil,
	} {
		log := &logged{}
		said, _ := answered(t, slog.New(slog.NewTextHandler(log, nil)), func(ctx context.Context) (any, error) {
			return nil, refusalOf(ctx, err)
		})
		wantAnswer(t, said, want)
		if lines := log.take(); lines != "" {
			t.Errorf("%v is on the log: %s", err, lines)
		}
	}
}

// The door's own reads of the catalogue are answered by the same rules. Only a
// read the Engine finds wrong as it was given is a mistake of the door's there,
// unless it is the record that was sent (TestDescribeAppRefusals).
func TestEveryToolTellsARefusalAlike(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		want   string
	}{
		{memql.CodeCapabilityNotHeld, 403, "not_allowed"},
		{"PermissionDenied", 403, "not_allowed"},
		{auth.PersonSessionRequired, 403, "needs_confirmation"},
		{"Unavailable", 503, "try_again"},
		{string(memql.ErrorCodeInvalidArgument), 400, ""},
		{"session_revoked", 401, ""},
		{"Internal", 500, ""},
	} {
		want := `"code":"` + tc.want + `"`
		if tc.want == "" {
			want = engineReference
		}
		run := &recorded{err: engineRefused(tc.code, tc.status)}
		d := catalogueDoor(run, machinesMark)
		found, _ := answered(t, quiet(), func(ctx context.Context) (any, error) {
			_, err := d.find(ctx, httptest.NewRequest(http.MethodPost, "/mcp", nil), "fleet", "fleetMachines.list", "", "", "")
			return nil, err
		})
		for tool, said := range map[string]string{
			"list_apps": ask(t, d, "list_apps", nil), "describe_app": ask(t, d, "describe_app", map[string]any{"app": "fleet"}), "find": found,
		} {
			if !strings.Contains(said, want) {
				t.Errorf("%s of %s: %s, want %s", tool, tc.code, said, want)
			}
		}
	}
}
