package work

// reads.go -- the record, read by people: their own goals and one of them with
// its runs and steps, by themselves or through their assistant, and everybody's
// goals in an account, by its owner, or where places decide what was done and
// for whom, by the Owner and the Manager.
//
// The rows are read as the instance, which sees everybody's. So who is asking,
// and in which account, is settled before anything is read, and every row that
// comes back is checked again for whose it is.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// errNotThere is the one answer for every goal a person may not read: another
// person's, their own of another account, one that never was, and text that is
// no id.
var errNotThere = fmt.Errorf("%w: there is no such work of yours in this account", memql.ErrInvalidArgument)

// goalSummary is a goal in a list.
type goalSummary struct {
	ID             string `json:"id"`
	Person         string `json:"person,omitempty"` // whose it is, in the list of an account
	Statement      string `json:"statement"`
	Client         string `json:"client"`
	Surface        string `json:"surface"`
	State          string `json:"state"`
	StartedAt      string `json:"startedAt"`
	LastActivityAt string `json:"lastActivityAt"`
	Steps          int    `json:"steps"`
}

type goalPage struct {
	Records []goalSummary `json:"records"`
	Next    string        `json:"next,omitempty"`
}

// doneSummary is somebody's goal as the Owner and the Manager see it where places decide: whose
// it is, when, and which actions with how each ended. It has none of the words that it was asked
// for in, nor which record an action was about.
type doneSummary struct {
	ID             string          `json:"id"`
	Person         string          `json:"person"`
	Client         string          `json:"client"`
	Surface        string          `json:"surface"`
	State          string          `json:"state"`
	StartedAt      string          `json:"startedAt"`
	LastActivityAt string          `json:"lastActivityAt"`
	Steps          int             `json:"steps"`
	Actions        []actionSummary `json:"actions"`
}

// actionSummary is a step without its record. What does not apply to it is "".
type actionSummary struct {
	App        string `json:"app"`
	Task       string `json:"task"`
	Status     string `json:"status"`
	Refusal    string `json:"refusal"`
	ErrorRef   string `json:"errorRef"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

type donePage struct {
	Records []doneSummary `json:"records"`
	Next    string        `json:"next,omitempty"`
}

// goalDetail is one goal, whole.
type goalDetail struct {
	ID        string      `json:"id"`
	Statement string      `json:"statement"`
	Client    string      `json:"client"`
	Surface   string      `json:"surface"`
	State     string      `json:"state"`
	StartedAt string      `json:"startedAt"`
	Runs      []runDetail `json:"runs"`
}

type runDetail struct {
	ID             string       `json:"id"`
	State          string       `json:"state"`
	StartedAt      string       `json:"startedAt"`
	LastActivityAt string       `json:"lastActivityAt"`
	Steps          []stepDetail `json:"steps"`
}

// stepDetail is a step. What does not apply to it is "".
type stepDetail struct {
	Seq        int    `json:"seq"`
	App        string `json:"app"`
	Task       string `json:"task"`
	RecordID   string `json:"recordId"`
	Status     string `json:"status"`
	Refusal    string `json:"refusal"`
	ErrorRef   string `json:"errorRef"`
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
}

// Capabilities are the reads. What writes the record is called from Go alone.
func (r *Recorder) Capabilities() []memql.IntegrationCapability {
	read := func(method string, answer func(context.Context, map[string]any) (any, error)) memql.IntegrationCapability {
		return memql.IntegrationCapability{Name: method, Handler: func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
			data, err := answer(ctx, args)
			if err != nil {
				return nil, err
			}
			payload, err := json.Marshal(data)
			if err != nil {
				return nil, err
			}
			now := r.now()
			return []memorynodes.MemoryNode{{ID: pluginName + "@" + strconv.FormatInt(now.UnixNano(), 36), Concept: pluginName,
				Type: memorynodes.NodeTypeObject, Payload: payload, CreatedAt: now}}, nil
		}}
	}
	return []memql.IntegrationCapability{read("mine", r.mine), read("one", r.whole), read("account", r.account)}
}

// mine lists the person's own goals in the account of their session.
func (r *Recorder) mine(ctx context.Context, args map[string]any) (any, error) {
	person, err := discovery.Admit(ctx, r.engine, pluginName, "mine")
	if err != nil {
		return nil, err
	}
	ctx, who, _, err := r.reader(ctx, person)
	if err != nil {
		return nil, err
	}
	goals, next, err := r.goals(ctx, "workGoalsOfPerson", map[string]any{"ownerUserId": who.Person, "accountId": who.Account}, args["after"])
	if err != nil {
		return nil, err
	}
	return r.page(ctx, slices.DeleteFunc(goals, func(goal map[string]any) bool { return !theirs(goal, who) }), next)
}

// whole answers one goal of the person's with its runs and their steps.
func (r *Recorder) whole(ctx context.Context, args map[string]any) (any, error) {
	person, err := discovery.Admit(ctx, r.engine, pluginName, "one")
	if err != nil {
		return nil, err
	}
	ctx, who, _, err := r.reader(ctx, person)
	if err != nil {
		return nil, err
	}
	id, _ := args["id"].(string)
	goal, err := r.goal(ctx, who, id)
	if err != nil {
		return nil, err
	}
	if goal == nil {
		return nil, errNotThere
	}
	runs, err := r.runs(ctx, []map[string]any{goal})
	if err != nil {
		return nil, err
	}
	detail := goalDetail{ID: text(goal, "id"), Statement: text(goal, "statement"), Client: text(goal, "client"), Surface: text(goal, "surface"),
		StartedAt: text(goal, "startedAt"), Runs: []runDetail{}}
	detail.State = state(r.goesOn(runs[detail.ID]))
	for _, run := range runs[detail.ID] {
		detail.Runs = append(detail.Runs, r.runDetail(run))
	}
	return detail, nil
}

// account lists everybody's goals in the account of the session, for the
// person who owns it. Where places decide it is for the Owner and the Manager,
// and has what was done and no words. It is closed to every assistant,
// whoever it acts for.
func (r *Recorder) account(ctx context.Context, args map[string]any) (any, error) {
	person, viaAssistant, err := discovery.Caller(ctx)
	if err != nil || viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	ctx, who, role, err := r.reader(ctx, person)
	if err != nil {
		return nil, err
	}
	ctx, failures := auth.ContextHearingReadFailures(ctx)
	may := discovery.ByPlace(func() bool {
		// The two owner roles have names of their own where two people hold them.
		return role == "owner" || role == "organization-owner" || role == "instance-owner"
	}, func() bool {
		// This right is the Owner's and the Manager's, and no tick gives it.
		return r.engine.OrganizationCapable(ctx, who.Account, auth.VerbCreate, "construct")
	})
	if err := discovery.Unread(ctx, failures); err != nil {
		return nil, err
	}
	if !may {
		return nil, memql.ErrCapabilityNotHeld
	}
	goals, next, err := r.goals(ctx, "workGoalsInAccount", map[string]any{"accountId": who.Account}, args["after"])
	if err != nil {
		return nil, err
	}
	goals = slices.DeleteFunc(goals, func(goal map[string]any) bool { return !same(text(goal, "accountId"), who.Account) })
	runs, err := r.runs(ctx, goals)
	if err != nil {
		return nil, err
	}
	page := r.pageOf(goals, runs, next)
	names := map[string]string{}
	for i, goal := range goals {
		id := memql.BareShortId(text(goal, "ownerUserId"))
		if _, asked := names[id]; !asked {
			name, err := r.rows.name(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("work: the name of a person: %w", err)
			}
			if name == "" && !discovery.NeedsDataRight() {
				name = discovery.NoName
			}
			names[id] = cmp.Or(name, id)
		}
		page.Records[i].Person = names[id]
	}
	if discovery.NeedsDataRight() {
		return page, nil
	}
	return r.done(page, runs), nil
}

// done is a page of goals with their actions and without their words. A step keeps the app and the
// task as an agent provider sent them, whatever they say, so only registered ones are shown.
func (r *Recorder) done(page goalPage, runs map[string][]*goalRun) donePage {
	out := donePage{Records: []doneSummary{}, Next: page.Next}
	for _, goal := range page.Records {
		is := doneSummary{ID: goal.ID, Person: goal.Person, Client: goal.Client, Surface: goal.Surface, State: goal.State,
			StartedAt: goal.StartedAt, LastActivityAt: goal.LastActivityAt, Steps: goal.Steps, Actions: []actionSummary{}}
		for _, run := range runs[goal.ID] {
			for _, step := range r.runDetail(run).Steps {
				app, task := step.App, step.Task
				if _, _, ok := discovery.Registered(app); !ok {
					app = ""
				}
				if !discovery.RegisteredTask(app, task) {
					task = ""
				}
				is.Actions = append(is.Actions, actionSummary{App: app, Task: task, Status: step.Status, Refusal: step.Refusal,
					ErrorRef: step.ErrorRef, StartedAt: step.StartedAt, FinishedAt: step.FinishedAt})
			}
		}
		out.Records = append(out.Records, is)
	}
	return out
}

// reader is the person of a call, the account their session is in and their
// role there, while they may read Work in it. What could not be read about them is
// an error of its own, and not a refusal.
func (r *Recorder) reader(ctx context.Context, person string) (context.Context, Origin, string, error) {
	refused := func(err error) (context.Context, Origin, string, error) { return ctx, Origin{}, "", err }
	// A session in no account is in none of the person's places.
	session, _ := auth.SessionAccountFromContext(ctx)
	ctx, failures := r.engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	places, err := r.engine.PersonAccounts(ctx, person)
	if err != nil {
		return refused(err)
	}
	at := slices.IndexFunc(places, func(place memql.PersonAccount) bool { return place.AccountID == session.Account })
	may := at >= 0 && r.engine.MayAccessAccountContent(ctx, session.Account) && r.engine.OrganizationCapable(ctx, session.Account, auth.VerbRead, resource)
	if err := discovery.Unread(ctx, failures); err != nil {
		return refused(err)
	}
	if !may {
		return refused(memql.ErrCapabilityNotHeld)
	}
	return ctx, Origin{Person: memql.BareShortId(person), Account: session.Account}, places[at].Role, nil
}

// goal is one goal of the person's in that account, or nil when it is not
// there for them.
func (r *Recorder) goal(ctx context.Context, who Origin, id string) (map[string]any, error) {
	id = rowID(goalConcept, id)
	if id == "" {
		return nil, nil
	}
	goal, err := r.one(ctx, "workRecorderGoal", map[string]any{"goalId": id})
	if err != nil || !theirs(goal, who) {
		return nil, err
	}
	return goal, nil
}

// goals reads one page of a list of goals and the marker of the next one, ""
// when nothing follows.
func (r *Recorder) goals(ctx context.Context, query string, args map[string]any, after any) ([]map[string]any, string, error) {
	marker, isText := after.(string)
	if after != nil && !isText {
		return nil, "", memql.ErrInvalidArgument
	}
	goals, next, err := r.rows.read(ctx, query, args, marker)
	if errors.Is(err, memql.ErrCursorMalformed) || errors.Is(err, memql.ErrCursorSortMismatch) {
		return nil, "", fmt.Errorf("%w: no page starts there", memql.ErrInvalidArgument)
	}
	if err != nil {
		return nil, "", fmt.Errorf("work: %s: %w", query, err)
	}
	if next != "" {
		following, _, err := r.rows.read(ctx, query, args, next)
		if err != nil {
			return nil, "", fmt.Errorf("work: %s: %w", query, err)
		}
		if len(following) == 0 {
			next = ""
		}
	}
	return goals, next, nil
}

// page is these goals as a list shows them.
func (r *Recorder) page(ctx context.Context, goals []map[string]any, next string) (goalPage, error) {
	runs, err := r.runs(ctx, goals)
	if err != nil {
		return goalPage{}, err
	}
	return r.pageOf(goals, runs, next), nil
}

func (r *Recorder) pageOf(goals []map[string]any, runs map[string][]*goalRun, next string) goalPage {
	page := goalPage{Records: []goalSummary{}, Next: next}
	for _, goal := range goals {
		s := goalSummary{ID: text(goal, "id"), Statement: text(goal, "statement"), Client: text(goal, "client"), Surface: text(goal, "surface"),
			StartedAt: text(goal, "startedAt"), LastActivityAt: text(goal, "startedAt")}
		s.State = state(r.goesOn(runs[s.ID]))
		var last time.Time
		for _, run := range runs[s.ID] {
			if beat := moment(run.row, "heartbeatAt"); beat.After(last) {
				last, s.LastActivityAt = beat, text(run.row, "heartbeatAt")
			}
			s.Steps += len(run.steps)
		}
		page.Records = append(page.Records, s)
	}
	return page
}

// goalRun is a run with its steps by their numbers.
type goalRun struct {
	row   map[string]any
	steps []map[string]any
}

// state is the word for a goal or a run that can go on, or for one that is over.
// There are no others.
func state(open bool) string {
	if open {
		return "active"
	}
	return "ended"
}

// goesOn is whether any of a goal's runs is open, and so the goal itself.
func (r *Recorder) goesOn(runs []*goalRun) bool {
	return slices.ContainsFunc(runs, func(run *goalRun) bool { return r.open(run.row) })
}

// runs reads the runs at these goals, by goal and from the first on.
func (r *Recorder) runs(ctx context.Context, goals []map[string]any) (map[string][]*goalRun, error) {
	rows, err := r.under(ctx, goals, "goalId", "workRunsOfGoals", "goalIds")
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return moment(a, "startedAt").Compare(moment(b, "startedAt")) })
	steps, err := r.under(ctx, rows, "runId", "workStepsOfRuns", "runIds")
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(steps, func(a, b map[string]any) int { return cmp.Compare(number(a, "seq"), number(b, "seq")) })
	byGoal, byRun := map[string][]*goalRun{}, map[string]*goalRun{}
	for _, row := range rows {
		goal, run := memql.BareShortId(text(row, "goalId")), &goalRun{row: row}
		byGoal[goal], byRun[text(row, "id")] = append(byGoal[goal], run), run
	}
	for _, step := range steps {
		run := byRun[memql.BareShortId(text(step, "runId"))]
		run.steps = append(run.steps, step)
	}
	return byGoal, nil
}

// under reads every row whose key names one of these, page by page. A row about
// another person than the one it names, or done in another account, is left out.
func (r *Recorder) under(ctx context.Context, parents []map[string]any, key, query, list string) ([]map[string]any, error) {
	if len(parents) == 0 {
		return nil, nil
	}
	ids, byID := make([]string, len(parents)), map[string]map[string]any{}
	for i, parent := range parents {
		ids[i] = text(parent, "id")
		byID[ids[i]] = parent
	}
	var found []map[string]any
	for after := ""; ; {
		page, next, err := r.rows.read(ctx, query, map[string]any{list: ids}, after)
		if err != nil {
			return nil, fmt.Errorf("work: %s: %w", query, err)
		}
		for _, row := range page {
			parent := byID[memql.BareShortId(text(row, key))]
			if theirs(row, Origin{Person: text(parent, "ownerUserId"), Account: text(parent, "accountId")}) {
				found = append(found, row)
			}
		}
		if next == "" {
			return found, nil
		}
		if next == after {
			return nil, fmt.Errorf("work: %s: a page is followed by itself", query)
		}
		after = next
	}
}

func (r *Recorder) runDetail(run *goalRun) runDetail {
	d := runDetail{ID: text(run.row, "id"), State: state(r.open(run.row)),
		StartedAt: text(run.row, "startedAt"), LastActivityAt: text(run.row, "heartbeatAt"), Steps: []stepDetail{}}
	for _, step := range run.steps {
		d.Steps = append(d.Steps, stepDetail{Seq: number(step, "seq"), App: text(step, "app"), Task: text(step, "task"), RecordID: text(step, "recordId"),
			Status: text(step, "status"), Refusal: text(step, "refusal"), ErrorRef: text(step, "errorRef"),
			StartedAt: text(step, "startedAt"), FinishedAt: text(step, "finishedAt")})
	}
	return d
}
