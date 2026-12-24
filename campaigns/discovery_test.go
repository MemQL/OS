package campaigns

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

type unreadable struct{ err error }

func (u unreadable) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, u.err
}

// Every check and inspection of Campaigns that reads a row records a read that
// failed, and records nothing for a refusal.
func TestACampaignsReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	draft := journeyRow{AccountID: "a1", Status: "draft"}
	draft.Revision = draft.Revision.AddDate(2026, 0, 0)
	for _, c := range []struct {
		name, kind string
		facts      any
		ask        func(context.Context, discovery.Request)
	}{
		{"audience record", "audience", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"sender record", "sender", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"journey record", "journey", nil, func(ctx context.Context, r discovery.Request) { inspectCampaign(ctx, r) }},
		{"audience change", "audience", nil, func(ctx context.Context, r discovery.Request) { audienceWrite(ctx, r) }},
		{"automation editor", "journey", draft, func(ctx context.Context, r discovery.Request) { editAutomation(ctx, r) }},
		{"journey choices", "journey", draft, func(ctx context.Context, r discovery.Request) { journeyChoices(ctx, r) }},
	} {
		for _, read := range []struct{ err, want error }{{broken, broken}, {memql.ErrCapabilityNotHeld, nil}} {
			engine, err := memql.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			w := &Worker{
				store:   NewStore(unreadable{read.err}),
				capable: func(context.Context, string, string, string) bool { return true },
				hold:    func(context.Context, ...string) (gateHold, error) { return nil, nil },
			}
			if err := engine.RegisterIntegration(w); err != nil {
				t.Fatal(err)
			}
			ctx, failures := auth.ContextWithReadFailures(context.Background())
			ctx = discovery.Asking(ctx)
			c.ask(ctx, discovery.Request{Engine: engine, Facts: c.facts,
				Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "a1"}},
				Target:  discovery.Target{ID: "r1", Kind: c.kind}})
			if got := failures.Err(); !errors.Is(got, read.want) || (got == nil) != (read.want == nil) {
				t.Errorf("%s: a read answering %v left %v", c.name, read.err, got)
			}
		}
	}
}
