package discovery

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	identityplugin "github.com/MemQL/Engine/integrations/identity"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// Where places decide an entry of Identity is shown to exactly the people who may do all it names,
// too. The list says who that is, and the Engine is asked in each case.
func TestAnEntryIsForExactlyThePlacesThatMayDoAllItNames(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	may := func(verb, resource string) []auth.VerbResource {
		return []auth.VerbResource{{Verb: verb, Resource: resource}}
	}
	// Two apps say these, and neither is linked here.
	auth.RegisterPermissions("interface", auth.Core, auth.Permission{ID: "use", Says: "Use the apps", For: auth.ForEverybody, Money: auth.NotMoney, Opens: may(auth.VerbRead, "app:interface")})
	auth.RegisterPermissions("people", auth.Core, auth.Permission{ID: "manage", Says: "Manage people", For: auth.ForOwnerAndManager, Money: auth.NotMoney, Opens: may(auth.VerbExecute, "app:people/manage")})
	t.Cleanup(func() { auth.UnregisterPermissions("interface"); auth.UnregisterPermissions("people") })

	own := strings.Fields("sessions passkeys badges personalTokens activity avatar privacy")
	manages := append(slices.Clone(own), strings.Fields("admission invitations enrolmentLinks directory signIns revocation configuration authoredAutomations machines signInClients")...)
	for role, want := range map[auth.Role][]string{
		auth.RoleOwner:   append(slices.Clone(manages), "audit"),
		auth.RoleManager: manages,
		auth.RoleMember:  own,
	} {
		rows := slices.DeleteFunc(slices.Clone(records), func(r discoverytest.Row) bool { return strings.Contains(r.ID, discoverytest.Client) })
		if role == auth.RoleOwner {
			rows = append(rows, account("self", person, false), user("other", "viewer"))
		} else {
			rows = append(rows, discoverytest.OnTheTeam(discoverytest.Person, auth.Place(role))...)
		}
		e := discoverytest.Instance(t, role, false, `{"Revision":"r1"}`, rows...)
		if err := e.RegisterIntegration(identityplugin.NewIdentityIntegrationWithEngine(e, nil, e.Logger)); err != nil {
			t.Fatal(err)
		}
		ctx := discoverytest.CallIn(role, "self", nil)
		answer, err := Read(ctx, e, "appForMe", identityApp)
		if err != nil {
			t.Fatal(role, err)
		}
		for _, entry := range apps["identity"].Protected {
			refused := sent(t, ctx, e, entry)
			for _, operation := range strings.Fields(entry.Operations) {
				if identityCeremonies[operation] == entry.ID {
					continue
				}
				if err := call(t, ctx, e, entry.ID, operation); err != nil {
					refused = append(refused, operation+": "+err.Error())
				}
			}
			listed := slices.Contains(want, entry.ID)
			if sees := slices.Contains(answer.App.Workflows, Workflow{"identity." + entry.ID, entry.Title}); sees != listed {
				t.Errorf("%s: %s is shown: %t, and refused is %q", role, entry.ID, sees, refused)
			}
			// There is one organization, so nobody has customers' accounts to manage, although each
			// may still write such a record of their own. Nor are there groups, and the Owner is still
			// answered with an empty list.
			if entry.ID != "accounts" && entry.ID != "groups" && listed != (len(refused) == 0) {
				t.Errorf("%s: %s is on the list: %t, and refused is %q", role, entry.ID, listed, refused)
			}
		}
		// The organization's name, and nothing else of its record.
		at := slices.IndexFunc(answer.App.Tasks, func(task Task) bool { return task.ID == "accounts.rename" })
		if (at >= 0) != (role != auth.RoleMember) {
			t.Errorf("%s: the name of the organization is offered: %t", role, at >= 0)
		} else if at >= 0 {
			task := answer.App.Tasks[at]
			var asks []string
			for _, in := range task.Inputs {
				asks = append(asks, fmt.Sprintf("%s %s %v %t", in.Name, in.Source, in.Value, in.Required))
			}
			if want := []string{"accountId fixed self true", "name input <nil> true"}; task.Operation != "updateClientAccount" || !slices.Equal(asks, want) || task.Inputs[1].MaxLength != 200 {
				t.Errorf("%s: the name is offered as %+v", role, task)
			}
		}
		if role != auth.RoleMember {
			through, err := Read(discoverytest.AssistantIn(role, "self"), e, "appForMe", identityApp)
			if err != nil || slices.ContainsFunc(through.App.Tasks, func(task Task) bool { return task.ID == "accounts.rename" }) {
				t.Errorf("the agent provider of the %s: %+v, %v", role, through.App, err)
			}
		}
		if _, err := Read(discoverytest.CallIn(role, "self", map[string]any{"class": "badge"}), e, "appForMe", identityApp); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s with a badge: %v", role, err)
		}
	}
}
