package queue

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

type Refusal string

const (
	NoMachine   Refusal = "no_machine"
	NotAllowed  Refusal = "not_allowed"
	TooLarge    Refusal = "too_large"
	BadSchema   Refusal = "bad_schema"
	Busy        Refusal = "busy"
	Expired     Refusal = "expired"
	MachineLost Refusal = "machine_lost"
	ModelFailed Refusal = "model_failed"
	Cancelled   Refusal = "cancelled"
)

type Size int

const (
	Small Size = iota + 1
	Medium
	Large
)

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}
type Request struct {
	Purpose, Reference string
	Messages           []Message
	Schema             json.RawMessage
	Size               Size
	Exact, Any         bool
	Within             time.Duration
}
type Result struct {
	Usage
	Machine   Agent
	Reference string
	Ticket    string
	Refused   Refusal
	Waiting   bool
	JSON      json.RawMessage
}
type Work struct {
	Model    string
	Ticket   string
	Attempt  int
	Messages []Message
	Schema   json.RawMessage
	Size     Size
	Deadline time.Time
}
type call struct {
	ticket                            string
	actor                             Actor
	created, deadline, last, finished time.Time
	req                               Request
	schema                            *jsonschema.Schema
	machine                           Agent
	attempt                           int
	model                             string
	assigned                          Size
	acknowledged                      bool
	result                            Result
	collected                         bool
}
type Queue struct {
	mu       sync.Mutex
	primary  string
	settings map[string]Settings
	now      func() time.Time
	access   func(Actor) Access
	agents   map[Agent]*machineState
	next     uint64
	calls    map[string]*call
	order    []string
	waiting  map[Agent]chan struct{}
}

// New uses an injected clock and membership lookup. The lookup must not
// re-enter the queue. Tickets identify rows, not access rights.
func New(primary string, now func() time.Time, access func(Actor) Access) *Queue {
	return &Queue{primary: primary, settings: map[string]Settings{}, now: now, access: access, agents: map[Agent]*machineState{}, calls: map[string]*call{}, waiting: map[Agent]chan struct{}{}}
}

// Purpose is retained on receipts. Accept short operation names only.
var purposeID = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,80}$")

func check(r Request) (*jsonschema.Schema, Refusal) {
	if len(r.Schema) > contract.MaxSchemaBytes || len(r.Purpose) > 80 || len(r.Reference) > 200 || r.Within > 10*time.Minute {
		return nil, TooLarge
	}
	if r.Within < 0 || !purposeID.MatchString(r.Purpose) || strings.TrimSpace(r.Reference) == "" || r.Size < Small || r.Size > Large || len(r.Messages) == 0 {
		return nil, BadSchema
	}
	total := 0
	for _, m := range r.Messages {
		total += len(m.Text) + len(m.Role)
		if total > contract.MaxMessagesBytes {
			return nil, TooLarge
		}
		if m.Role != "user" && m.Role != "system" && m.Role != "assistant" || strings.TrimSpace(m.Text) == "" {
			return nil, BadSchema
		}
	}
	if b, _ := json.Marshal(r.Messages); len(b) > contract.MaxMessagesBytes {
		return nil, TooLarge
	}
	schema, err := contract.Compile(r.Schema)
	if err != nil {
		return nil, BadSchema
	}
	return schema, ""
}
func (q *Queue) Ask(actor Actor, r Request) Result {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.can(actor, Inference) {
		return Result{Refused: NotAllowed}
	}
	schema, failure := check(r)
	if failure != "" {
		return Result{Refused: failure}
	}
	now := q.now()
	q.sweep(now)
	s := q.settingsFor(actor.Account)
	if r.Within > seconds(s.MaxWithin) {
		return Result{Refused: TooLarge}
	}
	if r.Within == 0 {
		r.Within = seconds(s.AnswerWithin)
	}
	c := &call{actor: actor, req: r, schema: schema, created: now, deadline: now.Add(r.Within)}
	found := false
	for id := range q.agents {
		if q.eligible(c, id, now) {
			found = true
			break
		}
	}
	if !found {
		// Only disclose a context limit for a model the caller can use.
		probe := *c
		probe.req.Messages = nil
		for id := range q.agents {
			if q.eligible(&probe, id, now) {
				return Result{Refused: TooLarge}
			}
		}
		return Result{Refused: NoMachine}
	}
	active, person, hour := 0, 0, 0
	for _, old := range q.calls {
		if old.actor.Account != actor.Account {
			continue
		}
		if old.actor == actor && now.Sub(old.created) < time.Hour {
			hour++
		}
		if old.finished.IsZero() {
			active++
			if old.actor == actor {
				person++
			}
		}
	}
	if active >= s.PerAccount || person >= s.PerPerson || hour >= s.PerHour {
		return Result{Refused: Busy}
	}
	q.next++
	c.ticket = strconv.FormatUint(q.next, 10)
	c.req.Messages = slices.Clone(r.Messages)
	c.req.Schema = slices.Clone(r.Schema)
	q.calls[c.ticket] = c
	q.order = append(q.order, c.ticket)
	q.wake()
	return Result{Ticket: c.ticket, Waiting: true}
}

func (q *Queue) Take(id Agent) (Work, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	q.sweep(now)
	return q.take(id, now)
}

func (q *Queue) take(id Agent, now time.Time) (Work, bool) {
	m := q.agents[id]
	if m == nil || m.paused || m.revoked || !q.can(m.owner, Machines) {
		return Work{}, false
	}
	m.seen = now
	for _, c := range q.calls {
		if c.finished.IsZero() && c.machine == id {
			return Work{}, false
		}
	}
	for _, t := range q.order {
		c := q.calls[t]
		if !c.finished.IsZero() || c.machine.ID != "" || !q.eligible(c, id, now) {
			continue
		}
		if m.owner != c.actor && now.Sub(c.created) < seconds(q.settingsFor(id.Account).HeadStart) && q.ownerOnline(c, now) {
			continue
		}
		model, size, _ := q.selectModel(m, c)
		if q.smallerAvailable(c, size, now) {
			continue
		}
		c.model, c.assigned = model, size
		c.machine = id
		c.attempt++
		c.last = now
		return Work{Ticket: c.ticket, Attempt: c.attempt, Messages: slices.Clone(c.req.Messages), Schema: slices.Clone(c.req.Schema), Size: c.assigned, Model: c.model, Deadline: c.deadline}, true
	}
	return Work{}, false
}
func (q *Queue) ownerOnline(c *call, now time.Time) bool {
	for id, m := range q.agents {
		if m.owner == c.actor && q.eligible(c, id, now) {
			return true
		}
	}
	return false
}
func (q *Queue) running(id Agent, ticket string, attempt int, now time.Time) *call {
	q.sweep(now)
	c := q.calls[ticket]
	if c == nil || id.ID == "" || c.machine != id || c.attempt != attempt || !c.finished.IsZero() || !q.eligible(c, id, now) {
		return nil
	}
	return c
}
func (q *Queue) Alive(id Agent, ticket string, attempt int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	c := q.running(id, ticket, attempt, now)
	if c == nil {
		return false
	}
	c.last = now
	q.agents[id].seen = now
	return true
}

// Answer acknowledges a current attempt even when it produced bad data.
// A failed model answer can never be collected as usable JSON.
func (q *Queue) Answer(id Agent, ticket string, attempt int, data []byte) bool {
	return q.AnswerWith(id, ticket, attempt, data, "", Usage{})
}
func (q *Queue) Collect(actor Actor, ticket string) Result {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweep(q.now())
	c := q.calls[ticket]
	if c == nil || c.collected || actor != c.actor || !q.can(actor, Inference) {
		return Result{Refused: NotAllowed}
	}
	if c.finished.IsZero() {
		return Result{Ticket: ticket, Waiting: true}
	}
	result := c.result
	c.clear()
	return result
}
func (q *Queue) Cancel(actor Actor, ticket string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	q.sweep(now)
	c := q.calls[ticket]
	if c == nil || actor != c.actor || !q.can(actor, Inference) || !c.finished.IsZero() {
		return false
	}
	c.finish(now, Cancelled)
	return true
}
func (c *call) finish(now time.Time, why Refusal) {
	c.finished = now
	c.req.Messages = nil
	c.req.Schema = nil
	c.schema = nil
	c.result = Result{Ticket: c.ticket, Refused: why, Reference: c.req.Reference, Machine: c.machine, Usage: Usage{Model: c.model}}
	c.req.Reference = ""
}
func (c *call) clear()  { c.result.JSON = nil; c.result.Reference = ""; c.collected = true }
func (q *Queue) Sweep() { q.mu.Lock(); defer q.mu.Unlock(); q.sweep(q.now()) }
func (q *Queue) sweep(now time.Time) {
	remaining := q.order[:0]
	for _, ticket := range q.order {
		c := q.calls[ticket]
		s := q.settingsFor(c.actor.Account)
		if c.finished.IsZero() {
			switch {
			case !now.Before(c.deadline):
				c.finish(now, Expired)
			case c.machine.ID != "" && (!q.eligible(c, c.machine, now) || now.Sub(c.last) >= seconds(s.LostAfter)):
				// Missing heartbeats override the longer idle presence window.
				// A fresh work poll can advertise the machine again.
				if now.Sub(c.last) >= seconds(s.LostAfter) {
					q.agents[c.machine].seen = time.Time{}
				}
				if c.attempt >= s.MaxAttempts {
					c.finish(now, MachineLost)
				} else {
					c.machine = Agent{}
					c.model = ""
					c.assigned = 0
					q.wake()
				}
			}
		}
		if !c.finished.IsZero() && now.Sub(c.created) >= seconds(s.ContentFor) {
			c.clear()
		}
		if !c.finished.IsZero() && now.Sub(c.finished) >= seconds(s.ReceiptsFor) {
			delete(q.calls, ticket)
			continue
		}
		remaining = append(remaining, ticket)
	}
	q.order = remaining
}

// Matches checks caller and operation scope before a ticket can be
// collected or cancelled by another app. A ticket is never reassigned.
func (q *Queue) Matches(a Actor, ticket, purpose, reference string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	c := q.calls[ticket]
	if c == nil || c.collected || a != c.actor || c.req.Purpose != purpose || reference == "" || !q.can(a, Inference) {
		return false
	}
	if c.finished.IsZero() {
		return c.req.Reference == reference
	}
	return c.result.Reference == reference
}
