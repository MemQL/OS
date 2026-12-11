package events

import (
	"sync"
	"time"
)

// Invalidations shares notifications that a computed read's inputs changed.
type Invalidations struct {
	changes *Feed[struct{}]
}

// NewInvalidations creates an idle feed for one read in one session. A burst
// of input changes produces one notification after 100 ms. During continuous
// change, subscribers receive a trailing notification at most once per second.
// Use a regular Feed when each source event must be delivered individually.
func NewInvalidations(listen func(func()) func()) *Invalidations {
	listenChanges := func(publish func(struct{})) func() {
		var mu sync.Mutex
		var pending *time.Timer
		var lastPublished time.Time
		var closed bool

		flush := func() {
			mu.Lock()
			if closed {
				mu.Unlock()
				return
			}
			pending = nil
			lastPublished = time.Now()
			mu.Unlock()
			publish(struct{}{})
		}
		stop := listen(func() {
			mu.Lock()
			defer mu.Unlock()
			if closed || pending != nil {
				return
			}
			delay := max(100*time.Millisecond, time.Second-time.Since(lastPublished))
			pending = time.AfterFunc(delay, flush)
		})
		return func() {
			mu.Lock()
			closed = true
			if pending != nil {
				pending.Stop()
			}
			mu.Unlock()
			stop()
		}
	}
	return &Invalidations{changes: New(listenChanges)}
}

// Subscribe retains the input listener until the last caller leaves. Calls to
// changed run on the timer goroutine. The final release discards any pending
// invalidation. A callback already dispatched may finish.
func (i *Invalidations) Subscribe(changed func()) func() {
	return i.changes.Subscribe(func(struct{}) { changed() })
}
