package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Settings belongs to one account. Time intervals are in seconds. Models
// lists approved names for each size in preference order. A machine cannot
// assign itself a different size or enable a model by advertising one.
type Settings struct {
	Models       map[Size][]string `json:"models"`
	PerPerson    int               `json:"perPerson"`
	PerHour      int               `json:"perHour"`
	PerAccount   int               `json:"perAccount"`
	AnswerWithin int               `json:"answerWithin"`
	MaxWithin    int               `json:"maxWithin"`
	PollSeconds  int               `json:"pollSeconds"`
	Heartbeat    int               `json:"heartbeat"`
	LostAfter    int               `json:"lostAfter"`
	OnlineFor    int               `json:"onlineFor"`
	HeadStart    int               `json:"headStart"`
	MaxAttempts  int               `json:"maxAttempts"`
	ContentFor   int               `json:"contentFor"`
	ReceiptsFor  int               `json:"receiptsFor"`
}

func DefaultSettings() Settings {
	return Settings{Models: map[Size][]string{}, PerPerson: 5, PerHour: 60, PerAccount: 200, AnswerWithin: 120, MaxWithin: 600, PollSeconds: 25, Heartbeat: 20, LostAfter: 90, OnlineFor: 120, HeadStart: 3, MaxAttempts: 2, ContentFor: 3600, ReceiptsFor: 30 * 86400}
}
func (s Settings) copy() Settings {
	m := make(map[Size][]string, len(s.Models))
	for k, v := range s.Models {
		m[k] = slices.Clone(v)
	}
	s.Models = m
	return s
}

var modelID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_./:+-]{0,179}$")

func validName(s string) bool {
	return len(s) <= 120 && strings.TrimSpace(s) != "" && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
func (s Settings) valid() bool {
	if s.PerPerson <= 0 || s.PerAccount <= 0 || s.PerHour <= 0 ||
		s.AnswerWithin <= 0 || s.AnswerWithin > s.MaxWithin || s.MaxWithin > 600 ||
		s.PollSeconds <= 0 || s.PollSeconds > 25 || s.Heartbeat <= 0 || s.Heartbeat >= s.LostAfter ||
		s.LostAfter > s.OnlineFor || s.OnlineFor > 600 || s.HeadStart < 0 || s.HeadStart > s.MaxWithin ||
		s.MaxAttempts < 1 || s.MaxAttempts > 2 || s.ContentFor < s.MaxWithin || s.ContentFor > 3600 ||
		s.ReceiptsFor < 3600 || s.ReceiptsFor > 30*86400 {
		return false
	}
	seen := map[string]bool{}
	for size, list := range s.Models {
		if size < Small || size > Large || len(list) > 100 {
			return false
		}
		for _, name := range list {
			if !modelID.MatchString(name) || seen[name] {
				return false
			}
			seen[name] = true
		}
	}
	return true
}
func (q *Queue) settingsFor(account string) Settings {
	if s, ok := q.settings[account]; ok {
		return s
	}
	return DefaultSettings()
}
func (q *Queue) Settings(account string) Settings {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.settingsFor(account).copy()
}
func (q *Queue) Configure(a Actor, s Settings) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.can(a, Manage) || !s.valid() {
		return false
	}
	q.settings[a.Account] = s.copy()
	q.sweep(q.now())
	q.wake()
	return true
}

type Offer struct {
	Name    string  `json:"name"`
	Size    Size    `json:"size,omitempty"`
	Context int     `json:"context"`
	Tested  bool    `json:"tested"`
	Speed   float64 `json:"speed,omitempty"`
}

func validOffers(models []Offer) bool {
	if len(models) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, m := range models {
		if !modelID.MatchString(m.Name) || seen[m.Name] || m.Context < 0 || m.Speed < 0 || math.IsNaN(m.Speed) || math.IsInf(m.Speed, 0) {
			return false
		}
		seen[m.Name] = true
	}
	return true
}
func (q *Queue) PairNamed(a Actor, id Agent, name string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !validName(name) || id.Account != a.Account || id.ID == "" || q.agents[id] != nil || !q.can(a, Machines) {
		return false
	}
	q.agents[id] = &machineState{owner: a, name: name}
	return true
}
func (q *Queue) enabled(m *machineState) bool {
	return m != nil && !m.paused && !m.revoked && q.can(m.owner, Machines)
}
func (q *Queue) Enabled(id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.enabled(q.agents[id])
}

// Offer replaces the authorized machine's current advertisement atomically.
// An empty name keeps its existing label. A zero-length list withdraws all models.
func (q *Queue) Offer(id Agent, name string, models []Offer) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if !q.enabled(m) || (name == "" && m.name == "") || (name != "" && !validName(name)) || !validOffers(models) {
		return false
	}
	if name != "" {
		m.name = name
	}
	m.size = 0
	m.models = slices.Clone(models)
	for i := range m.models {
		m.models[i].Size = 0
	}
	m.seen = q.now()
	q.sweep(m.seen)
	q.wake()
	return true
}
func seconds(i int) time.Duration { return time.Duration(i) * time.Second }

// selectModel chooses the smallest compatible size on a machine, then the
// first allowed model in that size. An in-flight job keeps its assigned model.
func (q *Queue) selectModel(m *machineState, c *call) (string, Size, bool) {
	minimum, exact := c.req.Size, c.req.Exact
	if m.size != 0 {
		return "", m.size, m.size >= minimum && (!exact || m.size == minimum) && c.model == ""
	}
	s := q.settingsFor(m.owner.Account)
	for size := minimum; size <= Large; size++ {
		if exact && size != minimum {
			break
		}
		for _, name := range s.Models[size] {
			if c.model != "" && (name != c.model || size != c.assigned) {
				continue
			}
			for _, offer := range m.models {
				if offer.Name == name && offer.Tested && offer.Context > len(c.req.Messages) {
					// Even one token per turn plus an answer must fit. The worker
					// performs the exact check with the selected model's tokenizer.
					return name, size, true
				}
			}
		}
	}
	return "", 0, false
}
func (q *Queue) online(m *machineState, now time.Time) bool {
	return q.enabled(m) && !m.seen.IsZero() && now.Sub(m.seen) < seconds(q.settingsFor(m.owner.Account).OnlineFor)
}
func (q *Queue) available(m *machineState, now time.Time) bool {
	if !q.online(m, now) {
		return false
	}
	_, _, ok := q.selectModel(m, &call{req: Request{Size: Small}})
	return ok
}
func (q *Queue) Available(id Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.available(q.agents[id], q.now())
}

// A larger model is a fallback, not a way for a fast poller to bypass an
// available smaller model. Keep the caller's own-machine head start.
func (q *Queue) smallerAvailable(c *call, candidate Size, now time.Time) bool {
	if candidate <= c.req.Size {
		return false
	}
	ownOnly := now.Sub(c.created) < seconds(q.settingsFor(c.actor.Account).HeadStart) && q.ownerOnline(c, now)
	busy := map[Agent]bool{}
	for _, other := range q.calls {
		if other.finished.IsZero() && other.machine.ID != "" {
			busy[other.machine] = true
		}
	}
	for id, m := range q.agents {
		if busy[id] || ownOnly && m.owner != c.actor || !q.eligible(c, id, now) {
			continue
		}
		if _, size, ok := q.selectModel(m, c); ok && size < candidate {
			return true
		}
	}
	return false
}

// Rename changes only the operator label. The machine cannot replace it
// while advertising a new model list.
func (q *Queue) Rename(a Actor, id Agent, name string) bool {
	return q.RenameReviewed(a, id, name, "")
}

// LabelVersion changes when the editable machine label changes.
func LabelVersion(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

// RenameReviewed checks the label in the same critical section as the write.
// An empty expectation preserves callers that do not use a review.
func (q *Queue) RenameReviewed(a Actor, id Agent, name, expected string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.agents[id]
	if m == nil || m.owner != a || m.revoked || !validName(name) || !q.can(a, Machines) || expected != "" && LabelVersion(m.name) != expected {
		return false
	}
	m.name = name
	return true
}
