package response_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/action"
	"github.com/MemQL/OS/interface/response"
)

// A read has finished but its reply is buffered, and a write has been dispatched
// but its acknowledgment has yet to arrive. Both belong to the checked sign-in.
func TestStandingCheckDuringProtectedOperations(t *testing.T) {
	unavailable := errors.New("standing read unavailable")
	for _, tc := range []struct {
		name                 string
		answer               access.Standing
		readErr              error
		retireOld, signedOut bool
	}{
		{name: "permission change", answer: access.Standing{Revision: "reduced"}, retireOld: true},
		{name: "confirmed sign-out", answer: access.Standing{SignedOut: true}, retireOld: true, signedOut: true},
		{name: "failed check", readErr: unavailable},
		{name: "unchanged revision", answer: access.Standing{Revision: "initial"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := access.NewSession("initial")
			defer session.SignOut()
			original := session.Scope()
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			reply := response.Call(original.Context(), logger, func(context.Context) (string, error) {
				return "earlier selection", nil
			})
			var mutation action.Action
			writes := 0
			ack := mutation.RunContext(original.Context(), func(context.Context) error {
				writes++
				// Deliver the standing answer after dispatch and before success.
				err := session.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
					return tc.answer, tc.readErr
				})
				if err != tc.readErr {
					t.Fatalf("standing check returned %v, want %v", err, tc.readErr)
				}
				return nil
			})
			if writes != 1 {
				t.Fatalf("in-flight write dispatched %d times", writes)
			}
			if tc.retireOld {
				if ack != context.Canceled {
					t.Fatalf("old write acknowledgment returned %v", ack)
				}
				checkRetiredReply(t, reply, &logs)
			} else {
				if ack != nil || session.Scope() != original {
					t.Fatalf("lost work under the last confirmed revision: %v", ack)
				}
				wire, err := json.Marshal(reply)
				if err != nil || string(wire) != `{"value":"earlier selection"}` {
					t.Fatalf("buffered reply: %s (%v)", wire, err)
				}
			}

			if tc.readErr != nil {
				// Retry before starting work that needs a fresh standing check.
				err := session.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
					return access.Standing{Revision: "initial"}, nil
				})
				if err != nil || session.Scope() != original {
					t.Fatalf("healthy retry lost the confirmed scope: %v", err)
				}
			}
			dispatched := false
			err := mutation.RunContext(session.Scope().Context(), func(context.Context) error {
				dispatched = true
				return nil
			})
			if tc.signedOut {
				if dispatched || err != context.Canceled {
					t.Fatalf("new attempt after sign-out: dispatched=%t, err=%v", dispatched, err)
				}
			} else if !dispatched || err != nil {
				t.Fatalf("new attempt under current scope: dispatched=%t, err=%v", dispatched, err)
			}
		})
	}
}
