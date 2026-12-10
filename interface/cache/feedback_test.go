package cache_test

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/loading"
)

func TestFeedbackDistinguishesInitialReadFromRefreshingAZeroValue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()
		c.Retain("summary")
		first := s.take(t, "summary")
		initial := c.Feedback("summary")
		if got := initial.Wait(t.Context(), time.Second); got != loading.InitialLoad {
			t.Fatalf("slow first read: %v", got)
		}
		first.reply <- answer{value: 0}
		<-initial.Changed
		if got := c.Snapshot("summary"); !got.HasValue || got.Loading || got.Value != 0 {
			t.Fatalf("first value on settlement: %+v", got)
		}

		idle := c.Feedback("summary")
		if got := idle.Wait(t.Context(), 0); got != loading.Quiet {
			t.Fatalf("after first value: %v", got)
		}
		select {
		case <-idle.Changed:
			t.Error("idle cache signaled before invalidation")
		default:
		}
		c.Invalidate("summary")
		select {
		case <-idle.Changed:
		default:
			t.Error("the invalidation did not wake the idle observer")
		}
		refresh := s.take(t, "summary")
		feedback := c.Feedback("summary")
		if got := feedback.Wait(t.Context(), time.Second); got != loading.Refresh {
			t.Fatalf("slow refresh of a zero value: %v", got)
		}
		if got := c.Snapshot("summary"); !got.HasValue || got.Value != 0 || !got.Loading {
			t.Errorf("cached value while refreshing: %+v", got)
		}
		if got := c.Feedback("other"); got.Changed != nil || got.WhenSlow != loading.Quiet {
			t.Error("another key inherited loading feedback")
		}
		failure := errors.New("unavailable")
		refresh.reply <- answer{err: failure}
		<-feedback.Changed
		if got := c.Snapshot("summary"); !got.HasValue || got.Loading || got.Err != failure {
			t.Errorf("failed refresh on settlement: %+v", got)
		}
		if got := c.Feedback("summary"); got.WhenSlow != loading.Quiet {
			t.Error("completed refresh still offers loading feedback")
		}
	})
}

func TestFastReadAndClosedCacheKeepFeedbackQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSource()
		defer close(s.stop)
		c := cache.New(s.fetch)
		defer c.Close()
		c.Retain("summary")
		first := s.take(t, "summary")
		initial := c.Feedback("summary")
		result := make(chan loading.Indicator, 1)
		go func() { result <- initial.Wait(t.Context(), time.Second) }()
		synctest.Wait()
		first.reply <- answer{value: 2}
		if got := <-result; got != loading.Quiet {
			t.Errorf("fast initial read: %v", got)
		}
		<-initial.Changed
		c.Invalidate("summary")
		refresh := s.take(t, "summary")
		feedback := c.Feedback("summary")
		go func() { result <- feedback.Wait(t.Context(), time.Second) }()
		synctest.Wait()
		c.Close()
		if got := <-result; got != loading.Quiet {
			t.Errorf("closing before grace expired: %v", got)
		}
		refresh.reply <- answer{value: 99}
		synctest.Wait()
		if got := c.Feedback("summary"); got.Changed != nil {
			t.Error("late refresh reopened a closed cache's feedback")
		}
	})
}
