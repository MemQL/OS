package work

// recorder.go -- writing the record. A step is written before its action runs
// and closed after it. In a conversation, the steps of one request share one
// goal and run; each press on a page is a goal of its own.
//
// Every row is read and written as the instance and never as the person, so an
// action is on record whether or not its person may change anything in the
// account, or is still in it when the action ends. The instance sees
// everybody's rows, and the checks here decide whose a row is.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
)

// Origin says who asked for a step and how. Person, Account and Client come
// from the person's verified session; Goal and Run come from the caller and
// are only ever a wish to carry on with them.
type Origin struct {
	Person, Account string // who the work is for, from the verified session
	Client          string // the assistant's label, from the verified session
	Surface         string // "chat" or "page"
	Statement       string // what was asked for, as the agent provider passed it on, at most 2,000 characters
	Goal, Run       string // ids to carry on with, or ""
}

// Step is the action about to run. Record is the id of the record it is about,
// or "".
type Step struct{ App, Task, Record string }

// Ticket names what Begin wrote, for End, and for a conversation to carry on
// with. End takes only a ticket Begin gave.
type Ticket struct {
	Goal, Run, Step string
	Page            bool
	person          string // whose work it is
}

// IdleAfter is how long a conversation's run stays open with no step ending in
// it. It counts from the last step's end, and from the run's opening until a
// first step has ended.
const IdleAfter = 30 * time.Minute

const (
	statementLimit = 2000
	recordLimit    = 200
)

// instanceActor names the recorder's reads and writes.
const instanceActor = "system:app:work"

const (
	surfaceChat = "chat"
	surfacePage = "page"
)

// Recorder writes the record and answers the reads of it. It is the Work app's
// plug-in, one to a node.
type Recorder struct {
	engine *memql.MemQLEngine // decides who may read
	rows   rows
	now    func() time.Time
}

func newRecorder(e *memql.MemQLEngine, r rows) *Recorder {
	return &Recorder{engine: e, rows: r, now: time.Now}
}

// IntegrationName names the plug-in.
func (*Recorder) IntegrationName() string { return pluginName }

// Begin writes the step, with status "running", before anything runs. A page's
// step opens a goal and run of its own. A conversation's carries on with the
// goal and run it names when both are the person's, in this account, from this
// client and from a conversation, the run is running and not idle, and the
// request is the goal's own; otherwise it opens new ones, and the ticket's ids
// say which it was. Naming ids that cannot be joined is never an error, and
// answers the same as naming ids that do not exist.
//
// An error means that the action must not run. New rows are written step, run,
// goal, so a failure part way can leave a step behind, or a step and its run,
// and never a goal. A list starts from the goals, so none shows what was left.
func (r *Recorder) Begin(ctx context.Context, o Origin, s Step) (Ticket, error) {
	o.Person, o.Account = memql.BareShortId(o.Person), memql.BareShortId(o.Account)
	switch {
	case o.Person == "" || o.Account == "" || o.Client == "":
		return Ticket{}, errors.New("work: a step needs a person, an account and a client")
	case o.Surface != surfaceChat && o.Surface != surfacePage:
		return Ticket{}, errors.New("work: the surface is chat or page")
	case s.App == "" || s.Task == "":
		return Ticket{}, errors.New("work: a step names its app and task")
	case utf8.RuneCountInString(s.Record) > recordLimit || strings.ContainsFunc(s.Record, notOfAnID):
		return Ticket{}, fmt.Errorf("work: a step's record is an id of at most %d characters, with no spaces", recordLimit)
	case strings.TrimSpace(o.Statement) == "":
		return Ticket{}, errors.New("work: a step needs the request it serves")
	case utf8.RuneCountInString(o.Statement) > statementLimit:
		return Ticket{}, fmt.Errorf("work: the request is longer than %d characters", statementLimit)
	}
	goal, run := rowID(goalConcept, o.Goal), rowID(runConcept, o.Run)
	if o.Surface == surfaceChat && goal != "" && run != "" {
		ticket, joined, err := r.join(ctx, o, s, goal, run)
		if err != nil || joined {
			return ticket, err
		}
	}

	ticket := Ticket{Goal: rand.Text(), Run: rand.Text(), Page: o.Surface == surfacePage, person: o.Person}
	step, err := r.step(ctx, o, s, ticket.Run, 1)
	if err != nil {
		return Ticket{}, err
	}
	ticket.Step = step
	at := r.stamp()
	err = r.write(ctx, "workRunStart", map[string]any{"runId": ticket.Run, "goalId": ticket.Goal,
		"ownerUserId": o.Person, "accountId": o.Account, "startedAt": at})
	if err != nil {
		return Ticket{}, err
	}
	err = r.write(ctx, "workGoalOpen", map[string]any{"goalId": ticket.Goal, "ownerUserId": o.Person, "accountId": o.Account,
		"statement": o.Statement, "client": o.Client, "surface": o.Surface, "startedAt": at})
	if err != nil {
		return Ticket{}, err
	}
	return ticket, nil
}

// join writes the step into the run named, when the caller may carry on with
// it. joined is false, with no error, when they may not.
func (r *Recorder) join(ctx context.Context, o Origin, s Step, goalID, runID string) (Ticket, bool, error) {
	// The number of a step follows the highest of its run, so reading the one
	// and writing the other is one section on every node.
	hold, err := r.rows.lock(ctx, gateKey(o.Person, runID))
	if err != nil {
		return Ticket{}, false, fmt.Errorf("work: %w", err)
	}
	defer hold.Release()

	goal, err := r.one(ctx, "workRecorderGoal", map[string]any{"goalId": goalID})
	if err != nil {
		return Ticket{}, false, err
	}
	run, err := r.one(ctx, "workRecorderRun", map[string]any{"runId": runID})
	if err != nil {
		return Ticket{}, false, err
	}
	if !theirs(goal, o) || !theirs(run, o) ||
		text(goal, "client") != o.Client || text(goal, "surface") != surfaceChat ||
		!sameWords(text(goal, "statement"), o.Statement) ||
		!same(text(run, "goalId"), goalID) || !r.open(run) {
		return Ticket{}, false, nil
	}

	last, err := r.one(ctx, "workRecorderLastStep", map[string]any{"runId": runID})
	if err != nil {
		return Ticket{}, false, err
	}
	// The number read holds only while the gate does.
	if err := hold.Verify(ctx); err != nil {
		return Ticket{}, false, fmt.Errorf("work: %w", err)
	}
	step, err := r.step(ctx, o, s, runID, number(last, "seq")+1)
	if err != nil {
		return Ticket{}, false, err
	}
	return Ticket{Goal: goalID, Run: runID, Step: step, person: o.Person}, true, nil
}

// open says whether a run still goes on: nothing closed it, and it is not idle.
func (r *Recorder) open(run map[string]any) bool {
	return text(run, "status") == "running" && r.now().Sub(moment(run, "heartbeatAt")) < IdleAfter
}

// step writes one running step and returns its id.
func (r *Recorder) step(ctx context.Context, o Origin, s Step, runID string, seq int) (string, error) {
	id := rand.Text()
	args := map[string]any{"stepId": id, "runId": runID, "ownerUserId": o.Person, "accountId": o.Account, "seq": seq,
		"app": s.App, "task": s.Task, "startedAt": r.stamp()}
	if s.Record != "" {
		args["recordId"] = s.Record
	}
	if err := r.write(ctx, "workStepBegin", args); err != nil {
		return "", err
	}
	return id, nil
}

// End closes the step. status is "done", "failed" (with errorRef) or "refused"
// (with the refusal's code). It moves the run's heartbeat, and for a page
// closes the run and the goal. Ending an ended step the same way again does not
// write the step, and does whatever of the rest is left, so a call that failed
// part way is finished by making it again; ending it another way is refused,
// and changes nothing. That holds for two calls at the same moment too: the
// first to write the step stands. A ticket whose step, run and goal do not
// belong together is refused as well.
//
// The action has happened by now, so the context must outlive the request that
// asked for it: one cancelled with the request would leave the step running.
func (r *Recorder) End(ctx context.Context, t Ticket, status, refusal, errorRef string) error {
	if status != "done" && status != "failed" && status != "refused" {
		return fmt.Errorf("work: a step ends done, failed or refused, not %q", status)
	}
	stepID, runID, goalID := rowID(stepConcept, t.Step), rowID(runConcept, t.Run), rowID(goalConcept, t.Goal)
	if t.person == "" || stepID == "" || runID == "" || goalID == "" {
		return errors.New("work: the ticket is not one that Begin gave")
	}
	if status != "refused" {
		refusal = ""
	}
	if status != "failed" {
		errorRef = ""
	}
	step, err := r.one(ctx, "workRecorderStep", map[string]any{"stepId": stepID})
	if err != nil {
		return err
	}
	if !same(text(step, "ownerUserId"), t.person) || !same(text(step, "runId"), runID) {
		return errors.New("work: the ticket names no step of its run")
	}
	run, err := r.one(ctx, "workRecorderRun", map[string]any{"runId": runID})
	if err != nil {
		return err
	}
	if !same(text(run, "goalId"), goalID) {
		return errors.New("work: the ticket names a goal that is not its run's")
	}
	at := r.stamp()
	args := map[string]any{"stepId": stepID, "status": status, "finishedAt": at}
	if refusal != "" {
		args["refusal"] = refusal
	}
	if errorRef != "" {
		args["errorRef"] = errorRef
	}
	err = r.over(ctx, "workRecorderStep", map[string]any{"stepId": stepID}, step, func(step map[string]any) error {
		switch ended := text(step, "status"); {
		case ended == "running":
			return r.writeOver(ctx, "workStepEnd", args, stepConcept, step)
		case ended == status && text(step, "refusal") == refusal && text(step, "errorRef") == errorRef:
			at = text(step, "finishedAt")
			return nil
		default:
			return fmt.Errorf("work: the step has already ended %s", ended)
		}
	})
	if err != nil {
		return err
	}

	if err := r.beat(ctx, runID, run, at); err != nil {
		return err
	}
	if !t.Page {
		return nil
	}
	ran := "failed"
	if status == "done" {
		ran = "succeeded"
	}
	if err := r.write(ctx, "workRunClose", map[string]any{"runId": runID, "status": ran}); err != nil {
		return err
	}
	return r.write(ctx, "workGoalClose", map[string]any{"goalId": goalID})
}

// beat moves a run's heartbeat to the time a step of it ended, and never back.
// Steps of one run can end at the same moment on several nodes, so a write
// stands only over the version of the run that was read. Whoever comes second
// reads the run again, and writes only if its own step is still the later one.
func (r *Recorder) beat(ctx context.Context, runID string, run map[string]any, at string) error {
	ended, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return fmt.Errorf("work: the ended step has no time: %w", err)
	}
	return r.over(ctx, "workRecorderRun", map[string]any{"runId": runID}, run, func(run map[string]any) error {
		if !moment(run, "heartbeatAt").Before(ended) {
			return nil
		}
		return r.writeOver(ctx, "workRunTouch", map[string]any{"runId": runID, "heartbeatAt": at}, runConcept, run)
	})
}

// over makes a change to a row by what was read of it. When another write came
// first it reads the row again by its query, and change decides again by what
// is there now.
func (r *Recorder) over(ctx context.Context, query string, args, row map[string]any, change func(row map[string]any) error) error {
	for {
		lost := change(row)
		if !memql.IsRowVersionChanged(lost) {
			return lost
		}
		now, err := r.one(ctx, query, args)
		if err != nil {
			return err
		}
		// Each turn lost is a step ended by another call, so the turns run out. A
		// refusal of the version just read is a fault, and no turn.
		if version(now).Equal(version(row)) {
			return lost
		}
		row = now
	}
}

// stamp is the time as a row keeps it: in UTC with every digit, because a list
// is sorted by its text.
func (r *Recorder) stamp() string { return r.now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00") }

func (r *Recorder) write(ctx context.Context, mutation string, args map[string]any) error {
	if err := r.rows.write(ctx, mutation, args); err != nil {
		return fmt.Errorf("work: %s: %w", mutation, err)
	}
	return nil
}

// writeOver is write for a row that must still be as it was read.
func (r *Recorder) writeOver(ctx context.Context, mutation string, args map[string]any, concept string, read map[string]any) error {
	if err := r.rows.writeOver(ctx, mutation, args, concept, text(read, "id"), version(read)); err != nil {
		return fmt.Errorf("work: %s: %w", mutation, err)
	}
	return nil
}

// one reads at most one row: nil when there is none. A read that fails is an
// error, never an absent row.
func (r *Recorder) one(ctx context.Context, query string, args map[string]any) (map[string]any, error) {
	found, _, err := r.rows.read(ctx, query, args, "")
	if err != nil {
		return nil, fmt.Errorf("work: %s: %w", query, err)
	}
	if len(found) == 0 {
		return nil, nil
	}
	return found[0], nil
}

// gateKey names a run's gate. It carries the person, so naming another
// person's run never waits on theirs.
func gateKey(person, runID string) string { return "work-run:" + person + "/" + runID }

var idShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// rowID is the bare id of a row of the concept, or "" for text that is not
// one.
func rowID(concept, id string) string {
	id = strings.TrimPrefix(id, concept+":")
	if !idShape.MatchString(id) {
		return ""
	}
	return id
}

func notOfAnID(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

// theirs says whether a row is the person's in the account of the call.
func theirs(row map[string]any, o Origin) bool {
	return same(text(row, "ownerUserId"), o.Person) && same(text(row, "accountId"), o.Account)
}

func same(a, b string) bool { return a != "" && memql.BareShortId(a) == memql.BareShortId(b) }

// sameWords says whether two requests are one: the same words, whatever their
// spacing. A goal keeps the words of one request, and no step keeps any.
func sameWords(a, b string) bool { return slices.Equal(strings.Fields(a), strings.Fields(b)) }

func text(row map[string]any, key string) string { v, _ := row[key].(string); return v }

// moment is a time a row holds, or the zero time.
func moment(row map[string]any, key string) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, text(row, key))
	return at
}

// version is when this version of a row was written.
func version(row map[string]any) time.Time { v, _ := row["createdAt"].(time.Time); return v }

func number(row map[string]any, key string) int {
	switch v := row[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// rows is how the app reads and writes its rows on the engine.
type rows interface {
	// read runs one of the app's queries as the instance and answers its first
	// page, or the one that follows after. Each row has its fields, its bare id,
	// and as createdAt the version it is. next marks the page after this one: a
	// full page of a list has it, whether or not a row follows.
	read(ctx context.Context, query string, args map[string]any, after string) (page []map[string]any, next string, err error)
	// name is what a person is called, also when they have been switched off, or
	// "" when the instance has no name for them.
	name(ctx context.Context, person string) (string, error)
	// write runs one of the app's mutations as the instance.
	write(ctx context.Context, mutation string, args map[string]any) error
	// writeOver is write for a row that must still be the version that was read.
	// Over another it is memql.ErrRowVersionChanged, and nothing is written.
	writeOver(ctx context.Context, mutation string, args map[string]any, concept, id string, version time.Time) error
	// lock holds a key across every node until released.
	lock(ctx context.Context, key string) (gate, error)
}

// gate is a held key, which can say whether it is still held.
type gate interface {
	Verify(context.Context) error
	Release()
}

type engineRows struct {
	engine memql.QueryRunner
	db     func() *sql.DB
}

// asInstance is the context of the recorder's own reads and writes.
func asInstance(ctx context.Context) (context.Context, error) {
	instance, err := memql.ContextAsInstance(ctx, instanceActor)
	if err != nil {
		return nil, err
	}
	return auth.ContextWithInternalOrigin(instance), nil
}

func (e engineRows) read(ctx context.Context, query string, args map[string]any, after string) ([]map[string]any, string, error) {
	result, err := e.ask(memql.ContextWithRootsOnlyRead(ctx), query, args, after)
	if err != nil {
		return nil, "", err
	}
	if result.Bundle == nil {
		return nil, "", errors.New("the read returned no rows of its own")
	}
	// A query with no shape answers each row whole. No field of a payload may be
	// called id or createdAt.
	var found []map[string]any
	for _, row := range result.Bundle.GetNodes() {
		fields := row.GetPayload().AsMap()
		fields["id"], fields["createdAt"] = memql.BareShortId(row.GetId()), row.GetCreatedAt().AsTime()
		found = append(found, fields)
	}
	meta := result.GetMeta()
	if meta == nil {
		return found, "", nil
	}
	// A run's last step is asked for alone. Of any other full page the rest has
	// to be within reach, or the answer is cut short.
	if meta.HasMore && meta.Cursor == "" && len(found) > 1 {
		return nil, "", errors.New("the read left rows out, with no marker to ask for them by")
	}
	return found, meta.Cursor, nil
}

// name asks the one query that also answers people who have been switched off:
// the engine's narrow read of a name leaves them out. This one answers all that
// is known of a person, and nothing but the name may leave here.
func (e engineRows) name(ctx context.Context, person string) (string, error) {
	result, err := e.ask(ctx, "searchUsers", map[string]any{"memberIds": []string{person}}, "")
	if err != nil {
		return "", err
	}
	for _, row := range memql.MaterializeRows(result.OutputPayload()) {
		if same(text(row, "id"), person) {
			return text(row, "displayName"), nil
		}
	}
	return "", nil
}

// ask runs a query fresh, as the instance. A read that failed inside it is an
// error, and never an answer with less in it.
func (e engineRows) ask(ctx context.Context, query string, args map[string]any, after string) (*memql.ExecuteResult, error) {
	call, err := parser.RenderCall("query "+query, args)
	if err != nil {
		return nil, err
	}
	instance, err := asInstance(ctx)
	if err != nil {
		return nil, err
	}
	reading, failures := auth.ContextWithReadFailures(instance)
	// The marker of a page the caller asked for is not this query's.
	result, err := e.engine.Execute(memql.ContextWithCursor(memql.ContextWithFreshRead(reading), after), call)
	if err != nil {
		return nil, err
	}
	if err := failures.Err(); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("the read returned no result")
	}
	return result, nil
}

func (e engineRows) write(ctx context.Context, mutation string, args map[string]any) error {
	call, err := parser.RenderCall("mutation "+mutation, args)
	if err != nil {
		return err
	}
	instance, err := asInstance(ctx)
	if err != nil {
		return err
	}
	_, err = e.engine.Execute(instance, call)
	return err
}

func (e engineRows) writeOver(ctx context.Context, mutation string, args map[string]any, concept, id string, version time.Time) error {
	return e.write(memql.ContextWithRowVersionFence(ctx, concept, id, version), mutation, args)
}

func (e engineRows) lock(ctx context.Context, key string) (gate, error) {
	hold, err := memql.AcquireGateHold(ctx, e.db(), 0, key)
	if err != nil {
		return nil, err
	}
	return hold, nil
}
