package web_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/web"
)

func TestOutageKeepsBriefInterruptionsQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var outage web.Outage
		quiet := requirePhase(t, &outage, web.Quiet)
		outage.Update(true, false)
		advanceOutageTime(1500 * time.Millisecond)
		outage.Update(true, true)
		advanceOutageTime(time.Minute)
		requirePhase(t, &outage, web.Quiet)
		requireSignal(t, quiet, false)
	})
}

func TestVisibleOutageEnablesRetryAtThirtySeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var outage web.Outage
		first := requirePhase(t, &outage, web.Quiet)
		second := requirePhase(t, &outage, web.Quiet)
		outage.Update(true, false)
		advanceOutageTime(1999 * time.Millisecond)
		requireSignal(t, first, false)
		requirePhase(t, &outage, web.Quiet)
		advanceOutageTime(time.Millisecond)
		reconnecting := requirePhase(t, &outage, web.Reconnecting)
		requireSignal(t, first, true)
		requireSignal(t, second, true)

		// A transport may alternate between dialing and disconnected.
		outage.Update(true, false)
		advanceOutageTime(27999 * time.Millisecond)
		requirePhase(t, &outage, web.Reconnecting)
		requireSignal(t, reconnecting, false)
		advanceOutageTime(time.Millisecond)
		retry := requirePhase(t, &outage, web.RetryAvailable)
		requireSignal(t, reconnecting, true)
		advanceOutageTime(time.Minute)
		requireSignal(t, retry, false)
		outage.Update(true, true)
		requirePhase(t, &outage, web.Quiet)
		requireSignal(t, retry, true)
	})
}

func TestHidingStartsAFreshVisibleOutageOnReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var outage web.Outage
		outage.Update(false, false)
		advanceOutageTime(time.Minute)
		requirePhase(t, &outage, web.Quiet)
		outage.Update(true, false)
		advanceOutageTime(29 * time.Second)
		visible := requirePhase(t, &outage, web.Reconnecting)
		outage.Update(false, false)
		quiet := requirePhase(t, &outage, web.Quiet)
		requireSignal(t, visible, true)
		advanceOutageTime(500 * time.Millisecond)
		outage.Update(true, false)
		advanceOutageTime(1999 * time.Millisecond) // Cross the old retry deadline.
		requireSignal(t, quiet, false)
		requirePhase(t, &outage, web.Quiet)
		advanceOutageTime(time.Millisecond)
		reconnecting := requirePhase(t, &outage, web.Reconnecting)
		advanceOutageTime(28 * time.Second)
		requireSignal(t, reconnecting, true)
		requirePhase(t, &outage, web.RetryAvailable)
	})
}

func requirePhase(t *testing.T, outage *web.Outage, want web.OutagePhase) <-chan struct{} {
	t.Helper()
	got, changed := outage.State()
	if got != want || changed == nil {
		t.Fatalf("outage state = (%v, %v), want phase %v and a change signal", got, changed, want)
	}
	return changed
}

func requireSignal(t *testing.T, changed <-chan struct{}, wantClosed bool) {
	t.Helper()
	select {
	case <-changed:
		if !wantClosed {
			t.Fatal("received an unexpected outage phase change")
		}
	default:
		if wantClosed {
			t.Fatal("missed an outage phase change")
		}
	}
}

func advanceOutageTime(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}
