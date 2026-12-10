package loading

import (
	"context"
	"time"
)

// Indicator describes which part of a read is still pending.
type Indicator uint8

const (
	// Quiet means the caller can omit loading feedback.
	Quiet Indicator = iota
	// InitialLoad means the first result is still outstanding.
	InitialLoad
	// Refresh means a previously successful value remains available.
	Refresh
	// NextPage means a continuation is pending and earlier pages are retained.
	NextPage
)

// Feedback observes a read. Wait decides whether to show WhenSlow. Changed
// wakes observers when a read starts, settles or is retired. Observe again
// after it closes. An absent or exhausted source may have a nil Changed channel.
type Feedback struct {
	WhenSlow Indicator
	Changed  <-chan struct{}
	started  <-chan struct{}
	since    *time.Time
	retired  <-chan struct{}
}

// RunningFeedback observes a fetch already dispatched by a read source.
// since is the dispatch time. The source closes settled after publishing a
// result or retiring that fetch, even if the transport continues running.
func RunningFeedback(kind Indicator, since time.Time, settled <-chan struct{}) Feedback {
	return Feedback{
		WhenSlow: kind,
		Changed:  settled,
		since:    &since,
		retired:  settled,
	}
}

// Feedback observes the current request, including one waiting for its input
// to settle. When idle, Changed wakes observers on the next load.
func (l *Loader[K, T]) Feedback() Feedback {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active == nil {
		if l.nextRead == nil {
			l.nextRead = make(chan struct{})
		}
		return Feedback{Changed: l.nextRead}
	}
	r := l.active
	return Feedback{
		WhenSlow: InitialLoad,
		Changed:  r.done,
		started:  r.started,
		since:    &r.startedAt,
		retired:  r.ctx.Done(),
	}
}

// Wait returns the indication once the fetch has been running for grace.
// A nonpositive grace permits immediate feedback when the fetch starts.
// Returns Quiet for an idle or retired read, or if the observing context
// ends. Canceling that context only stops this observation. When feedback
// appears, wait for Changed to read the owner's updated state.
func (f Feedback) Wait(ctx context.Context, grace time.Duration) Indicator {
	if f.since == nil {
		return Quiet
	}
	if f.started != nil {
		select {
		case <-f.started:
		case <-ctx.Done():
			return Quiet
		case <-f.retired:
			return Quiet
		}
	}
	if left := time.Until(f.since.Add(grace)); left > 0 {
		timer := time.NewTimer(left)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return Quiet
		case <-f.retired:
			return Quiet
		}
	}
	select {
	case <-ctx.Done():
		return Quiet
	case <-f.retired:
		return Quiet
	default:
		return f.WhenSlow
	}
}
