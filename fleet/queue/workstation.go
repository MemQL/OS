package queue

// Drained requires a pause under the owner's current permission and no
// assignment to the machine. A paused machine cannot take a new assignment.
// Do not sweep here. An outstanding assignment must not be hidden by a read.
func (q *Queue) Drained(a Actor, id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || !m.paused || m.revoked || m.owner != a || !q.can(a, Machines) {
		return false
	}
	for _, c := range q.calls {
		if c.finished.IsZero() && c.machine == id {
			return false
		}
	}
	return true
}
