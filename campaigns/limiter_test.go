package campaigns

import (
	"testing"
	"time"
)

// TestTheLimiterRefillsOverAMinute: a bucket of 2 a minute lets two sends go
// at once and refuses the third; half a minute later it has refilled one.
func TestTheLimiterRefillsOverAMinute(t *testing.T) {
	now := signupNow
	l := newRateLimiter(2, func() time.Time { return now })
	if !l.Allow() || !l.Allow() {
		t.Fatal("a full bucket of 2 refused one of its first two sends")
	}
	if l.Allow() {
		t.Fatal("an empty bucket let a third send go")
	}
	now = now.Add(30 * time.Second)
	if !l.Allow() {
		t.Fatal("half a minute at 2 a minute did not refill one send")
	}
	if l.Allow() {
		t.Fatal("half a minute at 2 a minute refilled more than one send")
	}
}
