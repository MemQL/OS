package store

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"time"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/suggest"
)

// The user-facing offer is just an opaque stamp and a closed set of goals.
// The question is rebuilt from current authorization on every request.
type guideOffer struct {
	Documented bool `json:"documented,omitempty"`
	reading    suggest.Reading
	Candidates map[string][]string `json:"candidates"`
	Revision   string              `json:"revision"`
	Goals      []string            `json:"goals"`
	guide      suggest.Guide
}
type guidedAnswer struct {
	discovery.Answer
	Guide *guideOffer `json:"guide,omitempty"`
}

func makeOffer(a discovery.Answer, personal string) *guideOffer {
	if a.App == nil || a.Scope == "" || a.Revision == "" || personal == "" || len(a.App.Tasks) > 256 {
		return nil
	}
	var tasks []suggest.Activity
	var docs []suggest.Document
	for _, task := range a.App.Tasks {
		if task.Confirm || task.Operation == "ownership" || task.Channel == "identity" {
			continue
		}
		docs = append(docs, suggest.Document{Subject: task.Subject, Intent: task.Intent, Operation: task.Operation, Documentation: task.Documentation})
		tasks = append(tasks, suggest.Activity{Subject: task.Subject, Intent: task.Intent})
	}
	g := suggest.NewGuide(a.App.ID, tasks)
	if len(g.Goals()) == 0 {
		return nil
	}
	reading := suggest.NewReading(a.App.ID, docs)
	return &guideOffer{
		Candidates: g.Candidates(), Goals: g.Goals(), guide: g, Documented: len(reading) > 0, reading: reading,
		Revision: fingerprint("guide-v2", a.App.ID, a.Scope, a.Revision, personal, g.Candidates(), reading),
	}
}

func (s *service) offer(ctx context.Context, a discovery.Answer) *guideOffer {
	if !s.guides || s.fleet == nil || a.App == nil {
		return nil
	}
	account, err := fullAccount(s.engine.CallAccount(ctx))
	if err != nil {
		return nil
	}
	ctx, failures, caller, err := s.enter(ctx, account)
	if err != nil || !s.people.OrganizationCapable(ctx, account, "execute", "app:interface") || !s.canPreview(ctx, account) {
		return nil
	}
	pref, err := s.readPreferenceToWrite(ctx, account, caller.user)
	if err != nil || failures.Err() != nil {
		return nil
	}
	return makeOffer(a, fingerprint(pref.updatedAt, pref.version))
}

type guideResult struct {
	Presentation *suggest.Presentation `json:"presentation,omitempty"`
	State        string                `json:"state"`
	Ticket       string                `json:"ticket,omitempty"`
	Subject      string                `json:"subject,omitempty"`
}

const guidePurpose = "interface.guide"

var guideTicket = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func (s *service) guidePreview(ctx context.Context, args map[string]any) (string, any, error) {
	for key := range args {
		switch key {
		case "app", "revision", "action", "ticket", "goal":
		default:
			return "", nil, invalid("unexpected guide argument")
		}
	}
	ctx, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	result := s.runGuide(ctx, args, func() *guideOffer {
		if !s.guides {
			return nil
		}
		answer, err := discovery.Read(ctx, s.engine, "appForMe", map[string]any{"app": text(args, "app")})
		if err != nil {
			return nil
		}
		return s.offer(ctx, answer)
	})
	return "interfaceGuide", result, nil
}

func (s *service) runGuide(ctx context.Context, args map[string]any, fresh func() *guideOffer) guideResult {
	off := guideResult{State: "unavailable"}
	if s.fleet == nil || ctx.Err() != nil {
		return off
	}
	action, ticket, goal := text(args, "action"), text(args, "ticket"), text(args, "goal")
	ref := fingerprint(guidePurpose, text(args, "app"), text(args, "revision"), goal)
	cancel := func() { _, _ = s.fleet.Resolve(ctx, ticket, guidePurpose, ref, true) }
	switch action {
	case "ask":
		if ticket != "" {
			return off
		}
	case "cancel", "poll":
		if !guideTicket.MatchString(ticket) {
			return off
		}
		if action == "cancel" {
			cancel()
			return off
		}
	default:
		return off
	}
	documented := goal == "explain"
	current := func(o *guideOffer) bool {
		return o != nil && o.Revision == text(args, "revision") && ctx.Err() == nil && ((documented && o.Documented) || (!documented && slices.Contains(o.Goals, goal) && len(o.Candidates[goal]) >= 2))
	}
	o := fresh()
	if !current(o) {
		if action == "poll" {
			cancel()
		}
		return off
	}
	if action == "ask" {
		system, user, schema := o.guide.Question(goal)
		if documented {
			system, user, schema = o.reading.Question()
		}
		request, _ := json.Marshal(map[string]any{
			"purpose": guidePurpose, "reference": ref, "size": "small", "machines": "own", "answerWithin": 30,
			"messages": []map[string]string{{"role": "system", "text": system}, {"role": "user", "text": string(user)}}, "schema": schema,
		})
		data, err := s.fleet.Ask(ctx, request)
		var r struct{ Ticket, Refused string }
		if err != nil || json.Unmarshal(data, &r) != nil || r.Refused != "" || !guideTicket.MatchString(r.Ticket) {
			return off
		}
		return guideResult{State: "waiting", Ticket: r.Ticket}
	}
	data, err := s.fleet.Resolve(ctx, ticket, guidePurpose, ref, false)
	var r struct {
		State, Reference, Refused string
		JSON                      json.RawMessage
	}
	if err != nil || json.Unmarshal(data, &r) != nil || r.Refused != "" {
		return off
	}
	if r.State == "waiting" {
		return guideResult{State: "waiting"}
	}
	if r.State != "done" || r.Reference != ref {
		return off
	}
	result := guideResult{State: "suggested"}
	if documented {
		result.Presentation = o.reading.Resolve(r.JSON)
		if result.Presentation == nil {
			return off
		}
	} else {
		subject, ok := o.guide.Resolve(goal, r.JSON)
		if !ok {
			return off
		}
		result.Subject = subject
	}
	// A permission or preference can also change during collection.
	if !current(fresh()) {
		return off
	}
	return result
}
