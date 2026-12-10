package cache_test

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/cache"
)

func TestPollWaitsFromSettlementAndKeepsValueThroughFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		const interval = 10 * time.Second
		leave := c.Retain("records")
		defer leave()
		first := s.take(t, "records")
		stop := c.Poll("records", interval)
		defer stop()
		time.Sleep(4 * interval)
		s.quiet(t)
		first.reply <- answer{value: 0}
		s.quiet(t)

		time.Sleep(interval - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		refresh := s.take(t, "records")
		time.Sleep(3 * interval)
		s.quiet(t)
		failure := errors.New("unavailable")
		refresh.reply <- answer{value: 99, err: failure}
		s.quiet(t)
		if state := c.Snapshot("records"); !state.HasValue || state.Value != 0 || state.Loading || state.Err != failure {
			t.Fatalf("after failed refresh: %+v", state)
		}
		time.Sleep(interval - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		s.take(t, "records").reply <- answer{value: 2}
		s.quiet(t)
		if state := c.Snapshot("records"); !state.HasValue || state.Value != 2 || state.Loading || state.Err != nil {
			t.Fatalf("after recovery: %+v", state)
		}
	})
}

func TestPollUsesFastestRetainedInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		long := c.Poll("records", 12*time.Second)
		s.take(t, "records").reply <- answer{value: 1}
		s.quiet(t)
		time.Sleep(time.Second)
		fast := c.Poll("records", 4*time.Second)
		otherFast := c.Poll("records", 4*time.Second)
		fast()
		fast()
		time.Sleep(3*time.Second - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		s.take(t, "records").reply <- answer{value: 2}
		s.quiet(t)

		time.Sleep(time.Second)
		otherFast()
		time.Sleep(11*time.Second - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		s.take(t, "records").reply <- answer{value: 3}
		s.quiet(t)

		// An ordinary observer keeps the value without keeping a poll timer.
		defer c.Retain("records")()
		long()
		time.Sleep(time.Hour)
		s.quiet(t)
	})
}

func TestPollOnReturnChecksAgeOfCachedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		const interval = time.Minute
		stop := c.Retain("records")
		s.take(t, "records").reply <- answer{value: 4}
		s.quiet(t)
		stop()
		time.Sleep(interval / 2)
		stop = c.Poll("records", interval)
		time.Sleep(interval/2 - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		s.take(t, "records").reply <- answer{value: 5}
		s.quiet(t)
		stop()
		time.Sleep(2 * interval)
		s.quiet(t)
		stop = c.Poll("records", interval)
		reopened := s.take(t, "records")
		if state := c.Snapshot("records"); !state.Loading || !state.HasValue || state.Value != 5 {
			t.Fatalf("while refreshing on return: %+v", state)
		}
		stop()
		if reopened.ctx.Err() == nil {
			t.Fatal("last polling caller left its read running")
		}
		reopened.reply <- answer{value: 99}
		s.quiet(t)
		if state := c.Snapshot("records"); state.Loading || !state.HasValue || state.Value != 5 {
			t.Fatalf("late reply after release: %+v", state)
		}
	})
}

func TestPollSharesInvalidationAndRestartsIntervalAfterFollowup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		const interval = 10 * time.Second
		defer c.Poll("records", interval)()
		s.take(t, "records").reply <- answer{value: 1}
		s.quiet(t)
		time.Sleep(interval - time.Second)
		c.Invalidate("records")
		change := s.take(t, "records")
		time.Sleep(2 * interval)
		s.quiet(t)
		change.reply <- answer{value: 2}
		s.quiet(t)
		time.Sleep(interval)
		timed := s.take(t, "records")
		c.Invalidate("records")
		c.Invalidate("records")
		timed.reply <- answer{value: 3}
		s.take(t, "records").reply <- answer{value: 4}
		s.quiet(t)
		time.Sleep(interval - time.Nanosecond)
		s.quiet(t)
		time.Sleep(time.Nanosecond)
		s.take(t, "records").reply <- answer{value: 5}
		s.quiet(t)
	})
}

func TestPollCanBeDisabledAndCloseStopsPendingTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		defer c.Poll("manual", 0)()
		defer c.Poll("manual", -time.Second)()
		s.take(t, "manual").reply <- answer{value: 1}
		s.quiet(t)
		time.Sleep(time.Hour)
		s.quiet(t)

		release := c.Poll("periodic", time.Minute)
		s.take(t, "periodic").reply <- answer{value: 2}
		s.quiet(t)
		c.Close()
		release()
		c.Poll("periodic", time.Minute)()
		time.Sleep(time.Hour)
		s.quiet(t)
		if state := c.Snapshot("periodic"); state.HasValue || state.Loading || state.Changed != nil {
			t.Fatalf("after close: %+v", state)
		}
	})
}
