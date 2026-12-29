package assistantdoor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// catalogueOf answers the door's reads with the catalogue itself, for one
// call, as the Engine does: what the catalogue refuses is a refused query.
type catalogueOf struct {
	ctx    context.Context
	engine *memql.MemQLEngine
}

func (c catalogueOf) Run(_ *http.Request, operation string, args map[string]any, _ string) (app.QueryResult, error) {
	answer, err := discovery.Read(c.ctx, c.engine, operation, args)
	if errors.Is(err, memql.ErrCapabilityNotHeld) {
		return app.QueryResult{}, &app.QueryRefusal{Code: memql.CodeCapabilityNotHeld, Status: http.StatusForbidden, Reference: engineReference}
	}
	if err != nil {
		return app.QueryResult{}, err
	}
	data, err := json.Marshal(answer)
	if err != nil {
		return app.QueryResult{}, err
	}
	var row map[string]any
	err = json.Unmarshal(data, &row)
	return app.QueryResult{Rows: []map[string]any{row}}, err
}

// An assistant is told about Identity, and by title what of it the person does
// for themselves.
func TestAnAssistantIsToldWhatIsThePersonsToDoInIdentity(t *testing.T) {
	discoverytest.RolesDecide(t)
	for name, c := range map[string]struct {
		role    auth.Role
		account string
	}{
		"an owner in the instance's account": {auth.RoleOwner, "self"},
		"a viewer in the instance's account": {discoverytest.Viewer, "self"},
		"an owner in a client account":       {auth.RoleOwner, discoverytest.Client},
		"a viewer in a client account":       {discoverytest.Viewer, discoverytest.Client},
	} {
		t.Run(name, func(t *testing.T) {
			engine := discoverytest.Instance(t, c.role, false, "")
			own, err := discovery.Read(discoverytest.CallIn(c.role, c.account, nil), engine, "appForMe", map[string]any{"app": "identity"})
			if err != nil || len(own.App.Workflows) == 0 {
				t.Fatal("the person's own answer:", err)
			}
			d := catalogueDoor(&recorded{})
			d.run = catalogueOf{discoverytest.AssistantIn(c.role, c.account), engine}
			d.registered = registeredApp
			got := ask(t, d, "describe_app", map[string]any{"app": "identity"})
			var answer struct{ Value appDescription }
			if err := json.Unmarshal([]byte(got), &answer); err != nil || answer.Value.App != "identity" {
				t.Fatalf("answered %s", got)
			}
			for _, w := range own.App.Workflows {
				if !slices.Contains(answer.Value.NotOffered, heldBack{w.Title, needsYou}) {
					t.Errorf("%q is not listed as the person's to do: %s", w.Title, got)
				}
			}
		})
	}
}
