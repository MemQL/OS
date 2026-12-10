//go:build js && wasm

package web

import (
	"sync"
	"syscall/js"
)

// OnVisibleEnd observes the end element for one list snapshot. It calls reached
// once, when an active list intersects the viewport of a visible, online tab.
// Drop the binding when the list closes, changes or becomes inactive. Bind
// the new snapshot when displaying another page or returning. Explicit requests
// remain available in browsers without IntersectionObserver.
func OnVisibleEnd(target js.Value, reached func()) func() {
	constructor := js.Global().Get("IntersectionObserver")
	if constructor.Type() != js.TypeFunction {
		return func() {}
	}
	var active bool
	var stop func()
	changed := js.FuncOf(func(_ js.Value, args []js.Value) any {
		entries := args[0]
		if !active || entries.Length() == 0 || !entries.Index(entries.Length()-1).Get("isIntersecting").Bool() {
			return nil
		}
		if !target.Get("isConnected").Bool() || target.Call("closest", `[hidden], [inert], [aria-hidden="true"]`).Truthy() {
			return nil
		}
		stop()
		reached()
		return nil
	})
	observer := constructor.New(changed)
	stopTab := WatchTab(func(tab TabState) {
		active = tab.Available()
		if active {
			observer.Call("observe", target)
		} else {
			observer.Call("disconnect")
			observer.Call("takeRecords")
		}
	})
	stop = sync.OnceFunc(func() {
		active = false
		stopTab()
		observer.Call("disconnect")
		observer.Call("takeRecords")
		changed.Release()
	})
	return stop
}
