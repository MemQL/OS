package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/events"
)

func TestReadWithholdsPublicValueFromFailureUntilRecovery(t *testing.T) {
	for _, recoverWith := range []string{"fetch", "live value"} {
		t.Run(recoverWith, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var src source
				type answer struct {
					value int
					err   error
				}
				answers := make(chan answer, 1)
				read := events.NewRead(src.listen, func(ctx context.Context) (int, error) {
					select {
					case a := <-answers:
						return a.value, a.err
					case <-ctx.Done():
						return 0, ctx.Err()
					}
				})
				leave := read.Subscribe(func() {})
				defer leave()

				check := func(stage string, value int, publish bool) {
					t.Helper()
					synctest.Wait()
					state := read.Snapshot()
					if !state.HasValue || state.Value != value {
						t.Fatalf("%s: internal snapshot lost value %d: %+v", stage, value, state)
					}
					if _, err := json.Marshal(state); (err == nil) != publish {
						t.Errorf("%s: snapshot encoded = %v, want %v", stage, err == nil, publish)
					}
				}
				answers <- answer{value: 1}
				check("initial", 1, true)
				read.Refresh(0)
				check("healthy refresh", 1, true)
				answers <- answer{err: errors.New("read refused")}
				check("refusal", 1, false)
				read.Retry()
				check("retry", 1, false)
				if s := read.Snapshot(); s.Err != nil || s.Current {
					t.Fatalf("retry did not clear the local error while the read was pending: %+v", s)
				}
				old := src.listeners[0]
				read.SetActive(false)
				check("parked", 1, false)
				read.SetConnected(false)
				read.SetActive(true)
				check("offline", 1, false)
				read.SetConnected(true)
				old(9)
				check("awaiting new connection's result", 1, false)

				if recoverWith == "fetch" {
					answers <- answer{value: 2}
				} else {
					src.emit(2)
					answers <- answer{err: errors.New("superseded read")}
				}
				check("recovered", 2, true)
			})
		})
	}
}
