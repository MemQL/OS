// Package loading coordinates on-demand reads whose results share one destination.
package loading

import (
	"context"
	"sync"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/internal/snapshotjson"
)

// Snapshot describes the most recently requested key. HasValue is true after
// a successful read, including one that returned the zero value.
type Snapshot[K, T any] struct {
	Key      K
	Value    T
	HasValue bool
	Loading  bool
	Err      error
	scope    *access.Scope
}

// MarshalJSON withholds retained data and diagnostics when the read failed.
func (s Snapshot[K, T]) MarshalJSON() ([]byte, error) {
	type plain Snapshot[K, T]
	return snapshotjson.Marshal(plain(s), s.Err != nil, s.scope)
}

// A Loader holds one current read. Use separate loaders for independent reads.
type Loader[K, T any] struct {
	fetch    func(context.Context, K) (T, error)
	mu       sync.Mutex
	active   *request
	state    Snapshot[K, T]
	nextRead chan struct{}
}

type request struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	started   chan struct{}
	startedAt time.Time // Published by closing started just before fetch.
}

// New creates an idle loader. Calls to fetch can overlap if a superseded
// fetch takes time to return after cancellation.
func New[K, T any](fetch func(context.Context, K) (T, error)) *Loader[K, T] {
	return &Loader[K, T]{fetch: fetch}
}

// Snapshot returns the current state. Treat its key and value as immutable.
func (l *Loader[K, T]) Snapshot() Snapshot[K, T] {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.state.scope; s != nil && !s.Valid() {
		return Snapshot[K, T]{Err: context.Canceled, scope: s}
	}
	return l.state
}

// Load clears the previous result, cancels any pending read and starts a fresh
// read, even for the same key. Include the identity and inputs of the read in
// key. An already-canceled caller leaves the current read alone. The returned
// channel closes on completion, cancellation or replacement.
func (l *Loader[K, T]) Load(parent context.Context, key K) <-chan struct{} {
	return l.LoadAfter(parent, key, 0)
}

// LoadAfter makes key current immediately and waits for pause before fetching.
// For search, call it when the input changes. Each call restarts the wait.
// Use Load for explicit submission. A nonpositive pause skips the wait.
// Cancellation and Clear also settle a request while it is waiting.
func (l *Loader[K, T]) LoadAfter(parent context.Context, key K, pause time.Duration) <-chan struct{} {
	ctx, cancel := context.WithCancel(parent)
	r := &request{
		ctx:     ctx,
		cancel:  cancel,
		done:    make(chan struct{}),
		started: make(chan struct{}),
	}
	scope := access.FromContext(parent)
	if !l.replace(r, Snapshot[K, T]{Key: key, Loading: true, scope: scope}) {
		return r.done
	}

	stop := context.AfterFunc(ctx, func() {
		var zero T
		l.finish(r, zero, ctx.Err())
	})
	var timer *time.Timer
	if pause > 0 {
		timer = time.NewTimer(pause)
	}
	go func() {
		if timer != nil {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return
		}
		if scope != nil && !scope.Valid() {
			var zero T
			stop()
			l.finish(r, zero, context.Canceled)
			return
		}
		r.startedAt = time.Now()
		close(r.started)
		value, err := l.fetch(ctx, key)
		stop()
		l.finish(r, value, err)
	}()
	return r.done
}

// Clear cancels any pending read and forgets its key, value and error.
func (l *Loader[K, T]) Clear() {
	l.replace(nil, Snapshot[K, T]{})
}

func (l *Loader[K, T]) replace(next *request, state Snapshot[K, T]) bool {
	l.mu.Lock()
	if next != nil && (next.ctx.Err() != nil || (state.scope != nil && !state.scope.Valid())) {
		l.mu.Unlock()
		next.release()
		return false
	}
	old := l.active
	l.active, l.state = next, state
	if next != nil && l.nextRead != nil {
		close(l.nextRead)
		l.nextRead = nil
	}
	l.mu.Unlock()
	if old != nil {
		old.release()
	}
	return true
}

func (l *Loader[K, T]) finish(r *request, value T, err error) {
	l.mu.Lock()
	if l.active != r {
		l.mu.Unlock()
		return
	}
	if cause := r.ctx.Err(); cause != nil {
		err = cause
	}
	if scope := l.state.scope; scope != nil && !scope.Valid() {
		err = context.Canceled
	}
	l.state.Loading = false
	l.state.Err = err
	if err == nil {
		l.state.Value = value
		l.state.HasValue = true
	}
	l.active = nil
	l.mu.Unlock()
	r.release()
}

// Only the caller that removed this request from active may release it.
func (r *request) release() {
	r.cancel()
	close(r.done)
}
