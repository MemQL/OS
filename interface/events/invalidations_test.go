package events_test

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/events"
)

func TestInvalidationsShareAndThrottleBursts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var changed func()
		var opens, stops int
		var first, second atomic.Int32
		feed := events.NewInvalidations(func(notify func()) func() {
			opens++
			changed = notify
			return func() { stops++ }
		})
		leaveFirst := feed.Subscribe(func() { first.Add(1) })
		leaveSecond := feed.Subscribe(func() { second.Add(1) })
		defer leaveFirst()
		defer leaveSecond()

		for range 1_000 {
			changed()
		}
		time.Sleep(99 * time.Millisecond)
		synctest.Wait()
		if first.Load() != 0 || second.Load() != 0 {
			t.Fatalf("one burst already notified callers %d and %d times", first.Load(), second.Load())
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if first.Load() != 1 || second.Load() != 1 || opens != 1 {
			t.Fatalf("burst delivery: first=%d second=%d opens=%d", first.Load(), second.Load(), opens)
		}

		// Continuing changes must neither fan out immediately nor postpone
		// the trailing refresh indefinitely.
		for range 99 {
			changed()
			time.Sleep(10 * time.Millisecond)
		}
		synctest.Wait()
		if first.Load() != 1 || second.Load() != 1 {
			t.Fatalf("continuous changes ran early: first=%d second=%d", first.Load(), second.Load())
		}
		leaveFirst()
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()
		if first.Load() != 1 || second.Load() != 2 || stops != 0 {
			t.Fatalf("trailing refresh: first=%d second=%d stops=%d", first.Load(), second.Load(), stops)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if second.Load() != 2 {
			t.Fatal("quiet input kept publishing refreshes")
		}
	})
}

func TestInvalidationsDropPendingWorkWhenReopened(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var changed func()
		var stops int
		var oldCalls, newCalls atomic.Int32
		feed := events.NewInvalidations(func(notify func()) func() {
			changed = notify
			return func() { stops++ }
		})
		leave := feed.Subscribe(func() { oldCalls.Add(1) })
		late := changed
		late()
		leave()
		leave()

		release := feed.Subscribe(func() { newCalls.Add(1) })
		late()
		time.Sleep(time.Second)
		synctest.Wait()
		if oldCalls.Load() != 0 || newCalls.Load() != 0 || stops != 1 {
			t.Fatalf("retired events survived: old=%d new=%d stops=%d", oldCalls.Load(), newCalls.Load(), stops)
		}
		changed()
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		release()
		if newCalls.Load() != 1 || stops != 2 {
			t.Fatalf("fresh registration: calls=%d stops=%d", newCalls.Load(), stops)
		}
	})
}

func TestInvalidationsRefreshAnObservedReadWithinItsScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := access.NewSession("initial")
		defer session.SignOut()
		var fetches atomic.Int32
		reads := cache.NewScoped(session.Scope(), func(context.Context, string) (int32, error) {
			return fetches.Add(1), nil
		})
		defer reads.Close()
		defer reads.Retain("total")()
		defer reads.Retain("total")()
		synctest.Wait()

		var changed func()
		feed := events.NewInvalidations(func(notify func()) func() {
			changed = notify
			return func() {}
		})
		defer feed.Subscribe(func() { reads.Invalidate("total") })()
		for range 100 {
			changed()
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if got := reads.Snapshot("total"); !got.HasValue || got.Value != 2 || fetches.Load() != 2 {
			t.Fatalf("two callers sharing one invalidated read: fetches=%d state=%+v", fetches.Load(), got)
		}

		changed()
		session.SetPermissions("restricted")
		time.Sleep(time.Second)
		synctest.Wait()
		if got := reads.Snapshot("total"); got.HasValue || fetches.Load() != 2 {
			t.Fatalf("queued invalidation revived a retired read: fetches=%d state=%+v", fetches.Load(), got)
		}
	})
}
