package shopper

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"
)

// constructErrorClass is what an operator may read about a construct's error
// without its text. Engine errors can name a row id derived from a person's
// address, so the surface logs this class and a declared refusal code instead.
func constructErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, memql.ErrWriteGateBusy):
		return "busy"
	case errors.Is(err, memql.ErrWriteGateLost):
		return "lost"
	case errors.Is(err, memql.ErrCapabilityNotHeld), errors.Is(err, memql.ErrNotLicensed), errors.Is(err, memql.ErrInvalidArgument):
		return "refused"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "ended"
	default:
		return "failed"
	}
}
