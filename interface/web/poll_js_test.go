//go:build js && wasm

package web_test

import (
	"context"
	"syscall/js"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/cache"
	"github.com/MemQL/OS/interface/web"
)

func TestBrowserPollsSharedReadOnlyWhileAvailable(t *testing.T) {
	window := js.Global()
	doc, nav := window.Get("document"), window.Get("navigator")
	set := func(target js.Value, name string, value any) {
		window.Get("Object").Call("defineProperty", target, name, map[string]any{"configurable": true, "value": value})
	}
	fire := func(target js.Value, event string) {
		target.Call("dispatchEvent", window.Get("Event").New(event))
	}
	set(doc, "visibilityState", "hidden")
	defer window.Get("Reflect").Call("deleteProperty", doc, "visibilityState")
	set(nav, "onLine", true)
	defer window.Get("Reflect").Call("deleteProperty", nav, "onLine")

	calls := make(chan context.Context, 4)
	replies := make(chan int, 1)
	c := cache.New(func(ctx context.Context, _ string) (int, error) {
		calls <- ctx
		select {
		case value := <-replies:
			return value, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	})
	defer c.Close()
	take := func() context.Context {
		t.Helper()
		select {
		case ctx := <-calls:
			return ctx
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for a read")
			return nil
		}
	}
	const key = "records"
	stop := web.WatchPolledRead(c, key, 50*time.Millisecond)
	defer stop()
	if s := c.Snapshot(key); s.Changed != nil {
		t.Fatalf("hidden page acquired the read: %+v", s)
	}
	set(nav, "onLine", false)
	fire(window, "offline")
	set(doc, "visibilityState", "visible")
	fire(doc, "visibilitychange")
	fire(window, "focus")
	if s := c.Snapshot(key); s.Changed != nil {
		t.Fatalf("visible offline page acquired the read: %+v", s)
	}
	set(nav, "onLine", true)
	fire(window, "online")
	fire(window, "focus")
	fire(window, "pageshow")
	take()
	replies <- 7
	refresh := take()
	if s := c.Snapshot(key); !s.HasValue || s.Value != 7 || !s.Loading {
		t.Fatalf("expected cached value during the periodic read: %+v", s)
	}

	leave := c.Retain(key)
	defer leave()
	fire(window, "pagehide")
	if refresh.Err() != nil {
		t.Fatal("parking canceled another caller's read")
	}
	leave()
	if refresh.Err() != context.Canceled {
		t.Fatal("parked page still owns the read")
	}
	fire(window, "pageshow")
	resumed := take()
	stop()
	stop()
	if resumed.Err() != context.Canceled {
		t.Fatal("stopped binding kept its read running")
	}
	fire(window, "pagehide")
	fire(window, "pageshow")
	if s := c.Snapshot(key); s.Loading || !s.HasValue || s.Value != 7 {
		t.Fatalf("closed binding responded to a page event: %+v", s)
	}
}
