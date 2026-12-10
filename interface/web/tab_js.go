//go:build js && wasm

package web

import (
	"sync"
	"syscall/js"
)

// TabState is the visibility and browser network state of the current page.
type TabState struct {
	Visible bool
	Online  bool
}

// Available reports whether this tab can use active reads. Pass this to
// Read.SetActive; the transport reports its own status through SetConnected.
func (s TabState) Available() bool { return s.Visible && s.Online }

// WatchTab reports the initial tab state and each subsequent change. Repeated
// return signals share one transition. The callback runs synchronously and
// must return without waiting for browser events. Call stop to detach.
func WatchTab(report func(TabState)) (stop func()) {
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
		switch args[0].Get("type").String() {
		case "pagehide":
			parked = true
		case "pageshow":
			parked = false
		}
		if next := sample(); next != state {
			state = next
			report(next)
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
