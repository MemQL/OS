package events_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/events"
)

func TestLiveReadRetiresWithCapturedAccess(t *testing.T) {
	for _, transition := range []string{"sign out", "change permissions"} {
		t.Run(transition, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := access.NewSession("initial")
				scope := session.Scope()
				var src source
				active := make(chan context.Context, 1)
				ret := make(chan int, 1)
				defer close(ret)
				r := events.NewScopedRead(scope, src.listen, func(ctx context.Context) (int, error) {
					active <- ctx
					return <-ret, nil // A delayed response may arrive after cancellation.
				})
				notifications := 0
				leave := r.Subscribe(func() { notifications++ })
				defer leave()
				<-active
				callback := src.listeners[0]
				callback(1)
				before := r.Snapshot()
				if !before.Current || before.Value != 1 {
					t.Fatalf("before retirement: %+v", before)
				}

				// Start a refresh after this live update, so its eventual reply is
				// eligible to change the value if the scope is still current.
				ret <- 3
				synctest.Wait()
				r.Refresh(0)
				ctx := <-active
				if transition == "sign out" {
					session.SignOut()
				} else {
					session.SetPermissions("restricted")
				}
				if s := r.Snapshot(); s.HasValue || s.Current || s.Value != 0 {
					t.Fatalf("retired read remained observable: %+v", s)
				}
				if _, err := json.Marshal(before); err == nil {
					t.Error("snapshot captured before retirement was published")
				}
				synctest.Wait()
				if ctx.Err() == nil || src.stops != 1 {
					t.Errorf("source still active: canceled=%v stops=%d", ctx.Err(), src.stops)
				}
				n := notifications
				callback(8)
				ret <- 9
				synctest.Wait()
				if s := r.Snapshot(); s.HasValue || s.Value != 0 || notifications != n {
					t.Fatalf("late response changed retired read: %+v notifications=%d, want %d", s, notifications, n)
				}
				r.SetConnected(false)
				r.SetConnected(true)
				r.Refresh(0)
				synctest.Wait()
				if len(src.listeners) != 1 {
					t.Fatal("retired subscription reconnected")
				}

				if transition == "sign out" {
					session = access.NewSession("initial")
				}
				var freshSource source
				fresh := events.NewScopedRead(session.Scope(), freshSource.listen, func(context.Context) (int, error) { return 2, nil })
				defer fresh.Subscribe(func() {})()
				synctest.Wait()
				if s := fresh.Snapshot(); !s.Current || s.Value != 2 {
					t.Fatalf("fresh read: %+v", s)
				}
			})
		})
	}
}

func TestLiveReadRejectsMissingScope(t *testing.T) {
	var src source
	r := events.NewScopedRead(nil, src.listen, func(context.Context) (int, error) {
		t.Error("read without access")
		return 1, nil
	})
	defer r.Subscribe(func() {})()
	if len(src.listeners) != 0 {
		t.Fatal("registered without access")
	}
	if _, err := json.Marshal(r.Snapshot()); err == nil {
		t.Error("published without access")
	}
}

func TestAccessChangeReachesSubscribersWhileListenerIsClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := access.NewSession("initial")
		closing, finish := make(chan struct{}), make(chan struct{})
		defer close(finish)
		r := events.NewScopedRead(session.Scope(), func(func(int)) func() {
			return func() { close(closing); <-finish }
		}, func(context.Context) (int, error) { return 1, nil })
		var hasValue []bool
		leave := r.Subscribe(func() { hasValue = append(hasValue, r.Snapshot().HasValue) })
		defer leave()
		synctest.Wait()
		session.SignOut()
		<-closing
		synctest.Wait()
		if len(hasValue) != 2 || !hasValue[0] || hasValue[1] {
			t.Fatalf("subscriber did not see retirement while transport close was stalled: %v", hasValue)
		}
	})
}
