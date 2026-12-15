package wholesale

// guard_test.go -- only the app's builtins write its rows.

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// The guard admits a write only at internal origin and under the permit of a
// builtin that decided on exactly that write. An application is written once,
// and a settings row stays with the account it is tied to.
func TestTheGuardAdmitsOnlyThePermittedWrite(t *testing.T) {
	permitted := func(mutation, concept, id string) context.Context {
		return context.WithValue(auth.ContextWithInternalOrigin(context.Background()), permitKey{}, permit{mutation, concept, id})
	}
	application := func(id string, prior map[string]any) *memql.GuardedWrite {
		return &memql.GuardedWrite{Concept: applicationConcept, ID: id, Mutation: "createApplicationRow", Prior: prior}
	}
	settings := func(held, supplied string) *memql.GuardedWrite {
		w := &memql.GuardedWrite{Concept: settingsConcept, ID: settingsConcept + ":" + theStore, Mutation: "setWholesaleSettingsRow",
			Supplied: map[string]any{"accountId": supplied}}
		if held != "-" {
			w.Prior = map[string]any{"accountId": held}
		}
		return w
	}
	appPermit := permitted("createApplicationRow", applicationConcept, "sub-1")
	setPermit := permitted("setWholesaleSettingsRow", settingsConcept, theStore)
	for _, c := range []struct {
		name    string
		ctx     context.Context
		write   *memql.GuardedWrite
		refused error
	}{
		{"the permitted application", appPermit, application(applicationConcept+":sub-1", nil), nil},
		{"the permitted application at its bare id", appPermit, application("sub-1", nil), nil},
		{"no permit", auth.ContextWithInternalOrigin(context.Background()), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"no internal origin", context.WithValue(context.Background(), permitKey{}, permit{"createApplicationRow", applicationConcept, "sub-1"}),
			application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another mutation", permitted("setWholesaleSettingsRow", applicationConcept, "sub-1"), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another concept", permitted("createApplicationRow", settingsConcept, "sub-1"), application("sub-1", nil), memql.ErrCapabilityNotHeld},
		{"a permit for another row", appPermit, application("sub-2", nil), memql.ErrCapabilityNotHeld},
		{"a permit naming no row", permitted("createApplicationRow", applicationConcept, ""), application("", nil), memql.ErrCapabilityNotHeld},
		{"a raw insert", appPermit, &memql.GuardedWrite{Concept: applicationConcept, ID: "sub-1"}, memql.ErrCapabilityNotHeld},
		{"an application written again", appPermit, application("sub-1", map[string]any{"storeId": theStore}), errWrittenOnce},
		{"a new settings row", setPermit, settings("-", theAccount), nil},
		{"a settings row in its account", setPermit, settings("self", theAccount), nil},
		{"a settings row tied for the first time", setPermit, settings("", theAccount), nil},
		{"a settings row moved to another account", setPermit, settings(theAccount, "v1:accounts:account:client-b"), memql.ErrCapabilityNotHeld},
	} {
		err := guardWrite(c.ctx, c.write)
		if c.refused == nil && err != nil || c.refused != nil && !errors.Is(err, c.refused) {
			t.Errorf("%s: %v, want %v", c.name, err, c.refused)
		}
	}
	if !errors.Is(errWrittenOnce, memql.ErrInvalidArgument) {
		t.Errorf("a second write of an application is refused as %v, want an invalid argument", errWrittenOnce)
	}
}
