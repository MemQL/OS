package queue

import (
	"context"
	"time"
)

// wake is called under the queue gate. Coalesce adjacent updates. The
// receiver always checks the current grants and deadlines under the gate.
func (q *Queue) wake() {
	for _, ch := range q.waiting {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Bye makes a disconnect visible immediately. Remove this poll's slot
// before waking it, so a pending poll cannot mark the agent online again.
func (q *Queue) Bye(id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || m.revoked || !q.can(m.owner, Machines) {
		return false
	}
	m.seen = time.Time{}
	q.sweep(q.now())
	q.wake()
	delete(q.waiting, id)
	return true
}

// Poll is the local stand-in for a held work request. There is no HTTP
// listener. A caller can abandon a poll before the 25 second ceiling.
func (q *Queue) Poll(ctx context.Context, id Agent) (Work, bool) {
	settings := q.Settings(id.Account)
	ctx, cancel := context.WithTimeout(ctx, seconds(settings.PollSeconds))
	defer cancel()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waiting[id] != nil || ctx.Err() != nil {
		return Work{}, false
	}
	ch := make(chan struct{}, 1)
	q.waiting[id] = ch
	defer func() {
		if q.waiting[id] == ch {
			delete(q.waiting, id)
		}
	}()
	for q.waiting[id] == ch && ctx.Err() == nil {
		now := q.now()
		q.sweep(now)
		m := q.agents[id]
		if m == nil || m.paused || m.revoked || !q.can(m.owner, Machines) {
			break
		}
		for _, c := range q.calls {
			if c.finished.IsZero() && c.machine == id {
				return Work{}, false
			}
		}
		if w, ok := q.take(id, now); ok {
			return w, true
		}
		// A head start or a heartbeat timeout can expire without another write.
		settings = q.settingsFor(id.Account)
		wait := seconds(settings.PollSeconds)
		for _, c := range q.calls {
			if !c.finished.IsZero() || c.actor.Account != id.Account {
				continue
			}
			next := c.created.Add(seconds(settings.HeadStart))
			if c.machine.ID != "" {
				next = c.last.Add(seconds(settings.LostAfter))
			}
			if next.After(now) {
				wait = min(wait, next.Sub(now))
			}
		}
		q.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-ch:
		case <-timer.C:
		}
		timer.Stop()
		q.mu.Lock()
	}
	return Work{}, false
}
