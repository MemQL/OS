// Package queue models the Fleet dispatch state machine with a single
// in-memory write gate. The host restores and commits private state under
// a database transaction and supplies the authenticated Actor or Agent.
package queue

import (
	"slices"
	"time"
)

type Actor struct {
	Account, Person string
	System          bool
}
type Agent struct{ Account, ID string }
type Area string

const (
	Read      Area = "app:fleet"
	Machines  Area = "app:fleet/machines"
	Lend      Area = "app:fleet/lend"
	Inference Area = "app:fleet/inference"
	Manage    Area = "app:fleet/manage"
)

// Access is a current membership snapshot. GroupGrants represents already
// resolved group policies, never values supplied by a calling machine.
type Access struct {
	Role                      string
	Groups                    []string
	PersonGrants, GroupGrants map[Area]bool
}

func (a Access) Allows(area Area) bool {
	if !slices.Contains([]string{"owner", "developer", "admin", "user", "viewer"}, a.Role) {
		return false
	}
	var allowed bool
	switch area {
	case Read, Machines:
		allowed = a.Role != "viewer"
	case Lend:
		allowed = a.Role == "owner" || a.Role == "developer"
	case Inference:
		allowed = true
	case Manage:
		allowed = a.Role == "owner"
	default:
		return false
	}
	if v, ok := a.PersonGrants[area]; ok {
		return v
	}
	if v, ok := a.GroupGrants[area]; ok {
		return v
	}
	return allowed
}
func (q *Queue) can(a Actor, area Area) bool {
	if a.Account == "" {
		return false
	}
	if a.System {
		return a.Person == "" && a.Account == q.primary && area == Inference
	}
	return a.Person != "" && q.access(a).Allows(area)
}

type Share struct {
	Everyone       bool
	People, Groups []string
}
type machineState struct {
	owner           Actor
	name            string
	models          []Offer
	size            Size
	share           Share
	paused, revoked bool
	seen            time.Time
}

func (q *Queue) Pair(a Actor, id Agent, size Size) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id.Account != a.Account || id.ID == "" || q.agents[id] != nil || size < Small || size > Large || !q.can(a, Machines) {
		return false
	}
	q.agents[id] = &machineState{owner: a, size: size, seen: q.now()}
	return true
}
func (q *Queue) Share(a Actor, id Agent, share Share) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || m.revoked || m.owner != a {
		return false
	}
	enabled := share.Everyone || len(share.People)+len(share.Groups) > 0
	if enabled && !q.can(a, Lend) || !enabled && !q.can(a, Machines) {
		return false
	}
	m.share = Share{Everyone: share.Everyone, People: slices.Clone(share.People), Groups: slices.Clone(share.Groups)}
	q.sweep(q.now())
	q.wake()
	return true
}
func (q *Queue) Pause(a Actor, id Agent, paused bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || m.revoked || m.owner != a || !q.can(a, Machines) {
		return false
	}
	m.paused = paused
	// A named worker must advertise again after a pause. Stand-ins paired
	// with a fixed size have no advertisement channel.
	if paused && m.name != "" {
		m.seen = time.Time{}
	}
	q.sweep(q.now())
	q.wake()
	return true
}
func (q *Queue) Revoke(a Actor, id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || m.revoked || id.Account != a.Account || !(m.owner == a && q.can(a, Machines) || q.can(a, Manage)) {
		return false
	}
	m.revoked = true
	m.share = Share{}
	q.sweep(q.now())
	q.wake()
	return true
}
func (q *Queue) Ping(id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if !q.enabled(m) {
		return false
	}
	m.seen = q.now()
	return true
}

// A system call is never an owner's call. It requires an explicit account
// share and cannot travel between accounts.
func (q *Queue) eligible(c *call, id Agent, now time.Time) bool {
	m := q.agents[id]
	if id.Account != c.actor.Account || !q.online(m, now) || !q.can(c.actor, Inference) {
		return false
	}
	if _, _, ok := q.selectModel(m, c); !ok {
		return false
	}
	return m.owner == c.actor || c.req.Any && q.authorizedShare(m, c.actor)
}
