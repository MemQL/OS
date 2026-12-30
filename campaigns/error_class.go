package campaigns

// error_class.go -- what a log line says of an error. The Engine's errors name
// the rows a statement met: a person's id, a consent event's, the id of an
// organization's opt-out of a mailbox, which is a hash anyone holding the
// address can make. The store keeps that text when it wraps them
// (Store.execute). So a line that must name no person logs the kind of
// failure it met, never the failure's text.

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"
)

// errorClass is the kind of failure err is, for a log line:
//
//   - "busy": the write gate could not take its keys in time;
//   - "lost": a held gate's keys were gone before a write;
//   - "no_link_key": the node reads no link key;
//   - "refused": a capability, an argument, or the app's guard, which refuses
//     with those two, turned a statement down;
//   - "ended": a context ended;
//   - "failed": anything else.
//
// "" for no error. The first that matches wins, in that order.
func errorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, memql.ErrWriteGateBusy):
		return "busy"
	case errors.Is(err, memql.ErrWriteGateLost):
		return "lost"
	case errors.Is(err, errNoLinkKey):
		return "no_link_key"
	case errors.Is(err, memql.ErrCapabilityNotHeld), errors.Is(err, memql.ErrNotLicensed), errors.Is(err, memql.ErrInvalidArgument):
		return "refused"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "ended"
	}
	return "failed"
}
