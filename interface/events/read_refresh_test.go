package events_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/events"
)

func TestRefreshCoalescesWithRecoveryAndKeepsANewerLiveValue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		calls := 0
		release := make(chan struct{}, 1)
		defer close(release)
		read := events.NewRead(src.listen, func(context.Context) (int, error) {
			calls++
			if calls == 2 {
				<-release
			}
			return calls, nil
		})

		leave := read.Subscribe(func() {})
		synctest.Wait()
		read.Refresh(time.Second) // Companion hint AFTER the initial read settled.
		synctest.Wait()
		if calls != 1 {
			t.Fatalf("initial recovery started %d fetches", calls)
		}
		time.Sleep(time.Second)
		read.Refresh(time.Second)
		synctest.Wait()
		if calls != 2 {
			t.Fatalf("separate wake: got %d fetches, want 2", calls)
		}
		time.Sleep(2 * time.Second)
		read.Refresh(time.Second) // Joins the slow read.
		src.emit(9)
		release <- struct{}{}
		synctest.Wait()
		read.Refresh(time.Second) // Companion of the hint that joined the slow read.
		synctest.Wait()
		if got := read.Snapshot(); calls != 2 || !got.Current || got.Value != 9 {
			t.Fatalf("after late success and companion: fetches=%d state=%+v", calls, got)
		}
		time.Sleep(time.Second)
		read.Refresh(time.Second)
		synctest.Wait()
		if got := read.Snapshot(); calls != 3 || got.Value != 3 || len(src.listeners) != 1 {
			t.Errorf("next wake: fetches=%d listeners=%d state=%+v", calls, len(src.listeners), got)
		}
		leave()
		read.Refresh(0)
		synctest.Wait()
		if calls != 3 || src.stops != 1 {
			t.Errorf("unobserved read: fetches=%d stops=%d", calls, src.stops)
		}
	})
}

func TestRefreshWaitsForRegistrationAndReconnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		opening, opened := make(chan struct{}), make(chan struct{}, 1)
		defer close(opened)
		calls := 0
		read := events.NewRead(func(next func(int)) func() {
			stop := src.listen(next)
			if len(src.listeners) == 1 {
				close(opening)
				<-opened
			}
			return stop
		}, func(context.Context) (int, error) { calls++; return calls, nil })
		release := make(chan func(), 1)
		go func() { release <- read.Subscribe(func() {}) }()
		<-opening
		read.Refresh(0)
		synctest.Wait()
		if calls != 0 {
			t.Error("read before listener registration finished")
		}
		opened <- struct{}{}
		leave := <-release
		defer leave()
		synctest.Wait()
		read.SetConnected(false)
		time.Sleep(5 * time.Second)
		read.Refresh(time.Second)
		synctest.Wait()
		if calls != 1 {
			t.Errorf("offline read: fetches=%d", calls)
		}
		read.SetConnected(true)
		synctest.Wait()
		read.Refresh(time.Second)
		synctest.Wait()
		if calls != 2 || len(src.listeners) != 2 {
			t.Errorf("reconnection and companion: fetches=%d opens=%d", calls, len(src.listeners))
		}
	})
}
