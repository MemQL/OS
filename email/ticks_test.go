package email

// ticks_test.go -- the connection and the receiver of delivery reports where places
// decide: whoever has the permission email/connection makes them, in a session of
// their own, and the instance keeps them.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// rights answers a question about a right with itself.
type rights func(ctx context.Context, account, verb, resource string) bool

func (r rights) OrganizationCapable(ctx context.Context, account, verb, resource string) bool {
	return r(ctx, account, verb, resource)
}

func connects(_ context.Context, account, verb, resource string) bool {
	return account == "self" && verb == auth.VerbExecute && resource == "app:email/connection"
}

func signedIn(id string, role auth.Role, more string, value any) context.Context {
	claims := map[string]any{"sub": id}
	if more != "" {
		claims[more] = value
	}
	return auth.ContextWithClaims(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: id, Role: role}), claims)
}

func connectionCalls() map[string]map[string]any {
	return map[string]map[string]any{
		"setConnection":         {"endpoint": connectionEndpoint, "accessKey": connectionKey},
		"setFeedbackReceiver":   receiverArgs(),
		"clearFeedbackReceiver": nil,
	}
}

func TestTheConnectionGoesByItsPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for capability, args := range connectionCalls() {
		// Whoever hears what became of a letter is set by the Owner alone.
		by, role := "manager-1", auth.RoleManager
		if capability != "setConnection" {
			f := newConnectionFixture(t)
			f.service.rights = rights(connects)
			if reply, err := f.runReceiver(t, signedIn(by, role, "", nil), capability, args); reply != nil || !errors.Is(err, errReportsAreTheOwners) || len(f.events) != 0 {
				t.Errorf("%s by a Manager: %v, %v, after %v", capability, reply, err, f.events)
			}
			by, role = "owner-1", auth.RoleOwner
		}
		f := newConnectionFixture(t)
		f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
		f.service.rights = rights(connects)
		// The rows are found as the instance too: a Manager is shown none, and would
		// write a second one of the name.
		find := f.service.find
		f.service.find = func(ctx context.Context, name string) ([]string, error) {
			if ac, _ := auth.AccessFromContext(ctx); ac == nil || !ac.Synthetic {
				t.Errorf("%s looked for %s as %+v", capability, name, ac)
			}
			return find(ctx, name)
		}
		call := f.service.call
		f.service.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			if actor := auth.ActorFromContext(ctx); actor != by {
				t.Errorf("%s: %s is on record for %q", capability, op, actor)
			}
			return call(ctx, op, args)
		}
		reply, err := f.runReceiver(t, signedIn(by, role, "", nil), capability, args)
		if err != nil || reply["reason"] != "ok" || len(f.written) == 0 {
			t.Fatalf("%s by %s answered %v, %v after %d writes", capability, by, reply, err, len(f.written))
		}
		for i, written := range f.written {
			if f.writers[i] != "system:email:connection" || written["addedBy"] != by {
				t.Errorf("%s was written as %s, added by %v", capability, f.writers[i], written["addedBy"])
			}
		}
		if slices.Contains(f.fresh, false) {
			t.Errorf("%s looked for a row in a read that was not fresh", capability)
		}
	}
}

func TestNobodyElseMakesTheConnection(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), "system:email:ticks-test")
	if err != nil {
		t.Fatal(err)
	}
	manager := signedIn("manager-1", auth.RoleManager, "", nil)
	none := func(context.Context, string, string, string) bool { return false }
	unread := func(ctx context.Context, _, _, _ string) bool {
		auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
		return false
	}
	for who, c := range map[string]struct {
		places  bool
		ctx     context.Context
		rights  rights
		session bool // it takes a session of their own
	}{
		"a Manager where places don't decide": {false, manager, connects, false},
		"a Manager without it":                {true, manager, none, false},
		"the Owner without it":                {true, signedIn("owner-1", auth.RoleOwner, "", nil), none, false},
		"rights that could not be read":       {true, manager, unread, false},
		"nobody to ask":                       {true, manager, nil, false},
		"nobody":                              {true, context.Background(), connects, false},
		"the instance":                        {true, instance, connects, false},
		"a Manager's personal access token":   {true, signedIn("manager-1", auth.RoleManager, "pat_id", "pat-1"), connects, true},
		"a Manager's assistant":               {true, signedIn("manager-1", auth.RoleManager, "class", "assistant"), connects, true},
		"a Manager's badge":                   {true, auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"sub": "manager-1", "class": "badge"})), connects, true},
		"a program for a Manager":             {true, auth.ContextWithAccess(context.Background(), auth.FallbackFromClaims(map[string]any{"sub": "manager-1", "class": "app_session"})), connects, true},
	} {
		undo := auth.SetPlacesDecide(c.places)
		for capability, args := range connectionCalls() {
			f := newConnectionFixture(t)
			f.found = map[string][]string{FeedbackSecret: {"receiver-row"}}
			if c.rights != nil {
				f.service.rights = c.rights
			}
			ctx, failures := auth.ContextWithReadFailures(c.ctx)
			reply, err := f.runReceiver(t, ctx, capability, args)
			if reply != nil || auth.IsPersonSessionRequired(err) != c.session || !c.session && !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s by %s: %v, %v", capability, who, reply, err)
			}
			if (failures.Err() != nil) != (who == "rights that could not be read") {
				t.Errorf("%s by %s: what could not be read is %v", capability, who, failures.Err())
			}
			if len(f.events) != 0 {
				t.Errorf("%s by %s made %v, want nothing", capability, who, f.events)
			}
		}
		undo()
	}
}

// Whoever is refused is told the permission that it takes, where places decide.
func TestARefusalNamesThePermission(t *testing.T) {
	none := rights(func(context.Context, string, string, string) bool { return false })
	for places, says := range map[bool]error{false: errNotConnectionOwner, true: discovery.NotPermitted("email/connection")} {
		undo := auth.SetPlacesDecide(places)
		for who, ctx := range map[string]context.Context{"nobody": context.Background(), "a Manager without it": signedIn("manager-1", auth.RoleManager, "", nil)} {
			f := newConnectionFixture(t)
			f.service.rights = none
			for capability, args := range connectionCalls() {
				if _, err := f.runReceiver(t, ctx, capability, args); err == nil || err.Error() != says.Error() {
					t.Errorf("places %v: %s by %s: %v", places, capability, who, err)
				}
			}
		}
		undo()
	}
}
