package events_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/events"
)

func TestRetiredFetchCannotReplaceNewRead(t *testing.T) {
	for _, cycle := range []string{"reconnect", "release and reopen"} {
		t.Run(cycle, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var src source
				var calls int
				var oldContext context.Context
				finish := make(chan struct{})
				read := events.NewRead(src.listen, func(ctx context.Context) (int, error) {
					calls++
					if calls == 1 {
						oldContext = ctx
						<-finish // Model a transport that completes even after cancellation.
						return 1, nil
					}
					return 2, nil
				})

				leave := read.Subscribe(func() {})
				synctest.Wait()
				if cycle == "reconnect" {
					read.SetConnected(false)
					read.SetConnected(true)
				} else {
					leave()
					leave = read.Subscribe(func() {})
				}
				defer leave()
				synctest.Wait()
				if oldContext == nil || oldContext.Err() == nil {
					t.Error("retiring the source did not cancel its fetch")
				}
				close(finish)
				synctest.Wait()
				got := read.Snapshot()
				if calls != 2 || !got.HasValue || !got.Current || got.Value != 2 || got.Err != nil {
					t.Fatalf("after late completion: calls=%d snapshot=%+v", calls, got)
				}
			})
		})
	}
}

func TestLiveSnapshotWinsOverPendingFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		finish := make(chan struct{})
		read := events.NewRead(src.listen, func(context.Context) (int, error) {
			<-finish
			return 1, nil
		})
		leave := read.Subscribe(func() {})
		defer leave()
		synctest.Wait()
		src.emit(2)
		close(finish)
		synctest.Wait()
		got := read.Snapshot()
		if !got.HasValue || !got.Current || got.Value != 2 || got.Err != nil {
			t.Fatalf("late fetch replaced the live snapshot: %+v", got)
		}
	})
}

func TestFailedRecoveryKeepsValueAndRetriesOnSameListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		var calls int
		finishRetry := make(chan struct{})
		failure := errors.New("read unavailable")
		read := events.NewRead(src.listen, func(context.Context) (int, error) {
			calls++
			if calls == 2 {
				return 0, failure
			}
			if calls == 3 {
				<-finishRetry
			}
			return calls, nil
		})
		leave := read.Subscribe(func() {})
		defer leave()
		synctest.Wait()
		read.SetConnected(false)
		read.SetConnected(true)
		synctest.Wait()
		got := read.Snapshot()
		if calls != 2 || !got.HasValue || got.Value != 1 || got.Current || !errors.Is(got.Err, failure) {
			t.Fatalf("failed recovery: calls=%d snapshot=%+v", calls, got)
		}

		read.Retry()
		synctest.Wait()
		read.Retry()
		close(finishRetry)
		synctest.Wait()
		got = read.Snapshot()
		if calls != 3 || !got.HasValue || got.Value != 3 || !got.Current || got.Err != nil {
			t.Fatalf("explicit retry: calls=%d snapshot=%+v", calls, got)
		}
		if len(src.listeners) != 2 || src.stops != 1 {
			t.Fatalf("retry reopened the source: registrations=%d releases=%d", len(src.listeners), src.stops)
		}
	})
}

func TestReconnectWhileRetiredListenerIsStillOpening(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		opening, finish := make(chan struct{}), make(chan struct{})
		reads := 0
		read := events.NewRead(func(receive func(int)) func() {
			stop := src.listen(receive)
			if len(src.listeners) == 1 {
				close(opening)
				<-finish
				receive(99) // The old connection completes after the new one.
			}
			return stop
		}, func(context.Context) (int, error) {
			reads++
			return 2, nil
		})
		release := make(chan func(), 1)
		go func() { release <- read.Subscribe(func() {}) }()
		<-opening
		read.SetConnected(false)
		read.SetConnected(true)
		synctest.Wait()
		close(finish)
		leave := <-release
		synctest.Wait()
		got := read.Snapshot()
		if !got.Current || got.Value != 2 || reads != 1 || src.stops != 1 || src.listeners[0] != nil {
			t.Errorf("after late registration: snapshot=%+v reads=%d releases=%d", got, reads, src.stops)
		}
		leave()
		if len(src.listeners) != 2 || src.stops != 2 || src.listeners[1] != nil {
			t.Fatalf("final cleanup: opens=%d releases=%d", len(src.listeners), src.stops)
		}
	})
}
