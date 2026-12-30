package main

// shipped_roles_gate_test.go -- the roles that come with the program, written down a second
// time and held to what the apps declare, and the name of each app that has a permission.

import (
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"

	"github.com/MemQL/OS/discovery"
)

// The page of the roles has each permission under the name of its app.
func TestEveryAppWithAPermissionHasAName(t *testing.T) {
	for _, app := range auth.Permissions() {
		if name, known := discovery.AppName(app.App); !known {
			t.Errorf("%s has permissions, and is called %q", app.App, name)
		}
	}
}

func TestTheRolesThatComeWithTheProgram(t *testing.T) {
	roles := auth.ShippedTeamRoles()
	for id, want := range map[string]auth.TeamRole{
		"shipped-developer": {Name: "Developer", Permissions: []string{
			"deployables/build", "deployables/domains", "deployables/publish", "deployables/see", "fleet/see", "fleet/use", "pipelines/connect", "pipelines/see"}},
		"shipped-marketing": {Name: "Marketing", Permissions: []string{
			"campaigns/people", "campaigns/see", "campaigns/send", "campaigns/write", "deployables/see"}},
	} {
		if is := roles[id]; is.Name != want.Name || !slices.Equal(is.Permissions, want.Permissions) {
			t.Errorf("%s is %+v, want %+v", id, is, want)
		}
	}
	needs := map[string]string{}
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if p.Needs != "" {
				needs[app.App+"/"+p.ID] = app.App + "/" + p.Needs
			}
		}
	}
	// Every role, also one of a program that is built on this repository.
	for id, role := range roles {
		if !auth.ShippedRole(id) || len(role.Permissions) == 0 {
			t.Errorf("%s: %+v", id, role)
		}
		for _, permission := range role.Permissions {
			if !auth.GivenByARole(permission) {
				t.Errorf("%s names %s, which no app here lets a role give", role.Name, permission)
			}
			if needed := needs[permission]; needed != "" && !slices.Contains(role.Permissions, needed) {
				t.Errorf("%s has %s without %s, which it needs", role.Name, permission, needed)
			}
			if app, _, _ := strings.Cut(permission, "/"); app == "commerce" {
				t.Errorf("%s has %s, which is money", role.Name, permission)
			}
		}
	}
}
