package assistantdoor

// limits.go: how much one assistant can ask of a node for one person. Each
// replica counts for itself and keeps what it counts in memory.

import (
	"sync"
	"time"
)

const (
	// callDeadline is the longest one call of a tool lasts. What stands in front
	// of an instance commonly ends an answer of which no byte has come for a
	// minute, and an assistant then never hears the door's own words: that a read
	// may be tried again, or under which reference to look whether an action
	// happened. So this and closingTime stay below a minute together, with some
	// seconds left to answer in.
	callDeadline = 45 * time.Second
	// slowRetrySeconds is when a read that passed its deadline may be tried
	// again.
	slowRetrySeconds = 5
	// sweepEvery is how often the limiter forgets the callers it no longer
	// holds anything against.
	sweepEvery = time.Minute
	// heldAtOnce is how many calls of one caller may wait for their person at the
	// same time: for a page that is open twice, and a conversation beside it.
	heldAtOnce = 3
)

// allowance is how many calls may be made at once, and how many come back in a
// minute.
type allowance struct{ atOnce, perMinute int }

// between is the time in which one call comes back.
func (a allowance) between() time.Duration { return time.Minute / time.Duration(a.perMinute) }

// wait is how long it is until one more call may be made, when what has been
// used is paid back at full.
func (a allowance) wait(full, now time.Time) time.Duration {
	// Nothing is owed. This also keeps the time of a caller never seen, which
	// is too far back to subtract from, out of the arithmetic.
	if !full.After(now) {
		return 0
	}
	return full.Sub(now) - time.Duration(a.atOnce-1)*a.between()
}

// spent is when what has been used is paid back, after one more call.
func (a allowance) spent(full, now time.Time) time.Time {
	if full.Before(now) {
		full = now
	}
	return full.Add(a.between())
}

var (
	// allTools is the allowance every call counts against.
	allTools = allowance{atOnce: 60, perMinute: 240}
	// toolLimits are the tools that have a tighter one of their own as well.
	toolLimits = map[string]allowance{
		"run_action": {atOnce: 10, perMinute: 30},
	}
)

// caller is one person through one assistant.
type caller struct{ person, assistant string }

// used is what a caller has taken: for each allowance, the time by which all
// of it has come back. A caller for whom every such time has passed is as one
// never seen.
type used struct {
	all time.Time
	own map[string]time.Time
	// refused says that this stretch of calls has been refused one already.
	refused bool
}

func (u *used) idle(now time.Time) bool {
	for _, full := range u.own {
		if full.After(now) {
			return false
		}
	}
	return !u.all.After(now)
}

type limiter struct {
	now     func() time.Time
	mu      sync.Mutex
	callers map[caller]*used
	swept   time.Time
	held    map[caller]int // how many calls wait, for each caller who has one
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, callers: map[caller]*used{}, swept: now(), held: map[caller]int{}}
}

// take says whether person, through that assistant, may make one more call of
// that tool now, and whether a refusal is the first since the caller had its
// whole allowance. A call that is refused uses nothing.
func (l *limiter) take(person, assistant, tool string) (ok bool, retryAfterSeconds int, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)
	who := caller{person, assistant}
	u := l.callers[who]
	if u == nil {
		u = &used{own: map[string]time.Time{}}
		l.callers[who] = u
	}
	if u.idle(now) {
		u.refused = false
	}
	wait := allTools.wait(u.all, now)
	own, tighter := toolLimits[tool]
	if tighter {
		wait = max(wait, own.wait(u.own[tool], now))
	}
	if wait > 0 {
		first, u.refused = !u.refused, true
		return false, int((wait + time.Second - 1) / time.Second), first
	}
	u.all = allTools.spent(u.all, now)
	if tighter {
		u.own[tool] = own.spent(u.own[tool], now)
	}
	return true, 0, false
}

// hold takes one of the places a caller has for calls that wait, and says whether
// there was one. The allowances above count calls as they come in, and not for how
// long each stays. release gives the place back.
func (l *limiter) hold(person, assistant string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	who := caller{person, assistant}
	if l.held[who] >= heldAtOnce {
		return func() {}, false
	}
	l.held[who]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.held[who]--; l.held[who] == 0 {
			delete(l.held, who)
		}
	}, true
}

func (l *limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < sweepEvery {
		return
	}
	l.swept = now
	for who, u := range l.callers {
		if u.idle(now) {
			delete(l.callers, who)
		}
	}
}
