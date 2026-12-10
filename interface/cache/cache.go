// Package cache shares retained reads within one session.
package cache

import (
	"context"
	"sync"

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
	Changed  <-chan struct{}
}

// Cache belongs to one session. Use a key that identifies every input to a
// read and treat cached values as immutable.
type Cache[K comparable, T any] struct {
	mu      sync.Mutex
	fetch   func(context.Context, K) (T, error)
	entries map[K]*entry[K, T]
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
}

// New creates an empty cache. Bind fetch to the session that owns the cache.
func New[K comparable, T any](fetch func(context.Context, K) (T, error)) *Cache[K, T] {
	return &Cache[K, T]{fetch: fetch, entries: make(map[K]*entry[K, T])}
}

// Retain shares the key's read and returns an idempotent release. The last
// release cancels pending work and keeps the last successful value. A clean
// value is immediately available to a returning caller without a new fetch.
func (c *Cache[K, T]) Retain(key K) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return func() {}
	}
	e := c.entries[key]
	if e == nil {
		e = &entry[K, T]{read: loading.New(c.fetch), changed: make(chan struct{}), dirty: true}
		c.entries[key] = e
	}
	e.callers++
	if e.dirty && e.pending == nil {
		c.start(key, e)
	}
	return sync.OnceFunc(func() { c.release(key) })
}

func (c *Cache[K, T]) release(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
		return
	}
	e.callers--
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
	e := c.entries[key]
	if e == nil {
		return Snapshot[T]{}
	}
	return Snapshot[T]{Value: e.value, HasValue: e.hasValue, Loading: e.pending != nil, Err: e.err, Changed: e.changed}
}

// Feedback observes loading activity for a retained key. Changed wakes a
// caller when a read starts, finishes or is retired. An absent key has no signal.
func (c *Cache[K, T]) Feedback(key K) loading.Feedback {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[key]
	if e == nil {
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
	done := e.read.Load(context.Background(), key)
	e.dirty = false
	e.pending, e.err = done, nil
	e.notify()
	go func() {
		<-done
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[key] != e || e.pending != done {
			return
		}
		s := e.read.Snapshot()
		e.pending, e.err = nil, s.Err
		if s.HasValue {
			e.value, e.hasValue = s.Value, true
		}
		if e.dirty {
			c.start(key, e)
			return
		}
		e.notify()
	}()
}

func (e *entry[K, T]) notify() {
	close(e.changed)
	e.changed = make(chan struct{})
}

// Close cancels outstanding reads, wakes waiters and forgets every value in
// this session. Later Retain and Invalidate calls leave the cache closed.
func (c *Cache[K, T]) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		e.read.Clear()
		close(e.changed)
	}
	c.entries = nil
	c.fetch = nil
}
