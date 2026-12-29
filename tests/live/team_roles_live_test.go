//go:build live

package live

// team_roles_live_test.go -- the roles of the people in these tests, where places decide.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
)

// The Owner and a Manager make, copy, change and reset a role, and each change counts for everybody
// who has it. Somebody is invited with two roles that give one permission both, and nobody is left
// without a role.
func TestTeamRolesLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	t.Cleanup(auth.SetPlacesDecide(true))
	for setting, value := range map[string]string{auth.PlacesEnv: "on", "MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "the roles of the team"),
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
	members := map[string]*livePerson{}
	for _, id := range []string{"ana", "ben", "cleo"} {
		members[id] = enrolAs(t, ctx, signIn, owner, id, "user")
		members[id].connect(t, ctx, api)
	}

	asks := func(p *livePerson, what string, args fm) fm {
		t.Helper()
		return p.mustRows(t, ctx, what, call(t, "builtin "+what, args))[0]
	}
	saves := func(p *livePerson, what string, args fm) fm {
		t.Helper()
		done := asks(p, what, args)
		if done["ok"] != true {
			t.Fatalf("%s is refused: %v %v", what, done["code"], done["message"])
		}
		return done
	}
	// has are the permissions that somebody holds by what they are told of themselves.
	has := func(p *livePerson) (names []string) {
		t.Helper()
		permissions, _ := asks(p, "myPermissions", nil)["permissions"].([]any)
		for _, one := range permissions {
			names = append(names, fmt.Sprint(one.(map[string]any)["permission"]))
		}
		return names
	}
	may := func(p *livePerson, permission string) bool {
		t.Helper()
		return slices.Contains(has(p), permission)
	}
	seesWebsites := func(p *livePerson) bool {
		_, err := p.queries.ExecuteNamed(ctx, "deployableInventory", call(t, "builtin deployableInventory", fm{"accountId": "self"}))
		return err == nil
	}
	gives := func(p *livePerson, id string, roles ...string) fm {
		t.Helper()
		args := fm{"id": id, "roles": roles}
		args["revision"] = saves(p, "teamPersonRolesCheck", args)["rolesRevision"]
		return saves(p, "teamPersonRolesSet", args)
	}
	change := func(p *livePerson, change string, args fm) fm {
		t.Helper()
		look := maps.Clone(args)
		look["change"] = change
		args["revision"] = saves(p, "teamRoleCheck", look)["revision"]
		return saves(p, map[string]string{"save": "teamRoleSave", "reset": "teamRoleReset", "delete": "teamRoleDelete"}[change], args)
	}
	idOf := func(done fm) string {
		role, _ := done["role"].(map[string]any)
		return fmt.Sprint(role["id"])
	}
	names := func(list any) (out []string) {
		all, _ := list.([]any)
		for _, one := range all {
			out = append(out, fmt.Sprint(one.(map[string]any)["name"]))
		}
		slices.Sort(out)
		return out
	}

	// One is made, copied and given.
	guides := idOf(saves(owner, "teamRoleSave", fm{"name": "Guides", "permissions": []string{"deployables/see"}}))
	if copied := saves(manager, "teamRoleSave", fm{"name": "Guides of the south", "permissions": []string{"deployables/see"}}); idOf(copied) == guides || !slices.Equal(names(copied["sameAs"]), []string{"Guides"}) {
		t.Errorf("a copy is saved as %v", copied)
	}
	for _, id := range []string{"ana", "ben"} {
		if seesWebsites(members[id]) {
			t.Errorf("%s sees the websites before", id)
		}
		gives(manager, id, guides)
		if !seesWebsites(members[id]) {
			t.Errorf("%s has the role and does not see the websites", id)
		}
	}

	// A change counts for everybody who has it, and is made as it was looked at.
	wider := fm{"id": guides, "name": "Guides", "permissions": []string{"deployables/see", "campaigns/see"}}
	look := saves(owner, "teamRoleCheck", fm{"change": "save", "id": guides, "name": "Guides", "permissions": wider["permissions"]})
	if gain := names(look["people"]); len(gain) != 2 {
		t.Errorf("the look at the change names %v", gain)
	}
	if may(members["ana"], "campaigns/see") {
		t.Error("a look has changed what Ana may do")
	}
	change(manager, "save", maps.Clone(wider))
	for id, want := range map[string]bool{"ana": true, "ben": true, "cleo": false} {
		if got := may(members[id], "campaigns/see"); got != want {
			t.Errorf("after the change %s sees campaigns: %t", id, got)
		}
	}
	wider["revision"] = look["revision"]
	if late := asks(owner, "teamRoleSave", wider); late["ok"] != false || late["code"] != "roles_look_again" {
		t.Errorf("a change after a look from before is answered %v", late)
	}

	// One that comes with the program is changed, and put back.
	const marketing, developer = "shipped-marketing", "shipped-developer"
	gives(owner, "cleo", marketing)
	change(owner, "save", fm{"id": marketing, "name": "Marketing", "permissions": []string{"campaigns/see"}})
	if may(members["cleo"], "campaigns/write") {
		t.Error("the changed role gives as before")
	}
	change(manager, "reset", fm{"id": marketing})
	if !may(members["cleo"], "campaigns/write") {
		t.Error("the role that was put back does not give as before")
	}

	// The last role stays, nobody changes their own, and a member sees to nobody.
	if no := asks(owner, "teamPersonRolesSet", fm{"id": "cleo", "roles": []string{}, "revision": saves(owner, "teamPersonRolesCheck", fm{"id": "cleo", "roles": []string{guides}})["rolesRevision"]}); no["ok"] != false || no["code"] != "roles_last" {
		t.Errorf("taking the last role is answered %v", no)
	}
	for _, what := range []string{"teamRoles", "teamPermissions", "teamSuspended", "teamRoleSave"} {
		args := map[string]fm{"teamRoleSave": {"name": "Mine", "permissions": []string{"campaigns/see"}}}[what]
		if _, err := members["ana"].queries.ExecuteNamed(ctx, what, call(t, "builtin "+what, args)); err == nil {
			t.Errorf("a member is answered %s", what)
		}
	}

	// Somebody comes with two roles, and the agent provider's person reads all of it before.
	access, _ := connectAssistantIn(t, ctx, manager, "self")
	door := atDoor{openDoor(t, ctx, access), manager}
	at, read := approvedLink(t, ctx, door, fm{"app": "people", "task": "teamInvite.invite", "request": "invite Dora", "surface": "page",
		"inputs": fm{"email": "dora@example.test", "roles": developer + "," + marketing}})
	for _, said := range []string{"dora@example.test", "Developer", "Marketing", "these 2 roles"} {
		if !strings.Contains(strings.Join(read, "\n"), said) {
			t.Errorf("before the approval nobody reads %q in %q", said, read)
		}
	}
	dora := comesByThis(t, ctx, owner, signIn, api, at)
	id := theId(t, ctx, dora)
	person := asks(owner, "teamPerson", fm{"id": id})
	if got := names(person["roles"]); !slices.Equal(got, []string{"Developer", "Marketing"}) || !may(dora, "campaigns/write") || !may(dora, "deployables/build") {
		t.Errorf("Dora has the roles %v and may %v", got, has(dora))
	}
	// What both give stays when one goes.
	gives(owner, id, developer)
	if !seesWebsites(dora) || may(dora, "campaigns/see") {
		t.Errorf("without Marketing Dora may %v", has(dora))
	}

	// Whoever is suspended is on a list of their own, with the roles that they have again later.
	suspend(t, ctx, owner, "cleo", true)
	away, _ := asks(manager, "teamSuspended", nil)["people"].([]any)
	if len(away) != 1 || away[0].(map[string]any)["id"] != "cleo" || !slices.Equal(names(away[0].(map[string]any)["roles"]), []string{"Marketing"}) {
		t.Errorf("suspended are %v", away)
	}
	suspend(t, ctx, owner, "cleo", false)
	if away, _ := asks(manager, "teamSuspended", nil)["people"].([]any); len(away) != 0 {
		t.Errorf("afterwards suspended are %v", away)
	}
}

// newcomer is a role that gives nothing on a node of this process: no app declares what it names.
// Whoever has it can do what is ticked for them, and no more.
const newcomer = "Newcomer"

func init() { auth.RegisterTeamRole("newcomer", newcomer, "nowhere/nothing") }

// theRoles are the roles that there are, by their names, and nil where roles decide the old way.
func theRoles(t *testing.T, ctx context.Context, owner *livePerson) map[string]string {
	t.Helper()
	if !auth.PlacesDecide() {
		return nil
	}
	ids := map[string]string{}
	roles, _ := owner.mustRows(t, ctx, "rolesList", "builtin rolesList()")[0]["roles"].([]any)
	for _, role := range roles {
		role := role.(map[string]any)
		ids[role["name"].(string)], _ = role["roleId"].(string)
	}
	return ids
}

// aNewcomersRoles are the roles of somebody new who is to do nothing by them. A node program does not
// have the one of this process. There it is one that lets them see which automations there are.
func aNewcomersRoles(t *testing.T, ctx context.Context, owner *livePerson) []string {
	t.Helper()
	roles := theRoles(t, ctx, owner)
	if roles == nil {
		return nil
	}
	if roles[newcomer] == "" {
		return []string{makesRole(t, ctx, owner, newcomer, "settings/automations")}
	}
	return []string{roles[newcomer]}
}

// makesRole has somebody make a role, and answers its id.
func makesRole(t *testing.T, ctx context.Context, by *livePerson, name string, permissions ...string) string {
	t.Helper()
	made := by.mustRows(t, ctx, "roleSave", call(t, "builtin roleSave", fm{"name": name, "permissions": permissions}))[0]
	role, _ := made["role"].(map[string]any)
	id, _ := role["roleId"].(string)
	if made["ok"] != true || id == "" {
		t.Fatalf("the role %s: %v", name, made)
	}
	return id
}

// givesRoles has the Owner give somebody the roles of these names, and no others.
func givesRoles(t *testing.T, ctx context.Context, owner *livePerson, id string, names ...string) {
	t.Helper()
	there, ids := theRoles(t, ctx, owner), []string{}
	for _, name := range names {
		ids = append(ids, there[name])
	}
	is := owner.mustRows(t, ctx, "personPermissions", call(t, "builtin personPermissions", fm{"userId": id}))[0]
	if done := owner.mustRows(t, ctx, "personRolesSet", call(t, "builtin personRolesSet", fm{"userId": id, "roleIds": ids, "revision": is["rolesRevision"]}))[0]; done["ok"] != true {
		t.Fatalf("the roles %v of %s: %v", names, id, done)
	}
}

// theirRoles are the names of somebody's roles, as whoever sees to the team reads them.
func theirRoles(t *testing.T, ctx context.Context, by *livePerson, id string) []string {
	t.Helper()
	names := []string{}
	roles, _ := by.mustRows(t, ctx, "personPermissions", call(t, "builtin personPermissions", fm{"userId": id}))[0]["roles"].([]any)
	for _, role := range roles {
		names = append(names, role.(map[string]any)["name"].(string))
	}
	return names
}
