//go:build live

package live

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
)

// The team is changed through an agent provider, each time with a touch of the person's passkey:
// roles, money, and who is on it. What was approved is what is done, and nothing else.
func TestTheTeamThroughAnAgentProviderLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	t.Cleanup(auth.SetPlacesDecide(true))
	for setting, value := range map[string]string{auth.PlacesEnv: "on", "MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "the team through an agent provider"),
		"MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp"} {
		t.Setenv(setting, value)
	}
	mailbox(t)
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	t.Setenv("LIVE_SIGNIN_HTTP", signIn)
	t.Setenv("LIVE_API_HTTP", web)
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	manager := enrol(t, ctx, signIn, owner, "developer")
	manager.connect(t, ctx, api)
	for _, id := range []string{"ana", "ben"} {
		enrolAs(t, ctx, signIn, owner, id, "user")
	}
	open := func(p *livePerson) atDoor {
		t.Helper()
		access, _ := connectAssistantIn(t, ctx, p, "self")
		return atDoor{openDoor(t, ctx, access), p}
	}
	owners, managers := open(owner), open(manager)
	reads := func(door atDoor, task string, inputs fm) fm {
		t.Helper()
		var is struct{ Rows []pageRow }
		door.tell(t, ctx, "read_data", fm{"app": "people", "task": task, "inputs": inputs}, &is)
		if len(is.Rows) != 1 {
			t.Fatalf("%s answers %d rows", task, len(is.Rows))
		}
		return is.Rows[0].Fields
	}
	// Of a recovery key the Owner's agent provider hears whether one is missing, and nobody else's does.
	keyMissing := func(want bool) {
		t.Helper()
		if is := reads(owners, "teamMine.look", fm{})["recoveryKey"]; !reflect.DeepEqual(is, map[string]any{"missing": want}) {
			t.Errorf("of the recovery key the Owner's agent provider hears %v, want missing %t", is, want)
		}
	}
	keyMissing(true)
	if is := reads(managers, "teamMine.look", fm{})["recoveryKey"]; is != nil {
		t.Errorf("of the recovery key the Manager's agent provider hears %v", is)
	}
	asksForAKey(t, ctx, owner)
	keyMissing(false)
	person := func(id string) fm {
		t.Helper()
		return owner.mustRows(t, ctx, "teamPerson", call(t, "builtin teamPerson", fm{"id": id}))[0]
	}
	rolesOf := func(id string) (names []string) {
		t.Helper()
		roles, _ := person(id)["roles"].([]any)
		for _, one := range roles {
			names = append(names, fmt.Sprint(one.(map[string]any)["name"]))
		}
		slices.Sort(names)
		return names
	}
	seesSales := func(id string) bool {
		t.Helper()
		apps, _ := person(id)["apps"].([]any)
		for _, app := range apps {
			permissions, _ := app.(map[string]any)["permissions"].([]any)
			for _, one := range permissions {
				if one := one.(map[string]any); one["permission"] == "commerce/sales" {
					return one["held"] == true
				}
			}
		}
		t.Fatal("there is no permission for the sales")
		return false
	}
	says := func(read []string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(strings.Join(read, "\n"), part) {
				t.Errorf("before the approval nobody reads %q in %q", part, read)
			}
		}
	}

	// Roles, by a Manager. The approval serves for these roles, and for no others.
	const marketing, developer = "shipped-marketing", "shipped-developer"
	look := reads(managers, "teamPersonRolesCheck.check", fm{"id": "ana", "roles": []string{marketing}})
	wants := func(roles ...string) fm {
		return fm{"app": "people", "task": "teamPersonRolesSet.set", "request": "change the roles of Ana", "surface": "page",
			"inputs": fm{"id": "ana", "roles": roles, "revision": look["rolesRevision"]}}
	}
	before := rolesOf("ana")
	var asked struct {
		Done     bool
		Approval struct {
			ID, Says string
			Details  []string
		}
	}
	if refused := managers.ask(t, ctx, "run_action", wants(marketing), &asked); refused != "" || asked.Done || asked.Approval.ID == "" {
		t.Fatalf("giving roles waits for no touch: %q, done: %t", refused, asked.Done)
	}
	connectionSecret("approval", asked.Approval.ID)
	says(asked.Approval.Details, "(ana).", "Marketing", "Gains: ")
	with := func(roles ...string) string {
		t.Helper()
		again := wants(roles...)
		again["approval"] = asked.Approval.ID
		return managers.ask(t, ctx, "run_action", again, new(any))
	}
	if !touch(t, ctx, manager, map[string]string{"purpose": "approve", "request": asked.Approval.ID}).Approved {
		t.Fatal("the touch does not count as the approval")
	}
	if refused := with(developer, marketing); refused != "approval_ended" || !slices.Equal(rolesOf("ana"), before) {
		t.Errorf("with the approval for other roles: %q, and Ana has %v", refused, rolesOf("ana"))
	}
	if refused := with(marketing); refused != "" || !slices.Equal(rolesOf("ana"), []string{"Marketing"}) {
		t.Errorf("with its approval: %q, and Ana has %v", refused, rolesOf("ana"))
	}
	if refused := with(marketing); refused == "" {
		t.Error("an approval serves twice")
	}

	// A role for everybody who has it.
	role := fm{"id": marketing, "name": "Marketing", "permissions": []string{"campaigns/see"}}
	checked := reads(managers, "teamRoleCheck.check", fm{"change": "save", "id": marketing, "name": "Marketing", "permissions": []string{"campaigns/see"}})
	role["revision"] = checked["revision"]
	says(managers.presses(t, ctx, "people", "teamRoleSave.save", "", role), "Change the role “Marketing”", "1 person has it now", "Lost: ")
	checked = reads(managers, "teamRoleCheck.check", fm{"change": "reset", "id": marketing})
	says(managers.presses(t, ctx, "people", "teamRoleReset.reset", "", fm{"id": marketing, "revision": checked["revision"]}), "Put back the role “Marketing”", "Gained: ")
	says(managers.presses(t, ctx, "people", "teamRoleSave.save", "", fm{"name": "Guides", "permissions": []string{"deployables/see"}}), "Make the role “Guides”.")
	var guides string
	for _, one := range managers.rows(t, ctx, "people", "teamRoles.list") {
		if one.Fields["name"] == "Guides" {
			guides = one.ID
		}
	}
	checked = reads(managers, "teamRoleCheck.check", fm{"change": "delete", "id": guides})
	says(managers.presses(t, ctx, "people", "teamRoleDelete.delete", "", fm{"id": guides, "revision": checked["revision"]}), "Delete the role “Guides”", "It does not come back.")

	// Money, by the Owner alone.
	if no := reads(managers, "teamPersonPermissionsCheck.check", fm{"id": "ana", "permissions": []string{"commerce/sales"}}); no["ok"] != false {
		t.Errorf("a Manager may give money: %v", no)
	}
	checked = reads(owners, "teamPersonPermissionsCheck.check", fm{"id": "ana", "permissions": []string{"commerce/sales"}})
	money := fm{"id": "ana", "permissions": []string{"commerce/sales"}, "revision": checked["rolesRevision"]}
	if refused := managers.ask(t, ctx, "run_action", fm{"app": "people", "task": "teamPersonPermissionsSet.set", "request": "let Ana see the sales", "surface": "page", "inputs": money}, new(any)); refused == "" {
		t.Error("a Manager is asked to approve money")
	}
	says(owners.presses(t, ctx, "people", "teamPersonPermissionsSet.set", "", money), "Change the permissions of ", "Gains, money: ")
	if !seesSales("ana") {
		t.Error("Ana does not see the sales after the approval")
	}

	// Somebody goes, and comes back with a role.
	checked = reads(managers, "teamRemoveCheck.check", fm{"id": "ben"})
	says(managers.presses(t, ctx, "people", "teamRemove.remove", "", fm{"id": "ben", "revision": checked["revision"]}), "off the team.", "end now and don't come back", "for 30 days")
	if slices.ContainsFunc(owners.rows(t, ctx, "people", "peopleList.list"), func(one pageRow) bool { return one.ID == "ben" }) {
		t.Error("Ben is on the team after the approval")
	}
	gone := owners.one(t, ctx, "people", "teamRemoved.list", "ben")
	says(owners.presses(t, ctx, "people", "teamBringBack.bringBack", "", fm{"id": "ben", "roles": []string{developer}, "revision": gone["revision"]}), "back to the team.", "Developer")
	if got := rolesOf("ben"); !slices.Equal(got, []string{"Developer"}) {
		t.Errorf("Ben is back with %v", got)
	}
}
