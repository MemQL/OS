package events_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/events"
	"github.com/MemQL/OS/interface/loading"
)

func TestLiveValueSettlesInitialFeedbackBeforeLateFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		reply := make(chan struct{})
		defer close(reply)
		r := events.NewRead(src.listen, func(context.Context) (int, error) {
			<-reply
			return 99, nil
		})
		leave := r.Subscribe(func() {})
		defer leave()
		f := r.Feedback()
		if got := f.Wait(t.Context(), 0); got != loading.InitialLoad {
			t.Errorf("initial feedback = %v", got)
		}
		src.emit(0)
		select {
		case <-f.Changed:
		default:
			t.Error("live delivery left the initial feedback active")
		}
		if got := r.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("after live delivery: feedback = %v", got)
		}
		reply <- struct{}{}
		synctest.Wait()
		if s := r.Snapshot(); s.Value != 0 || !s.HasValue || !s.Current {
			t.Errorf("late read disturbed the live zero value: %+v", s)
		}
	})
}

func TestRefreshFeedbackUsesOriginalStartAndSettlesOnFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		replies := make(chan error, 2)
		defer close(replies)
		replies <- nil
		r := events.NewRead(src.listen, func(context.Context) (int, error) { return 0, <-replies })
		leave := r.Subscribe(func() {})
		defer leave()
		synctest.Wait()
		r.Refresh(0)
		time.Sleep(8 * time.Millisecond)
		r.Refresh(0) // Joining a fetch must not restart its reveal clock.
		t0 := time.Now()
		f := r.Feedback()
		if got := f.Wait(t.Context(), 10*time.Millisecond); got != loading.Refresh || time.Since(t0) != 2*time.Millisecond {
			t.Errorf("retained zero: feedback=%v, remaining wait=%v", got, time.Since(t0))
		}
		failure := errors.New("read failed")
		replies <- failure
		synctest.Wait()
		select {
		case <-f.Changed:
		default:
			t.Error("failure left refresh feedback active")
		}
		if got := r.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("feedback after failure = %v", got)
		}
		if s := r.Snapshot(); s.Err != failure || !s.HasValue || s.Value != 0 {
			t.Errorf("failed refresh: %+v", s)
		}
	})
}

func TestRetiringAReadSettlesFeedbackWithoutWaitingForTheSource(t *testing.T) {
	for _, reason := range []string{"disconnected", "parked", "released"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var src source
				release := make(chan struct{})
				defer close(release)
				r := events.NewRead(src.listen, func(context.Context) (int, error) {
					<-release
					return 1, nil
				})
				leave := r.Subscribe(func() {})
				defer leave()
				f := r.Feedback()
				switch reason {
				case "disconnected":
					r.SetConnected(false)
				case "parked":
					r.SetActive(false)
				case "released":
					leave()
				}
				select {
				case <-f.Changed:
				default:
					t.Error("retired feedback still pending")
				}
				if got := r.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
					t.Errorf("feedback for unavailable read = %v", got)
				}
			})
		})
	}
}

func TestRegistrationDoesNotStartLoadingFeedback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		register := make(chan struct{})
		task := make(chan func(), 1)
		r := events.NewRead(func(receive func(int)) func() {
			<-register
			return src.listen(receive)
		}, func(context.Context) (int, error) { return 0, nil })
		go func() { task <- r.Subscribe(func() {}) }()
		synctest.Wait()
		if got := r.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("feedback before source registration = %v", got)
		}
		close(register)
		leave := <-task
		defer leave()
		synctest.Wait()
		if got := r.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
			t.Errorf("feedback after success = %v", got)
		}
	})
}

func TestIdleFeedbackWakesWhenARefreshStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		replies := make(chan int, 1)
		defer close(replies)
		replies <- 0
		r := events.NewRead(src.listen, func(context.Context) (int, error) { return <-replies, nil })
		leave := r.Subscribe(func() {})
		defer leave()
		synctest.Wait()
		idle := r.Feedback()
		other := r.Feedback()
		if idle.Wait(t.Context(), 0) != loading.Quiet || idle.Changed != other.Changed {
			t.Fatal("idle observers must share the same quiet state")
		}
		select {
		case <-idle.Changed:
			t.Error("idle read woke before the next fetch")
		default:
		}
		r.Refresh(0)
		select {
		case <-idle.Changed:
		default:
			t.Error("refresh admission did not wake idle observers")
		}
		active := r.Feedback()
		if got := active.Wait(t.Context(), 0); got != loading.Refresh {
			t.Errorf("after refresh admission: feedback=%v", got)
		}
		replies <- 1
		synctest.Wait()
		next := r.Feedback()
		if next.Changed == nil || next.Changed == idle.Changed || next.Changed == active.Changed {
			t.Error("returning to idle failed to start a new observation")
		}
	})
}
