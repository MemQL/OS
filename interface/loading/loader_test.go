package loading_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/loading"
)

func TestSlowResponseCannotOverwriteNewerResponse(t *testing.T) {
	failure := errors.New("read failed")
	for _, tc := range []struct {
		name   string
		oldErr error
		newErr error
	}{
		{name: "late success"},
		{name: "late failure", oldErr: failure},
		{name: "newer failure", newErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var first context.Context
				finishFirst := make(chan struct{})
				loader := loading.New(func(ctx context.Context, _ string) (int, error) {
					if first == nil {
						first = ctx
						<-finishFirst // The source ignores cancellation.
						return 1, tc.oldErr
					}
					return 2, tc.newErr
				})

				oldDone := loader.Load(t.Context(), "record")
				synctest.Wait()
				// Repeating the same key still starts a newer request.
				<-loader.Load(t.Context(), "record")
				if first.Err() != context.Canceled {
					t.Error("the second load did not cancel the first")
				}
				select {
				case <-oldDone:
				default:
					t.Error("the replaced load still has a waiter")
				}
				close(finishFirst)
				synctest.Wait()

				want := loading.Snapshot[string, int]{Key: "record", Err: tc.newErr}
				if tc.newErr == nil {
					want.Value, want.HasValue = 2, true
				}
				if got := loader.Snapshot(); got != want {
					t.Errorf("after the slow response: got %+v, want %+v", got, want)
				}
			})
		})
	}
}

func TestSwitchingIdentityClearsPriorDataWhileLoading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type key struct{ session, record string }
		prior := key{"first", "shared"}
		current := key{"second", "shared"}
		refresh := make(chan int, 1)
		next := make(chan int, 1)
		loader := loading.New(func(_ context.Context, k key) (int, error) {
			if k == prior {
				return <-refresh, nil
			}
			return <-next, nil
		})

		refresh <- 7
		<-loader.Load(t.Context(), prior)
		if got := loader.Snapshot(); !got.HasValue || got.Value != 7 {
			t.Fatalf("first session read: %+v", got)
		}
		loader.Load(t.Context(), prior)
		synctest.Wait()
		done := loader.Load(t.Context(), current)
		want := loading.Snapshot[key, int]{Key: current, Loading: true}
		if got := loader.Snapshot(); got != want {
			t.Errorf("on switching sessions: got %+v, want %+v", got, want)
		}
		refresh <- 8
		synctest.Wait()
		if got := loader.Snapshot(); got != want {
			t.Errorf("old session returned during new load: got %+v, want %+v", got, want)
		}
		select {
		case <-done:
			t.Error("the old response completed the new load")
		default:
		}
		next <- 0
		<-done
		want = loading.Snapshot[key, int]{Key: current, HasValue: true, Value: 0}
		if got := loader.Snapshot(); got != want {
			t.Errorf("new session read: got %+v, want %+v", got, want)
		}
	})
}
