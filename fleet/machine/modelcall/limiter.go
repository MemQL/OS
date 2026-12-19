package modelcall

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Limiter is how many model calls this machine runs at once. There is one for
// the machine, however many callers it has: the ceiling is a statement about
// the hardware, so whoever runs calls here shares it.
//
// A call that finds the machine full waits for a slot (Acquire). It is not
// refused at once, because a refused call is a failed call.
//
// It counts slots taken, never calls on their way to one. A call that has
// taken nothing yet is not counted: counted, two calls arriving together
// against a ceiling of one would each see the other and wait for a slot
// neither holds.
type Limiter struct {
	mu       sync.Mutex
	perModel map[string]int
	total    int
	// freed is closed and replaced each time a slot is given back. A waiter
	// takes the channel, checks again, and wakes when it closes. A channel
	// and not a condition, so a waiter can also wait on its own time and
	// cancellation.
	freed chan struct{}
}

// NewLimiter returns an empty one. Share it across the machine.
func NewLimiter() *Limiter {
	return &Limiter{perModel: make(map[string]int), freed: make(chan struct{})}
}

// ErrFull is what Acquire's error is when no slot came free in the time it
// was given.
var ErrFull = errors.New("the machine stayed at its model concurrency limit")

// fullError names the ceiling that stayed full, and for how long.
type fullError struct{ detail string }

func (e *fullError) Error() string        { return e.detail }
func (e *fullError) Is(target error) bool { return target == ErrFull }

// Acquire takes one slot for the model, waiting for one while the machine is
// full, for as long as wait at most. modelCap and machineCap are the ceilings
// for this model and for the machine; zero means that one is not stated and
// does not bind. It returns the function that gives the slot back, which may
// be called more than once.
//
// When no slot comes free in time the error is ErrFull, and when ctx ends
// first it is ctx's. Either way no slot is held.
func (l *Limiter) Acquire(ctx context.Context, modelID string, modelCap, machineCap int, wait time.Duration) (release func(), err error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		// The channel is taken before the try, so a slot given back between
		// a failed try and the wait is never missed.
		freed := l.changed()
		if l.tryAcquire(modelID, modelCap, machineCap) {
			var once sync.Once
			return func() { once.Do(func() { l.release(modelID) }) }, nil
		}
		select {
		case <-freed:
		case <-deadline.C:
			if modelCap > 0 {
				return nil, &fullError{fmt.Sprintf("model %q stayed at its concurrency limit of %d on this machine for %s", modelID, modelCap, wait)}
			}
			return nil, &fullError{fmt.Sprintf("this machine stayed at its model concurrency limit of %d for %s", machineCap, wait)}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// tryAcquire takes one slot for modelID if both ceilings allow it.
func (l *Limiter) tryAcquire(modelID string, modelCap, machineCap int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if modelCap > 0 && l.perModel[modelID] >= modelCap {
		return false
	}
	if machineCap > 0 && l.total >= machineCap {
		return false
	}
	l.perModel[modelID]++
	l.total++
	return true
}

// changed is the channel the next release closes.
func (l *Limiter) changed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.freed
}

// release gives back the slot tryAcquire took for modelID, and wakes every
// waiter to check again.
func (l *Limiter) release(modelID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := l.perModel[modelID]; n <= 1 {
		delete(l.perModel, modelID)
	} else {
		l.perModel[modelID] = n - 1
	}
	if l.total > 0 {
		l.total--
	}
	close(l.freed)
	l.freed = make(chan struct{})
}

// InFlightByModel reports the slots held, by model.
func (l *Limiter) InFlightByModel() map[string]int {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int, len(l.perModel))
	for id, n := range l.perModel {
		if n > 0 {
			out[id] = n
		}
	}
	return out
}

// InFlight reports how many slots are held.
func (l *Limiter) InFlight() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
}
