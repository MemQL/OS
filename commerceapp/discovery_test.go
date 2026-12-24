package commerce

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// The authorization behind a sales report records a read that failed, on the
// caller's own holder, and nothing for a refusal.
func TestASalesAuthorizationReadThatFailedIsRecorded(t *testing.T) {
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	const user = "v1:identity:user:u1"
	person := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	person = auth.ContextWithAccess(person, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	p := &provider{engine}
	ctx, failures := auth.ContextWithReadFailures(person)
	ctx = discovery.Asking(ctx)
	if _, _, err := p.authorizedReport(ctx, "a1", "s1", "production"); !errors.Is(err, memql.ErrCapabilityNotHeld) || failures.Err() == nil {
		t.Fatal("with no database the report answered", err, "and kept", failures.Err())
	}
	ctx, failures = auth.ContextWithReadFailures(context.Background())
	ctx = discovery.Asking(ctx)
	if _, _, err := p.authorizedReport(ctx, "a1", "s1", "production"); err == nil || failures.Err() != nil {
		t.Fatal("a caller with no session is refused, not failed", err, failures.Err())
	}
}

// The website's and the store's own rows, through the reads a report makes: a
// read that failed is recorded before it is answered as a refusal. An argument
// refused before any read records nothing.
func TestAReportStoreThatCouldNotBeReadIsRecorded(t *testing.T) {
	engine, err := memql.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &provider{engine}
	for _, c := range []struct {
		site   string
		failed bool
	}{{"s1", true}, {"not a site", false}} {
		ctx, failures := auth.ContextWithReadFailures(context.Background())
		ctx = discovery.Asking(ctx)
		_, _, err := p.reportTarget(ctx, "a1", c.site, "production")
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || (failures.Err() != nil) != c.failed {
			t.Errorf("site %q: %v, kept %v", c.site, err, failures.Err())
		}
	}
}
