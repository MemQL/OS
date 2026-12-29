//go:build live

package live

// team_roles_live_test.go -- the roles of the people in these tests, where places decide.

import (
	"context"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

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
