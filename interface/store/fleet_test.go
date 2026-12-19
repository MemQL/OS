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
