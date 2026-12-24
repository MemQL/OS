package wholesale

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

// The reads behind the store's inspection record a read that failed, and
// nothing for a refusal.
func TestAWholesaleReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	for _, read := range []struct{ err, want error }{{broken, broken}, {memql.ErrCapabilityNotHeld, nil}} {
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		p := &Provider{engine: unreadable{read.err}}
		if err := engine.RegisterIntegration(p); err != nil {
			t.Fatal(err)
		}
		for name, ask := range map[string]func(context.Context){
			"store record": func(ctx context.Context) {
				inspectStore(ctx, discovery.Request{Engine: engine, Target: discovery.Target{ID: "s1", Kind: "store"}})
			},
			"the site serving the store": func(ctx context.Context) { p.siteServingStore(ctx, "w1", "s1") },
		} {
			ctx, failures := auth.ContextWithReadFailures(context.Background())
			ctx = discovery.Asking(ctx)
			ask(ctx)
			if got := failures.Err(); !errors.Is(got, read.want) || (got == nil) != (read.want == nil) {
				t.Errorf("%s: a read answering %v left %v", name, read.err, got)
			}
		}
	}
}
