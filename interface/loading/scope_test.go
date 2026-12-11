package loading_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/loading"
)

func TestRetiringAccessDropsLoadedAndInFlightResults(t *testing.T) {
	s := access.NewSession("initial")
	defer s.SignOut()
	answers := make(chan int, 1)
	started := make(chan struct{}, 1)
	read := loading.New(func(context.Context, string) (int, error) {
		started <- struct{}{}
		return <-answers, nil // A source can finish after cancellation.
	})
	answers <- 1
	<-read.Load(s.Scope().Context(), "same")
	<-started
	saved := read.Snapshot()
	first := read.Load(s.Scope().Context(), "same")
	<-started
	s.SetPermissions("reduced")
	answers <- 99
	<-first
	if _, err := json.Marshal(saved); err == nil {
		t.Error("snapshot captured under old access could still be sent")
	}
	if got := read.Snapshot(); got.HasValue || got.Value != 0 || got.Key != "" {
		t.Errorf("previous access remains readable: %+v", got)
	}
	answers <- 2
	<-read.Load(s.Scope().Context(), "same")
	<-started
	if got := read.Snapshot(); !got.HasValue || got.Value != 2 {
		t.Errorf("fresh read: %+v", got)
	}
	s.SignOut()
	if got := read.Snapshot(); got.HasValue || got.Key != "" {
		t.Error("a completed read outlived sign-out")
	}
}

func TestSingleReadAcrossCallers(t *testing.T) {
	for _, first := range []string{"submit", "typing"} {
		t.Run(first+" first", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := access.NewSession("current")
				defer session.SignOut()
				scope := session.Scope()
				refused := errors.New("read refused")
				started, finishOld := make(chan struct{}), make(chan struct{}, 1)
				defer close(finishOld)
				var keys []string
				read := loading.New(func(ctx context.Context, key string) (int, error) {
					if access.FromContext(ctx) != scope {
						t.Error("read dispatched outside the caller's access scope")
					}
					keys = append(keys, key)
					switch len(keys) {
					case 1:
						close(started)
						<-finishOld // A slow source can outlive the caller.
						return 99, nil
					case 2:
						return 88, refused
					default:
						return 7, nil
					}
				})

				submit := func(ctx context.Context) <-chan struct{} {
					return read.Load(ctx, "record")
				}
				typing := func(ctx context.Context) <-chan struct{} {
					read.LoadAfter(ctx, "re", time.Second)
					return read.LoadAfter(ctx, "record", time.Second)
				}
				old, current := submit, typing
				if first == "typing" {
					old, current = typing, submit
				}
				caller, leave := context.WithCancel(scope.Context())
				defer leave()
				old(caller)
				<-started
				<-current(scope.Context())
				leave()
				<-old(caller) // A queued edit or click after this caller closed.
				finishOld <- struct{}{}
				synctest.Wait()

				if s := read.Snapshot(); s.Key != "record" || s.Err != refused || s.Loading || s.HasValue || s.Value != 0 {
					t.Fatalf("late success or closed caller displaced the refusal: %+v", s)
				}
				<-current(scope.Context())
				if s := read.Snapshot(); s.Key != "record" || s.Err != nil || s.Loading || !s.HasValue || s.Value != 7 {
					t.Fatalf("remaining caller's retry: %+v", s)
				}
				if want := []string{"record", "record", "record"}; !slices.Equal(keys, want) {
					t.Errorf("requests %q, want %q", keys, want)
				}
			})
		})
	}
}
