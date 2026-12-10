package cache_test

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/cache"
)

func TestQueuedRefreshWaitsForSuccessBeforePublishingAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()
		leave := c.Retain("summary")
		s.take(t, "summary").reply <- answer{value: 4}
		s.quiet(t)

		c.Invalidate("summary")
		refresh := s.take(t, "summary")
		if _, err := json.Marshal(c.Snapshot("summary")); err != nil {
			t.Fatalf("healthy refresh hid the last good value: %v", err)
		}
		c.Invalidate("summary") // Queue a second read before the refusal arrives.
		refresh.reply <- answer{err: errors.New("read refused")}
		retry := s.take(t, "summary")
		checkHeld := func() {
			t.Helper()
			state := c.Snapshot("summary")
			if !state.HasValue || state.Value != 4 || state.Err != nil {
				t.Fatalf("unexpected local recovery state: %+v", state)
			}
			if _, err := json.Marshal(state); err == nil {
				t.Error("retained value became public before recovery")
			}
		}
		checkHeld()
		leave()
		checkHeld()
		defer c.Retain("summary")()
		fresh := s.take(t, "summary")
		retry.reply <- answer{value: 8} // This fetch was canceled on release.
		s.quiet(t)
		checkHeld()
		fresh.reply <- answer{value: 0}
		s.quiet(t)
		state := c.Snapshot("summary")
		if !state.HasValue || state.Value != 0 || state.Loading {
			t.Fatalf("failed to install the new value: %+v", state)
		}
		if _, err := json.Marshal(state); err != nil {
			t.Fatalf("successful retry still withheld: %v", err)
		}
	})
}
