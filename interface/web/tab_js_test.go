//go:build js && wasm

package web_test

import (
	"context"
	"slices"
	"syscall/js"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/events"
	"github.com/MemQL/OS/interface/web"
)

// Exercise browser event delivery with deterministic visibility and network state.
func TestBrowserTabRecoversMissedChangesOnce(t *testing.T) {
	window := js.Global()
	doc, nav := window.Get("document"), window.Get("navigator")
	set := func(target js.Value, name string, value any) {
		window.Get("Object").Call("defineProperty", target, name, map[string]any{"configurable": true, "value": value})
	}
	defer window.Get("Reflect").Call("deleteProperty", doc, "visibilityState")
	defer window.Get("Reflect").Call("deleteProperty", nav, "onLine")
	fire := func(target js.Value, name string) {
		target.Call("dispatchEvent", window.Get("Event").New(name))
	}
	set(doc, "visibilityState", "visible")
	set(nav, "onLine", true)

	opens, closes, fetches, value := 0, 0, 0, 1
	read := events.NewRead(func(func(int)) func() {
		opens++
		return func() { closes++ }
	}, func(context.Context) (int, error) { fetches++; return value, nil })
	var states []web.TabState
	stop := web.WatchTab(func(s web.TabState) {
		states = append(states, s)
		read.SetActive(s.Available())
	})
	defer stop()
	changed := make(chan struct{}, 8)
	leave := read.Subscribe(func() { changed <- struct{}{} })
	defer leave()
	waitFor := func(value int) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			if s := read.Snapshot(); s.Current && s.Value == value {
				return
			}
			select {
			case <-changed:
			case <-timeout:
				t.Fatalf("waiting for %d, snapshot=%+v", value, read.Snapshot())
			}
		}
	}
	waitFor(1)
	set(doc, "visibilityState", "hidden")
	fire(doc, "visibilitychange")
	value = 2
	set(nav, "onLine", false)
	fire(window, "offline")
	read.SetConnected(false)
	set(doc, "visibilityState", "visible")
	fire(doc, "visibilitychange")
	fire(window, "focus")
	set(nav, "onLine", true)
	fire(window, "online")
	if s := read.Snapshot(); s.Current || s.Value != 1 || opens != 1 || closes != 1 || fetches != 1 {
		t.Fatalf("tab returned before transport: snapshot=%+v opens=%d closes=%d fetches=%d", s, opens, closes, fetches)
	}
	read.SetConnected(true)
	fire(window, "pageshow")
	fire(window, "focus")
	waitFor(2)
	want := []web.TabState{
		{Visible: true, Online: true}, {Online: true}, {}, {Visible: true}, {Visible: true, Online: true},
	}
	if !slices.Equal(states, want) || opens != 2 || fetches != 2 {
		t.Fatalf("after recovery: states=%v opens=%d fetches=%d", states, opens, fetches)
	}

	// pagehide can precede the document's visibility change on navigation.
	fire(window, "pagehide")
	fire(window, "focus")
	value = 3
	fire(window, "pageshow")
	waitFor(3)
	if opens != 3 || closes != 2 || fetches != 3 {
		t.Errorf("restored page: opens=%d closes=%d fetches=%d", opens, closes, fetches)
	}
	leave()
	stop()
	stop()
	before := len(states)
	set(nav, "onLine", false)
	fire(window, "offline")
	if len(states) != before || closes != opens {
		t.Errorf("after closing: reports=%d, previously %d; opens=%d closes=%d", len(states), before, opens, closes)
	}
}
