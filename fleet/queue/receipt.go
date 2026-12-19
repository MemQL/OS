package queue

import (
	"math"
	"slices"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
)

type Usage struct {
	Model     string  `json:"model,omitempty"`
	Seconds   float64 `json:"seconds,omitempty"`
	TokensIn  int     `json:"tokensIn,omitempty"`
	TokensOut int     `json:"tokensOut,omitempty"`
}

func (u Usage) valid() bool {
	return (u.Model == "" || modelID.MatchString(u.Model)) && u.Seconds >= 0 && u.Seconds <= 600 && !math.IsNaN(u.Seconds) && u.TokensIn >= 0 && u.TokensOut >= 0
}

type Receipt struct {
	Usage
	Ticket    string    `json:"ticket"`
	Actor     Actor     `json:"actor"`
	Machine   Agent     `json:"machine"`
	Purpose   string    `json:"purpose"`
	Size      Size      `json:"size"`
	Attempt   int       `json:"attempt"`
	Created   time.Time `json:"created"`
	Finished  time.Time `json:"finished"`
	Refused   Refusal   `json:"refused,omitempty"`
	Collected bool      `json:"collected"`
}

func (q *Queue) Receipt(a Actor, ticket string) (Receipt, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sweep(q.now())
	c := q.calls[ticket]
	if c == nil || c.finished.IsZero() || a.Account != c.actor.Account || !(a == c.actor && q.can(a, Inference) || q.can(a, Manage)) {
		return Receipt{}, false
	}
	return Receipt{Usage: c.result.Usage, Ticket: c.ticket, Actor: c.actor, Machine: c.machine, Purpose: c.req.Purpose, Size: c.req.Size, Attempt: c.attempt, Created: c.created, Finished: c.finished, Refused: c.result.Refused, Collected: c.collected}, true
}

// AnswerWith accepts a terminal message at most once. A retry for the same
// assignment only acknowledges its receipt. It cannot replace saved content,
// even after collection, and cannot resurrect a cancelled or stale attempt.
func (q *Queue) AnswerWith(id Agent, ticket string, attempt int, data []byte, failure Refusal, usage Usage) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	q.sweep(now)
	c := q.calls[ticket]
	if c == nil || id.ID == "" || c.machine != id || attempt <= 0 || c.attempt != attempt || !usage.valid() ||
		(c.model != "" && usage.Model != c.model) || (failure != "" && (failure != ModelFailed && failure != TooLarge || len(data) != 0)) {
		return false
	}
	if c.acknowledged {
		return usage == c.result.Usage && q.enabled(q.agents[id]) && q.can(c.actor, Inference)
	}
	if !c.finished.IsZero() || !q.eligible(c, id, now) {
		return false
	}
	if failure == "" && contract.Validate(c.schema, data) != nil {
		failure = ModelFailed
	}
	c.finish(now, failure)
	c.acknowledged = true
	c.result.Usage = usage
	if failure == "" {
		c.result.JSON = slices.Clone(data)
	}
	return true
}
