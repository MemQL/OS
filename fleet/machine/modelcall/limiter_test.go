package modelcall

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// hold takes one slot for model "m" with a ceiling of one, and fails the test
// if it has to wait.
func hold(t *testing.T, l *Limiter) (release func()) {
	t.Helper()
	release, err := l.Acquire(context.Background(), "m", 1, 0, time.Second)
	if err != nil {
		t.Fatalf("the first call found the machine full: %v", err)
	}
	return release
}

// The ceiling is a statement about this machine's hardware, so everyone who
// runs calls on the machine shares one Limiter. With a ceiling each, two
// callers together could run twice what the hardware can. The second call
// waits for the slot, and runs the moment the first gives it back.
func TestTheCeilingIsTheWholeMachine(t *testing.T) {
	shared := NewLimiter()
	releaseFirst := hold(t, shared)

	got := make(chan func(), 1)
	go func() {
		release, err := shared.Acquire(context.Background(), "m", 1, 0, 10*time.Second)
		if err != nil {
			t.Errorf("the waiting call was refused: %v", err)
		}
		got <- release
	}()
	select {
	case <-got:
		t.Fatal("the second call took a slot while the first held the machine's only one")
	case <-time.After(50 * time.Millisecond):
	}
	if shared.InFlight() != 1 {
		t.Fatalf("InFlight = %d, want 1", shared.InFlight())
	}

	releaseFirst()
	select {
	case releaseSecond := <-got:
		if shared.InFlight() != 1 {
			t.Fatalf("InFlight = %d, want the waiting call's 1", shared.InFlight())
		}
		releaseSecond()
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting call never ran once the slot was free")
	}
	if shared.InFlight() != 0 {
		t.Fatalf("the slots were never given back: InFlight = %d", shared.InFlight())
	}
}

// The wait ends after the time the caller gives it. Only then is the call
// refused, and the refusal names the ceiling and the wait.
func TestAWaitForASlotEndsAtItsLimit(t *testing.T) {
	l := NewLimiter()
	defer hold(t, l)()

	began := time.Now()
	release, err := l.Acquire(context.Background(), "m", 1, 0, 100*time.Millisecond)
	if !errors.Is(err, ErrFull) || release != nil {
		t.Fatalf("error = %v, want a full machine and no slot", err)
	}
	if want := `model "m" stayed at its concurrency limit of 1 on this machine for 100ms`; err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
	if waited := time.Since(began); waited < 100*time.Millisecond {
		t.Fatalf("refused after %s, want only after the 100ms it was given", waited)
	}
	if l.InFlight() != 1 {
		t.Fatalf("InFlight = %d, want 1: the refused call must not have taken a slot", l.InFlight())
	}
}

// When only the machine's ceiling binds, the refusal names that one.
func TestARefusalNamesTheCeilingThatStayedFull(t *testing.T) {
	l := NewLimiter()
	release, err := l.Acquire(context.Background(), "a", 0, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = l.Acquire(context.Background(), "b", 0, 1, 20*time.Millisecond)
	if want := "this machine stayed at its model concurrency limit of 1 for 20ms"; !errors.Is(err, ErrFull) || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

// A call cancelled while it waits ends cancelled, and takes no slot.
func TestACancelledWaitEndsCancelled(t *testing.T) {
	l := NewLimiter()
	releaseHolder := hold(t, l)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := l.Acquire(ctx, "m", 1, 0, 30*time.Second)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrFull) {
			t.Fatalf("error = %v, want the cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled wait never ended")
	}
	if l.InFlight() != 1 {
		t.Fatalf("InFlight = %d, want 1: the cancelled waiter must not have taken a slot", l.InFlight())
	}
	releaseHolder()
	if l.InFlight() != 0 {
		t.Fatalf("InFlight = %d, want 0: no waiter may leave a slot behind", l.InFlight())
	}
}

// Separate Limiters are separate ceilings. Asserted so the difference above
// is visibly the shared one.
func TestSeparateLimitersDoNotShareACeiling(t *testing.T) {
	defer hold(t, NewLimiter())()
	defer hold(t, NewLimiter())()
}

// Two calls arriving together against a ceiling of one run one at a time, and
// both finish. The ceiling counts slots taken, never calls still on their
// way: counted the other way, two arrivals could each see the other and wait
// for a slot neither holds.
func TestTwoArrivalsAgainstACeilingOfOneRunOneAtATime(t *testing.T) {
	var mu sync.Mutex
	inside, most := 0, 0
	for round := 0; round < 10; round++ {
		l := NewLimiter()
		var wg sync.WaitGroup
		for call := 0; call < 2; call++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				release, err := l.Acquire(context.Background(), "m", 1, 0, 10*time.Second)
				if err != nil {
					t.Errorf("round %d: a call was refused (%v), want both to run", round, err)
					return
				}
				mu.Lock()
				inside++
				most = max(most, inside)
				mu.Unlock()
				time.Sleep(2 * time.Millisecond)
				mu.Lock()
				inside--
				mu.Unlock()
				release()
			}()
		}
		wg.Wait()
		if l.InFlight() != 0 {
			t.Fatalf("round %d: InFlight = %d after both finished", round, l.InFlight())
		}
	}
	if most != 1 {
		t.Fatalf("%d calls ran at once, want at most the ceiling of 1", most)
	}
}

// Giving a slot back twice gives back one slot.
func TestASlotIsGivenBackOnce(t *testing.T) {
	l := NewLimiter()
	first := hold(t, l)
	first()
	second := hold(t, l)
	first()
	if l.InFlight() != 1 {
		t.Fatalf("InFlight = %d, want 1: the first call gave back the second call's slot", l.InFlight())
	}
	second()
}

// A nil Limiter holds nothing.
func TestNilLimiterHoldsNothing(t *testing.T) {
	var l *Limiter
	if l.InFlight() != 0 {
		t.Fatal("a nil Limiter holds nothing")
	}
}
