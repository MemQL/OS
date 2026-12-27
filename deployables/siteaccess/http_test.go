package siteaccess

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// closedPart answers for the engine: what the organization reads, and one row to anything else.
type closedPart struct {
	organization []map[string]any
	unread       error
	asked        []context.Context // for what a visitor called
}

func (e *closedPart) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	if strings.Contains(statement, "clientAccountById") {
		if !strings.Contains(statement, `"v1:accounts:account:a"`) {
			return nil, errors.New("another organization")
		}
		auth.NoteReadFailure(ctx, e.unread)
		return memql.NewResultWithOutput(e.organization), nil
	}
	e.asked = append(e.asked, ctx)
	return memql.NewResultWithOutput([]map[string]any{{"topic": "hello"}}), nil
}

// Nobody is signed in on a website, so what a visitor with a pass calls is the website's own work.
// It goes on whatever becomes of whoever made the website, and only while its organization is active.
func TestTheClosedPartWorksForAnActiveOrganization(t *testing.T) {
	policy := &Policy{Binding: Binding{Account: "v1:accounts:account:a", Site: "v1:deployables:site:b"}}
	for what, one := range map[string]struct {
		organization []map[string]any
		unread       error
		answers      bool
	}{
		"active":              {[]map[string]any{{"id": "v1:accounts:account:a", "status": "active"}}, nil, true},
		"archived":            {[]map[string]any{{"id": "v1:accounts:account:a", "status": "archived"}}, nil, false},
		"not there":           {nil, nil, false},
		"it cannot be read":   {nil, errors.New("the database is away"), false},
		"something is unread": {[]map[string]any{{"id": "v1:accounts:account:a", "status": "active"}}, errors.New("the database is away"), false},
	} {
		engine := &closedPart{organization: one.organization, unread: one.unread}
		rows, err := Handler{Store: Store{Policy: policy}, Engine: engine}.run(t.Context(), "query reports()")
		if (err == nil) != one.answers || (len(rows) == 1) != one.answers || (len(engine.asked) == 1) != one.answers {
			t.Errorf("%s: %v, %v, asked %d times", what, rows, err, len(engine.asked))
		}
		for _, ctx := range engine.asked {
			actor, _ := auth.AccessFromContext(ctx)
			account, _ := auth.CallAccountFromContext(ctx)
			if actor == nil || !actor.Synthetic || actor.UserId != "system:deployables:access" || account != "a" || !auth.OriginFromContext(ctx).IsInternal() {
				t.Errorf("%s: it is asked as %v in %q", what, actor, account)
			}
		}
	}
}
