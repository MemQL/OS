package events_test

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/MemQL/OS/interface/events"
)

func TestReconnectReplaysOneSharedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		value, reads := 1, 0
		read := events.NewRead(src.listen, func(context.Context) (int, error) {
			// The registration for this connection must exist before the read.
			if last := len(src.listeners) - 1; last < 0 || src.listeners[last] == nil {
				t.Error("read started without a source listener")
			}
			reads++
			return value, nil
		})
		var first, second []events.Snapshot[int]
		leaveFirst := read.Subscribe(func() { first = append(first, read.Snapshot()) })
		leaveSecond := read.Subscribe(func() { second = append(second, read.Snapshot()) })
		synctest.Wait()
		initial := events.Snapshot[int]{Value: 1, HasValue: true, Current: true}
		if reads != 1 || len(src.listeners) != 1 || read.Snapshot() != initial {
			t.Fatalf("initial snapshot=%+v reads=%d registrations=%d", read.Snapshot(), reads, len(src.listeners))
		}
		queued := src.listeners[0]
		read.SetConnected(false)
		read.SetConnected(false)
		value = 2 // The authoritative state changes while no listener exists.
		queued(99)
		if s := read.Snapshot(); s.Current || !s.HasValue || s.Value != 1 || src.stops != 1 {
			t.Fatalf("offline snapshot=%+v releases=%d", s, src.stops)
		}
		first, second = nil, nil
		read.SetConnected(true)
		read.SetConnected(true)
		synctest.Wait()
		queued(88)
		restored := events.Snapshot[int]{Value: 2, HasValue: true, Current: true}
		for _, seen := range [][]events.Snapshot[int]{first, second} {
			if len(seen) != 1 || seen[0] != restored {
				t.Errorf("caller saw %+v, want exactly one recovered snapshot", seen)
			}
		}
		if reads != 2 || len(src.listeners) != 2 {
			t.Fatalf("after reconnect: reads=%d registrations=%d", reads, len(src.listeners))
		}
		src.emit(3)
		if s := read.Snapshot(); s.Value != 3 || !s.Current {
			t.Fatalf("live updates after replay: %+v", s)
		}

		leaveFirst()
		leaveSecond()
		read.SetConnected(false)
		read.SetConnected(true)
		synctest.Wait()
		if src.stops != 2 || len(src.listeners) != 2 || reads != 2 {
			t.Errorf("unobserved read replayed or leaked: releases=%d registrations=%d reads=%d",
				src.stops, len(src.listeners), reads)
		}
	})
}

func TestOnlyActiveSubscriptionsReplayAfterAnOfflineChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var src source
		reads := 0
		read := events.NewRead(src.listen, func(context.Context) (int, error) {
			reads++
			return 7, nil
		})
		read.SetConnected(false)
		var left, kept int
		leave := read.Subscribe(func() { left++ })
		stay := read.Subscribe(func() { kept++ })
		leave()
		synctest.Wait()
		if len(src.listeners) != 0 || reads != 0 {
			t.Fatal("an offline subscription contacted the source")
		}
		read.SetConnected(true)
		synctest.Wait()
		stay()
		if left != 0 || kept != 1 || reads != 1 || len(src.listeners) != 1 || src.stops != 1 {
			t.Fatalf("left=%d kept=%d reads=%d registrations=%d releases=%d", left, kept, reads, len(src.listeners), src.stops)
		}
	})
}
