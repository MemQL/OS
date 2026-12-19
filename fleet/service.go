// Package fleet provides structured completions through a caller-scoped
// queue. The registered provider wraps each transition in a transaction.
// Service is also used directly for local protocol tests.
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
)

// Service has no ambient account. The trusted adapter supplies the acting
// principal for each request and the queue resolves current grants.
type Service struct {
	q     *queue.Queue
	actor func(context.Context) queue.Actor
}

func New(q *queue.Queue, actor func(context.Context) queue.Actor) *Service {
	return &Service{q: q, actor: actor}
}

type request struct {
	Purpose      string          `json:"purpose"`
	Reference    string          `json:"reference"`
	Messages     []queue.Message `json:"messages"`
	Schema       json.RawMessage `json:"schema"`
	Size         string          `json:"size"`
	Machines     string          `json:"machines"`
	AnswerWithin int             `json:"answerWithin"`
	Exact        bool            `json:"exact"`
}

// The standard struct decoder also accepts case variants. Enforce exact
// envelope names without restricting case-sensitive schema property names.
func envelope(body []byte, r *request) bool {
	if contract.UniqueJSON(body) != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return false
	}
	for name, value := range fields {
		if string(value) == "null" {
			return false
		}
		switch name {
		case "purpose", "reference", "messages", "schema", "size", "machines", "answerWithin", "exact":
		default:
			return false
		}
	}
	var turns []map[string]json.RawMessage
	if json.Unmarshal(fields["messages"], &turns) != nil {
		return false
	}
	for _, turn := range turns {
		if len(turn) != 2 || turn["role"] == nil || turn["text"] == nil {
			return false
		}
	}
	return json.Unmarshal(body, r) == nil
}

func (s *Service) ask(ctx context.Context, body []byte) queue.Result {
	if len(body) > 64*1024 {
		return queue.Result{Refused: queue.TooLarge}
	}
	var r request
	if !envelope(body, &r) || r.Machines != "own" && r.Machines != "any" || r.AnswerWithin < 0 {
		return queue.Result{Refused: queue.BadSchema}
	}
	if r.AnswerWithin > 600 {
		return queue.Result{Refused: queue.TooLarge}
	}
	size := map[string]queue.Size{"small": queue.Small, "medium": queue.Medium, "large": queue.Large}[r.Size]
	return s.q.Ask(s.actor(ctx), queue.Request{
		Purpose: r.Purpose, Reference: r.Reference, Messages: r.Messages, Schema: r.Schema,
		Size: size, Exact: r.Exact, Any: r.Machines == "any", Within: time.Duration(r.AnswerWithin) * time.Second,
	})
}

type response struct {
	State     string          `json:"state,omitempty"`
	Ticket    string          `json:"ticket,omitempty"`
	Refused   queue.Refusal   `json:"refused,omitempty"`
	Reference string          `json:"reference,omitempty"`
	JSON      json.RawMessage `json:"json,omitempty"`
}

func (s *Service) Ask(ctx context.Context, body []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := s.ask(ctx, body)
	return json.Marshal(response{Ticket: r.Ticket, Refused: r.Refused})
}
func encode(r queue.Result) ([]byte, error) {
	switch {
	case r.Waiting:
		return json.Marshal(response{State: "waiting"})
	case r.Refused == queue.NotAllowed:
		return json.Marshal(response{Refused: r.Refused})
	case r.Refused != "":
		return json.Marshal(response{State: "failed", Reference: r.Reference, Refused: r.Refused})
	default:
		return json.Marshal(response{State: "done", Reference: r.Reference, JSON: r.JSON})
	}
}
func (s *Service) Collect(ctx context.Context, ticket string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return encode(s.q.Collect(s.actor(ctx), ticket))
}
func (s *Service) Cancel(ctx context.Context, ticket string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.q.Cancel(s.actor(ctx), ticket) {
		return errors.New("call not available")
	}
	return nil
}

// Complete is for background tasks with a caller deadline. First paint
// always uses the immediate Ask and Collect forms or no call at all.
func (s *Service) Complete(ctx context.Context, body []byte) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("completion needs a deadline")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := s.ask(ctx, body)
	if r.Refused != "" {
		return json.Marshal(response{Refused: r.Refused})
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.q.Cancel(s.actor(context.WithoutCancel(ctx)), r.Ticket)
			return nil, ctx.Err()
		case <-tick.C:
			if ctx.Err() != nil {
				continue
			}
			got := s.q.Collect(s.actor(ctx), r.Ticket)
			if !got.Waiting {
				return encode(got)
			}
		}
	}
}

// Resolve handles a ticket passed back through another app. Refuse a
// mismatched operation or preview revision without consuming the result.
func (s *Service) Resolve(ctx context.Context, ticket, purpose, reference string, cancel bool) ([]byte, error) {
	if ctx.Err() != nil || !s.q.Matches(s.actor(ctx), ticket, purpose, reference) {
		return nil, errors.New("call unavailable")
	}
	if cancel {
		// An edit may be abandoned just as the answer arrives. Clear a
		// finished result as well as a pending request, returning no data.
		actor := s.actor(ctx)
		s.q.Cancel(actor, ticket)
		discarded := s.q.Collect(actor, ticket)
		if discarded.Waiting || discarded.Refused == queue.NotAllowed {
			return nil, errors.New("call unavailable")
		}
		return nil, nil
	}
	return s.Collect(ctx, ticket)
}
