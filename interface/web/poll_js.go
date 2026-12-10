//go:build js && wasm

package web

import (
	"sync"
	"time"

	"github.com/MemQL/OS/interface/cache"
)

// WatchPolledRead retains a cached read for polling while this tab is visible
// and online. Parking the tab or calling stop releases this caller's interest.
// A returning tab shares the cache's existing value and refresh schedule.
func WatchPolledRead[K comparable, T any](c *cache.Cache[K, T], key K, interval time.Duration) func() {
	var mu sync.Mutex
	var release func()
	stopped := false
	detach := WatchTab(func(s TabState) {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		if s.Available() {
			release = c.Poll(key, interval)
		} else if release != nil {
			release()
			release = nil
		}
	})
	return sync.OnceFunc(func() {
		detach()
		mu.Lock()
		defer mu.Unlock()
		stopped = true
		if release != nil {
			release()
			release = nil
		}
	})
}
