// Package action coordinates repeated attempts to perform one interface operation.
package action

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/MemQL/OS/interface/access"
)

// ErrBlocked means this attempt was declined locally and its work never ran.
var ErrBlocked = errors.New("action is pending or waiting to retry")

// State describes the running operation and any remaining wait before a retry.
// Another attempt can start when Pending is false and RetryAfter is zero.
type State struct {
	Pending    bool
	RetryAfter time.Duration
}

// An Action belongs to one operation in one caller's session. All attempts at
// that operation share it. The zero value is ready to use without a click
// cooldown. An Action must not be copied after first use.
type Action struct {
	mu       sync.Mutex
	cooldown time.Duration
	pending  bool
	retryAt  time.Time
}

// New sets the minimum interval between starts, even when work finishes quickly.
func New(cooldown time.Duration) *Action {
	return &Action{cooldown: cooldown}
}

// Run executes work synchronously once or returns ErrBlocked. It returns the
// operation's own error unchanged. If the error (possibly wrapped) supplies
// RetryAfter() time.Duration, Run honors that additional wait from the refusal.
// A retry always requires another call to Run.
func (a *Action) Run(work func() error) error {
	return a.run(context.Background(), nil, work)
}

func (a *Action) run(ctx context.Context, scope *access.Scope, work func() error) error {
	done := ctx.Done()
	a.mu.Lock()
	now := time.Now()
	if a.pending || now.Before(a.retryAt) {
		a.mu.Unlock()
		return ErrBlocked
	}
	// Check both lifetimes at admission, before spending the cooldown.
	// Request cancellation can lag behind retirement of its access scope.
	select {
	case <-done:
		a.mu.Unlock()
		return ctx.Err()
	default:
	}
	if scope != nil && !scope.Valid() {
		a.mu.Unlock()
		return context.Canceled
	}
	a.pending = true
	a.retryAt = now.Add(a.cooldown)
	a.mu.Unlock()

	var serverDeadline time.Time
	defer func() {
		a.mu.Lock()
		if serverDeadline.After(a.retryAt) {
			a.retryAt = serverDeadline
		}
		a.pending = false
		a.mu.Unlock()
	}()

	err := work()
	var limited interface{ RetryAfter() time.Duration }
	if errors.As(err, &limited) {
		serverDeadline = time.Now().Add(limited.RetryAfter())
	}
	return err
}

// RunContext runs the guarded write with the caller's context. A protected
// write checks its captured access scope at dispatch and before returning
// the outcome. A retired scope yields context.Canceled. A canceled request
// yields ctx.Err(). The guard stays pending until work returns and honors
// any retry window the server reports, including a late refusal.
func (a *Action) RunContext(ctx context.Context, work func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scope := access.FromContext(ctx)
	err := a.run(ctx, scope, func() error { return work(ctx) })
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if scope != nil && !scope.Valid() {
		return context.Canceled
	}
	return err
}

// State returns a snapshot. Run checks admission again when the caller submits.
func (a *Action) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return State{Pending: a.pending, RetryAfter: max(0, time.Until(a.retryAt))}
}
