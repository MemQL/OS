package events_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/events"
	"github.com/MemQL/OS/interface/response"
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
		const key = "total"
		original := session.Scope()
		late := make(chan struct{})
		defer close(late)
		var fetches atomic.Int32
		fetch := func(ctx context.Context, k string) (int, error) {
			n := fetches.Add(1)
			if k != key || access.FromContext(ctx) == nil {
				t.Errorf("unexpected unscoped read or key %q", k)
			}
			if access.FromContext(ctx) == original {
				if n <= 2 {
					return 39 + int(n), nil
				}
				<-late // This source can finish after its scope retires.
				return 42, nil
			}
			return 2, nil
		}

		captureBoth := func(scope *access.Scope, reads *cache.Cache[string, int]) [2]response.Reply {
			capture := func() response.Reply {
				return response.Call(scope.Context(), slog.New(slog.DiscardHandler), func(context.Context) (cache.Snapshot[int], error) {
					return reads.Snapshot(key), nil
				})
			}
			polled := capture()
			stop := reads.Retain(key) // The other caller opens on demand for each read.
			defer stop()
			return [2]response.Reply{polled, capture()}
		}
		check := func(replies [2]response.Reply, want int, allowed bool) {
			t.Helper()
			for caller, reply := range replies {
				wire, err := json.Marshal(reply)
				if err != nil {
					t.Fatal(err)
				}
				var result struct {
					Value *cache.Snapshot[int]
					Error *struct {
						ID string `json:"error_id"`
					}
				}
				if err := json.Unmarshal(wire, &result); err != nil {
					t.Fatal(err)
				}
				if allowed {
					if result.Error != nil || result.Value == nil || !result.Value.HasValue || result.Value.Value != want {
						t.Fatalf("caller %d: got %s, want value %d", caller, wire, want)
					}
				} else if result.Value != nil || result.Error == nil || result.Error.ID == "" {
					t.Fatalf("caller %d: retired reply exposed a value or lacked an error reference: %s", caller, wire)
				}
			}
		}

		old := cache.NewScoped(original, fetch)
		defer old.Close()
		defer old.Poll(key, time.Minute)()
		var changed func()
		feed := events.NewInvalidations(func(notify func()) func() {
			changed = notify
			return func() {}
		})
		defer feed.Subscribe(func() { old.Invalidate(key) })()
		synctest.Wait()
		before := captureBoth(original, old)
		check(before, 40, true)
		leave := old.Retain(key) // The on-demand caller stays through this burst.
		for range 100 {
			changed()
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		leave()
		check(captureBoth(original, old), 41, true)
		if got := fetches.Load(); got != 2 {
			t.Fatalf("initial read plus one shared refresh: %d reads", got)
		}

		changed()
		time.Sleep(time.Second)
		synctest.Wait()
		during := captureBoth(original, old)
		check(during, 41, true)
		if !old.Snapshot(key).Loading || fetches.Load() != 3 {
			t.Fatal("the old refresh must be in flight when access changes")
		}
		changed() // Another invalidation is still queued when this scope retires.
		session.SetPermissions("restricted")
		current := session.Scope()
		fresh := cache.NewScoped(current, fetch)
		defer fresh.Close()
		defer fresh.Poll(key, time.Minute)()
		synctest.Wait()
		check(captureBoth(current, fresh), 2, true)
		late <- struct{}{}
		time.Sleep(time.Second)
		synctest.Wait()
		check(before, 0, false)
		check(during, 0, false)
		check(captureBoth(original, old), 0, false)
		check(captureBoth(current, fresh), 2, true)
		if old.Snapshot(key).HasValue || fetches.Load() != 4 {
			t.Fatalf("retired cache regained data or scheduled a read: fetches=%d", fetches.Load())
		}
	})
}
