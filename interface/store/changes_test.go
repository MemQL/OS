package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestObservedRead(t *testing.T) {
	f := newChangeFeed()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	calls := make(chan int, 4)
	denied := errors.New("no longer offered")
	go func() {
		n := 0
		_, err := f.wait(ctx, "baseline", time.Second, func() (string, error) {
			n++
			calls <- n
			if n == 3 {
				return "", denied
			}
			return "baseline", nil
		})
		done <- err
	}()
	for i := 1; i <= 2; i++ {
		select {
		case <-calls:
		case <-ctx.Done():
			t.Fatal("lost invalidation")
		case <-done:
			t.Fatal("unrelated event escaped")
		}
		f.signal()
	}
	if !errors.Is(<-done, denied) || f.notify.Load() != nil {
		t.Fatal("did not revoke and release")
	}
	n := 0
	got, err := f.wait(ctx, "before", time.Millisecond, func() (string, error) {
		n++
		if n == 1 {
			return "before", nil
		}
		return "after", nil
	})
	if err != nil || got != "after" || n != 2 {
		t.Fatal("heartbeat did not reconcile")
	}
	_, err = f.wait(ctx, "same", time.Second, func() (string, error) { cancel(); return "same", nil })
	if !errors.Is(err, context.Canceled) || f.notify.Load() != nil {
		t.Fatal("retained cancelled observer")
	}
}
