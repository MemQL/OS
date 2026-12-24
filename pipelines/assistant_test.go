package pipelines

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// oneSource is an engine that knows one active source, and the count of what
// it was asked.
type oneSource struct{ asked int }

func (e *oneSource) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	e.asked++
	return memql.NewResultWithOutput([]map[string]any{{"id": packageConcept + ":p1", "accountId": "a1", "ownerUserId": "v1:identity:user:u1",
		"sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/sample"}}), nil
}

// An assistant may not deploy, whatever its person may do. Its call stops
// before its arguments are looked at and before the source is read. Everybody
// who could deploy before still gets as far as the source's lock: the person, a
// command with their token, a pipeline's service account, and the server while
// it acts for the source's owner as the schedule does.
func TestDeployRefusesAnAssistantAndNobodyElse(t *testing.T) {
	const owner = "v1:identity:user:u1"
	call := func(claims map[string]any) context.Context {
		claims["sub"] = owner
		return auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), claims), &auth.AccessContext{UserId: owner, Role: auth.RoleOwner})
	}
	through := func(ctx context.Context) context.Context {
		return auth.ContextWithAssistantSession(ctx, auth.AssistantCaller{UserID: owner, SessionID: "s1", Label: "helper", Account: "a1"})
	}
	schedule, err := memql.ContextAsInstance(context.Background(), "system:pipelines:poll")
	if err != nil {
		t.Fatal(err)
	}
	schedule = auth.ContextWithUserActor(auth.ContextWithClientOrigin(schedule), owner)
	schedule = auth.ContextWithAccess(schedule, &auth.AccessContext{UserId: owner, Role: auth.RoleOwner})
	for _, c := range []struct {
		what    string
		ctx     context.Context
		refused bool
	}{
		{"an assistant", through(call(map[string]any{"class": "assistant"})), true},
		{"an assistant beside the person's own session", through(call(map[string]any{})), true},
		{"the person", call(map[string]any{}), false},
		{"a command with the person's token", call(map[string]any{"pat_id": "p1"}), false},
		{"a pipeline's service account", call(map[string]any{"class": "service_account"}), false},
		{"the server acting for the owner", schedule, false},
	} {
		for form, args := range map[string]map[string]any{
			"analysis":     {"packageId": "p1"},
			"confirmation": {"packageId": "p1", "deploymentId": "d1", "confirm": true},
		} {
			engine, judged := &oneSource{}, 0
			s := &Sources{engine: engine, capable: func(context.Context, string, string, string) bool { judged++; return true }}
			out, err := s.Deploy(c.ctx, args, nil)
			if c.refused && (out != nil || err != memql.ErrCapabilityNotHeld || engine.asked != 0 || judged != 0) {
				t.Errorf("the %s of %s: %v %v, after %d reads and %d questions about the role", form, c.what, out, err, engine.asked, judged)
			}
			if !c.refused && (!errors.Is(err, memql.ErrWriteGatePoolMissing) || engine.asked != 1 || judged != 3) {
				t.Errorf("the %s of %s stopped before the source's lock: %v, after %d reads and %d questions about the role", form, c.what, err, engine.asked, judged)
			}
		}
		if _, err := (&Sources{}).Deploy(c.ctx, nil, nil); err == nil || (err == memql.ErrCapabilityNotHeld) != c.refused {
			t.Errorf("%s, naming no source: %v", c.what, err)
		}
	}
}
