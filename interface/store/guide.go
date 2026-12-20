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
	// A field comparison carries one view and no menu goals.
	view *suggest.View
}
type guidedAnswer struct {
	discovery.Answer
	Guide *guideOffer `json:"guide,omitempty"`
	Views []viewOffer `json:"views,omitempty"`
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

// Every comparison needs Interface execution, preview access and the current
// personal revision. Recheck them on each request, never from a saved offer.
func (s *service) personal(ctx context.Context) (string, bool) {
	if !s.guides || s.fleet == nil {
		return "", false
	}
	account, err := fullAccount(s.engine.CallAccount(ctx))
	if err != nil {
		return "", false
	}
	ctx, failures, caller, err := s.enter(ctx, account)
	if err != nil || !s.people.OrganizationCapable(ctx, account, "execute", "app:interface") || !s.canPreview(ctx, account) {
		return "", false
	}
	pref, err := s.readPreferenceToWrite(ctx, account, caller.user)
	if err != nil || failures.Err() != nil {
		return "", false
	}
	return fingerprint(pref.updatedAt, pref.version), true
}

func (s *service) offer(ctx context.Context, a discovery.Answer) *guideOffer {
	personal, ok := s.personal(ctx)
	if !ok || a.App == nil {
		return nil
	}
	return makeOffer(a, personal)
}

// Only an app-level answer offers menu comparisons. Each answer can offer
// field comparisons for the tables, records and forms it permits.
func (s *service) guided(ctx context.Context, a discovery.Answer, menu bool) (guidedAnswer, bool) {
	if a.App == nil {
		return guidedAnswer{}, false
	}
	personal, ok := s.personal(ctx)
	if !ok {
		return guidedAnswer{}, false
	}
	g := guidedAnswer{Answer: a, Views: makeViews(a, personal)}
	if menu {
		g.Guide = makeOffer(a, personal)
	}
	return g, g.Guide != nil || len(g.Views) > 0
}

type guideResult struct {
	Presentation *suggest.Presentation      `json:"presentation,omitempty"`
	Fields       *suggest.FieldPresentation `json:"fields,omitempty"`
	State        string                     `json:"state"`
	Ticket       string                     `json:"ticket,omitempty"`
	Subject      string                     `json:"subject,omitempty"`
}

const guidePurpose = "interface.guide"

var guideTicket = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

func (s *service) guidePreview(ctx context.Context, args map[string]any) (string, any, error) {
	fields := text(args, "goal") == "fields"
	for key := range args {
		switch key {
		case "app", "revision", "action", "ticket", "goal":
		case "task", "recordId", "recordType":
			if !fields {
				return "", nil, invalid("a view argument needs the fields goal")
			}
		default:
			return "", nil, invalid("unexpected guide argument")
		}
	}
	if fields && (text(args, "task") == "" || text(args, "recordType") != "" && text(args, "recordId") == "") {
		return "", nil, invalid("a field comparison names one task and an optional record")
	}
	ctx, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	result := s.runGuide(ctx, args, func() *guideOffer {
		if !s.guides {
			return nil
		}
		// Read the same selection again. A record view needs current access
		// to that record, and a form needs its current offer.
		selection := map[string]any{"app": text(args, "app")}
		for _, key := range []string{"recordId", "recordType"} {
			if v := text(args, key); fields && v != "" {
				selection[key] = v
			}
		}
		answer, err := discovery.Read(ctx, s.engine, "appForMe", selection)
		if err != nil {
			return nil
		}
		if !fields {
			return s.offer(ctx, answer)
		}
		personal, ok := s.personal(ctx)
		if !ok {
			return nil
		}
		for _, v := range makeViews(answer, personal) {
			if v.Task == text(args, "task") {
				return v.offer()
			}
		}
		return nil
	})
	return "interfaceGuide", result, nil
}

func (s *service) runGuide(ctx context.Context, args map[string]any, fresh func() *guideOffer) guideResult {
	off := guideResult{State: "unavailable"}
	if s.fleet == nil || ctx.Err() != nil {
		return off
	}
	action, ticket, goal := text(args, "action"), text(args, "ticket"), text(args, "goal")
	reference := []any{guidePurpose, text(args, "app"), text(args, "revision"), goal}
	fields := goal == "fields"
	if fields {
		reference = append(reference, text(args, "task"), text(args, "recordId"), text(args, "recordType"))
	}
	ref := fingerprint(reference...)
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
		if o == nil || o.Revision != text(args, "revision") || ctx.Err() != nil {
			return false
		}
		if fields || o.view != nil {
			return fields && o.view != nil
		}
		return (documented && o.Documented) || (!documented && slices.Contains(o.Goals, goal) && len(o.Candidates[goal]) >= 2)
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
		if fields {
			system, user, schema = o.view.Question()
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
	if fields {
		result.Fields = o.view.Resolve(r.JSON)
		if result.Fields == nil {
			return off
		}
	} else if documented {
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
