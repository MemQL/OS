package discovery

import (
	"context"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// offered is what an answer about an app says can be done: its tasks by id and
// its workflows by title, ownership apart.
func offered(d *Description) (tasks, workflows, ownership []string) {
	for _, task := range d.Tasks {
		if task.Operation == "ownership" {
			ownership = append(ownership, task.ID)
			continue
		}
		tasks = append(tasks, task.ID)
	}
	for _, w := range d.Workflows {
		workflows = append(workflows, w.Title)
	}
	return tasks, workflows, ownership
}

var identityApp = map[string]any{"app": "identity"}

// An assistant is told of Identity what its person is told, but not who owns
// the instance, which the Engine gives to the person alone.
func TestAnAssistantIsToldOfIdentityWhatItsPersonIs(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		what    string
		role    auth.Role
		account string
		split   bool
	}{
		{"an owner in the instance's account", auth.RoleOwner, "self", false},
		{"a viewer in the instance's account", discoverytest.Viewer, "self", false},
		{"an owner in a client account", auth.RoleOwner, discoverytest.Client, false},
		{"a viewer in a client account", discoverytest.Viewer, discoverytest.Client, false},
		{"an owner who has something to do about ownership", auth.RoleOwner, "self", true},
	} {
		t.Run(c.what, func(t *testing.T) {
			e := discoverytest.Instance(t, c.role, c.split, `{"Revision":"r1"}`)
			own, err := Read(discoverytest.CallIn(c.role, c.account, nil), e, "appForMe", identityApp)
			if err != nil {
				t.Fatal("the person:", err)
			}
			theirs, err := Read(discoverytest.AssistantIn(c.role, c.account), e, "appForMe", identityApp)
			if err != nil {
				t.Fatal("the assistant:", err)
			}
			tasks, workflows, ownership := offered(own.App)
			gotTasks, gotWorkflows, gotOwnership := offered(theirs.App)
			if len(tasks) == 0 || len(workflows) == 0 || (len(ownership) > 0) != c.split {
				t.Fatalf("the person is told %d tasks, %d workflows, ownership %v", len(tasks), len(workflows), ownership)
			}
			if !slices.Equal(gotTasks, tasks) || !slices.Equal(gotWorkflows, workflows) {
				t.Errorf("the assistant is told %q and %q, the person %q and %q", gotTasks, gotWorkflows, tasks, workflows)
			}
			if len(gotOwnership) != 0 || theirs.App.OwnerRevision != "" || len(theirs.App.OwnerRoles) != 0 {
				t.Errorf("the assistant is told of ownership: %v %q %v", gotOwnership, theirs.App.OwnerRevision, theirs.App.OwnerRoles)
			}
		})
	}
}

// Leaving ownership out is for an assistant alone. A person whose ownership
// cannot be read is refused, as before.
func TestAPersonWhoseOwnershipCannotBeReadIsRefused(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, true, "")
	if _, err := Read(discoverytest.CallIn(auth.RoleOwner, "self", nil), e, "appForMe", identityApp); err == nil {
		t.Error("the person was answered")
	}
	if _, err := Read(discoverytest.AssistantIn(auth.RoleOwner, "self"), e, "appForMe", identityApp); err != nil {
		t.Error("the assistant, which asks nothing about ownership:", err)
	}
}

// What an assistant brought stays its person's. While somebody else acts it is
// neither's, and it is told nothing.
func TestACallAnAssistantBroughtForSomebodyElseGetsNoPersonalWorkflow(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	another := auth.AssistantCaller{UserID: "u2", SessionID: "s2", Label: "helper", Account: "self"}
	for what, ctx := range map[string]context.Context{
		"an assistant's token, somebody else acting":   auth.ContextWithAccess(discoverytest.AssistantIn(auth.RoleOwner, "self"), &auth.AccessContext{UserId: "u2", Role: auth.RoleOwner}),
		"a person's session under another's assistant": auth.ContextWithAssistantSession(discoverytest.CallIn(auth.RoleOwner, "self", nil), another),
	} {
		answer, err := Read(ctx, e, "appForMe", identityApp)
		if answer.App != nil {
			tasks, workflows, _ := offered(answer.App)
			// Where the Engine answers at all, the workflows of a person's own
			// session stay closed.
			if len(workflows) != 0 {
				t.Errorf("%s: told %q and %q, %v", what, tasks, workflows, err)
			}
		} else if err == nil {
			t.Errorf("%s: answered with no app and no error", what)
		}
		if personal(ctx, Request{Session: memql.DiscoverySession{Person: discoverytest.Person}}) {
			t.Errorf("%s: passes for the person", what)
		}
	}
}
