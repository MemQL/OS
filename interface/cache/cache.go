// Package cache shares retained reads within one session.
package cache

import (
	"context"
	"sync"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/internal/snapshotjson"
	"github.com/MemQL/OS/interface/loading"
)

// Snapshot holds the last successful value and the status of the current read.
// Changed closes when the snapshot may have changed. Take a fresh snapshot
// after it closes. Changed is nil if the key is absent or the cache is closed.
type Snapshot[T any] struct {
	Value    T
	HasValue bool
	Loading  bool
	Err      error
	Changed  <-chan struct{} `json:"-"`
	withheld bool
	scope    *access.Scope
}

// MarshalJSON withholds failed reads and snapshots whose access has expired.
func (s Snapshot[T]) MarshalJSON() ([]byte, error) {
	type plain Snapshot[T]
	return snapshotjson.Marshal(plain(s), s.Err != nil || s.withheld, s.scope)
}

// Cache belongs to one session. Use a key that identifies every input to a
// read and treat cached values as immutable.
type Cache[K comparable, T any] struct {
	mu             sync.Mutex
	fetch          func(context.Context, K) (T, error)
	entries        map[K]*entry[K, T]
	scope          *access.Scope
	stopRetirement func() bool
}

type entry[K comparable, T any] struct {
	read     *loading.Loader[K, T]
	callers  int
	dirty    bool
	pending  <-chan struct{}
	changed  chan struct{}
	value    T
	hasValue bool
	err      error
	withheld bool // Outlasts the error displayed for a single attempt.

	settled   time.Time
	intervals map[time.Duration]int
	timer     *time.Timer
}

// New creates an empty cache. Bind fetch to the session that owns the cache.
func New[K comparable, T any](fetch func(context.Context, K) (T, error)) *Cache[K, T] {
	return &Cache[K, T]{fetch: fetch, entries: make(map[K]*entry[K, T])}
}

// Retain shares the key's read and returns an idempotent release. The last
// release cancels pending work and keeps the last successful value. A clean
// value is immediately available to a returning caller without a new fetch.
// A returning caller retries a failed read when it has no other observers.
func (c *Cache[K, T]) Retain(key K) func() {
	return c.Poll(key, 0)
}

// Poll retains the key and refreshes it at the shortest positive interval
// requested by its callers. A nonpositive interval retains without polling.
// The interval starts when a read settles, including after a failure. A
// returning caller sees the cached value while an overdue read refreshes it.
// Release stops this caller's polling and follows the same rules as Retain.
func (c *Cache[K, T]) Poll(key K, interval time.Duration) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || c.retired() {
		return func() {}
	}
	e := c.entries[key]
	if e == nil {
		e = &entry[K, T]{read: loading.New(c.fetch), changed: make(chan struct{}), dirty: true}
		c.entries[key] = e
	}
	if e.callers == 0 && interval <= 0 && e.err != nil {
		// A manual observer returning after an error has no timer to retry it.
		e.dirty = true
	}
	e.callers++
	if interval > 0 {
		if e.intervals == nil {
			e.intervals = make(map[time.Duration]int)
		}
		e.intervals[interval]++
	}
	if e.dirty && e.pending == nil {
		c.start(key, e)
	} else if interval > 0 {
		c.schedulePoll(key, e)
	}
	return sync.OnceFunc(func() { c.release(key, interval) })
}

func (c *Cache[K, T]) release(key K, interval time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		return
	}
	e.callers--
	if interval > 0 {
		e.intervals[interval]--
		if e.intervals[interval] == 0 {
			delete(e.intervals, interval)
		}
		c.schedulePoll(key, e)
	}
	if e.callers > 0 {
		return
	}
	if e.pending != nil {
		e.pending = nil
		e.dirty = true
		e.read.Clear()
	}
	if !e.hasValue {
		delete(c.entries, key)
		close(e.changed)
		return
	}
	e.notify()
}

// Snapshot returns the key's current state without requesting it.
func (c *Cache[K, T]) Snapshot(key K) Snapshot[T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.retired() {
		return Snapshot[T]{Err: context.Canceled, scope: c.scope}
	}
	e := c.entries[key]
	if e == nil {
		return Snapshot[T]{scope: c.scope}
	}
	return Snapshot[T]{
		Value: e.value, HasValue: e.hasValue, Loading: e.pending != nil,
		Err: e.err, Changed: e.changed, withheld: e.withheld, scope: c.scope,
	}
}

// Feedback observes loading activity for a retained key. Changed wakes a
// caller when a read starts, finishes or is retired. An absent key has no signal.
func (c *Cache[K, T]) Feedback(key K) loading.Feedback {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil || c.retired() {
		return loading.Feedback{}
	}
	if e.pending == nil {
		return loading.Feedback{Changed: e.changed}
	}
	f := e.read.Feedback()
	if e.hasValue && f.WhenSlow == loading.InitialLoad {
		f.WhenSlow = loading.Refresh
	}
	f.Changed = e.changed
	return f
}

// Invalidate requests a fresh value or retries a failure. Changes during a
// pending read schedule one follow-up. An unobserved cached key waits until
// its next Retain. An unknown key does no work.
func (c *Cache[K, T]) Invalidate(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		return
	}
	e.dirty = true
	if e.callers > 0 && e.pending == nil {
		c.start(key, e)
	}
}

func (c *Cache[K, T]) start(key K, e *entry[K, T]) {
	e.stopTimer()
	ctx := context.Background()
	if c.scope != nil {
		if !c.scope.Valid() {
			return
		}
		ctx = c.scope.Context()
	}
	done := e.read.Load(ctx, key)
	e.dirty = false
	e.pending, e.err = done, nil
	e.notify()
	go func() {
		<-done
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[key] != e || e.pending != done || c.retired() {
			return
		}
		s := e.read.Snapshot()
		e.settled = time.Now()
		e.pending, e.err = nil, s.Err
		e.withheld = s.Err != nil
		if s.HasValue {
			e.value, e.hasValue = s.Value, true
		}
		if e.dirty {
			c.start(key, e)
			return
		}
		e.notify()
		c.schedulePoll(key, e)
	}()
}

func (e *entry[K, T]) notify() {
	close(e.changed)
	e.changed = make(chan struct{})
}

// Close cancels outstanding reads, wakes waiters and forgets every value in
// this session. Later calls leave the cache closed.
func (c *Cache[K, T]) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopRetirement != nil {
		c.stopRetirement()
		c.stopRetirement = nil
	}
	for _, e := range c.entries {
		e.stopTimer()
		e.read.Clear()
		close(e.changed)
	}
	c.entries = nil
	c.fetch = nil
}
