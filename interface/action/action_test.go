package action_test

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/action"
)

func TestBurstStartsOneAction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var submit action.Action
		var calls atomic.Int32
		start := make(chan struct{})
		finish := make(chan struct{})
		results := make(chan error, 100)
		for range 100 {
			go func() {
				<-start
				results <- submit.Run(func() error {
					calls.Add(1)
					<-finish
					return nil
				})
			}()
		}
		close(start)
		synctest.Wait()
		pending := submit.State().Pending
		close(finish)

		var completed, blocked int
		for range 100 {
			switch err := <-results; err {
			case nil:
				completed++
			case action.ErrBlocked:
				blocked++
			default:
				t.Fatalf("unexpected result: %v", err)
			}
		}
		if !pending || calls.Load() != 1 || completed != 1 || blocked != 99 {
			t.Fatalf("pending=%v calls=%d completed=%d blocked=%d", pending, calls.Load(), completed, blocked)
		}
		if state := submit.State(); state != (action.State{}) {
			t.Fatalf("after completion: %+v", state)
		}
	})
}

func TestFastCompletionKeepsTheClickCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		submit := action.New(400 * time.Millisecond)
		var calls int
		work := func() error {
			calls++
			return nil
		}
		if err := submit.Run(work); err != nil {
			t.Fatal(err)
		}
		time.Sleep(399 * time.Millisecond)
		if err := submit.Run(work); err != action.ErrBlocked {
			t.Fatalf("inside cooldown: %v", err)
		}
		time.Sleep(time.Millisecond)
		if err := submit.Run(work); err != nil || calls != 2 {
			t.Fatalf("at cutoff: err=%v calls=%d", err, calls)
		}
	})
}

func TestOrdinaryFailureAllowsExplicitRetry(t *testing.T) {
	var submit action.Action
	failure := errors.New("submission failed")
	var calls int
	work := func() error {
		calls++
		if calls == 1 {
			return failure
		}
		return nil
	}
	if err := submit.Run(work); err != failure || calls != 1 {
		t.Fatalf("first attempt: err=%v calls=%d", err, calls)
	}
	if err := submit.Run(work); err != nil || calls != 2 {
		t.Fatalf("retry: err=%v calls=%d", err, calls)
	}
}

// A transport reports the wait supplied by the server.
type rateLimit time.Duration

func (r rateLimit) Error() string             { return "rate limited" }
func (r rateLimit) RetryAfter() time.Duration { return time.Duration(r) }

func TestServerWaitStartsWhenTheRefusalArrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		submit := action.New(400 * time.Millisecond)
		failure := fmt.Errorf("submission: %w", rateLimit(6*time.Second))
		var calls int
		work := func() error {
			calls++
			if calls == 1 {
				time.Sleep(2 * time.Second)
				return failure
			}
			return nil
		}
		if err := submit.Run(work); err != failure {
			t.Fatalf("first attempt: %v", err)
		}
		if state := submit.State(); state != (action.State{RetryAfter: 6 * time.Second}) {
			t.Fatalf("after refusal: %+v", state)
		}
		time.Sleep(5 * time.Second)
		if err := submit.Run(work); err != action.ErrBlocked || calls != 1 {
			t.Fatalf("after five seconds: err=%v calls=%d", err, calls)
		}
		time.Sleep(time.Second)
		if err := submit.Run(work); err != nil || calls != 2 {
			t.Fatalf("after six seconds: err=%v calls=%d", err, calls)
		}
	})
}

func TestShortServerWaitKeepsTheLongerClickCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		submit := action.New(time.Second)
		err := submit.Run(func() error { return rateLimit(100 * time.Millisecond) })
		if err == nil {
			t.Fatal("expected a refusal")
		}
		if wait := submit.State().RetryAfter; wait != time.Second {
			t.Fatalf("remaining wait = %v, want 1s", wait)
		}
	})
}
