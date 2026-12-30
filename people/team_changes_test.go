package people

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// whoWent are Gia, whom the Owner removed, Max, who left as a Manager, and Vi, whom Max brought in and
// who goes too unless the Owner keeps her.
func whoWent() []discoverytest.Row {
	gone := func(id, name, place, by string, roles ...string) discoverytest.Row {
		row := somebody(id, name, "viewer")
		row.Fields["active"], row.Fields["removedAt"], row.Fields["removedBy"] = false, "2099-01-02T03:04:05Z", ref("identity:user", by)
		row.Fields["removedPlace"], row.Fields["removedRoles"], row.Fields["removedByPlace"] = place, roles, map[bool]string{true: "manager", false: "owner"}[by == id]
		return row
	}
	vi := somebody("vi", "Vi", "viewer")
	vi.Fields["place"], vi.Fields["broughtInBy"], vi.Fields["leavesAt"] = "member", "max", "2099-01-09T03:04:05Z"
	return []discoverytest.Row{gone("gia", "Gia", "member", "olive", "guides"), gone("max", "Max", "manager", "max"), vi}
}

// withDesk is one more permission that a role can have.
func withDesk(t *testing.T) {
	auth.RegisterPermissions("desk", auth.Core, auth.Permission{ID: "open", Says: "Open the desk", For: auth.ForTeam, Money: auth.NotMoney,
		Opens: []auth.VerbResource{{Verb: auth.VerbExecute, Resource: "app:desk/open"}}})
	t.Cleanup(func() { auth.UnregisterPermissions("desk") })
}

// Before somebody approves a change of the team they read whom or what it is about, all that is
// gained and lost, money by itself, and what does not come back.
func TestWhatIsReadBeforeAChangeOfTheTeam(t *testing.T) {
	withSales(t)
	withDesk(t)
	s := inCompany(auth.RoleOwner)
	p, _ := aTeam(t, s, &approvals{}, append(whoWent(), discoverytest.Ticked("mo", "commerce/sales")...)...)
	revision := func(check, name string, args map[string]any) string {
		t.Helper()
		var is map[string]any
		if err := answer(t, s.assistant(), p, check, args, &is); err != nil {
			t.Fatal(check, err)
		}
		if is["ok"] != true {
			t.Fatalf("%s: %v", check, is)
		}
		return is[name].(string)
	}
	var off struct {
		People []struct {
			ID, Revision string
			MayBringBack bool
		}
		Leaving []struct {
			ID, BroughtInBy string
			MayKeep         bool
		}
	}
	if err := answer(t, s.assistant(), p, "teamRemoved", nil, &off); err != nil {
		t.Fatal(err)
	}
	if len(off.People) != 2 || len(off.Leaving) != 1 || off.Leaving[0].ID != "vi" || off.Leaving[0].BroughtInBy != "Max" || !off.Leaving[0].MayKeep {
		t.Fatalf("off the team are %+v", off)
	}
	gias := ""
	for _, one := range off.People {
		if one.ID == "gia" {
			gias = one.Revision
		}
		if !one.MayBringBack {
			t.Errorf("the Owner may not bring %s back", one.ID)
		}
	}
	role := map[string]any{"id": "hosts", "name": "Hosts", "permissions": []any{"desk/open"}, "drop": []any{"gone/away"}}
	for name, c := range map[string]struct {
		method, check, revision string
		args                    map[string]any
		reads                   []string
	}{
		"money for one": {"teamPersonPermissionsSet", "teamPersonPermissionsCheck", "rolesRevision", map[string]any{"id": "tim", "permissions": []any{"commerce/sales", "settings/automations"}},
			[]string{"\"Tim\" (tim@example.test)", "Gains, money: See the sales", "Gains: See the automations (Settings)", "Beside their roles then, money: See the sales"}},
		"nothing beside the roles": {"teamPersonPermissionsSet", "teamPersonPermissionsCheck", "rolesRevision", map[string]any{"id": "mo", "permissions": []any{}},
			[]string{"\"Mo\" (mo@example.test)", "Loses, money: See the sales", "Then they have nothing beside their roles."}},
		"other roles": {"teamPersonRolesSet", "teamPersonRolesCheck", "rolesRevision", map[string]any{"id": "mo", "roles": []any{"hosts"}},
			[]string{"\"Mo\" (mo@example.test)", "Their roles then: \"Hosts\".", "What they can do stays the same."}},
		"a role for everybody": {"teamRoleSave", "teamRoleCheck", "revision", role,
			[]string{"Change the role \"Hosts\"", "It gives then: Open the desk (desk).", "1 person has it now: \"Mo\".", "Gained: Open the desk (desk). Who: \"Mo\"."}},
		"a new role":            {"teamRoleSave", "", "", map[string]any{"name": "Desk", "permissions": []any{"desk/open"}}, []string{"Make the role \"Desk\"", "It gives then: Open the desk", "Nobody has it yet."}},
		"a new role, said so":   {"teamRoleSave", "", "", map[string]any{"id": " ", "name": "Desk", "permissions": []any{"desk/open"}}, []string{"Make the role \"Desk\"", "It gives then: Open the desk", "Nobody has it yet."}},
		"a role back":           {"teamRoleReset", "teamRoleCheck", "revision", map[string]any{"id": "shipped-marketing"}, []string{"Put the role \"Marketing\" on the team", "back to what it was"}},
		"a role less":           {"teamRoleDelete", "teamRoleCheck", "revision", map[string]any{"id": "hosts"}, []string{"Delete the role \"Hosts\"", "It does not come back.", "1 person has it now: \"Mo\"."}},
		"a role and what is in": {"teamRoleDelete", "teamRoleCheck", "revision", map[string]any{"id": "guides", "replacement": "hosts"}, []string{"Delete the role \"Guides\"", "Whoever has no other role gets: \"Hosts\".", "\"Vi\""}},
		"somebody less": {"teamRemove", "teamRemoveCheck", "revision", map[string]any{"id": "mo"},
			[]string{"Remove \"Mo\" (mo@example.test) from the team", "end now and don't come back", "They lose the roles: \"Guides\"; \"Hosts\".", "money: See the sales", "for 30 days", "their name stays"}},
		"somebody stays":       {"teamKeep", "", "", map[string]any{"people": []any{"vi"}}, []string{"Keep 1 person", "Stays: \"Vi\" (vi@example.test).", "9 January 2099"}},
		"somebody comes back":  {"teamBringBack", "", gias, map[string]any{"id": "gia", "roles": []any{"guides"}}, []string{"Bring \"Gia\" (gia@example.test) back", "Role “Guides”: See the automations", "a letter to this address"}},
		"somebody of long ago": {"teamPersonRolesSet", "teamPersonRolesCheck", "rolesRevision", map[string]any{"id": "tim", "roles": []any{"guides"}}, []string{"\"Tim\"", "Gains: "}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.check != "" {
				ask := map[string]any{}
				for name, value := range c.args {
					ask[name] = value
				}
				if c.check == "teamRoleCheck" {
					ask["change"] = strings.ToLower(strings.TrimPrefix(c.method, "teamRole"))
				}
				c.args["revision"] = revision(c.check, c.revision, ask)
			} else if c.revision != "" {
				c.args["revision"] = c.revision
			}
			var got words
			if err := answer(t, s.assistant(), p, c.method+says, c.args, &got); err != nil {
				t.Fatal(err)
			}
			read := got.Says + "\n" + strings.Join(got.Details, "\n")
			for _, needs := range c.reads {
				if !strings.Contains(read, needs) {
					t.Errorf("nobody reads %q in:\n%s", needs, read)
				}
			}
			for _, line := range got.Details {
				if n := len([]rune(line)); n == 0 || n > identity.MostApprovalLineCharacters || line != discovery.Shown(line) {
					t.Errorf("a line has %d characters: %q", n, line)
				}
			}
			if len([]rune(got.Says)) > 300 {
				t.Errorf("it says %q", got.Says)
			}
			// It is about the revision that was looked at, and about no other.
			if _, has := c.args["revision"]; has {
				c.args["revision"] = "another"
				if err := answer(t, s.assistant(), p, c.method+says, c.args, &got); refusedAs(err) != "people_look_again" {
					t.Errorf("with another revision: %v", err)
				}
			}
		})
	}
}

// An approval is held to the words that were read. So for each change they begin with the line that
// the Engine looks for, and no two changes of one kind read the same.
func TestNoTwoChangesOfTheTeamReadTheSame(t *testing.T) {
	withSales(t)
	withDesk(t)
	s := inCompany(auth.RoleOwner)
	mo := somebody("mo", "Mo", "viewer")
	mo.Fields["place"], mo.Fields["broughtInBy"], mo.Fields["leavesAt"] = "member", "max", "2099-01-09T03:04:05Z"
	p, _ := aTeam(t, s, &approvals{}, append(whoWent(), mo)...)
	marketing, developer := "shipped-marketing", "shipped-developer"
	for method, c := range map[string]struct {
		check, revision, first string
		one, other             map[string]any
	}{
		"teamRoleSave":             {"teamRoleCheck", "revision", "Change the role “Hosts” (hosts).", map[string]any{"id": "hosts", "name": "Hosts", "permissions": []any{"settings/automations"}}, map[string]any{"id": "hosts", "name": "Hosts", "permissions": []any{"desk/open"}}},
		"teamRoleReset":            {"teamRoleCheck", "revision", "Put back the role “Marketing” (" + marketing + ").", map[string]any{"id": marketing}, map[string]any{"id": developer}},
		"teamRoleDelete":           {"teamRoleCheck", "revision", "Delete the role “Guides” (guides).", map[string]any{"id": "guides", "replacement": "hosts"}, map[string]any{"id": "guides", "replacement": marketing}},
		"teamPersonRolesSet":       {"teamPersonRolesCheck", "rolesRevision", "Change the roles of “Tim” (tim).", map[string]any{"id": "tim", "roles": []any{"hosts"}}, map[string]any{"id": "tim", "roles": []any{"guides"}}},
		"teamPersonPermissionsSet": {"teamPersonPermissionsCheck", "rolesRevision", "Change the permissions of “Tim” (tim).", map[string]any{"id": "tim", "permissions": []any{"settings/automations"}}, map[string]any{"id": "tim", "permissions": []any{"commerce/sales"}}},
		"teamRemove":               {"teamRemoveCheck", "revision", "Take “Tim” (tim) off the team.", map[string]any{"id": "tim"}, map[string]any{"id": "vi"}},
		"teamKeep":                 {"", "", "Keep “Vi” (vi) on the team.", map[string]any{"people": []any{"vi"}}, map[string]any{"people": []any{"vi", "mo"}}},
		"teamBringBack":            {"", "gia", "Bring “Gia” (gia) back to the team.", map[string]any{"id": "gia", "roles": []any{"hosts"}}, map[string]any{"id": "gia", "roles": []any{"guides"}}},
	} {
		var read []words
		for _, args := range []map[string]any{c.one, c.other} {
			if c.check != "" {
				ask, is := map[string]any{}, map[string]any{}
				for name, value := range args {
					ask[name] = value
				}
				if c.check == "teamRoleCheck" {
					ask["change"] = strings.ToLower(strings.TrimPrefix(method, "teamRole"))
				}
				if err := answer(t, s.assistant(), p, c.check, ask, &is); err != nil || is["ok"] != true {
					t.Fatal(c.check, is, err)
				}
				args["revision"] = is[c.revision]
			} else if c.revision != "" {
				is, err := p.offTheTeam(s.assistant())
				if err != nil {
					t.Fatal(err)
				}
				for _, one := range is.People {
					if one.ID == c.revision {
						args["revision"] = one.Revision
					}
				}
			}
			var got words
			if err := answer(t, s.assistant(), p, method+says, args, &got); err != nil {
				t.Fatal(method, err)
			}
			read = append(read, got)
		}
		if read[0].Details[0] != c.first {
			t.Errorf("%s begins with %q", method, read[0].Details[0])
		}
		if read[0].Says == read[1].Says && strings.Join(read[0].Details, "\n") == strings.Join(read[1].Details, "\n") {
			t.Errorf("%s reads the same for another one: %v", method, read[0])
		}
	}
}

// A check that says no has every field that its mark names, for the door answers no less.
func TestACheckThatSaysNoHasEveryField(t *testing.T) {
	withSales(t)
	s := inCompany(auth.RoleAdmin)
	p, _ := aTeam(t, s, &approvals{}, whoWent()...)
	for method, args := range map[string]map[string]any{
		"teamRoleCheck":              {"change": "save", "name": ""},
		"teamPersonRolesCheck":       {"id": "tim", "roles": []any{}},
		"teamPersonPermissionsCheck": {"id": "tim", "permissions": []any{"commerce/sales"}},
		"teamRemoveCheck":            {"id": "olive"},
	} {
		var is map[string]any
		if err := answer(t, s.assistant(), p, method, args, &is); err != nil || is["ok"] != false {
			t.Fatal(method, is, err)
		}
		found := false
		for _, mark := range discovery.Marks() {
			if mark.Operation != method {
				continue
			}
			found = true
			for _, field := range mark.Offered.Read.Fields {
				if _, has := is[field.Name]; !has {
					t.Errorf("%s has no %s", method, field.Name)
				}
			}
		}
		if !found {
			t.Errorf("%s is not offered", method)
		}
	}
}

// Whoever loses something by a role is named with it, as far as a line has room.
func TestWhoLosesByARoleIsNamed(t *testing.T) {
	withSales(t)
	loses := func(e effect) []permissionSaid { return e.Loses }
	person := func(name string, loses ...permissionSaid) effect { return effect{Name: name, Loses: loses} }
	sales, team := permissionSaid{Permission: "commerce/sales", App: "commerce", Says: "See the sales"}, permissionSaid{Permission: "people/see", App: "people", Says: "See who is on the team"}
	got := byWhom("Lost", []effect{person("Mo", team, sales), person("\u05d3\u05e0\u05d4", team)}, loses)
	want := []string{`Lost, money: See the sales (commerce). Who: "Mo".`, "Lost: See who is on the team (People). Who: \"Mo\", \"\u05d3\u05e0\u05d4\"."}
	if !slices.Equal(got, want) {
		t.Errorf("they read %q, want %q", got, want)
	}
	many := []effect{}
	for i := range 40 {
		many = append(many, person(fmt.Sprintf("Somebody %02d", i), team))
	}
	if got := byWhom("Lost", many, loses); len(got) != 1 || !strings.HasSuffix(got[0], " more.") || len([]rune(got[0])) > identity.MostApprovalLineCharacters {
		t.Errorf("of many they read %q", got)
	}
	team.Says = strings.Repeat("See what is there ", 7)
	long := byWhom("Lost", []effect{person("Mo", team), person("Vi", team)}, loses)
	if all := strings.Join(long, " "); !strings.Contains(all, "2 people") || strings.Contains(all, `"Mo"`) {
		t.Errorf("without room for a name they read %q", long)
	}
}

// Whoever gains is named too. Without room the lines say how many they are, and that they do.
func TestWhoGainsByARoleIsNamed(t *testing.T) {
	withSales(t)
	see := permissionSaid{Permission: "people/see", App: "people", Says: "See who is on the team"}
	open := permissionSaid{Permission: "desk/open", App: "desk", Says: "Open the desk"}
	people := []effect{{Name: "Mo", Gains: []permissionSaid{see, open}, Loses: []permissionSaid{see}}, {Name: "Vi", Gains: []permissionSaid{see}}}
	got := strings.Join(whoChanges(people, 3), "\n")
	if !strings.Contains(got, `Gained: See who is on the team (People). Who: "Mo", "Vi".`) || !strings.Contains(got, `Lost: See who is on the team (People). Who: "Mo".`) || strings.Contains(got, "no room") {
		t.Errorf("they read:\n%s", got)
	}
	got = strings.Join(whoChanges(people, 2), "\n")
	if !strings.Contains(got, "no room for all the names") || !strings.Contains(got, "2 people") || strings.Contains(got, `"`) {
		t.Errorf("without room they read:\n%s", got)
	}
}

// What the Engine refuses has no words, so nobody approves it for nothing, and an agent provider
// is told in this app's own.
func TestAChangeOfTheTeamThatIsRefusedHasNoWords(t *testing.T) {
	withSales(t)
	for name, c := range map[string]struct {
		role   auth.Role
		method string
		args   map[string]any
		as     string
	}{
		"money by a Manager":                   {auth.RoleAdmin, "teamPersonPermissionsSet", map[string]any{"id": "tim", "permissions": []any{"commerce/sales"}, "revision": "r"}, "people_money_owner_alone"},
		"for oneself":                          {auth.RoleAdmin, "teamPersonPermissionsSet", map[string]any{"id": me, "permissions": []any{}, "revision": "r"}, "people_own_access"},
		"the last role":                        {auth.RoleOwner, "teamPersonRolesSet", map[string]any{"id": "vi", "roles": []any{}, "revision": "r"}, "people_role_needed"},
		"the Owner":                            {auth.RoleAdmin, "teamRemove", map[string]any{"id": "olive", "revision": "r"}, "people_change_refused"},
		"a Manager":                            {auth.RoleOwner, "teamRemove", map[string]any{"id": "ada", "revision": "r"}, "people_manager_not_here"},
		"another Manager":                      {auth.RoleAdmin, "teamRemove", map[string]any{"id": "ada", "revision": "r"}, "people_owner_alone"},
		"oneself":                              {auth.RoleAdmin, "teamRemove", map[string]any{"id": me, "revision": "r"}, "people_own_access"},
		"keeping by a Manager":                 {auth.RoleAdmin, "teamKeep", map[string]any{"people": []any{"vi"}}, "people_owner_alone"},
		"whom the Owner removed, by a Manager": {auth.RoleAdmin, "teamBringBack", map[string]any{"id": "gia", "roles": []any{"guides"}, "revision": "r"}, "people_owner_alone"},
		"nobody who went":                      {auth.RoleOwner, "teamBringBack", map[string]any{"id": "mo", "roles": []any{"guides"}, "revision": "r"}, "people_look_again"},
		"with another input":                   {auth.RoleOwner, "teamRemove", map[string]any{"id": "vi", "revision": "r", "keep": []any{}}, "invalid"},
	} {
		s := inCompany(c.role)
		p, _ := aTeam(t, s, &approvals{}, whoWent()...)
		if err := answer(t, s.assistant(), p, c.method+says, c.args, new(any)); refusedAs(err) != c.as {
			t.Errorf("%s: %v, want %q", name, err, c.as)
		}
	}
}

// The last one who went comes first, and whoever has no day last.
func TestWhoWentLastIsFirst(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if later, earlier, none := lastFirst(at.Add(time.Second).Format(time.RFC3339)), lastFirst(at.Format(time.RFC3339)), lastFirst(""); later >= earlier || earlier >= none {
		t.Errorf("the order is %q, %q, %q", later, earlier, none)
	}
}

// A setting with an address of theirs is named as people know it.
func TestASettingIsNamed(t *testing.T) {
	for want, is := range map[string][2]string{
		"the organization's own": {"v1:accounts:account", "self"}, "how people sign in": {"v1:identity:clusterSettings", "self"},
		`"REPORTS_TO"`: {"v1:platform:globalVariable", "REPORTS_TO"}, `"News" (People)`: {"people", "News"},
	} {
		if got := settingCalled(is[0], is[1]); got != want {
			t.Errorf("%v is called %s, want %s", is, got, want)
		}
	}
}

// Whoever comes back with a role that connects repositories has them built again, so that is said.
func TestARoleConnectsRepositories(t *testing.T) {
	for permission, want := range map[string]bool{"pipelines/connect": true, "pipelines/see": false} {
		var role memql.TeamRole
		role.Permissions = []string{permission}
		if got := connects([]memql.TeamRole{{}, role}); got != want {
			t.Errorf("%s connects repositories: %t", permission, got)
		}
	}
}
