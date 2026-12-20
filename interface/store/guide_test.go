package store

import (
	"context"
	"encoding/json"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet"
	"github.com/MemQL/OS/fleet/queue"
	"strings"
	"testing"
	"time"
)

func TestGuideBoundToAccessAndPersonalRevision(t *testing.T) {
	actor := queue.Actor{Account: "self", Person: "owner"}
	worker := queue.Agent{Account: "self", ID: "tester"}
	q := queue.New("self", time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	s := &service{fleet: fleet.New(q, func(context.Context) queue.Actor { return actor })}
	ctx := t.Context()
	a := discovery.Answer{Scope: "unshared-scope", Revision: "unshared-revision", App: &discovery.Description{Summary: discovery.Summary{ID: "campaigns", Purpose: "untrusted string"}, Tasks: []discovery.Task{
		{Subject: "template", Intent: "list", Effect: "untrusted", Operation: "unshared-id"},
		{Subject: "audience", Intent: "list"},
		{Subject: "delivery", Intent: "check"},
		{Subject: "audience", Intent: "create", Confirm: true},
		{Subject: "profile", Intent: "read"},
	}}}
	offer := makeOffer(a, "personal-stamp")
	if offer == nil || len(offer.Goals) != 2 {
		t.Fatal("expected browse and check only")
	}
	args := map[string]any{"app": "campaigns", "revision": offer.Revision, "goal": "explore"}
	call := func(action, ticket string) guideResult {
		args["action"] = action
		args["ticket"] = ticket
		return s.runGuide(ctx, args, func() *guideOffer { return offer })
	}
	if call("ask", "").State != "unavailable" || !q.Pair(actor, worker, queue.Small) {
		t.Fatal("offline or pairing")
	}
	args["goal"] = "setup"
	if call("ask", "").State != "unavailable" {
		t.Fatal("inference spent on a single choice")
	}
	for _, what := range []string{"ok", "cancel", "denied", "goal", "scope", "revision", "preference", "invalid", "keep", "wrong actor"} {
		offer = makeOffer(a, "personal-stamp")
		args["goal"] = "explore"
		issued := call("ask", "")
		if issued.State != "waiting" || issued.Ticket == "" || call("poll", issued.Ticket).State != "waiting" {
			t.Fatal(what, issued)
		}
		job, ok := q.Take(worker)
		if !ok {
			t.Fatal(what, "not dispatched")
		}
		b, _ := json.Marshal(job.Messages)
		for _, secret := range []string{"unshared", "untrusted", "personal", "profile", "delivery", "owner", "self", offer.Revision} {
			if strings.Contains(string(b), secret) {
				t.Fatal("unreviewed model input", secret)
			}
		}
		reply := `{"edit":"g0"}`
		if what == "invalid" {
			reply = `{"edit":"g0","do":"publish"}`
		}
		if what == "keep" {
			reply = `{"edit":"keep"}`
		}
		q.Answer(worker, job.Ticket, job.Attempt, []byte(reply))
		switch what {
		case "cancel":
			call("cancel", issued.Ticket)
		case "denied":
			offer = nil
		case "scope":
			other := a
			other.Scope += "changed"
			offer = makeOffer(other, "personal-stamp")
		case "goal":
			args["goal"] = "setup"
		case "preference":
			offer = makeOffer(a, "new-stamp")
		case "revision":
			other := a
			other.Revision += "changed"
			offer = makeOffer(other, "personal-stamp")
		case "wrong actor":
			actor.Person = "elsewhere"
		}
		got := call("poll", issued.Ticket)
		actor.Person = "owner"
		if what == "ok" {
			if got.State != "suggested" || got.Subject != "audience" || got.Ticket != "" {
				t.Fatal(got)
			}
			if call("poll", issued.Ticket).State != "unavailable" {
				t.Fatal("replay")
			}
		} else if got.Subject != "" || got.State == "suggested" {
			t.Fatal(what, got)
		}
		args["goal"] = "explore"
		call("cancel", issued.Ticket)
	}
}
