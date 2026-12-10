package loading_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/loading"
)

func TestSlowInitialReadRevealsFeedbackOnlyAfterItsGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reply := make(chan int, 1)
		defer close(reply)
		read := loading.New(func(context.Context, string) (int, error) { return <-reply, nil })
		if f := read.Feedback(); f.Wait(t.Context(), 0) != loading.Quiet || f.Changed == nil {
			t.Fatal("idle loader indicated work")
		}
		done := read.Load(t.Context(), "key")
		f := read.Feedback()
		synctest.Wait()
		if got := f.Wait(t.Context(), 0); got != loading.InitialLoad {
			t.Fatalf("immediate policy: %v", got)
		}
		// A caller can attach partway through the same fetch.
		start := time.Now()
		time.Sleep(80 * time.Millisecond)
		if got := f.Wait(t.Context(), 100*time.Millisecond); got != loading.InitialLoad {
			t.Fatalf("slow read: %v", got)
		}
		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Errorf("revealed at %s from fetch start", elapsed)
		}
		if f.Changed != done {
			t.Error("indicator does not track the observed read")
		}
		reply <- 0
		<-f.Changed
		if got := f.Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("old indicator after completion: %v", got)
		}
		if s := read.Snapshot(); !s.HasValue || s.Value != 0 || s.Err != nil || s.Loading {
			t.Errorf("successful zero value: %+v", s)
		}
	})
}

func TestFastReadSettlesWithoutShowingAPlaceholder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("read failed")
		for _, err := range []error{nil, failure} {
			read := loading.New(func(context.Context, string) (int, error) {
				time.Sleep(time.Millisecond)
				return 7, err
			})
			read.Load(t.Context(), "key")
			f := read.Feedback()
			start := time.Now()
			if got := f.Wait(t.Context(), time.Second); got != loading.Quiet {
				t.Errorf("fast response showed %v", got)
			}
			<-f.Changed
			if s := read.Snapshot(); s.Err != err || s.HasValue != (err == nil) || s.Loading || time.Since(start) != time.Millisecond {
				t.Errorf("fast result=%+v elapsed=%v", s, time.Since(start))
			}
		}
	})
}

func TestFeedbackExcludesTypingDelayAndRetiresWithTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		read := loading.New(func(context.Context, string) (int, error) { <-release; return 1, nil })
		start := time.Now()
		read.LoadAfter(t.Context(), "same", time.Second)
		old := read.Feedback()
		if got := old.Wait(t.Context(), 100*time.Millisecond); got != loading.InitialLoad || time.Since(start) != 1100*time.Millisecond {
			t.Fatalf("delayed input feedback=%v elapsed=%v", got, time.Since(start))
		}
		read.Load(t.Context(), "same")
		fresh := read.Feedback()
		<-old.Changed
		if got := old.Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("replaced request showed %v", got)
		}
		observer, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if got := fresh.Wait(observer, time.Hour); got != loading.Quiet || !read.Snapshot().Loading {
			t.Errorf("observer timeout: feedback=%v state=%+v", got, read.Snapshot())
		}
		read.Clear()
		<-fresh.Changed
		if got := fresh.Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("cleared read showed %v", got)
		}
	})
}

func TestDeadlineEndsAnUncooperativeReadBeforeFeedback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		read := loading.New(func(context.Context, string) (int, error) { <-release; return 1, nil })
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		read.Load(ctx, "key")
		f := read.Feedback()
		if got := f.Wait(t.Context(), time.Second); got != loading.Quiet {
			t.Errorf("timed-out read showed %v", got)
		}
		<-f.Changed
		if s := read.Snapshot(); s.HasValue || s.Loading || s.Err != context.DeadlineExceeded {
			t.Errorf("deadline: %+v", s)
		}
	})
}

func TestIdleObserversWakeWhenAnotherCallerLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		read := loading.New(func(context.Context, string) (int, error) { <-release; return 1, nil })
		first, second := read.Feedback(), read.Feedback()
		read.Load(t.Context(), "key")
		for _, f := range []loading.Feedback{first, second} {
			select {
			case <-f.Changed:
			default:
				t.Fatal("an idle observer missed the start of a read")
			}
		}
		f := read.Feedback()
		if got := f.Wait(t.Context(), 0); got != loading.InitialLoad {
			t.Errorf("feedback after admission: %v", got)
		}
		read.Clear()
		select {
		case <-f.Changed:
		default:
			t.Error("observer missed the end of a retired read")
		}
	})
}
