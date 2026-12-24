package discovery

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

type askedKey struct{}

// Asking marks ctx, which holds the failed reads of one catalogue question, as
// the one NoteReadFailure records on. A check may read under a holder of its
// own, whose failures the question would otherwise never hear.
func Asking(ctx context.Context) context.Context { return context.WithValue(ctx, askedKey{}, ctx) }

// NoteReadFailure records a read that failed behind a check or an inspection,
// so that Read refuses with err instead of answering "no". A refusal, an
// argument no read accepts and a row that is not there are answers, and are
// not recorded. Outside a catalogue question it does nothing: what runs an
// action decides for itself about its reads.
func NoteReadFailure(ctx context.Context, err error) {
	asked, ok := ctx.Value(askedKey{}).(context.Context)
	if !ok || errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, sql.ErrNoRows) {
		return
	}
	auth.NoteReadFailure(asked, err)
}

// Unread is what kept a check from reading all it needs: a read that failed
// under failures, or the end of the call's time, since not every read that is cut
// short is reported. It is nil when everything was read, and only then is "not
// held" an answer: whoever hears that does not ask again.
func Unread(ctx context.Context, failures *auth.ReadFailures) error {
	return cmp.Or(failures.Err(), ctx.Err())
}

// answered is what Read returns. What could not be read while the answer was
// made takes its place, whatever it came to: a shorter list and "not held" are
// both wrong then.
func answered(ctx context.Context, failures *auth.ReadFailures, a Answer, err error) (Answer, error) {
	if unread := Unread(ctx, failures); unread != nil {
		return Answer{}, unread
	}
	return a, err
}
