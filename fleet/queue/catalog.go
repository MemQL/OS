package queue

import (
	"cmp"
	"slices"
	"time"
)

type MachineInfo struct {
	Agent     Agent     `json:"agent"`
	Name      string    `json:"name"`
	Owner     Actor     `json:"owner"`
	Models    []Offer   `json:"models,omitempty"`
	Share     Share     `json:"share"`
	Online    bool      `json:"online"`
	Available bool      `json:"available"`
	Paused    bool      `json:"paused"`
	Revoked   bool      `json:"revoked"`
	Seen      time.Time `json:"seen"`
}

func (q *Queue) authorizedShare(m *machineState, a Actor) bool {
	if m.owner.Account != a.Account || !q.can(m.owner, Lend) {
		return false
	}
	if m.share.Everyone {
		return true
	}
	if a.System {
		return false
	}
	if slices.Contains(m.share.People, a.Person) {
		return true
	}
	for _, g := range q.access(a).Groups {
		if slices.Contains(m.share.Groups, g) {
			return true
		}
	}
	return false
}
func copyShare(s Share) Share {
	return Share{Everyone: s.Everyone, People: slices.Clone(s.People), Groups: slices.Clone(s.Groups)}
}
func (q *Queue) sortedAgents() []Agent {
	ids := make([]Agent, 0, len(q.agents))
	for id := range q.agents {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b Agent) int {
		if n := cmp.Compare(a.Account, b.Account); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return ids
}

// Machines exposes sharing and hardware details only to the owner or a manager.
func (q *Queue) Machines(a Actor) []MachineInfo {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := []MachineInfo{}
	manager := q.can(a, Manage)
	if !manager && !q.can(a, Read) {
		return list
	}
	now := q.now()
	for _, id := range q.sortedAgents() {
		if id.Account != a.Account {
			continue
		}
		m := q.agents[id]
		privileged := manager || m.owner == a
		if !privileged && (m.revoked || !q.can(m.owner, Machines) || !q.authorizedShare(m, a)) {
			continue
		}
		info := MachineInfo{Agent: id, Name: m.name, Online: q.online(m, now), Available: q.available(m, now), Paused: m.paused, Revoked: m.revoked}
		if privileged {
			info.Owner = m.owner
			info.Share = copyShare(m.share)
			info.Seen = m.seen
			info.Models = slices.Clone(m.models)
			for i, offer := range info.Models {
				for size, names := range q.settingsFor(id.Account).Models {
					if slices.Contains(names, offer.Name) {
						info.Models[i].Size = size
						break
					}
				}
			}
		}
		list = append(list, info)
	}
	return list
}
