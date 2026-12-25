package queue

import (
	"cmp"
	"slices"
	"time"
)

// MachineInfo is a machine as one person sees it. Whole is false for somebody it
// is only lent to. They are not told its models, whom else it is lent to or when
// it was last in touch.
type MachineInfo struct {
	Agent                     Agent
	Name                      string
	Owner                     Actor
	Mine, Whole               bool
	Usable                    bool // whether they may use its inference
	State                     string
	Online, Available, Paused bool
	Models                    []ModelInfo
	Share                     Share
	Seen                      time.Time
}

// ModelInfo is a tested model of a machine, with the sizes of work it is chosen
// for.
type ModelInfo struct {
	Name  string
	Sizes []Size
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

// Machines are the ones a person may see in their account, without those that
// were removed: their own, those lent to them, and every one for a manager.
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
		m := q.agents[id]
		if id.Account != a.Account || m.revoked {
			continue
		}
		mine := m.owner == a
		lent := q.can(m.owner, Machines) && q.authorizedShare(m, a)
		if !manager && !mine && !lent {
			continue
		}
		info := MachineInfo{Agent: id, Name: m.name, Owner: m.owner, Mine: mine, Whole: manager || mine, Usable: (mine || lent) && q.can(a, Inference),
			State: q.state(id, m, now), Online: q.online(m, now), Available: q.available(m, now), Paused: m.paused}
		if info.Whole {
			info.Share = copyShare(m.share)
			info.Seen = m.seen
			info.Models = q.tested(m)
		}
		list = append(list, info)
	}
	return list
}

// state is what the machine is doing, in one word. The first that is true
// counts, because it is what somebody has to do something about.
func (q *Queue) state(id Agent, m *machineState, now time.Time) string {
	switch {
	case m.paused:
		return "paused"
	case !q.online(m, now):
		return "offline"
	case !q.available(m, now):
		return "needs_model"
	}
	for _, c := range q.calls {
		if c.finished.IsZero() && c.machine == id {
			return "working"
		}
	}
	return "ready"
}
func (q *Queue) tested(m *machineState) []ModelInfo {
	models := []ModelInfo{}
	chosen := q.settingsFor(m.owner.Account).Models
	for _, offer := range m.models {
		if !offer.Tested {
			continue
		}
		info := ModelInfo{Name: offer.Name, Sizes: []Size{}}
		for size := Small; size <= Large; size++ {
			if slices.Contains(chosen[size], offer.Name) {
				info.Sizes = append(info.Sizes, size)
			}
		}
		models = append(models, info)
	}
	return models
}

// Offered are the tested models of an account's machines, by name.
func (q *Queue) Offered(account string) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	names := []string{}
	for id, m := range q.agents {
		if id.Account != account || m.revoked {
			continue
		}
		for _, model := range q.tested(m) {
			names = append(names, model.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
