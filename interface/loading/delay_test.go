package loading_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/loading"
)

func TestTypingFetchesOnlyAfterTheLastEditSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const pause = 250 * time.Millisecond
		calls := make(chan string, 3)
		l := loading.New(func(_ context.Context, key string) (string, error) {
			calls <- key
			return key, nil
		})
		var done <-chan struct{}
		for _, term := range []string{"r", "re", "red "} {
			done = l.LoadAfter(t.Context(), term, pause)
			time.Sleep(pause - time.Millisecond)
			synctest.Wait()
			if len(calls) != 0 {
				t.Fatalf("fetched %q before final edit settled", <-calls)
			}
		}
		if s := l.Snapshot(); s.Key != "red " || !s.Loading || s.HasValue {
			t.Fatalf("while waiting for the pause: %+v", s)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("latest read did not finish at its configured delay")
		}
		got := l.Snapshot()
		if n := len(calls); n != 1 {
			t.Fatalf("got %d fetches, want one", n)
		}
		if key := <-calls; key != "red " || !got.HasValue || got.Loading || got.Err != nil || got.Value != "red " {
			t.Errorf("settled search: fetched %q, snapshot=%+v", key, got)
		}
	})
}

func TestSubmittingWhileTypingRunsImmediatelyAndOnlyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		l := loading.New(func(_ context.Context, key string) (string, error) {
			calls++
			return key, nil
		})
		delayed := l.LoadAfter(t.Context(), "ready", time.Hour)
		synctest.Wait()
		immediate := l.Load(t.Context(), "ready")
		synctest.Wait()
		select {
		case <-delayed:
		default:
			t.Fatal("explicit submit left the old request pending")
		}
		select {
		case <-immediate:
		default:
			t.Fatal("explicit submit waited for the typing pause")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := l.Snapshot(); calls != 1 || !got.HasValue || got.Value != "ready" {
			t.Errorf("after submit and the original delay: calls=%d snapshot=%+v", calls, got)
		}
	})
}

func TestNewEditRejectsAnOldReplyDuringThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var old context.Context
		l := loading.New(func(ctx context.Context, key string) (string, error) {
			if key == "old" {
				old = ctx
				<-release
			}
			return key, nil
		})
		l.Load(t.Context(), "old")
		synctest.Wait()
		done := l.LoadAfter(t.Context(), "", time.Second)
		if old.Err() != context.Canceled {
			t.Error("new input did not cancel the previous fetch")
		}
		close(release)
		synctest.Wait()
		if got := l.Snapshot(); got.Key != "" || got.HasValue || !got.Loading || got.Err != nil {
			t.Errorf("old result published during the pause: %+v", got)
		}
		<-done
		if got := l.Snapshot(); !got.HasValue || got.Value != "" || got.Err != nil {
			t.Errorf("clearing the text did not deliver the empty query: %+v", got)
		}
	})
}

func TestDelayedReadCanEndBeforeContactingTheSource(t *testing.T) {
	for _, clear := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			l := loading.New(func(context.Context, string) (int, error) {
				t.Error("retired input reached the source")
				return 1, nil
			})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := l.LoadAfter(ctx, "retired", time.Minute)
			synctest.Wait()
			if clear {
				l.Clear()
			} else {
				time.Sleep(time.Second)
			}
			synctest.Wait()
			select {
			case <-done:
			default:
				t.Fatal("retired input kept its waiter")
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			want := loading.Snapshot[string, int]{}
			if !clear {
				want.Key, want.Err = "retired", context.DeadlineExceeded
			}
			if got := l.Snapshot(); got != want {
				t.Errorf("after retirement: got %+v, want %+v", got, want)
			}
		})
	}
}
