package discovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// A read that failed is kept for Read to refuse with. A refusal, an argument
// no read accepts and a row that is not there are answers.
func TestOnlyAReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	for _, c := range []struct {
		err  error
		want error
	}{
		{broken, broken},
		{nil, nil},
		{sql.ErrNoRows, nil},
		{fmt.Errorf("%w: not this caller", memql.ErrCapabilityNotHeld), nil},
		{fmt.Errorf("%w: no such kit", memql.ErrInvalidArgument), nil},
	} {
		ctx, failures := auth.ContextWithReadFailures(context.Background())
		NoteReadFailure(Asking(ctx), c.err)
		if got := failures.Err(); got != c.want {
			t.Errorf("after %v the call holds %v, want %v", c.err, got, c.want)
		}
	}
}

// A check's own holder hears its reads first. The failure still reaches the
// question, and nothing is recorded where no question is being answered.
func TestAFailureReachesTheQuestionAndNothingElse(t *testing.T) {
	broken := errors.New("the database is unreachable")
	ctx, question := auth.ContextWithReadFailures(context.Background())
	inner, check := auth.ContextWithReadFailures(Asking(ctx))
	NoteReadFailure(inner, broken)
	if question.Err() != broken || check.Err() != nil {
		t.Fatal("the question holds", question.Err(), "and the check", check.Err())
	}
	ctx, action := auth.ContextWithReadFailures(context.Background())
	NoteReadFailure(ctx, broken)
	if action.Err() != nil {
		t.Fatal("an action's holder was written to", action.Err())
	}
}

// What a check with a holder of its own did not read is passed on to the call, and to the
// question that the call answers. When it read everything there is nothing to hear.
func TestWhatACheckDidNotReadIsPassedOn(t *testing.T) {
	for _, unread := range []error{errors.New("the database is unreachable"), context.DeadlineExceeded, nil} {
		ctx, question := auth.ContextWithReadFailures(context.Background())
		ctx, call := auth.ContextWithReadFailures(Asking(ctx))
		PassOn(ctx, unread)
		if question.Err() != unread || call.Err() != unread {
			t.Errorf("of %v the question holds %v and the call %v", unread, question.Err(), call.Err())
		}
	}
}

// Whatever an answer came to, a refusal included, a read that failed while it
// was made is the answer.
func TestAFailedReadIsAnsweredInPlaceOfARefusal(t *testing.T) {
	broken := errors.New("the database is unreachable")
	ctx, failures := auth.ContextWithReadFailures(context.Background())
	listed := Answer{Version: 1, Apps: []Summary{{ID: "a"}}}
	if a, err := answered(ctx, failures, listed, nil); err != nil || len(a.Apps) != 1 {
		t.Fatal("an answer no read failed under", a, err)
	}
	if _, err := answered(ctx, failures, Answer{}, memql.ErrCapabilityNotHeld); err != memql.ErrCapabilityNotHeld {
		t.Fatal("a refusal no read failed under", err)
	}
	auth.NoteReadFailure(ctx, broken)
	for _, refused := range []error{nil, memql.ErrCapabilityNotHeld, memql.ErrInvalidArgument} {
		if a, err := answered(ctx, failures, listed, refused); !errors.Is(err, broken) || !discoverytest.TriesAgain(err) || a.Apps != nil {
			t.Errorf("an answer of %v under a failed read gave %v and %v", refused, a, err)
		}
	}
}

// Whoever is answered with a read that failed is told to try again, whatever that
// read itself was answered with. A refusal in it is not one of this call.
func TestAFailedReadIsNoRefusalOfTheCall(t *testing.T) {
	if NotRead(nil) != nil {
		t.Error("nothing failed, and there is an error")
	}
	for _, c := range []error{errors.New("the database is unreachable"), context.DeadlineExceeded} {
		if err := fmt.Errorf("reading the names: %w", NotRead(c)); !discoverytest.TriesAgain(err) || !errors.Is(err, c) {
			t.Errorf("%v is told as %v", c, err)
		}
	}
	_, signedOut := auth.RequirePersonSession(context.Background())
	for _, c := range []error{&memql.BuiltinRefusal{Status: 7, Code: "not_yours", Sentence: "it is not yours"}, memql.ErrCapabilityNotHeld, memql.ErrNotLicensed, memql.ErrInvalidArgument, signedOut} {
		err := NotRead(fmt.Errorf("reading the names: %w", c))
		if !discoverytest.TriesAgain(err) || !strings.Contains(err.Error(), c.Error()) || errors.As(err, new(*memql.BuiltinRefusal)) ||
			errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) || auth.IsPersonSessionRequired(err) {
			t.Errorf("%v is told as %v", c, err)
		}
	}
}

// A database can fail to answer one read of a question, or be so slow that the
// call's time runs out in the middle of it. Whichever read that meets, nobody is
// told that something is not theirs: the answer is that failure.
func TestNobodyIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNobodyIsRefusedForWhatWasNotRead)
}

func testNobodyIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin, auth.RoleWriter} {
		e := discoverytest.Instance(t, role, false, `{"Revision":"r1"}`)
		for _, account := range discoverytest.Accounts() {
			for op, args := range map[string]map[string]any{"myApps": nil, "appForMe": {"app": "identity"}} {
				if auth.PlacesDecide() && (role == auth.RoleWriter || role != auth.RoleOwner && op == "appForMe") {
					continue // their assistant has nothing to do there
				}
				what := fmt.Sprintf("%s of %s in %s", op, role, account)
				discoverytest.NeverRefused(t, what, discoverytest.AssistantIn(role, account), func(ctx context.Context) error {
					_, err := Read(ctx, e, op, args)
					// Nothing was changed, so they can ask again.
					if err != nil && !discoverytest.TriesAgain(err) {
						t.Errorf("%s: whoever asked is not told to try again: %v", what, err)
					}
					return err
				})
			}
		}
	}
}

// Nobody is there to try again when the app's own work could not read what decides who
// sees a row, so the work is told of it. A person's own call is not: the Engine tells them.
// Whoever listens for the call hears of it either way.
func TestTheAppsOwnWorkIsToldWhatWasNotRead(t *testing.T) {
	down := errors.New("the permissions could not be read")
	for name, c := range map[string]struct {
		as   func(context.Context) context.Context
		told error
	}{
		"the app itself": {func(ctx context.Context) context.Context { return auth.ContextWithSystemActor(ctx, "an-app:work") }, down},
		"a person":       {func(ctx context.Context) context.Context { return auth.ContextWithUserActor(ctx, "somebody") }, nil},
		"nobody":         {auth.ContextWithAnonymousActor, nil},
		"no actor":       {func(ctx context.Context) context.Context { return ctx }, nil},
	} {
		call, heard := auth.ContextHearingReadFailures(context.Background())
		asked, unread := Unattended(c.as(call))
		if err := unread(); err != nil {
			t.Errorf("%s: told of %v before anything was asked", name, err)
		}
		auth.NoteReadFailure(asked, down)
		if err := unread(); !errors.Is(err, c.told) || c.told == nil && err != nil {
			t.Errorf("%s: told of %v, want %v", name, err, c.told)
		}
		if !errors.Is(heard.Err(), down) {
			t.Errorf("%s: whoever listens for the call hears %v", name, heard.Err())
		}
	}
}
