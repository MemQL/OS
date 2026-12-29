package branding

import (
	"context"
	"fmt"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// An engine with no database fails every read. A check and the inspection
// record that, and a caller who carries no access at all is only refused.
func TestABrandingReadThatFailedIsRecorded(t *testing.T) {
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.RegisterIntegration(&service{engine: engine}); err != nil {
		t.Fatal(err)
	}
	const user = "v1:identity:user:u1"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	r := discovery.Request{Engine: engine, Target: discovery.Target{ID: "k1", Kind: "kit"},
		Session: memql.DiscoverySession{Person: user, Account: memql.PersonAccount{AccountID: "a1"}}}
	for name, ask := range map[string]func(context.Context){
		"a check":      func(ctx context.Context) { mayCreateKit(ctx, r) },
		"a kit record": func(ctx context.Context) { inspectKit(ctx, r) },
	} {
		ctx, failures := auth.ContextWithReadFailures(person)
		ctx = discovery.Asking(ctx)
		ask(ctx)
		if failures.Err() == nil {
			t.Errorf("%s answered no and kept no failure", name)
		}
		ctx, failures = auth.ContextWithReadFailures(context.Background())
		ctx = discovery.Asking(ctx)
		ask(ctx)
		if err := failures.Err(); err != nil {
			t.Errorf("%s recorded a refusal as a failure: %v", name, err)
		}
	}
}

// Whoever may see an account's kits is let in, or is told that something could not
// be read. They are not told that the kits are not theirs.
func TestNoBrandKitIsRefusedForWhatWasNotRead(t *testing.T) {
	discoverytest.BothWays(t, testNoBrandKitIsRefusedForWhatWasNotRead)
}

func testNoBrandKitIsRefusedForWhatWasNotRead(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		s := &service{engine: discoverytest.Instance(t, role, false, "", discoverytest.Row{Kind: "v1:accounts:account", ID: "self", Fields: map[string]any{
			"name": "self", "status": "active", "configuredAt": "2026-01-01T00:00:00Z", "ownerUserId": "v1:identity:user:" + discoverytest.Person}})}
		for _, account := range discoverytest.Accounts() {
			discoverytest.NeverRefused(t, fmt.Sprintf("the kits of %s for its %s", account, role), discoverytest.CallIn(role, account, nil), func(ctx context.Context) error {
				_, _, _, err := s.admit(ctx, discoverytest.Person, "v1:accounts:account:"+account, false)
				return err
			})
		}
	}
}
