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

// inPasses is how many an hour really go when sends are tried only in passes,
// one every every: fewer than perHour, because the bucket refills no further
// than it holds while the next pass is awaited.
//
// At 60 an hour the bucket holds one, and is full again 60 s after a send, just
// as the second pass after it comes. A pass comes to its send a moment earlier
// or later each time, so about half of the emails go with that pass, after
// 60 s, and half miss it by a moment and go with the third, after 90 s. That is
// 75 s an email: 3600 / 75 = 48 an hour. From 120 an hour on every pass finds
// an email to send, and nothing is lost.
//
// It is counted on buckets like this one, over an hour of passes that each come
// a hair early and one of passes that each come a hair late, and the time an
// email takes is the mean of the two.
func (l *rateLimiter) inPasses(every time.Duration) int {
	hour := func(off time.Duration) float64 {
		var now time.Time
		trial, gone := newHourlyLimiter(l.perHour(), func() time.Time { return now }), 0
		trial.tokens = 0
		for range time.Hour / every {
			now = now.Add(every + off)
			for trial.Allow() {
				gone++
			}
		}
		return float64(gone) + trial.tokens
	}
	early, late := hour(-time.Millisecond), hour(time.Millisecond)
	return max(1, int(2*early*late/(early+late)+0.5))
}

// rest empties the bucket so that the next send goes no sooner than after: the
// wait a provider asked for.
func (l *rateLimiter) rest(after time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = l.now()
	l.tokens = min(l.tokens, 1-after.Seconds()*l.perSec)
}
