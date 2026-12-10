//go:build js && wasm

package web_test

import (
	"context"
	"slices"
	"syscall/js"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/pagination"
	"github.com/MemQL/OS/interface/web"
)

func TestBrowserScrollAndExplicitRequestsReachTheSameRecords(t *testing.T) {
	for _, policy := range []pagination.Strategy{pagination.Explicit, pagination.OnScroll} {
		container, end := scrollFixture(t)
		var calls []string
		pager := pagination.New(func(_ context.Context, cursor string) (pagination.Page[int], error) {
			calls = append(calls, cursor)
			if cursor == "" {
				return pagination.Page[int]{Rows: []int{4, 2}, NextCursor: "next"}, nil
			}
			return pagination.Page[int]{Rows: []int{2, 7}}, nil
		}, func(n int) int { return n })
		<-pager.Open(t.Context())
		view := pager.Snapshot()
		signals := make(chan (<-chan struct{}), 2)
		stop := web.OnVisibleEnd(end, func() { signals <- pager.ObserveEnd(t.Context(), policy, view, true) })
		t.Cleanup(stop)
		if intersects(t, end) {
			t.Fatal("the test end must start outside the viewport")
		}
		select {
		case <-signals:
			t.Error("an offscreen end requested a page")
		default:
		}
		container.Set("scrollTop", container.Get("scrollHeight"))
		select {
		case done := <-signals:
			<-done
		case <-time.After(3 * time.Second):
			t.Fatal("scrolling the end into view produced no signal")
		}
		if policy == pagination.Explicit {
			if !slices.Equal(calls, []string{""}) {
				t.Fatalf("scroll advanced the explicit list: %q", calls)
			}
			<-pager.Next(t.Context())
		}
		if got := pager.Snapshot(); !got.Exhausted || !slices.Equal(got.Rows, []int{4, 2, 7}) || !slices.Equal(calls, []string{"", "next"}) {
			t.Fatalf("policy %d: requests=%q snapshot=%+v", policy, calls, got)
		}
		container.Set("scrollTop", 0)
		if intersects(t, end) {
			t.Fatal("scrolling back should hide the end")
		}
		container.Set("scrollTop", container.Get("scrollHeight"))
		intersects(t, end)
		select {
		case <-signals:
			t.Error("the same binding fired twice")
		default:
		}
		stop()
	}
}

func TestBrowserParkedOrReleasedEndStaysQuiet(t *testing.T) {
	window := js.Global()
	nav := window.Get("navigator")
	setOnline := func(online bool, name string) {
		window.Get("Object").Call("defineProperty", nav, "onLine", map[string]any{"configurable": true, "value": online})
		window.Call("dispatchEvent", window.Get("Event").New(name))
	}
	defer window.Get("Reflect").Call("deleteProperty", nav, "onLine")
	container, end := scrollFixture(t)
	container.Set("scrollTop", container.Get("scrollHeight"))
	setOnline(false, "offline")
	hits := make(chan bool, 2)
	dispose := web.OnVisibleEnd(end, func() { hits <- false })
	dispose()
	stop := web.OnVisibleEnd(end, func() { hits <- true })
	defer stop()
	if !intersects(t, end) {
		t.Fatal("end should be visible to the browser")
	}
	intersects(t, end) // Allow all observers from the preceding layout to run.
	select {
	case <-hits:
		t.Fatal("an offline list signaled a continuation")
	default:
	}
	setOnline(true, "online")
	select {
	case live := <-hits:
		if !live {
			t.Fatal("a released observation fired")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("returning online did not recheck the visible end")
	}
}

func TestBrowserInertListDoesNotRequestAPage(t *testing.T) {
	box, end := scrollFixture(t)
	box.Call("setAttribute", "inert", "")
	box.Set("scrollTop", box.Get("scrollHeight"))
	hits := make(chan struct{}, 1)
	stop := web.OnVisibleEnd(end, func() { hits <- struct{}{} })
	defer stop()
	if !intersects(t, end) {
		t.Fatal("inert end should still occupy space in the viewport")
	}
	intersects(t, end)
	select {
	case <-hits:
		t.Error("an inactive list requested a page")
	default:
	}
}

func scrollFixture(t *testing.T) (js.Value, js.Value) {
	t.Helper()
	doc := js.Global().Get("document")
	box := doc.Call("createElement", "div")
	box.Get("style").Set("cssText", "height:32px;width:32px;overflow:auto")
	spacer := doc.Call("createElement", "div")
	spacer.Get("style").Set("height", "128px")
	end := doc.Call("createElement", "div")
	end.Get("style").Set("height", "1px")
	box.Call("append", spacer, end)
	doc.Get("body").Call("append", box)
	t.Cleanup(func() { box.Call("remove") })
	return box, end
}

// An independent browser observation waits for layout, without sleeping.
func intersects(t *testing.T, target js.Value) bool {
	t.Helper()
	result := make(chan bool, 1)
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		result <- args[0].Index(0).Get("isIntersecting").Bool()
		return nil
	})
	defer callback.Release()
	observer := js.Global().Get("IntersectionObserver").New(callback)
	defer observer.Call("disconnect")
	observer.Call("observe", target)
	select {
	case hit := <-result:
		return hit
	case <-time.After(3 * time.Second):
		t.Fatal("browser did not report the test target's intersection")
		return false
	}
}
