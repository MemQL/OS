package campaigns

// error_class_test.go -- what a log line says of an error: its class, never
// its text.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// TestErrorClassNamesTheKindOfFailure -- each failure a page or a send can
// meet has one class, met bare or wrapped as the store wraps an Engine error,
// and no class carries anything of the error's text: an Engine error naming a
// person's row is "failed", and no more.
func TestErrorClassNamesTheKindOfFailure(t *testing.T) {
	asTheStoreWraps := func(err error) error {
		return fmt.Errorf("campaigns: %s: %w", "mutation setRecipientSubscription", err)
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"a busy gate", fmt.Errorf("%w: campaign-journey:recipient:r1 is held", memql.ErrWriteGateBusy), "busy"},
		{"a busy gate past a deadline", fmt.Errorf("%w: %w", memql.ErrWriteGateBusy, context.DeadlineExceeded), "busy"},
		{"a lost gate", memql.ErrWriteGateLost, "lost"},
		{"no link key", errNoLinkKey, "no_link_key"},
		{"a capability not held", memql.ErrCapabilityNotHeld, "refused"},
		{"the guard's denial", denied, "refused"},
		{"the guard's refusal of a move", invalid("campaigns rows cannot move between organizations"), "refused"},
		{"an argument the Engine refused", fmt.Errorf("%w: recipientId %q", memql.ErrInvalidArgument, "r1"), "refused"},
		{"a request that ended", context.Canceled, "ended"},
		{"a deadline", context.DeadlineExceeded, "ended"},
		{"an Engine error naming a row", fmt.Errorf("update(): no existing row for concept %q id %q (use insert() to create)", "recipient", "r1"), "failed"},
		{"a read that failed", fmt.Errorf("read latest row for concept %q id %q: %w", "suppression", "29a35cb1", errors.New("storage unavailable")), "failed"},
		{"a gate with no pool", memql.ErrWriteGatePoolMissing, "failed"},
		{"a link read that failed", linkReadFailure{errors.New("the vault did not answer")}, "failed"},
	}
	for _, c := range cases {
		if got := errorClass(c.err); got != c.want {
			t.Errorf("%s: errorClass = %q, want %q", c.name, got, c.want)
		}
		if got := errorClass(asTheStoreWraps(c.err)); got != c.want {
			t.Errorf("%s, as the store wraps it: errorClass = %q, want %q", c.name, got, c.want)
		}
	}
	if got := errorClass(nil); got != "" {
		t.Errorf("errorClass(nil) = %q, want empty", got)
	}
}
