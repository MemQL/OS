//go:build js && wasm

package web

import (
	"sync"
	"syscall/js"
	"time"

	"github.com/MemQL/OS/interface/events"
)

// TabState is the visibility and browser network state of the current page.
type TabState struct {
	Visible bool
	Online  bool
}

// Available reports whether this tab can use active reads. Pass this to
// Read.SetActive; the transport reports its own status through SetConnected.
func (s TabState) Available() bool { return s.Visible && s.Online }

// WatchRead connects one shared read to the tab. A visible return signal
// refreshes the current listener; companion signals within a second share
// that recovery. The transport still reports its status through SetConnected.
// Stop detaches the binding. Subscribers retain and release the read separately.
func WatchRead[T any](read *events.Read[T]) func() {
	return watchTab(func(s TabState) { read.SetActive(s.Available()) }, func() { read.Refresh(time.Second) })
}

// WatchTab reports the initial tab state and each subsequent change. Repeated
// return signals share one transition. The callback runs synchronously and
// must return without waiting for browser events. Call stop to detach.
func WatchTab(report func(TabState)) (stop func()) {
	return watchTab(report, nil)
}

func watchTab(report func(TabState), wake func()) func() {
	window := js.Global()
	doc, nav := window.Get("document"), window.Get("navigator")
	parked := false
	sample := func() TabState {
		return TabState{
			Visible: !parked && doc.Get("visibilityState").String() == "visible",
			Online:  nav.Get("onLine").Bool(),
		}
	}
	state := sample()
	changed := js.FuncOf(func(_ js.Value, args []js.Value) any {
		event := args[0].Get("type").String()
		switch event {
		case "pagehide":
			parked = true
		case "pageshow":
			parked = false
		}
		if next := sample(); next != state {
			state = next
			report(next)
		} else if wake != nil && next.Available() {
			switch event {
			case "pageshow":
				// The first pageshow follows load, which can finish long after
				// the initial read. A restored document needs a fresh read.
				if persisted := args[0].Get("persisted"); persisted.Type() != js.TypeBoolean || persisted.Bool() {
					wake()
				}
			case "visibilitychange", "focus", "online":
				wake()
			}
		}
		return nil
	})
	windowEvents := [...]string{"pagehide", "pageshow", "focus", "offline", "online"}
	doc.Call("addEventListener", "visibilitychange", changed)
	for _, name := range windowEvents {
		window.Call("addEventListener", name, changed)
	}
	report(state)
	return sync.OnceFunc(func() {
		doc.Call("removeEventListener", "visibilitychange", changed)
		for _, name := range windowEvents {
			window.Call("removeEventListener", name, changed)
		}
		changed.Release()
	})
}
