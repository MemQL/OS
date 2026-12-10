// Package loading coordinates on-demand reads whose results share one destination.
package loading

import (
	"context"
	"sync"
)

// Snapshot describes the most recently requested key. HasValue is true after
// a successful read, including one that returned the zero value.
type Snapshot[K, T any] struct {
	Key      K
	Value    T
	HasValue bool
	Loading  bool
	Err      error
}

// A Loader holds one current read. Use separate loaders for independent reads.
type Loader[K, T any] struct {
	fetch  func(context.Context, K) (T, error)
	mu     sync.Mutex
	active *request
	state  Snapshot[K, T]
}

type request struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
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
	return l.state
}

// Load clears the previous result, cancels any pending read and starts a fresh
// read, even for the same key. Include the identity and inputs of the read in
// key. The returned channel closes on completion, cancellation or replacement.
func (l *Loader[K, T]) Load(parent context.Context, key K) <-chan struct{} {
	ctx, cancel := context.WithCancel(parent)
	r := &request{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	l.replace(r, Snapshot[K, T]{Key: key, Loading: true})

	stop := context.AfterFunc(ctx, func() {
		var zero T
		l.finish(r, zero, ctx.Err())
	})
	go func() {
		if ctx.Err() != nil {
			return
		}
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

func (l *Loader[K, T]) replace(next *request, state Snapshot[K, T]) {
	l.mu.Lock()
	old := l.active
	l.active, l.state = next, state
	l.mu.Unlock()
	if old != nil {
		old.release()
	}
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
