package store

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet"
	"github.com/MemQL/OS/fleet/machine"
	"github.com/MemQL/OS/fleet/machine/modelcall"
	"github.com/MemQL/OS/fleet/queue"
)

// An opt-in, local comparison using the real question, queue, inference
// adapter, schema and reply checks. The worker is in memory. No device keys.
// The reference task is fixed before inference and never given to the model.
// Rank is a navigation proxy, not a claim about human task completion.
func TestLocalGuideComparison(t *testing.T) {
	if os.Getenv("MEMQL_GUIDE_MEASURE") != "local" {
		t.Skip("requires an isolated local model")
	}
	type scenario struct {
		app, goal, target string
		groups            []string
	}
	campaigns := []string{"template:list,create", "audience:list,create", "delivery:check", "journey:list", "sender:list,create"}
	identity := []string{"ownership:reserved", "profile:read", "sessions:reserved", "session history:reserved", "badges:reserved", "passkeys:reserved", "sign-in methods:reserved", "personal tokens:reserved", "profile photo:reserved", "preferences:edit", "account:reserved"}
	ui := []string{"preferences:read,edit", "account appearance:read", "screen:list"}
	pool := []string{"fleet settings:read", "machine:list"}
	scenarios := []scenario{
		{"campaigns", "explore", "audience", campaigns},
		{"campaigns", "prepare", "audience", campaigns},
		{"campaigns", "setup", "delivery", campaigns},
		{"identity", "setup", "preferences", identity},
		{"identity", "explore", "profile", identity},
		{"fleet", "explore", "machine", pool},
		{"fleet", "setup", "fleet settings", pool},
		{"interface", "setup", "preferences", ui},
		{"interface", "explore", "screen", ui},
		{"branding", "explore", "brand kit", []string{"brand outputs:list", "brand kit:list"}},
	}
	local := localMachine(t)
	for round := 1; round <= 2; round++ {
		for _, sc := range scenarios {
			ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
			app := &discovery.Description{Summary: discovery.Summary{ID: sc.app}}
			var order []string
			for _, row := range sc.groups {
				group, verbs, _ := strings.Cut(row, ":")
				order = append(order, group)
				for _, verb := range strings.Split(verbs, ",") {
					app.Tasks = append(app.Tasks, discovery.Task{Subject: group, Intent: verb})
				}
			}
			offer := makeOffer(discovery.Answer{App: app, Scope: "test", Revision: "v1"}, "default")
			if offer == nil || !slices.Contains(offer.Goals, sc.goal) {
				t.Fatal("missing offer", sc.app)
			}
			start := time.Now()
			var got guideResult
			var result modelcall.Result
			if choices := offer.Candidates[sc.goal]; len(choices) == 1 {
				got.Subject = choices[0]
			} else {
				got, result = local.compare(t, ctx, sc.app, sc.goal, offer)
			}
			elapsed := time.Since(start)
			stop()
			if got.Subject != "" && !slices.Contains(offer.Candidates[sc.goal], got.Subject) {
				t.Fatal("unknown group")
			}
			moving := map[string]bool{}
			for _, subjects := range offer.Candidates {
				for _, v := range subjects {
					moving[v] = true
				}
			}
			var groups []string
			if got.Subject != "" {
				groups = append(groups, got.Subject)
			}
			for _, v := range order {
				if moving[v] && v != got.Subject {
					groups = append(groups, v)
				}
			}
			proposed := slices.Clone(order)
			for i, v := range order {
				if moving[v] {
					proposed[i], groups = groups[0], groups[1:]
				}
			}
			before := slices.Index(order, sc.target) + 1
			after := slices.Index(proposed, sc.target) + 1
			if before < 1 || after < 1 || len(groups) != 0 {
				t.Fatal("target lost")
			}
			line, _ := json.Marshal(map[string]any{"round": round, "app": sc.app, "goal": sc.goal, "target": sc.target, "selected": got.Subject, "before": before, "after": after, "candidates": len(offer.Candidates[sc.goal]), "ms": elapsed.Milliseconds(), "loadMs": result.Times.Load.Milliseconds(), "tokensIn": result.Usage.InputTokens, "tokensOut": result.Usage.OutputTokens, "model": machine.Recommended})
			t.Logf("GUIDE_RESULT %s", line)
		}
	}
}

type guideMachine struct {
	s       *service
	q       *queue.Queue
	worker  queue.Agent
	runtime modelcall.Client
}

func localMachine(t *testing.T) *guideMachine {
	t.Helper()
	actor := queue.Actor{Account: "test", Person: "session"}
	worker := queue.Agent{Account: actor.Account, ID: "memory"}
	q := queue.New(actor.Account, time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	if !q.Pair(actor, worker, queue.Small) {
		t.Fatal("queue")
	}
	s := &service{fleet: fleet.New(q, func(context.Context) queue.Actor { return actor })}
	httpClient := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(httpClient.CloseIdleConnections)
	runtime := modelcall.NewOllama("http://127.0.0.1:21434", httpClient)
	return &guideMachine{s, q, worker, runtime}
}
func (m *guideMachine) compare(t *testing.T, ctx context.Context, app, goal string, offer *guideOffer) (guideResult, modelcall.Result) {
	t.Helper()
	args := map[string]any{"app": app, "goal": goal, "revision": offer.Revision, "action": "ask"}
	fresh := func() *guideOffer { return offer }
	ask := m.s.runGuide(ctx, args, fresh)
	job, ok := m.q.Take(m.worker)
	if !ok || ask.State != "waiting" {
		t.Fatal("no work", app)
	}
	req := modelcall.ChatRequest{Model: machine.Recommended, Schema: job.Schema, Params: modelcall.Params{TemperatureSet: true, SeedSet: true, Seed: 7, ContextTokens: 8192, MaxOutputTokens: 2048}}
	for _, m := range job.Messages {
		req.Messages = append(req.Messages, modelcall.Message{Role: m.Role, Content: m.Text})
	}
	var answer strings.Builder

	result, err := m.runtime.Chat(ctx, req, func(s string) error { answer.WriteString(s); return nil })
	if err != nil || !result.RuntimeCompleted || !m.q.Answer(m.worker, job.Ticket, job.Attempt, []byte(answer.String())) {
		t.Fatalf("runtime answer was unavailable or invalid for %s (%v)", app, err)
	}
	args["action"] = "poll"
	args["ticket"] = ask.Ticket
	return m.s.runGuide(ctx, args, fresh), result
}
