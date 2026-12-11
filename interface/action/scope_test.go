package action_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/action"
)

func TestMutationAccessAtDispatchAndCompletion(t *testing.T) {
	for _, change := range []struct {
		name   string
		retire func(*access.Session)
	}{
		{"sign-out", (*access.Session).SignOut},
		{"permission loss", func(s *access.Session) { s.SetPermissions("reduced") }},
	} {
		t.Run(change.name+"/before dispatch", func(t *testing.T) {
			session := access.NewSession("initial")
			defer session.SignOut()
			// Keep the real scope marker while holding back request cancellation.
			ctx := context.WithoutCancel(session.Scope().Context())
			change.retire(session)
			submit := action.New(time.Hour)
			err := submit.RunContext(ctx, func(context.Context) error {
				t.Error("retired caller dispatched a mutation")
				return nil
			})
			if err != context.Canceled || submit.State() != (action.State{}) {
				t.Errorf("retired attempt returned %v and left state %+v", err, submit.State())
			}
		})

		t.Run(change.name+"/before acknowledgment", func(t *testing.T) {
			session := access.NewSession("initial")
			defer session.SignOut()
			ctx := context.WithoutCancel(session.Scope().Context())
			var submit action.Action
			var writes int
			applied, acknowledge := make(chan struct{}), make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- submit.RunContext(ctx, func(context.Context) error {
					writes++
					close(applied)
					<-acknowledge // This write already took effect.
					return nil
				})
			}()
			select {
			case <-applied:
			case err := <-result:
				t.Fatalf("mutation returned before writing: %v", err)
			}
			change.retire(session)
			if err := submit.Run(func() error { writes++; return nil }); err != action.ErrBlocked {
				t.Errorf("second dispatch while awaiting acknowledgment: %v", err)
			}
			close(acknowledge)
			if err := <-result; err != context.Canceled {
				t.Errorf("late acknowledgment returned %v", err)
			}
			if writes != 1 || submit.State().Pending {
				t.Errorf("acknowledgment settled with %d writes and state %+v", writes, submit.State())
			}
		})
	}
}

func TestMutationAccessChangePreservesServerRetryWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := access.NewSession("initial")
		defer session.SignOut()
		ctx := context.WithoutCancel(session.Scope().Context())
		var submit action.Action
		err := submit.RunContext(ctx, func(context.Context) error {
			session.SetPermissions("reduced")
			return rateLimit(time.Minute)
		})
		if err != context.Canceled || submit.State().RetryAfter != time.Minute {
			t.Fatalf("late refusal returned %v and left state %+v", err, submit.State())
		}
		fresh := session.Scope().Context()
		if err := submit.RunContext(fresh, func(context.Context) error {
			t.Error("resent the mutation during the server's retry window")
			return nil
		}); err != action.ErrBlocked {
			t.Fatalf("retry during the server's wait: %v", err)
		}
		time.Sleep(time.Minute)
		if err := submit.RunContext(fresh, func(context.Context) error {
			session.SetPermissions("reduced")
			return nil
		}); err != nil {
			t.Fatalf("explicit retry with unchanged permissions: %v", err)
		}
	})
}
