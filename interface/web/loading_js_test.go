//go:build js && wasm

package web_test

import (
	"context"
	"syscall/js"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/events"
	"github.com/MemQL/OS/interface/loading"
	"github.com/MemQL/OS/interface/web"
)

func TestBrowserParkingStopsFeedbackForAStalledRead(t *testing.T) {
	window := js.Global()
	replies := make(chan chan int, 2)
	release := make(chan struct{})
	defer close(release)
	read := events.NewRead(func(func(int)) func() { return func() {} }, func(context.Context) (int, error) {
		reply := make(chan int, 1)
		replies <- reply
		select {
		case value := <-reply:
			return value, nil
		case <-release:
			return 0, context.Canceled
		}
	})
	stop := web.WatchRead(read)
	defer stop()
	leave := read.Subscribe(func() {})
	defer leave()
	first := <-replies
	f := read.Feedback()
	if got := f.Wait(t.Context(), time.Millisecond); got != loading.InitialLoad {
		t.Fatalf("first read: %v", got)
	}
	window.Call("dispatchEvent", window.Get("Event").New("pagehide"))
	select {
	case <-f.Changed:
	default:
		t.Fatal("parked tab still indicates a pending read")
	}
	if got := read.Feedback().Wait(t.Context(), 0); got != loading.Quiet {
		t.Errorf("hidden tab: %v", got)
	}
	window.Call("dispatchEvent", window.Get("Event").New("pageshow"))
	second := <-replies
	resumed := read.Feedback()
	first <- 99 // The source finishes the retired read after the tab returns.
	second <- 7
	<-resumed.Changed
	if got := read.Snapshot(); got.Value != 7 || !got.Current || got.Err != nil {
		t.Errorf("resumed tab: %+v", got)
	}
}
