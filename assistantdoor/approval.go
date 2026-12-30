package assistantdoor

// approval.go: the actions a person approves with their passkey before they are
// made. The first call of one makes a request and changes nothing. The person
// reads on a page of the sign-in node what they are asked for, in words of the
// app's own, and touches. A second call with the same inputs then takes the
// approval and is carried out as any action.
//
// What holds the two together is a digest of the whole call as it would run, and of
// the words the person read. The second call is put together from the inputs that
// come with it, and its words are asked for anew: nothing is kept of the first, and
// an approval is good for no other digest.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/response"
)

const (
	// approvalWait is how long a call waits for the person, and lookEvery how
	// often it looks meanwhile.
	approvalWait = 20 * time.Second
	lookEvery    = time.Second
	// changeTime is what a call that waits leaves of its time for the change. An
	// approval is used up as it is found, also when there is no time left to do
	// what was approved.
	changeTime = 20 * time.Second
	// notHeldSeconds is when a call that could not wait may look again. Every look
	// is one of the calls that its caller may make in a minute (limits.go).
	notHeldSeconds = 10

	// What a person is given to read, in characters. The lines are as long and as many as the
	// Engine takes.
	maxSaysRunes   = 300
	maxDetailRunes = identity.MostApprovalLineCharacters
	maxDetails     = identity.MostApprovalLines
)

// approvals asks a person to approve something, and says what became of it. It
// is the Engine's *app.Approvals, which keeps each request to the person, the
// account and the session of the assistant that made it.
type approvals interface {
	Ask(r *http.Request, ask app.ApprovalAsk) (app.PendingApproval, error)
	// Take answers app.ApprovalApproved once for a request.
	Take(r *http.Request, id, digest string) (app.ApprovalState, error)
	// With is r with the approval that Take gave out for it, and r without one where
	// it gave out none.
	With(r *http.Request, id string) *http.Request
}

// approvalsOf is what this node asks a person with, or nil. A node without it has
// a door all the same: what needs a touch is then the person's to do, signed in.
func approvalsOf(w wiring, marks []discovery.Mark) approvals {
	asking, err := w.Approvals()
	if err == nil && asking != nil {
		return asking
	}
	if slices.ContainsFunc(marks, func(m discovery.Mark) bool { return touchOf(m) != "" }) {
		w.Logger().Warn("nobody can be asked to approve anything here, so assistants are not offered what needs it", "cause", err)
	}
	return nil
}

// touchOf is the builtin that says what a person approves with a marked action,
// or "" for a task that needs no approval.
func touchOf(m discovery.Mark) string {
	if m.Offered.Action == nil {
		return ""
	}
	return m.Offered.Action.Touch
}

// open says whether an assistant can have a marked task run at this door.
func (d *door) open(m discovery.Mark) bool { return touchOf(m) == "" || d.approvals != nil }

// askedAnswer is the answer to an action that waits for its person. Nothing has
// been changed.
type askedAnswer struct {
	Done     bool            `json:"done"`
	Approval pendingApproval `json:"approval"`
}

type pendingApproval struct {
	ID      string   `json:"id"`
	Says    string   `json:"says"`
	Details []string `json:"details"`
	// URL is the page where the person reads the same words, and approves.
	URL     string `json:"url"`
	Expires string `json:"expires"`
}

// askThePerson makes the request for a call. Where the app refuses to word it,
// nobody is asked.
func (d *door) askThePerson(ctx context.Context, r *http.Request, who app.Assistant, o offeredTask, args map[string]any) (*askedAnswer, error) {
	ask, err := d.worded(ctx, r, who, o, args)
	if err != nil {
		return nil, err
	}
	asked, err := d.approvals.Ask(r, ask)
	if err != nil {
		return nil, refusalOf(ctx, err)
	}
	return &askedAnswer{Approval: pendingApproval{ID: asked.ID, Says: ask.Says, Details: ask.Details, URL: asked.URL,
		Expires: asked.Expires.UTC().Format(time.RFC3339)}}, nil
}

// worded is what a person is asked for a call, as it is now. What they read is the
// app's to say, asked for as the person and with the very arguments of the call. It
// refuses here what the call would be refused for, with the reason that the call has.
func (d *door) worded(ctx context.Context, r *http.Request, who app.Assistant, o offeredTask, args map[string]any) (app.ApprovalAsk, error) {
	result, err := d.run.Run(r, touchOf(o.Mark), args, "")
	if err != nil {
		return app.ApprovalAsk{}, refusalOfAction(ctx, o.Mark, err)
	}
	says, details, err := wordsOf(result.Rows)
	if err != nil {
		return app.ApprovalAsk{}, refusalOf(ctx, fmt.Errorf("the words of %s: %w", touchOf(o.Mark), err))
	}
	digest, err := digestOf(who, o, args, says, details)
	if err != nil {
		return app.ApprovalAsk{}, refusalOf(ctx, err)
	}
	return app.ApprovalAsk{Says: says, Details: details, Digest: digest, Subject: o.App + "." + o.Task.ID}, nil
}

// wordsOf reads what an app says a person approves. Words that are not as the app
// promised are an error, which holds none of them. They are never cut: what is
// cut could be what matters.
func wordsOf(rows []map[string]any) (says string, details []string, err error) {
	if len(rows) != 1 {
		return "", nil, fmt.Errorf("%d rows and not one", len(rows))
	}
	var words struct {
		Says    string
		Details []string
	}
	data, err := json.Marshal(rows[0])
	if err == nil {
		err = json.Unmarshal(data, &words)
	}
	if err != nil {
		return "", nil, err
	}
	// The words hold names that people chose. The page shows them as ShownName
	// has them, on one line each and without the marks that turn the direction of
	// writing, and so the assistant is told them.
	says, details = identity.ShownName(words.Says), []string{}
	for _, line := range words.Details {
		if line = identity.ShownName(line); line != "" {
			details = append(details, line)
		}
	}
	switch {
	case says == "":
		return "", nil, errors.New("it says nothing")
	case utf8.RuneCountInString(says) > maxSaysRunes:
		return "", nil, fmt.Errorf("it says more than %d characters", maxSaysRunes)
	case len(details) > maxDetails:
		return "", nil, fmt.Errorf("it has more than %d lines of details", maxDetails)
	case slices.ContainsFunc(details, func(line string) bool { return utf8.RuneCountInString(line) > maxDetailRunes }):
		return "", nil, fmt.Errorf("a line of its details has more than %d characters", maxDetailRunes)
	}
	return says, details, nil
}

// digestOf names a call as it would run and what its person reads of it: for whom,
// in which account, which task of which app and at which revision, on which record,
// with which arguments, and the words. Each part has a place of its own, and the
// arguments are written in the order of their names, so two calls have one digest
// only when they are the same.
//
// The arguments alone would not do. The same ones come to something else when the
// record has changed since, or the app has, and the words are what tells it.
func digestOf(who app.Assistant, o offeredTask, args map[string]any, says string, details []string) (string, error) {
	data, err := json.Marshal([]any{who.UserID, who.Account, o.App, o.Task.ID, o.Revision, o.Record, args, says, details})
	if err != nil {
		return "", fmt.Errorf("%s: its call cannot be written down: %w", o.Task.ID, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// onceApproved is the call of an action as it is to run now that the person has
// approved it. It asks for the words, waits for the person, and then asks for
// everything a second time: what was found before the wait may not be the person's
// any longer, or come to something else. What it finds has to be the very call that
// was approved, in the very words.
//
// Words that differ before the wait leave the approval where it is. Whatever goes
// wrong after the wait changes nothing, and the approval is used up: the person has
// to be asked again.
func (d *door) onceApproved(ctx context.Context, r *http.Request, who app.Assistant, in actionInputs, o offeredTask, args map[string]any) (offeredTask, map[string]any, error) {
	read, err := d.worded(ctx, r, who, o, args)
	if isSoAlready(err) {
		return o, nil, refuse("approval_ended")
	}
	if err != nil {
		return o, nil, err
	}
	if err := d.approved(ctx, r, who, in.Approval, read.Digest); err != nil {
		return o, nil, err
	}
	// The person has said yes, so nothing depends on the caller any longer.
	ctx, stop := unattended(ctx)
	defer stop()
	calls, stopCalls := unattended(r.Context())
	defer stopCalls()
	r = r.WithContext(calls)
	was := o.Revision
	o, args, err = d.action(ctx, r, who, in)
	if err != nil {
		return o, nil, usedUp(err)
	}
	if o.Revision != was {
		return o, nil, refuse("stale_offer")
	}
	now, err := d.worded(ctx, r, who, o, args)
	if err != nil && !isSoAlready(err) {
		return o, nil, usedUp(err)
	}
	if now.Digest != read.Digest { // it has none when it is so already
		return o, nil, ended("What would happen has changed since you were asked, and nothing was done. Read again before you ask for the change again.")
	}
	return o, args, nil
}

// ended is the refusal of a call whose approval is used up, where the door knows why
// nothing was done.
func ended(why string) *refusal {
	r := refuse("approval_ended")
	r.Message = why
	return r
}

// usedUp is what keeps an approved call from its change, as its caller is told once
// the approval is used up. The same call can be tried again as often as they like and
// only hears that its approval has ended.
func usedUp(err error) error {
	var no *refusal
	if errors.As(err, &no) && no.Code == "try_again" {
		why := "This could not be done just now, and nothing was changed."
		if no.Message != refusalMessages["try_again"] {
			why = no.Message // the app's own
		}
		return ended(why + " Ask for the change again.")
	}
	return err
}

// isSoAlready is whether an app refuses to word a change for its inputs. It took
// the same ones when the person was asked, so what it says is that the change has
// nothing to do any longer, as when the answer to an earlier call was lost.
func isSoAlready(err error) bool {
	var no *refusal
	return errors.As(err, &no) && no.Code == "invalid_input"
}

// approved waits for the person's answer to a request, and gives nil when they
// approved it. The approval is used up then. Any other answer is a refusal, and
// "waiting" is the one after which the same request can be asked about again.
//
// A look can fail while the Engine cannot read the request, or what the person may do.
// That decides nothing, and the request is still there: the call looks again as if they
// had not answered yet. When its last look failed it says that, with "try_again".
//
// A caller may have only a few calls waiting. One more looks once and does not
// wait. Between two looks a call holds its connection and nothing else.
func (d *door) approved(ctx context.Context, r *http.Request, who app.Assistant, id, digest string) error {
	release, mayWait := d.limits.hold(who.UserID, who.Label)
	defer release()
	until := time.Now().Add(approvalWait)
	if end, _ := r.Context().Deadline(); end.Add(-changeTime).Before(until) {
		until = end.Add(-changeTime)
	}
	for {
		state, unread := d.look(r, id, digest)
		switch {
		case unread != nil:
		case state == app.ApprovalApproved:
			return nil
		case state == app.ApprovalDeclined:
			return refuse("declined")
		case state == app.ApprovalEnded:
			return refuse("approval_ended")
		case state != app.ApprovalWaiting:
			return refusalOf(ctx, errors.New("the answer about an approval is no state of a request"))
		}
		waiting := refuse("waiting")
		if unread != nil {
			waiting = tryAgain(unavailableSeconds)
			waiting.Message = "Whether you approved this could not be read just now, so nothing was changed this time. Try again shortly."
		}
		waiting.undecided = true
		pause := min(lookEvery, time.Until(until))
		if !mayWait {
			waiting.RetryAfterSeconds, pause = notHeldSeconds, 0
		}
		if pause <= 0 {
			if unread != nil {
				response.Logger(ctx).ErrorContext(ctx, "the door for assistants could not read whether a person approved an action, and did nothing", "cause", unread)
			}
			return waiting
		}
		select {
		case <-r.Context().Done():
			return waiting // which nobody hears
		case <-time.After(pause):
		}
	}
}

// look asks once what became of a request. It goes on when the caller has gone,
// because it may be the look that uses the approval up.
func (d *door) look(r *http.Request, id, digest string) (app.ApprovalState, error) {
	ctx, stop := unattended(r.Context())
	defer stop()
	return d.approvals.Take(r.WithContext(ctx), id, digest)
}
