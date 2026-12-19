package queue

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// State is an internal storage format. Only trusted storage adapters should
// read or write it. It carries private messages while a call is outstanding.
// A store may split the arrays into separate rows. Restore needs all active
// calls and uncollected answers, plus the last hour's receipts for quotas.
// Always preserve Next, even if there are no rows left.
type State struct {
	Version  int                 `json:"version"`
	Primary  string              `json:"primary"`
	Next     uint64              `json:"next"`
	Settings map[string]Settings `json:"settings"`
	Machines []StoredMachine     `json:"machines"`
	Calls    []StoredCall        `json:"calls"`
}

type StoredMachine struct {
	Agent   Agent     `json:"agent"`
	Owner   Actor     `json:"owner"`
	Name    string    `json:"name"`
	Size    Size      `json:"size"`
	Models  []Offer   `json:"models"`
	Share   Share     `json:"share"`
	Paused  bool      `json:"paused"`
	Revoked bool      `json:"revoked"`
	Seen    time.Time `json:"seen"`
}

type StoredCall struct {
	Ticket       string    `json:"ticket"`
	Actor        Actor     `json:"actor"`
	Created      time.Time `json:"created"`
	Deadline     time.Time `json:"deadline"`
	Last         time.Time `json:"last"`
	Finished     time.Time `json:"finished"`
	Request      Request   `json:"request"`
	Machine      Agent     `json:"machine"`
	Attempt      int       `json:"attempt"`
	Model        string    `json:"model"`
	Assigned     Size      `json:"assigned"`
	Acknowledged bool      `json:"acknowledged"`
	Result       Result    `json:"result"`
	Collected    bool      `json:"collected"`
	// Byte slices ensure a storage round trip preserves the exact JSON,
	// including whitespace and numeric literals, even in JSONB stores.
	Schema []byte `json:"schema"`
	Answer []byte `json:"answer"`
}

// Snapshot never stores the access resolver, clock, compiled schemas or
// local waiting channels. Those are process-local resources on each node.
func (q *Queue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweep(q.now())
	state := State{Version: 1, Primary: q.primary, Next: q.next, Settings: q.settings, Machines: make([]StoredMachine, 0, len(q.agents)), Calls: make([]StoredCall, 0, len(q.calls))}
	for _, id := range q.sortedAgents() {
		m := q.agents[id]
		state.Machines = append(state.Machines, StoredMachine{Agent: id, Owner: m.owner, Name: m.name, Size: m.size, Models: m.models, Share: m.share, Paused: m.paused, Revoked: m.revoked, Seen: m.seen})
	}
	for _, ticket := range q.order {
		c := q.calls[ticket]
		row := StoredCall{Ticket: ticket, Actor: c.actor, Created: c.created, Deadline: c.deadline, Last: c.last, Finished: c.finished, Request: c.req, Machine: c.machine, Attempt: c.attempt, Model: c.model, Assigned: c.assigned, Acknowledged: c.acknowledged, Result: c.result, Collected: c.collected, Schema: c.req.Schema, Answer: c.result.JSON}
		row.Request.Schema = nil
		row.Result.JSON = nil
		state.Calls = append(state.Calls, row)
	}
	return json.Marshal(state)
}

// Storage errors must not echo a message, model answer or schema fragment.
var errState = errors.New("invalid fleet queue state")

// Restore validates the version and account links, rebuilds the closed
// schema for each active call and rechecks current grants and deadlines.
// Data from a missing record can be passed as nil to start a new queue.
func Restore(data []byte, primary string, now func() time.Time, access func(Actor) Access) (*Queue, error) {
	if now == nil || access == nil {
		return nil, errState
	}
	q := New(primary, now, access)
	if data == nil {
		return q, nil
	}
	var state State
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if contract.UniqueJSON(data) != nil || decoder.Decode(&state) != nil || state.Version != 1 || state.Primary != primary || state.Next == ^uint64(0) {
		return nil, errState
	}
	q.next = state.Next
	for account, s := range state.Settings {
		if account == "" || !s.valid() {
			return nil, errState
		}
		q.settings[account] = s
	}
	for _, m := range state.Machines {
		if m.Agent.Account == "" || m.Agent.ID == "" || m.Agent.Account != m.Owner.Account || m.Owner.Person == "" || m.Owner.System || q.agents[m.Agent] != nil || !validOffers(m.Models) ||
			m.Size < 0 || m.Size > Large || m.Size == 0 && !validName(m.Name) || m.Size != 0 && len(m.Models) > 0 {
			return nil, errState
		}
		q.agents[m.Agent] = &machineState{owner: m.Owner, name: m.Name, size: m.Size, models: m.Models, share: m.Share, paused: m.Paused, revoked: m.Revoked, seen: m.Seen}
	}
	busy := map[Agent]bool{}
	for _, r := range state.Calls {
		n, err := strconv.ParseUint(r.Ticket, 10, 64)
		if err != nil || n == 0 || n > q.next || strconv.FormatUint(n, 10) != r.Ticket || q.calls[r.Ticket] != nil {
			return nil, errState
		}
		c := q.restoreCall(r)
		if c == nil {
			return nil, errState
		}
		if c.machine.ID != "" && c.finished.IsZero() {
			if busy[c.machine] {
				return nil, errState
			}
			busy[c.machine] = true
		}
		q.calls[c.ticket] = c
		q.order = append(q.order, c.ticket)
	}
	slices.SortFunc(q.order, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return bytes.Compare([]byte(a), []byte(b))
	})
	q.sweep(now())
	return q, nil
}

func (q *Queue) restoreCall(r StoredCall) *call {
	// A nil json.RawMessage serializes as null and decodes as the four bytes of that literal.
	if string(r.Request.Schema) == "null" {
		r.Request.Schema = nil
	}
	if string(r.Result.JSON) == "null" {
		r.Result.JSON = nil
	}
	if r.Actor.Account == "" || r.Actor.System != (r.Actor.Person == "") || r.Actor.System && r.Actor.Account != q.primary ||
		r.Created.IsZero() || !r.Deadline.After(r.Created) || r.Deadline.Sub(r.Created) != r.Request.Within || r.Request.Within > 10*time.Minute ||
		!purposeID.MatchString(r.Request.Purpose) || r.Request.Size < Small || r.Request.Size > Large ||
		r.Request.Schema != nil || r.Result.JSON != nil || r.Attempt < 0 || r.Attempt > 2 || r.Result.Waiting || !r.Result.Usage.valid() {
		return nil
	}
	if r.Machine.ID != "" {
		if r.Machine.Account != r.Actor.Account || q.agents[r.Machine] == nil || r.Attempt == 0 || r.Last.IsZero() || r.Assigned < r.Request.Size || r.Assigned > Large ||
			r.Request.Exact && r.Assigned != r.Request.Size || r.Model != "" && !modelID.MatchString(r.Model) {
			return nil
		}
	} else if r.Machine.Account != "" || r.Assigned != 0 || r.Model != "" || r.Acknowledged {
		return nil
	}
	c := &call{ticket: r.Ticket, actor: r.Actor, created: r.Created, deadline: r.Deadline, last: r.Last, finished: r.Finished, req: r.Request, machine: r.Machine, attempt: r.Attempt, model: r.Model, assigned: r.Assigned, acknowledged: r.Acknowledged, result: r.Result, collected: r.Collected}
	if r.Finished.IsZero() {
		if r.Collected || r.Acknowledged || r.Answer != nil || r.Result.Ticket != "" || r.Result.Reference != "" || r.Result.Machine != (Agent{}) || r.Result.Refused != "" || r.Result.Usage != (Usage{}) {
			return nil
		}
		c.req.Schema = r.Schema
		schema, refusal := check(c.req)
		if refusal != "" {
			return nil
		}
		c.schema = schema
		return c
	}
	if r.Schema != nil || r.Request.Messages != nil || r.Request.Reference != "" || r.Result.Ticket != r.Ticket || r.Result.Machine != r.Machine || r.Model != "" && r.Model != r.Result.Model ||
		r.Collected && (r.Answer != nil || r.Result.Reference != "") || !r.Collected && r.Result.Reference == "" {
		return nil
	}
	switch r.Result.Refused {
	case "":
		if !r.Acknowledged || !r.Collected && (len(r.Answer) > contract.MaxAnswerBytes || contract.UniqueJSON(r.Answer) != nil) {
			return nil
		}
	case TooLarge, ModelFailed:
		if !r.Acknowledged || r.Answer != nil {
			return nil
		}
	case Cancelled, Expired, MachineLost:
		if r.Acknowledged || r.Answer != nil {
			return nil
		}
	default:
		return nil
	}
	c.result.JSON = r.Answer
	return c
}
