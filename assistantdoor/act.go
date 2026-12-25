package assistantdoor

// act.go: run_action, the one tool that changes something. What is asked for
// leaves a step of work, which is written before anything runs and closed with
// what became of it. From the moment the step is begun, nothing depends on the
// caller still being there: when somebody presses a button and closes the page,
// the change goes through and its record says so.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/interface/response"
	"github.com/MemQL/OS/work"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// maxStatementRunes is the longest request of a person, in characters, that
	// Work keeps.
	maxStatementRunes = 2000
	// closingTime is how long a step has to be closed in, whatever the action
	// before it took. callDeadline says what both together stay below.
	closingTime = 10 * time.Second
	// answerTooLarge is the Engine's code for a call whose answer it could not
	// send. It sizes an answer only once the call has run.
	answerTooLarge = "RESULT_TOO_LARGE"
)

// callableName is what the name of an app or of a task looks like.
var callableName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.]{0,99}$`)

// recorder writes the record of what was done for a person. It is Work's
// *work.Recorder.
type recorder interface {
	Begin(ctx context.Context, o work.Origin, s work.Step) (work.Ticket, error)
	End(ctx context.Context, t work.Ticket, status, refusal, errorRef string) error
}

// recorderOf is Work's recorder on this node. A node without it does not start:
// its door would offer actions and keep no record of them.
func recorderOf(w wiring) (recorder, error) {
	record, ok := work.From(w)
	if !ok {
		return nil, errors.New("assistant-door: this node has no Work, and no action runs without a record of it")
	}
	return record, nil
}

// actionInputs has no word for whom the action is, in which account or through
// which assistant: the connection says so.
type actionInputs struct {
	App        string         `json:"app"`
	Task       string         `json:"task"`
	Record     string         `json:"record,omitempty"`
	RecordType string         `json:"recordType,omitempty"`
	Inputs     map[string]any `json:"inputs,omitempty"`
	Request    string         `json:"request"`
	Surface    string         `json:"surface"`
	Goal       string         `json:"goal,omitempty"`
	Run        string         `json:"run,omitempty"`
	Revision   string         `json:"revision,omitempty"`
	Approval   string         `json:"approval,omitempty"`
}

// wrong names the inputs that cannot be right, whoever sends them. Whatever Work
// would not take is among them: refused there, it would be a failure, which
// names nothing.
func (in actionInputs) wrong() []string {
	var names []string
	must := func(name string, right bool) {
		if !right {
			names = append(names, name)
		}
	}
	must("app", callableName.MatchString(in.App))
	must("task", callableName.MatchString(in.Task))
	id := func(text string) bool {
		return len(text) <= maxRecordBytes && !strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		})
	}
	must("record", id(in.Record))
	must("approval", id(in.Approval))
	// No row can hold a NUL.
	must("request", strings.TrimSpace(in.Request) != "" && utf8.RuneCountInString(in.Request) <= maxStatementRunes &&
		!strings.ContainsRune(in.Request, 0))
	must("surface", in.Surface == "chat" || in.Surface == "page")
	return names
}

// workIDs say where the record of an action is. A conversation sends the goal
// and the run back, with the same request, to carry on with them.
type workIDs struct {
	Goal string `json:"goal"`
	Run  string `json:"run"`
	Step string `json:"step"`
}

// actionAnswer is the answer to an action that was carried out. What the action
// itself answered is neither in it nor in the record.
type actionAnswer struct {
	Done bool    `json:"done"`
	Work workIDs `json:"work"`
	// Changed are the reads whose answers are no longer what they were.
	Changed []string `json:"changed"`
}

// actionTools is run_action.
func (d *door) actionTools() []tool {
	return []tool{
		newTool(mcp.Tool{
			Name: "run_action", Title: "Run an action", Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true)},
			Description: "Carries out one action task from describe_app as the person, and records it as their work. Use it only when the person asked for the change. Pass their words in request. " +
				"An action with \"touch\" is not carried out by the first call. That one answers with an \"approval\": show the person what it \"says\" and its whole \"url\", where they approve with their passkey. " +
				"Once they say they are done, call again with the same inputs and its \"id\" as \"approval\". While that is refused as waiting, call again. After declined or approval_ended, ask for a new approval only if the person wants it. " +
				"An approval that ended may have been used already: read again before you ask for the change again. " +
				"In a page, show a change as made only on \"done\": true, and waiting as waiting.",
		}, d.runAction),
	}
}

func (d *door) runAction(ctx context.Context, r *http.Request, who app.Assistant, in actionInputs) (any, error) {
	if wrong := in.wrong(); len(wrong) > 0 {
		return nil, wrongInputs(wrong)
	}
	o, args, err := d.action(ctx, r, who, in)
	if err == nil && touchOf(o.Mark) != "" {
		if in.Approval == "" {
			asked, unasked := d.askThePerson(ctx, r, who, o, args)
			if unasked == nil {
				return asked, nil
			}
			err = unasked
		} else {
			o, args, err = d.onceApproved(ctx, r, who, in, o, args)
		}
	}
	var no *refusal
	if err != nil && (!errors.As(err, &no) || no.undecided) {
		// The door could not tell whether the action is the person's, or whether
		// they approve it, because they have not said so yet or it cannot be read.
		// It refused nothing and ran nothing, so there is nothing to record.
		return nil, err
	}
	// From here on nothing depends on the caller being there.
	ctx, stop := unattended(ctx)
	defer stop()
	calls, stopCalls := unattended(r.Context())
	defer stopCalls()
	ticket, err := d.recorder.Begin(ctx,
		work.Origin{Person: who.UserID, Account: who.Account, Client: who.Label,
			Surface: in.Surface, Statement: in.Request, Goal: in.Goal, Run: in.Run},
		// The inputs are not recorded: they can hold anything.
		work.Step{App: in.App, Task: in.Task, Record: in.Record})
	if err != nil {
		response.Logger(ctx).ErrorContext(ctx, "nothing was done for an assistant, because its step of work could not be written", "cause", err)
		if no != nil {
			// It is refused whether or not it could be kept that they asked.
			return nil, no
		}
		if touchOf(o.Mark) != "" {
			return nil, usedUp(tryAgain(unavailableSeconds))
		}
		no = tryAgain(unavailableSeconds)
		no.Message = "This could not be done just now, and nothing was changed. Try again shortly."
		return nil, no
	}
	err = d.onRecord(ctx, ticket, func() error {
		if no != nil {
			return no
		}
		change, touch := r.WithContext(calls), touchOf(o.Mark) != ""
		if touch {
			// The change alone runs with it: discovery.Admit asks for it.
			change = d.approvals.With(change, in.Approval)
		}
		_, err := d.run.Run(change, o.Mark.Operation, args, "")
		// Such a change is made. Nothing of an action's answer is told anyway.
		var engine *app.QueryRefusal
		if errors.As(err, &engine) && engine.Code == answerTooLarge {
			return nil
		}
		err = refusalOfAction(ctx, o.Mark, err)
		if touch {
			err = usedUp(err)
		}
		return err
	})
	ids := workIDs{Goal: ticket.Goal, Run: ticket.Run, Step: ticket.Step}
	if errors.As(err, &no) {
		no.Work = &ids
	}
	if err != nil {
		return nil, err
	}
	return actionAnswer{Done: true, Work: ids, Changed: d.changes(o.Mark)}, nil
}

// action finds the action that was asked for and fills in its call. An error is
// the refusal that is due, or a failure whose cause is on the log.
func (d *door) action(ctx context.Context, r *http.Request, who app.Assistant, in actionInputs) (offeredTask, map[string]any, error) {
	o, err := d.find(ctx, r, in.App, in.Task, in.Record, in.RecordType, in.Revision)
	if err != nil {
		return o, nil, err
	}
	if o.Mark.Offered.Action == nil {
		return o, nil, refuse("invalid_input", "task")
	}
	if in.Approval != "" && touchOf(o.Mark) == "" {
		return o, nil, refuse("invalid_input", "approval")
	}
	args, err := compose(o, who.Account, "", in.Inputs)
	return o, args, refusalOf(ctx, err)
}

// unattended is a context that goes on when the caller has gone, until the
// call's deadline, which inTime has set. Whose connection it is stays in it.
func unattended(ctx context.Context) (context.Context, context.CancelFunc) {
	end, _ := ctx.Deadline()
	return context.WithDeadline(context.WithoutCancel(ctx), end)
}

// onRecord carries out what a step was begun for, and closes the step with what
// became of it: done, refused with the refusal's code, or failed with the
// reference the assistant is given. A panic is a failure too.
//
// It answers what do did, also when the record could not be closed completely.
// What was changed is changed, and the step may be left running.
func (d *door) onRecord(ctx context.Context, ticket work.Ticket, do func() error) (err error) {
	err = errors.New("the action panicked") // unless do returns
	defer func() {
		status, code, reference := "done", "", ""
		var no *refusal
		switch {
		case errors.As(err, &no):
			status, code = "refused", no.Code
		case err != nil:
			status, reference = "failed", referenceOf(ctx, err)
		}
		// An action may have used up all the time the call had.
		closing, stop := context.WithTimeout(context.WithoutCancel(ctx), closingTime)
		defer stop()
		if lost := d.recorder.End(closing, ticket, status, code, reference); lost != nil {
			response.Logger(ctx).ErrorContext(ctx, "the record of an assistant's action could not be closed completely",
				"step", ticket.Step, "status", status, "cause", lost)
		}
	}()
	return do()
}
