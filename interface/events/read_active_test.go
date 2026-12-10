package events_test

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/events"
)

func TestReadResumesOnceWhenCallerAndTransportAreAvailable(t *testing.T) {
	for _, transportFirst := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var src source
			reads := 0
			r := events.NewRead(src.listen, func(context.Context) (int, error) { reads++; return reads, nil })
			r.SetActive(false)
			leave := r.Subscribe(func() {})
			defer leave()
			synctest.Wait()
			if reads != 0 || len(src.listeners) != 0 {
				t.Error("a parked caller opened a read")
			}
			r.SetActive(true)
			synctest.Wait()
			r.SetActive(false)
			r.SetConnected(false)
			if transportFirst {
				r.SetConnected(true)
			} else {
				r.SetActive(true)
			}
			synctest.Wait()
			if got := r.Snapshot(); got.Current || !got.HasValue || got.Value != 1 || reads != 1 || src.stops != 1 {
				t.Errorf("one cause still unavailable: %+v reads=%d stops=%d", got, reads, src.stops)
			}
			r.SetActive(true)
			r.SetConnected(true)
			r.SetActive(true)
			synctest.Wait()
			if got := r.Snapshot(); !got.Current || got.Value != 2 || len(src.listeners) != 2 || reads != 2 {
				t.Errorf("after both recovered: %+v reads=%d opens=%d", got, reads, len(src.listeners))
			}
		})
	}
}
