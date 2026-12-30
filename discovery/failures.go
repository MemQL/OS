package discovery

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/memql"
)

type askedKey struct{}

// Asking marks ctx, which holds the failed reads of one catalogue question, as
// the one NoteReadFailure records on. A check may read under a holder of its
// own, whose failures the question would otherwise never hear.
func Asking(ctx context.Context) context.Context { return context.WithValue(ctx, askedKey{}, ctx) }

// Missing is for a call that can go on without some of its reads. NoteReadFailure records
// those that failed on the holder it returns, beside the one that ctx has: an answer stays
// one without them, and a refusal does not.
func Missing(ctx context.Context) (context.Context, *auth.ReadFailures) {
	asked, missing := auth.ContextHearingReadFailures(ctx)
	return context.WithValue(ctx, askedKey{}, asked), missing
}

// NoteReadFailure records a read that failed behind a check or an inspection,
// so that Read refuses with err instead of answering "no". A refusal, an
// argument no read accepts and a row that is not there are answers, and are
// not recorded. Outside a catalogue question and a call that asks for them with
// Missing it does nothing: what runs an action decides for itself about its reads.
func NoteReadFailure(ctx context.Context, err error) {
	asked, ok := ctx.Value(askedKey{}).(context.Context)
	if !ok || errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrNotLicensed) || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, sql.ErrNoRows) {
		return
	}
	auth.NoteReadFailure(asked, err)
}

// PassOn hands what a check could not read on to whoever called with ctx, and to the
// catalogue question behind them if there is one. A check that listens for failed reads
// itself keeps them from both, and its refusal would then be told as one. With this the
// Engine tells whoever is refused to try again.
func PassOn(ctx context.Context, unread error) {
	auth.NoteReadFailure(ctx, unread)
	NoteReadFailure(ctx, unread)
}

// Unattended is for what an app asks the Engine as itself, for work that nobody is signed
// in for: a step of an email series, a visitor's form. While the Engine cannot read what
// decides who sees a row, it shows none, and says of the call alone that a read failed. A
// person who made the call is told so. Such work would take a row that was not shown for
// one that is not there. It asks on the context returned here, and unread says then what
// could not be read. For a person's own call unread is nil.
func Unattended(ctx context.Context) (asked context.Context, unread func() error) {
	asked, failures := auth.ContextHearingReadFailures(ctx)
	return asked, func() error {
		err := failures.Err()
		auth.NoteReadFailure(ctx, err)
		if ac, ok := auth.AccessFromContext(ctx); !ok || !ac.Synthetic {
			return nil
		}
		return err
	}
}

// Unread is what kept a check from reading all it needs: a read that failed
// under failures, or the end of the call's time, since not every read that is cut
// short is reported. It is nil when everything was read, and only then is "not
// held" an answer: whoever hears that does not ask again.
func Unread(ctx context.Context, failures *auth.ReadFailures) error {
	return cmp.Or(failures.Err(), ctx.Err())
}

// NotRead is a read that failed, as the answer of a call that has changed nothing:
// whoever asked is told to try again. To an assistant the Engine says so of no other
// error of a handler. Any other is a call that failed, perhaps halfway.
//
// errors.Is still finds what the read ended with, but for a refusal: that was one of
// the read, and must not count as one of the call.
func NotRead(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrNotLicensed) || errors.Is(err, memql.ErrInvalidArgument) || auth.IsPersonSessionRequired(err) {
		err = errors.New(err.Error())
	}
	return &verifier.StandingUnavailableError{Err: ofTheRead{err}}
}

// Reads runs what a call reads before it changes anything. When some of that could not be
// read, the call has no answer yet, whatever read made of it: whoever asked is told to try
// again.
func Reads(ctx context.Context, read func(context.Context) error) error {
	asked, failures := auth.ContextHearingReadFailures(ctx)
	err := read(asked)
	if unread := Unread(asked, failures); unread != nil {
		PassOn(ctx, unread)
		return NotRead(unread)
	}
	return err
}

// ofTheRead keeps a refusal of the Engine's (memql.BuiltinRefusal) and the mark of a
// call that the handler made (memql.OwnError) from errors.As and errors.Unwrap.
type ofTheRead struct{ error }

func (e ofTheRead) Is(target error) bool { return errors.Is(e.error, target) }

// answered is what Read returns. What could not be read while the answer was
// made takes its place, whatever it came to: a shorter list and "not held" are
// both wrong then.
func answered(ctx context.Context, failures *auth.ReadFailures, a Answer, err error) (Answer, error) {
	if unread := Unread(ctx, failures); unread != nil {
		return Answer{}, NotRead(unread)
	}
	return a, err
}
