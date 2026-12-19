package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/cmd/os-fleet-measure/standin"
	"github.com/MemQL/OS/fleet"
	"github.com/MemQL/OS/fleet/queue"
)

type previewActorKey struct{}

func TestFleetPreviewWireAndFallback(t *testing.T) {
	s := &service{}
	a := queue.Actor{Account: "scope", Person: "owner"}
	ctx := context.WithValue(context.Background(), previewActorKey{}, a)
	m := queue.Agent{Account: a.Account, ID: "local"}
	q := queue.New("scope", time.Now, func(actor queue.Actor) queue.Access {
		if actor == a {
			return queue.Access{Role: "owner"}
		}
		return queue.Access{}
	})
	fn := func(ctx context.Context) queue.Actor { v, _ := ctx.Value(previewActorKey{}).(queue.Actor); return v }
	factor := fleet.StandIn(q, fn)
	provider, err := factor(memql.PluginContext{})
	if err != nil || provider.IntegrationName() != "fleet" || len(provider.Capabilities()) != 0 {
		t.Fatal("unexpected plug-in contract")
	}
	lookup := func(name string) memql.IntegrationProvider {
		if name != "fleet" {
			t.Fatal(name)
		}
		return provider
	}
	current := editOptions{Revision: "v1", Look: "tidy", Kit: "custom", Density: "roomy", Looks: []string{"tidy", "classic"}, Kits: []string{"custom"}}
	proposal := func() *pendingEdit { return s.askEdit(ctx, current, "Apply Classic if offered") }
	s.bindFleet(func(string) memql.IntegrationProvider { t.Fatal("disabled lookup"); return nil }, false)
	if proposal() != nil {
		t.Fatal("disabled")
	}
	s.bindFleet(func(string) memql.IntegrationProvider { return nil }, true)
	if proposal() != nil {
		t.Fatal("missing plugin")
	}
	s.bindFleet(lookup, true)
	if proposal() != nil {
		t.Fatal("no machine")
	}
	if !q.Pair(a, m, queue.Small) {
		t.Fatal("pair stand-in")
	}
	if s.askEdit(context.Background(), current, "Apply Classic") != nil {
		t.Fatal("no actor")
	}
	p := proposal()
	if p == nil {
		t.Fatal("no ticket")
	}
	if _, status := p.poll(ctx, current); status != pending {
		t.Fatal(status)
	}
	job, ok := q.Take(m)
	if !ok {
		t.Fatal("missing work")
	}
	if strings.Contains(string(job.Schema), "kit-graphite") || strings.Contains(job.Messages[1].Text, "scope") {
		t.Fatal("scope or unavailable kit disclosed")
	}
	if !q.Answer(m, job.Ticket, job.Attempt, []byte(`{"edit":"preset-classic"}`)) {
		t.Fatal("answer")
	}
	got, status := p.poll(ctx, current)
	if status != suggested || got.Look != "classic" || got.Kit != "custom" || got.Density != "compact" {
		t.Fatal(got, status)
	}
	if current.Look != "tidy" || current.Density != "roomy" {
		t.Fatal("auto applied")
	}
	if _, status := p.poll(ctx, current); status != fallback {
		t.Fatal("double collect")
	}

	for _, answer := range []string{`{"edit":"kit-graphite"}`, `{"edit":"density-normal","markup":"no"}`, `{"edit":"keep"}`} {
		p = proposal()
		job, _ = q.Take(m)
		q.Answer(m, job.Ticket, job.Attempt, []byte(answer))
		if _, status := p.poll(ctx, current); status != fallback {
			t.Fatal("did not preserve the user's settings", answer)
		}
	}

	for _, alter := range []func(*editOptions){
		func(x *editOptions) { x.Revision = "v2" },
		func(x *editOptions) { x.Kits = []string{"custom", "graphite"} },
		func(x *editOptions) { x.Density = "normal" },
	} {
		p = proposal()
		newer := current
		alter(&newer)
		if _, status := p.poll(ctx, newer); status != fallback {
			t.Fatal("stale answer")
		}
		if _, ok := q.Take(m); ok {
			t.Fatal("stale queued suggestion")
		}
	}
}
func TestFleetSuggestionAlsoChecksTheReply(t *testing.T) {
	input := editOptions{Revision: "r", Look: "tidy", Kit: "custom", Density: "normal", Looks: []string{"tidy", "classic"}, Kits: []string{"custom"}}
	for _, payload := range []string{`{"edit":"kit-graphite"}`, `{"edit":"look-classic","html":"ignore"}`, `{"edit":"keep","edit":"look-classic"}`, `{"edit":"look-classic"} []`, `{"Edit":"look-classic"}`} {
		if _, ok := input.resolve(json.RawMessage(payload)); ok {
			t.Fatalf("accepted %s", payload)
		}
	}
}

// The measured prompts and choices must be identical to the stand-in's.
func TestPreviewUsesMeasuredExamples(t *testing.T) {
	cases, err := standin.SuggestionCases()
	if err != nil {
		t.Fatal(err)
	}
	a := queue.Actor{Account: "isolated", Person: "user"}
	m := queue.Agent{Account: a.Account, ID: "machine"}
	q := queue.New(a.Account, time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "user"} })
	s := service{fleet: fleet.New(q, func(context.Context) queue.Actor { return a })}
	ctx := context.Background()
	q.Pair(a, m, queue.Small)
	for _, c := range cases {
		var in standin.EditRequest
		if err := json.Unmarshal([]byte(c.Request.Messages[1].Text), &in); err != nil {
			t.Fatal(err)
		}
		o := editOptions{Revision: "local", Look: in.Current.Look, Kit: in.Current.Kit, Density: in.Current.Density, Looks: in.Looks, Kits: in.Kits}
		p := s.askEdit(ctx, o, in.Request)
		w, ok := q.Take(m)
		if p == nil || !ok {
			t.Fatal(c.ID)
		}
		if len(w.Messages) != 2 || w.Messages[0].Text != c.Request.Messages[0].Text || w.Messages[1].Text != c.Request.Messages[1].Text || string(w.Schema) != string(c.Request.Schema) {
			t.Error(c.ID, "runtime prompt or choices differ from measured fixture")
		}
		p.cancel(ctx)
	}
}

type previewPeople struct{ people }

func (previewPeople) CallAccount(context.Context) string { return "self" }
func (p previewPeople) OrganizationCapable(ctx context.Context, a, v, r string) bool {
	return (r == "app:fleet/inference" && v == "execute") || p.people.OrganizationCapable(ctx, a, v, r)
}
func TestSignedInPreview(t *testing.T) {
	f := newFixture(t)
	f.s.people = previewPeople{f.s.people}
	a := queue.Actor{Account: "self", Person: "owner"}
	m := queue.Agent{Account: "self", ID: "worker"}
	q := queue.New("self", time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	read := func() ownLook { return f.mustLook(owner, opLookRead, self(nil)) }
	if read().PreviewRevision != "" {
		t.Fatal("opted in by default")
	}
	f.s.fleet = fleet.New(q, func(context.Context) queue.Actor { return a })
	before := read()
	rev := before.PreviewRevision
	if rev == "" {
		t.Fatal("no preview revision")
	}
	ask := func(action, ticket string) previewResult {
		args := self(map[string]any{"action": action, "revision": rev, "look": before.Effective.Look, "kit": before.Effective.Kit, "density": before.Effective.Density})
		if action == "ask" {
			args["instruction"] = "Q2xhc3NpYw"
		} else {
			args["ticket"] = ticket
		}
		got, err := f.s.preview(as(owner), args)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if ask("ask", "").State != "unavailable" {
		t.Fatal("no worker")
	}
	if !q.Pair(a, m, queue.Small) {
		t.Fatal("pairing")
	}
	id := ask("ask", "").Ticket
	if id == "" || ask("poll", id).State != "waiting" {
		t.Fatal("expected ticket")
	}
	w, ok := q.Take(m)
	if !ok || strings.Contains(w.Messages[1].Text, rev) || !strings.Contains(w.Messages[1].Text, "Classic") {
		t.Fatal("request shape")
	}
	if !q.Answer(m, w.Ticket, w.Attempt, []byte(`{"edit":"preset-classic"}`)) {
		t.Fatal("answer")
	}
	result := ask("poll", id)
	if result.State != "suggested" || result.Choice.Look != "classic" || read().Has || ask("poll", id).State != "unavailable" {
		t.Fatal("unexpected preview result")
	}
	id = ask("ask", "").Ticket
	if id == "" || ask("cancel", id).State != "unavailable" {
		t.Fatal("cancel failed")
	}
	if _, ok := q.Take(m); ok {
		t.Fatal("cancelled work left")
	}
	id = ask("ask", "").Ticket
	if id == "" {
		t.Fatal("missing ticket")
	}
	f.mustLook(owner, opLookSet, self(map[string]any{"mode": "dark"}))
	if read().PreviewRevision == rev || ask("poll", id).State != "unavailable" {
		t.Fatal("stale result")
	}
	if _, ok := q.Take(m); ok {
		t.Fatal("stale work not cancelled")
	}
	if ask("ask", "").Ticket != "" {
		t.Fatal("stale editor")
	}
	if _, err := f.s.preview(as(stranger), self(nil)); err == nil {
		t.Fatal("stranger")
	}
}

func TestPreviewCannotOverwriteAnotherTab(t *testing.T) {
	f := newFixture(t)
	f.s.people = previewPeople{f.s.people}
	f.s.fleet = fleet.New(nil, nil)
	before := f.mustLook(owner, opLookRead, self(nil))
	args := welcome(emptyTaste, `[]`)
	args["kit"] = before.Effective.Kit
	args["previewRevision"] = before.PreviewRevision
	f.mustLook(owner, opLookSet, self(map[string]any{"mode": "light"}))
	if _, err := f.look(owner, opLookSaveWelcome, args); err == nil {
		t.Fatal("stale draft overwrote newer settings")
	}
	now := f.mustLook(owner, opLookRead, self(nil))
	if now.Mode != "light" {
		t.Fatal("mode changed")
	}
	args["previewRevision"] = now.PreviewRevision
	f.mustLook(owner, opLookSaveWelcome, args)
}

func TestPreviewCannotCollectOrCancelAnotherCall(t *testing.T) {
	a := queue.Actor{Account: "self", Person: "owner"}
	m := queue.Agent{Account: "self", ID: "machine"}
	q := queue.New("self", time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	q.Pair(a, m, queue.Small)
	s := service{fleet: fleet.New(q, func(context.Context) queue.Actor { return a })}
	o := editOptions{Revision: "version", Look: "tidy", Kit: "custom", Density: "roomy", Looks: []string{"tidy", "classic"}, Kits: []string{"custom"}}
	p := s.askEdit(t.Context(), o, "Classic")
	if p == nil {
		t.Fatal("no preview")
	}
	for _, cancel := range []bool{true, false} {
		if _, err := s.fleet.Resolve(t.Context(), p.ticket, "interface.preview", "other", cancel); err == nil {
			t.Fatal("wrong reference")
		}
		if _, err := s.fleet.Resolve(t.Context(), p.ticket, "other", fingerprint(o), cancel); err == nil {
			t.Fatal("wrong purpose")
		}
	}
	w, ok := q.Take(m)
	if !ok || !q.Answer(m, w.Ticket, w.Attempt, []byte(`{"edit":"preset-classic"}`)) {
		t.Fatal("lost call")
	}
	if _, err := s.fleet.Resolve(t.Context(), p.ticket, "other", fingerprint(o), false); err == nil {
		t.Fatal("wrong purpose read completed answer")
	}
	if _, status := p.poll(t.Context(), o); status != suggested {
		t.Fatal("answer was consumed")
	}
}

func TestPreviewBusySlowInvalidAndAbandoned(t *testing.T) {
	now := time.Now()
	a := queue.Actor{Account: "self", Person: "owner"}
	m := queue.Agent{Account: "self", ID: "machine"}
	q := queue.New("self", func() time.Time { return now }, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	q.Pair(a, m, queue.Small)
	s := service{fleet: fleet.New(q, func(context.Context) queue.Actor { return a })}
	o := editOptions{Revision: "v", Look: "tidy", Kit: "test", Density: "roomy", Looks: []string{"tidy", "classic"}, Kits: []string{"test"}}
	ask := func() *pendingEdit { return s.askEdit(t.Context(), o, "Classic") }
	for range 5 {
		if ask() == nil {
			t.Fatal("unexpected refusal")
		}
	}
	if ask() != nil {
		t.Fatal("ignored busy response")
	}
	now = now.Add(31 * time.Second)
	p := ask()
	if p == nil {
		t.Fatal("expired slots held")
	}
	if _, state := p.poll(t.Context(), o); state != pending {
		t.Fatal("slow request blocked")
	}
	now = now.Add(31 * time.Second)
	if _, state := p.poll(t.Context(), o); state != fallback {
		t.Fatal("did not fall back on expiry")
	}
	p = ask()
	w, ok := q.Take(m)
	if p == nil || !ok || !q.Answer(m, w.Ticket, w.Attempt, []byte(`{"edit":"execute"}`)) {
		t.Fatal("missing invalid-model fixture")
	}
	if _, state := p.poll(t.Context(), o); state != fallback {
		t.Fatal("unexpected operation")
	}
	p = ask()
	w, ok = q.Take(m)
	if p == nil || !ok || !q.Answer(m, w.Ticket, w.Attempt, []byte(`{"edit":"preset-classic"}`)) {
		t.Fatal("missing late answer")
	}
	p.cancel(t.Context())
	if r := q.Collect(a, w.Ticket); len(r.JSON) > 0 {
		t.Fatal("cancel raced a completed reply and left the result readable")
	}
}
