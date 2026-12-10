package action_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/action"
)

func TestClosingCallerAbortsWriteAndSuppressesLateSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var submit action.Action
		caller, closeCaller := context.WithCancel(t.Context())
		defer closeCaller()
		started := make(chan context.Context, 1)
		finish := make(chan struct{})
		result := make(chan error, 1)
		go func() {
			result <- submit.RunContext(caller, func(ctx context.Context) error {
				started <- ctx
				<-finish // The transport can return success after cancellation.
				return nil
			})
		}()
		write := <-started
		closeCaller()
		if write.Err() != context.Canceled {
			t.Error("closing the caller did not cancel the write context")
		}
		anotherCall := false
		if err := submit.Run(func() error { anotherCall = true; return nil }); err != action.ErrBlocked || anotherCall {
			t.Errorf("another caller while write is unsettled: err=%v ran=%t", err, anotherCall)
		}
		close(finish)
		if err := <-result; err != context.Canceled {
			t.Errorf("closed caller received %v, want context.Canceled", err)
		}
		synctest.Wait()
		if err := submit.RunContext(t.Context(), func(context.Context) error { return nil }); err != nil {
			t.Errorf("new caller after write settled: %v", err)
		}
	})
}

func TestClosedCallerCannotStartOrSpendCooldown(t *testing.T) {
	submit := action.New(time.Hour)
	caller, closeCaller := context.WithCancel(t.Context())
	closeCaller()
	if err := submit.RunContext(caller, func(context.Context) error {
		t.Error("closed caller started work")
		return nil
	}); err != context.Canceled {
		t.Errorf("closed caller received %v", err)
	}
	failure := errors.New("write failed")
	if err := submit.RunContext(t.Context(), func(context.Context) error { return failure }); err != failure {
		t.Errorf("active caller received %v, want original error", err)
	}
}

func TestLateRefusalStillSetsServerRetryWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var submit action.Action
		caller, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := submit.RunContext(caller, func(ctx context.Context) error {
			<-ctx.Done()
			return fmt.Errorf("write: %w", rateLimit(6*time.Second))
		})
		if err != context.DeadlineExceeded {
			t.Errorf("expired caller received %v, want context.DeadlineExceeded", err)
		}
		synctest.Wait()
		if wait := submit.State().RetryAfter; wait != 6*time.Second {
			t.Errorf("wait reported to remaining callers = %v, want 6s", wait)
		}
		retry := func(context.Context) error { return nil }
		time.Sleep(5 * time.Second)
		if err := submit.RunContext(t.Context(), retry); err != action.ErrBlocked {
			t.Errorf("during server retry window: %v", err)
		}
		time.Sleep(time.Second)
		if err := submit.RunContext(t.Context(), retry); err != nil {
			t.Errorf("after server retry window: %v", err)
		}
	})
}
