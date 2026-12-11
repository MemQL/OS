package loading_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/loading"
)

func TestCancellationSettlesBeforeSlowFetchReturns(t *testing.T) {
	for _, reason := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(reason.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var fetching context.Context
				release := make(chan struct{})
				loader := loading.New(func(ctx context.Context, key string) (string, error) {
					fetching = ctx
					<-release // The transport returns success even after cancellation.
					return key, nil
				})
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				done := loader.Load(ctx, "request")
				synctest.Wait()
				if reason == context.Canceled {
					cancel()
				} else {
					time.Sleep(time.Second)
				}
				synctest.Wait()
				if fetching == nil || !errors.Is(fetching.Err(), reason) {
					t.Error("fetch context did not receive the cancellation")
				}
				select {
				case <-done:
				default:
					t.Error("load stayed pending after cancellation")
				}
				got := loader.Snapshot()
				if got.Loading || got.HasValue || !errors.Is(got.Err, reason) {
					t.Errorf("on cancellation: %+v", got)
				}
				close(release)
				synctest.Wait()
				got = loader.Snapshot()
				if got.Loading || got.HasValue || !errors.Is(got.Err, reason) {
					t.Errorf("after late success: %+v", got)
				}
			})
		})
	}
}

func TestClearCancelsAndLoaderCanBeReused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var oldContext context.Context
		loader := loading.New(func(ctx context.Context, key string) (string, error) {
			if key == "previous" {
				oldContext = ctx
				<-release
			}
			return key, nil
		})
		loader.Load(t.Context(), "previous")
		synctest.Wait()
		loader.Clear()
		synctest.Wait()
		if oldContext == nil || oldContext.Err() != context.Canceled {
			t.Error("clearing the loader did not cancel the fetch")
		}
		if got := loader.Snapshot(); got.Key != "" || got.Value != "" || got.HasValue || got.Loading || got.Err != nil {
			t.Errorf("cleared snapshot: %+v", got)
		}
		loader.Load(t.Context(), "next")
		synctest.Wait()
		close(release)
		synctest.Wait()
		if got := loader.Snapshot(); got.Key != "next" || got.Value != "next" || !got.HasValue || got.Loading || got.Err != nil {
			t.Errorf("after reuse and late completion: %+v", got)
		}
	})
}

func TestClosedCallerCannotReplaceCurrentRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, closeOld := context.WithCancel(t.Context())
		closeOld()
		source := make(chan string)
		defer close(source)
		read := loading.New(func(ctx context.Context, key string) (string, error) {
			if key != "current" {
				t.Errorf("closed caller dispatched %q", key)
			}
			select {
			case value := <-source:
				return value, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
		current := read.Load(t.Context(), "current")
		synctest.Wait()
		<-read.LoadAfter(old, "late input", time.Second)
		synctest.Wait()
		if got := read.Snapshot(); !got.Loading || got.Key != "current" || got.Err != nil {
			t.Fatalf("old input displaced the current read: %+v", got)
		}
		source <- "result"
		<-current
		<-read.Load(old, "late retry")
		if got := read.Snapshot(); !got.HasValue || got.Value != "result" || got.Key != "current" || got.Err != nil {
			t.Errorf("old retry displaced the completed read: %+v", got)
		}
	})
}
