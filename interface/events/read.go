package events

import (
	"context"
	"sync"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/internal/snapshotjson"
	"github.com/MemQL/OS/interface/loading"
)

// Snapshot is the last complete value of a read. HasValue stays true during
// an outage; Current becomes true again after a successful fetch or live
// update. Err is the latest fetch failure. Treat Value as immutable.
type Snapshot[T any] struct {
	Value    T
	HasValue bool
	Current  bool
	Err      error
	withheld bool // A failed fetch keeps the value private until a new result arrives.
	scope    *access.Scope
}

// MarshalJSON withholds a failed read through retries and reconnection.
func (s Snapshot[T]) MarshalJSON() ([]byte, error) {
	type plain Snapshot[T]
	return snapshotjson.Marshal(plain(s), s.Err != nil || s.withheld, s.scope)
}

// Read shares one replayable subscription for one read in one session.
type Read[T any] struct {
	listen  func(func(T)) func()
	fetch   func(context.Context) (T, error)
	changes *Feed[struct{}]
	scope   *access.Scope

	mu        sync.Mutex
	connected bool
	active    bool
	watchers  *readWatchers
	cycle     *readCycle
	state     Snapshot[T]
	nextFetch context.Context // Done when a fetch starts or the access scope retires.
	wakeIdle  context.CancelFunc
}

type readWatchers struct {
	notify func(struct{})
}

// A fresh cycle fences off callbacks and fetches from every older connection.
type readCycle struct {
	ctx         context.Context
	cancel      context.CancelFunc
	stop        func()
	notify      func(struct{})
	revision    uint64        // Counts live updates since this listener was attached.
	fetchStart  time.Time     // Nonzero until the fetch returns, even if a live update supersedes it.
	settled     chan struct{} // Closed as soon as that fetch can no longer change the snapshot.
	lastRefresh time.Time     // Zero until registration completes and the initial fetch starts.
}

// NewRead creates an idle read. listen registers a listener for complete values
// on the current connection and returns its release function. fetch reads the
// authoritative value after registration. Both must describe the same read.
func NewRead[T any](listen func(func(T)) func(), fetch func(context.Context) (T, error)) *Read[T] {
	r := &Read[T]{listen: listen, fetch: fetch, connected: true, active: true}
	r.changes = New(r.watch)
	return r
}

// NewScopedRead binds both the listener and authoritative fetch to one access
// scope. Retirement releases the listener and makes earlier snapshots private.
// A new access scope needs a new read.
func NewScopedRead[T any](scope *access.Scope, listen func(func(T)) func(), fetch func(context.Context) (T, error)) *Read[T] {
	r := NewRead(listen, fetch)
	if scope == nil {
		scope = new(access.Scope)
	}
	r.scope = scope
	return r
}

func (r *Read[T]) retired() bool { return r.scope != nil && !r.scope.Valid() }

func (r *Read[T]) scopeContext() context.Context {
	if r.scope != nil {
		return r.scope.Context()
	}
	return context.Background()
}

// Subscribe retains the read until the returned release function is called.
// Read Snapshot after subscribing and whenever changed is called. Changes may
// be signalled by the transport or the fetch goroutine. The last release
// cancels outstanding work and forgets this read's value.
func (r *Read[T]) Subscribe(changed func()) func() {
	if r.retired() {
		return func() {}
	}
	return r.changes.Subscribe(func(struct{}) { changed() })
}

// Snapshot returns the latest read state without contacting the source.
func (r *Read[T]) Snapshot() Snapshot[T] {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired() {
		return Snapshot[T]{scope: r.scope}
	}
	s := r.state
	s.scope = r.scope
	return s
}

// Feedback observes the authoritative fetch on the active listener. An idle
// observation changes when a fetch starts or its scope retires. A live value
// ends active feedback immediately, even if the fetch is still out.
func (r *Read[T]) Feedback() loading.Feedback {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired() {
		return loading.Feedback{}
	}
	c := r.cycle
	if c == nil || c.settled == nil {
		if r.nextFetch == nil {
			r.nextFetch, r.wakeIdle = context.WithCancel(r.scopeContext())
		}
		return loading.Feedback{Changed: r.nextFetch.Done()}
	}
	kind := loading.InitialLoad
	if r.state.HasValue {
		kind = loading.Refresh
	}
	return loading.RunningFeedback(kind, c.fetchStart, c.settled)
}

func (r *Read[T]) watch(notify func(struct{})) func() {
	group := &readWatchers{notify: notify}
	r.mu.Lock()
	r.watchers = group
	r.state = Snapshot[T]{}
	old, next := r.replaceCycleLocked()
	r.mu.Unlock()

	// Register before opening the listener, which can synchronously call
	// user code or block. The last subscriber releases this registration.
	var stopExpiry func() bool
	if r.scope != nil {
		stopExpiry = context.AfterFunc(r.scope.Context(), func() { r.unwatch(group, true) })
	}
	r.replaceListener(old, next)

	return func() {
		if stopExpiry != nil {
			stopExpiry()
		}
		r.unwatch(group, false)
	}
}

func (r *Read[T]) unwatch(group *readWatchers, expired bool) {
	r.mu.Lock()
	if r.watchers != group {
		r.mu.Unlock()
		return
	}
	r.watchers = nil
	r.state = Snapshot[T]{}
	old, _ := r.replaceCycleLocked()
	r.mu.Unlock()
	// Closing a transport listener can block. Let subscribers discard the
	// old value as soon as this group has detached.
	defer r.replaceListener(old, nil)
	if expired {
		group.notify(struct{}{})
	}
}

// SetConnected reports transport transitions. Initially the transport is
// considered connected. A false-to-true transition restores an observed read;
// repeated status notifications do not open extra listeners or replay writes.
func (r *Read[T]) SetConnected(connected bool) {
	r.setAvailability(&r.connected, connected)
}

// SetActive reports availability for this whole shared read, initially true.
// Parking the read releases its listener and retains its last value. Both
// activation and a connected transport are required to resume. Individual
// subscribers use their release functions when they leave.
func (r *Read[T]) SetActive(active bool) {
	r.setAvailability(&r.active, active)
}

func (r *Read[T]) setAvailability(flag *bool, value bool) {
	r.mu.Lock()
	wasAvailable := r.connected && r.active
	*flag = value
	available := r.connected && r.active
	if available == wasAvailable {
		r.mu.Unlock()
		return
	}
	r.state.Current = false
	r.state.Err = nil
	group := r.watchers
	old, next := r.replaceCycleLocked()
	r.mu.Unlock()
	r.replaceListener(old, next)
	if !available && group != nil {
		group.notify(struct{}{})
	}
}

// Retry repeats a failed fetch on the same live listener. Multiple requests
// for retry while the fetch is pending are coalesced.
func (r *Read[T]) Retry() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.cycle; c != nil && r.state.Err != nil {
		r.requestLocked(c, 0)
	}
}

// Refresh requests an authoritative snapshot on the current listener. Calls
// inside minInterval of a recovery share it, even after it has completed.
// A call during a pending fetch joins that fetch. An unavailable or
// unobserved read does no work.
func (r *Read[T]) Refresh(minInterval time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.cycle; c != nil && !c.lastRefresh.IsZero() {
		r.requestLocked(c, minInterval)
	}
}

func (r *Read[T]) requestLocked(c *readCycle, minInterval time.Duration) {
	if c.ctx.Err() != nil {
		return
	}
	now := time.Now()
	if now.Sub(c.lastRefresh) < minInterval {
		return
	}
	c.lastRefresh = now
	if !c.fetchStart.IsZero() {
		return
	}
	c.fetchStart = now
	c.settled = make(chan struct{})
	if r.wakeIdle != nil {
		r.wakeIdle()
		r.nextFetch, r.wakeIdle = nil, nil
	}
	r.state.Err = nil
	go r.refresh(c, c.revision)
}

func (r *Read[T]) replaceCycleLocked() (old, next *readCycle) {
	old = r.cycle
	if r.connected && r.active && r.watchers != nil && !r.retired() {
		ctx, cancel := context.WithCancel(r.scopeContext())
		next = &readCycle{ctx: ctx, cancel: cancel, notify: r.watchers.notify}
	}
	r.cycle = next
	if old != nil {
		old.settleFeedback()
	}
	return old, next
}

func (c *readCycle) settleFeedback() {
	if c.settled != nil {
		close(c.settled)
		c.settled = nil
	}
}

// Source registration, release and notifications can call back into Read.
func (r *Read[T]) replaceListener(old, next *readCycle) {
	if old != nil {
		old.cancel()
		if old.stop != nil {
			old.stop()
		}
	}
	if next == nil || next.ctx.Err() != nil {
		return
	}
	stop := r.listen(func(value T) {
		r.mu.Lock()
		if r.cycle != next || next.ctx.Err() != nil {
			r.mu.Unlock()
			return
		}
		next.revision++
		r.state = Snapshot[T]{Value: value, HasValue: true, Current: true}
		next.settleFeedback()
		r.mu.Unlock()
		next.notify(struct{}{})
	})

	r.mu.Lock()
	if r.cycle != next {
		// The caller left or the transport changed while listen was opening.
		r.mu.Unlock()
		stop()
		return
	}
	next.stop = stop
	r.requestLocked(next, 0)
	r.mu.Unlock()
}

func (r *Read[T]) refresh(c *readCycle, revision uint64) {
	if c.ctx.Err() != nil {
		return
	}
	value, err := r.fetch(c.ctx)
	r.mu.Lock()
	if r.cycle != c || c.ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	c.fetchStart = time.Time{}
	if c.revision != revision {
		r.mu.Unlock()
		return
	}
	if err != nil {
		r.state.Current = false
		r.state.Err = err
		r.state.withheld = true
	} else {
		r.state = Snapshot[T]{Value: value, HasValue: true, Current: true}
	}
	c.settleFeedback()
	r.mu.Unlock()
	c.notify(struct{}{})
}
