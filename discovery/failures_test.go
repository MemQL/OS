package discovery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
		if a, err := answered(ctx, failures, listed, refused); err != broken || a.Apps != nil {
			t.Errorf("an answer of %v under a failed read gave %v and %v", refused, a, err)
		}
	}
}

// A database can fail to answer one read of a question, or be so slow that the
// call's time runs out in the middle of it. Whichever read that meets, nobody is
// told that something is not theirs: the answer is that failure.
func TestNobodyIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper, auth.RoleAdmin, auth.RoleWriter} {
		e := discoverytest.Instance(t, role, false, `{"Revision":"r1"}`)
		for _, account := range []string{"self", discoverytest.Client} {
			for op, args := range map[string]map[string]any{"myApps": nil, "appForMe": {"app": "identity"}} {
				discoverytest.NeverRefused(t, fmt.Sprintf("%s of %s in %s", op, role, account), discoverytest.AssistantIn(role, account), func(ctx context.Context) error {
					_, err := Read(ctx, e, op, args)
					return err
				})
			}
		}
	}
}
