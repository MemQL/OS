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

// newHourlyLimiter is a bucket for a rate too low to count by the minute: at
// most perHour sends an hour, never more than a minute's share of them at once.
func newHourlyLimiter(perHour int, now func() time.Time) *rateLimiter {
	l := newRateLimiter(1, now)
	l.perSec = float64(max(perHour, 1)) / 3600
	l.capacity = max(1, l.perSec*60)
	l.tokens = l.capacity
	return l
}

// perHour is the rate, in sends an hour.
func (l *rateLimiter) perHour() int { return max(1, int(l.perSec*3600+0.5)) }

// rest empties the bucket so that the next send goes no sooner than after: the
// wait a provider asked for.
func (l *rateLimiter) rest(after time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = l.now()
	l.tokens = min(l.tokens, 1-after.Seconds()*l.perSec)
}
