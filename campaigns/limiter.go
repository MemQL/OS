package campaigns

import (
	"sync"
	"time"
)

// limiter.go -- this node's own pace for the email it sends. The provider
// limits it too: a refusal for the rate (a throttle) names how long to wait,
// and a journey's step waits that long. Both are needed. Reacting to
// throttles alone finds the limit by passing it, on every send, and each
// refusal costs a request; a fixed pace alone never learns the limit the
// provider holds now. So the node paces to stay under the limit it expects,
// and the provider is obeyed when the expectation is wrong.
//
// A token bucket, not a sleep between sends: after a quiet spell it lets a
// minute's allowance go at once, and then settles to the steady rate, which
// is also the shape of the provider's own limit.
//
// One bucket per node, and not a counter shared between nodes, which would
// put a write on the path of every message. Journeys are drained by one node
// at a time, the holder of their schedule's lease, so its bucket is the
// instance's pace. A node that takes the lease over starts with a full
// bucket, one minute's allowance; the provider's throttle covers that.

// rateLimiter is a token bucket refilled continuously at ratePerMinute.
type rateLimiter struct {
	mu       sync.Mutex
	capacity float64
	tokens   float64
	perSec   float64
	last     time.Time
	now      func() time.Time
}

// newRateLimiter is a full bucket of one minute's allowance at the given rate
// (at least one a minute), read on the clock now.
func newRateLimiter(ratePerMinute int, now func() time.Time) *rateLimiter {
	if ratePerMinute <= 0 {
		ratePerMinute = 1
	}
	if now == nil {
		now = time.Now
	}
	capacity := float64(ratePerMinute)
	return &rateLimiter{
		capacity: capacity,
		tokens:   capacity,
		perSec:   capacity / 60,
		last:     now(),
		now:      now,
	}
}

// Allow takes one token, and reports whether a send may go now. It never
// waits: a send it refuses is made again later.
func (l *rateLimiter) Allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if elapsed := now.Sub(l.last); elapsed > 0 {
		l.tokens += elapsed.Seconds() * l.perSec
		if l.tokens > l.capacity {
			l.tokens = l.capacity
		}
		l.last = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}
