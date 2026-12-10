// Package web provides headless policies for web interfaces.
package web

import (
	"sync"
	"time"
)

// OutagePhase is the feedback appropriate for the current visible outage.
type OutagePhase uint8

const (
	// Quiet covers connected, hidden, and briefly disconnected callers.
	Quiet OutagePhase = iota
	// Reconnecting begins after two seconds of visible disconnection.
	Reconnecting
	// RetryAvailable begins after thirty seconds of visible disconnection.
	// The caller decides whether to ask the transport to retry.
	RetryAvailable
)

// An Outage tracks one connection's visible recovery period. Its zero value is
// quiet. A caller that closes reports itself hidden to release the timer.
type Outage struct {
	mu      sync.Mutex
	active  *outageWindow
	phase   OutagePhase
	changed chan struct{}
}

type outageWindow struct {
	retryAt time.Time
	timer   *time.Timer
}

// Update records visibility and transport connectivity together. All transport
// states short of connected share the same continuous outage.
func (o *Outage) Update(visible, connected bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	recovering := visible && !connected
	if recovering == (o.active != nil) {
		return
	}
	if !recovering {
		o.active.timer.Stop()
		o.active = nil
		o.setPhase(Quiet)
		return
	}
	w := &outageWindow{retryAt: time.Now().Add(30 * time.Second)}
	o.active = w
	w.timer = time.AfterFunc(2*time.Second, func() { o.advance(w) })
}

// State returns the current phase and a signal that closes on its next
// change. Read State again after the signal closes to observe the latest phase.
func (o *Outage) State() (OutagePhase, <-chan struct{}) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.changed == nil {
		o.changed = make(chan struct{})
	}
	return o.phase, o.changed
}

func (o *Outage) advance(w *outageWindow) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active != w {
		return
	}
	if remaining := time.Until(w.retryAt); remaining > 0 {
		o.setPhase(Reconnecting)
		w.timer.Reset(remaining)
		return
	}
	o.setPhase(RetryAvailable)
}

func (o *Outage) setPhase(next OutagePhase) {
	if next == o.phase {
		return
	}
	o.phase = next
	if o.changed != nil {
		close(o.changed)
		o.changed = nil
	}
}
