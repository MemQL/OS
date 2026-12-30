package work

import (
	"context"

	"github.com/MemQL/OS/discovery"
)

// resource is what a role is granted to read Work.
const resource = "app:work"

func endpoint(method string) *discovery.Endpoint {
	return &discovery.Endpoint{Method: method, Verb: "read", Resource: resource}
}

func init() {
	// What the list and the whole record tell an assistant alike.
	statement := discovery.OfferedField{Name: "statement", Says: "What was asked for, as the agent provider passed it on: the person's own words, or what the button on a page says."}
	client := discovery.OfferedField{Name: "client", Says: "The agent provider it was done through, by its label on this instance."}
	surface := discovery.OfferedField{Name: "surface", Says: "chat when it was asked for in a conversation, page when somebody pressed something on a page."}
	startedAt := discovery.OfferedField{Name: "startedAt", Says: "When it began, in UTC."}
	discovery.Register(discovery.App{
		ID: "work", Domain: "work", Provider: pluginName, Name: "Work",
		Purpose:  "See what was done for you, and through which agent provider.",
		Resource: resource, RecordType: "work", Inspect: inspectGoal,
		Tasks: []discovery.Binding{
			{Channel: "builtin", Operation: "workMine", Endpoint: endpoint("mine"), Subject: "work", Intent: "list", Shape: "page",
				Inputs: map[string]string{"after": discovery.Cursor}, Outputs: []string{"records", "next"},
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: "records", Key: "id", Next: "next", After: "after", ReadAgainSeconds: 60,
					Fields: []discovery.OfferedField{statement, client, surface,
						{Name: "state", Says: "active while it can go on, in a conversation until 30 minutes after lastActivityAt, then ended; active does not mean that a step is unfinished."},
						startedAt,
						{Name: "lastActivityAt", Says: "When its last step ended, in UTC, or when it began while none has ended."},
						{Name: "steps", Says: "How many actions it has, refused and failed ones included; the record itself has each of them with its status."},
					}}}},
			{Channel: "builtin", Operation: "workOne", Endpoint: endpoint("one"), Subject: "work", Intent: "read", Shape: "one", RequiresRecord: true, Check: itsPersons,
				Effect: "Show one thing that was done for you, with every step.",
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"id", "statement", "client", "surface", "state", "startedAt", "runs"},
				Offered: &discovery.Offered{Read: &discovery.OfferedRead{ReadAgainSeconds: 60,
					Fields: []discovery.OfferedField{statement, client, surface,
						{Name: "state", Says: "active while it can go on, in a conversation until 30 minutes after its last step, then ended; what became of each step is its status in runs."},
						startedAt,
						{Name: "runs", Says: "Its runs with their steps (app, task, recordId), each running (or its end is unknown), done, failed (errorRef; may still have been done) or refused (refusal)."},
					}}}},
		}})
}

// inspectGoal answers whether the selected goal is the person's, in the account
// of their session.
func inspectGoal(ctx context.Context, r discovery.Request) any {
	p, ok := r.Engine.IntegrationByName(pluginName).(*Recorder)
	if !ok {
		return false
	}
	goal, err := p.goal(ctx, Origin{Person: r.Session.Person, Account: r.Session.Account.AccountID}, r.Target.ID)
	discovery.NoteReadFailure(ctx, err)
	return goal != nil
}

func itsPersons(_ context.Context, r discovery.Request) bool {
	theirs, _ := r.Facts.(bool)
	return theirs
}
