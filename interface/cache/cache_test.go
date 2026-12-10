package cache_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/cache"
)

type answer struct {
	value int
	err   error
}

type request struct {
	key   string
	ctx   context.Context
	reply chan answer
}

// The source can complete a read even after the cache has canceled it.
type source struct {
	calls chan request
	stop  chan struct{}
}

func newSource() *source {
	return &source{calls: make(chan request, 100), stop: make(chan struct{})}
}

func (s *source) fetch(ctx context.Context, key string) (int, error) {
	call := request{key: key, ctx: ctx, reply: make(chan answer, 1)}
	s.calls <- call
	select {
	case a := <-call.reply:
		return a.value, a.err
	case <-s.stop:
		return 0, context.Canceled
	}
}

func (s *source) take(t *testing.T, key string) request {
	t.Helper()
	synctest.Wait()
	select {
	case call := <-s.calls:
		if call.key != key {
			t.Fatalf("requested %q, want %q", call.key, key)
		}
		return call
	default:
		t.Fatalf("missing read of %q", key)
		return request{}
	}
}

func (s *source) quiet(t *testing.T) {
	t.Helper()
	synctest.Wait()
	select {
	case call := <-s.calls:
		t.Fatalf("unexpected read of %q", call.key)
	default:
	}
}

func TestCallersShareReadAndCoalesceInvalidations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()

		var release [2]func()
		var group sync.WaitGroup
		for i := range release {
			group.Go(func() { release[i] = c.Retain("records") })
		}
		group.Wait()
		first := s.take(t, "records")
		before := c.Snapshot("records")
		if !before.Loading || before.HasValue {
			t.Fatalf("before first response: %+v", before)
		}
		for range 100 {
			c.Invalidate("records")
		}
		release[0]()
		release[0]()
		if first.ctx.Err() != nil {
			t.Error("one release canceled the remaining caller's read")
		}
		s.quiet(t)
		first.reply <- answer{value: 0}
		next := s.take(t, "records")
		select {
		case <-before.Changed:
		default:
			t.Error("a waiter missed the first value")
		}
		if got := c.Snapshot("records"); !got.HasValue || got.Value != 0 || !got.Loading || got.Err != nil {
			t.Fatalf("during follow-up read: %+v", got)
		}
		next.reply <- answer{value: 2}
		s.quiet(t)
		release[1]()

		reopened := c.Retain("records")
		defer reopened()
		if got := c.Snapshot("records"); !got.HasValue || got.Value != 2 || got.Loading || got.Err != nil {
			t.Fatalf("reopened read: %+v", got)
		}
		s.quiet(t)
	})
}

func TestLastReleaseCancelsAndFencesLateReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()
		leave := c.Retain("first")
		old := s.take(t, "first")
		c.Invalidate("first")
		leave()
		if !errors.Is(old.ctx.Err(), context.Canceled) {
			t.Fatal("the last caller left its read running")
		}

		c.Retain("second")
		s.take(t, "second").reply <- answer{value: 7}
		c.Retain("first")
		fresh := s.take(t, "first")
		old.reply <- answer{value: 99}
		s.quiet(t)
		if got := c.Snapshot("first"); !got.Loading || got.HasValue {
			t.Errorf("late result crossed into reopened read: %+v", got)
		}
		if got := c.Snapshot("second"); !got.HasValue || got.Value != 7 {
			t.Errorf("independent key: %+v", got)
		}
		fresh.reply <- answer{value: 1}
		s.quiet(t)
		if got := c.Snapshot("first"); !got.HasValue || got.Value != 1 || got.Loading {
			t.Errorf("fresh read: %+v", got)
		}
	})
}

func TestInvalidationWhileAwayRefreshesOnReturnAndFailureCanRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()
		leave := c.Retain("summary")
		s.take(t, "summary").reply <- answer{value: 3}
		s.quiet(t)
		leave()
		for range 5 {
			c.Invalidate("summary")
		}
		s.quiet(t)
		c.Retain("summary")
		refresh := s.take(t, "summary")
		if got := c.Snapshot("summary"); !got.HasValue || got.Value != 3 || !got.Loading {
			t.Errorf("cached value during refresh: %+v", got)
		}
		failure := errors.New("unavailable")
		refresh.reply <- answer{value: 88, err: failure}
		s.quiet(t)
		if got := c.Snapshot("summary"); got.Err != failure || !got.HasValue || got.Value != 3 || got.Loading {
			t.Errorf("after refresh failure: %+v", got)
		}
		c.Invalidate("summary")
		s.take(t, "summary").reply <- answer{value: 4}
		s.quiet(t)
		if got := c.Snapshot("summary"); got.Err != nil || !got.HasValue || got.Value != 4 || got.Loading {
			t.Errorf("after retry: %+v", got)
		}
	})
}

func TestCloseForgetsSessionAndWakesWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		first := cache.New(s.fetch)
		second := cache.New(s.fetch)
		defer second.Close()
		leave := first.Retain("same")
		s.take(t, "same").reply <- answer{value: 1}
		s.quiet(t)
		first.Invalidate("same")
		old := s.take(t, "same")
		wait := first.Snapshot("same").Changed

		second.Retain("same")
		s.take(t, "same").reply <- answer{value: 2}
		first.Close()
		first.Close()
		leave()
		select {
		case <-wait:
		default:
			t.Error("closing the session did not wake its waiter")
		}
		if old.ctx.Err() != context.Canceled {
			t.Error("closing the session kept its fetch running")
		}
		old.reply <- answer{value: 99}
		first.Retain("same")()
		first.Invalidate("same")
		s.quiet(t)
		if got := first.Snapshot("same"); got.HasValue || got.Loading || got.Err != nil || got.Changed != nil {
			t.Errorf("after closing: %+v", got)
		}
		if got := second.Snapshot("same"); !got.HasValue || got.Value != 2 || got.Loading {
			t.Errorf("other session: %+v", got)
		}
	})
}
