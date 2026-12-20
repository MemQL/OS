package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet"
	"github.com/MemQL/OS/fleet/queue"
)

func TestGuideChecksDocumentationBeforeAndAfterCollection(t *testing.T) {
	actor := queue.Actor{Account: "test", Person: "member"}
	worker := queue.Agent{Account: actor.Account, ID: "memory"}
	q := queue.New(actor.Account, time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	if !q.Pair(actor, worker, queue.Small) {
		t.Fatal("pair")
	}
	s := &service{fleet: fleet.New(q, func(context.Context) queue.Actor { return actor })}
	a := discovery.Answer{Scope: "hidden", Revision: "hidden", App: &discovery.Description{Summary: discovery.Summary{ID: "fleet"}, Tasks: []discovery.Task{
		{Operation: "fleetMachines", Subject: "machine", Intent: "list", Documentation: "List the machines visible in the current account. hidden", Effect: "hidden"},
		{Operation: "fleetSettings", Subject: "fleet settings", Intent: "read", Documentation: "Read or update model assignments and limits."},
	}}}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "machines visible") {
		t.Fatal("leaked raw documentation")
	}
	first := makeOffer(a, "personal")
	if first == nil || !first.Documented {
		t.Fatal("missing offer")
	}
	for _, kind := range []string{"success", "preference", "revoked", "documentation", "confirmed", "identity", "after", "order", "invalid"} {
		o := first
		args := map[string]any{"app": "fleet", "action": "ask", "goal": "explain", "revision": o.Revision}
		fresh := func() *guideOffer { return o }
		ask := s.runGuide(t.Context(), args, fresh)
		job, ok := q.Take(worker)
		if !ok || ask.State != "waiting" {
			t.Fatal("no question", kind)
		}
		prompt, _ := json.Marshal(job.Messages)
		if strings.Contains(string(prompt), "hidden") || !strings.Contains(string(prompt), "model assignments and limits") || strings.Contains(string(prompt), "update model") {
			t.Fatal("incorrect disclosure")
		}
		reply := `{"heading":"topics","explanation":"brief","grouping":"topic","component":"notes"}`
		if kind == "invalid" {
			reply = `{"edit":"g1"}`
		}
		q.Answer(worker, job.Ticket, job.Attempt, []byte(reply))
		args["action"] = "poll"
		args["ticket"] = ask.Ticket
		switch kind {
		case "preference":
			o = makeOffer(a, "changed")
		case "revoked":
			o = nil
		case "documentation", "confirmed", "identity":
			task := &a.App.Tasks[0]
			orig := *task
			if kind == "documentation" {
				task.Documentation = "unknown"
			} else if kind == "confirmed" {
				task.Confirm = true
			} else {
				task.Channel = "identity"
			}
			o = makeOffer(a, "personal")
			*task = orig
			if o != nil && o.Documented {
				t.Fatal("unreviewed")
			}
		case "after":
			fresh = func() *guideOffer { v := o; o = nil; return v }
		case "order":
			args["goal"] = "explore"
		}
		got := s.runGuide(t.Context(), args, fresh)
		if kind == "success" {
			if got.State != "suggested" || got.Presentation == nil || got.Subject != "" || got.Presentation.Component != "notes" {
				t.Fatal(kind, got)
			}
		} else if got.State != "unavailable" || got.Presentation != nil {
			t.Fatal(kind, got)
		}
	}
}
