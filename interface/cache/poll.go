package cache

import "time"

// Called under the cache lock whenever the next read deadline may change.
func (c *Cache[K, T]) schedulePoll(key K, e *entry[K, T]) {
	e.stopTimer()
	if e.pending != nil || len(e.intervals) == 0 {
		return
	}
	var shortest time.Duration
	for interval := range e.intervals {
		if shortest == 0 || interval < shortest {
			shortest = interval
		}
	}
	delay := time.Until(e.settled.Add(shortest))
	if delay <= 0 {
		c.start(key, e)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A release or invalidation may replace this timer after it fires
		// and before its callback gets the lock.
		if e.timer == timer {
			c.start(key, e)
		}
	})
	e.timer = timer
}

func (e *entry[K, T]) stopTimer() {
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
}
