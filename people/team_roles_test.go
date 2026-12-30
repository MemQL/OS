package people

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/Engine/integrations/rbac" // its plug-in

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// teamRole is a role that was made here, and hasTeamRoles are the roles of somebody.
func teamRole(id, name string, permissions ...string) discoverytest.Row {
	return discoverytest.Row{Kind: "v1:rbac:permissionSet", ID: id, Fields: map[string]any{"name": name, "permissions": permissions, "active": true}}
}

func hasTeamRoles(person string, roles ...string) (rows []discoverytest.Row) {
	for _, role := range roles {
		rows = append(rows, discoverytest.Row{Kind: "v1:rbac:personSet", ID: person + "-" + role, Fields: map[string]any{"userId": person, "setId": role, "active": true}})
	}
	return rows
}

// bringing is an open invitation with these roles.
func bringing(id string, roles ...string) discoverytest.Row {
	row := invited("self", id, "viewer", "viewer")
	row.Fields["roleIds"] = roles
	return row
}

// aTeam is the company of s with two roles made here. Mo has both, and Vi has the first and one
// permission of her own.
func aTeam(t *testing.T, s setting, kept *approvals, more ...discoverytest.Row) (*provider, *[]string) {
	t.Helper()
	rows := slices.Concat([]discoverytest.Row{teamRole("guides", "Guides", "people/see", "settings/automations"), teamRole("hosts", "Hosts", "settings/automations", "gone/away")},
		hasTeamRoles("mo", "guides", "hosts"), hasTeamRoles("vi", "guides"), discoverytest.Ticked("vi", "settings/automations"), more)
	p, asked := companyWith(t, s, kept, rows...)
	discoverytest.Plugin(t, p.engine, "rbac")
	return p, asked
}

type teamAnswer struct {
	Roles []struct {
		ID, Name        string
		Shipped, Edited bool
		Permissions     []allowance
		People          []hasRole
		SameAs          []named
	}
	WithoutRole   []hasRole
	MayChange     bool
	NeedsApproval bool
}

func own(s setting) context.Context { return discoverytest.CallIn(s.role, s.account, nil) }

// The Owner, a Manager and what acts for either read every role, what it gives in the words of the
// apps, and who has it.
func TestTheRolesOfTheTeam(t *testing.T) {
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleAdmin} {
		s := inCompany(role)
		p, _ := aTeam(t, s, &approvals{})
		for who, ctx := range map[string]context.Context{"themselves": own(s), "through an agent provider": s.assistant()} {
			var got teamAnswer
			if err := answer(t, ctx, p, "teamRoles", nil, &got); err != nil {
				t.Fatal(s.name, who, err)
			}
			if !got.MayChange || got.NeedsApproval != (who != "themselves") {
				t.Errorf("%s, %s: may change: %t, with an approval: %t", s.name, who, got.MayChange, got.NeedsApproval)
			}
			names := []string{}
			for _, r := range got.Roles {
				names = append(names, r.Name)
				if r.Name != "Hosts" {
					continue
				}
				if len(r.People) != 1 || r.People[0].ID != "mo" || r.People[0].Name != "Mo" {
					t.Errorf("%s, %s: has Hosts: %+v", s.name, who, r.People)
				}
				at := slices.IndexFunc(r.Permissions, func(a allowance) bool { return a.App == "settings" })
				gone := slices.IndexFunc(r.Permissions, func(a allowance) bool { return a.App == "gone" })
				if at < 0 || gone < 0 || r.Permissions[at].AppName != "Settings" || r.Permissions[at].Says == "" || !r.Permissions[at].Gives || r.Permissions[gone].Gives {
					t.Errorf("%s, %s: Hosts gives %+v", s.name, who, r.Permissions)
				}
			}
			for _, name := range []string{"Developer", "Guides", "Hosts", "Marketing"} {
				if !slices.Contains(names, name) {
					t.Errorf("%s, %s: there is no %s in %q", s.name, who, name, names)
				}
			}
			var person struct {
				ID, Name, Place string
				BroughtInBy     named
				Roles           []named
				Apps            []struct {
					App, AppName string
					Permissions  []struct {
						Permission   string
						From         []string
						Ticked, Held bool
					}
				}
			}
			if err := answer(t, ctx, p, "teamPerson", map[string]any{"id": "vi"}, &person); err != nil {
				t.Fatal(s.name, who, err)
			}
			if person.ID != "vi" || person.Name != "Vi" || person.Place != "member" || person.BroughtInBy != (named{"mo", "Mo"}) || !slices.Equal(person.Roles, []named{{"guides", "Guides"}}) {
				t.Errorf("%s, %s: Vi is %+v", s.name, who, person)
			}
			for _, app := range person.Apps {
				for _, one := range app.Permissions {
					if one.Permission == "settings/automations" && (!one.Held || !one.Ticked || !slices.Equal(one.From, []string{"Guides"}) || app.AppName != "Settings") {
						t.Errorf("%s, %s: Vi has %+v", s.name, who, one)
					}
				}
			}
		}
		list := struct {
			People []struct {
				ID    string
				Roles *[]named
			}
		}{}
		if err := answer(t, s.assistant(), p, "list", nil, &list); err != nil {
			t.Fatal(err)
		}
		for _, m := range list.People {
			want := map[string]int{"mo": 2, "vi": 1}[m.ID]
			if m.Roles == nil || len(*m.Roles) != want {
				t.Errorf("%s: the list has the roles %v for %s", s.name, m.Roles, m.ID)
			}
		}
	}
}

// aside is somebody who has a place and cannot sign in for now, and withSales has the app of the sales
// here for one test.
func aside(id, name, place string) discoverytest.Row {
	row := somebody(id, name, "viewer")
	row.Fields["place"], row.Fields["active"], row.Fields["suspendedAt"] = place, false, "2026-01-01T00:00:00Z"
	return row
}

func withSales(t *testing.T) {
	auth.RegisterPermissions("commerce", auth.Licensed, auth.Permission{ID: "sales", Says: "See the sales", For: auth.ForTeam, Money: auth.IsMoney,
		Opens: []auth.VerbResource{{Verb: auth.VerbExecute, Resource: "app:deployables/sales"}}})
	t.Cleanup(func() { auth.UnregisterPermissions("commerce") })
}

// Whoever is suspended is on no list of who is here, so they have one of their own, Managers too.
func TestWhoIsSuspended(t *testing.T) {
	gone := aside("gia", "Gia", "member")
	gone.Fields["suspendedAt"], gone.Fields["place"] = "", nil
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleAdmin} {
		s := inCompany(role)
		p, _ := aTeam(t, s, &approvals{}, append(hasTeamRoles("sam", "hosts"), aside("max", "", "manager"), placed("self", "acct-self", "max", "admin"), gone)...)
		for who, ctx := range map[string]context.Context{"themselves": own(s), "through an agent provider": s.assistant()} {
			var got struct {
				People []struct {
					ID, Name, Email, Place string
					Roles                  []named
				}
			}
			if err := answer(t, ctx, p, "teamSuspended", nil, &got); err != nil {
				t.Fatal(s.name, who, err)
			}
			if len(got.People) != 2 || got.People[0].ID != "max" || got.People[0].Name != "max@example.test" || got.People[0].Place != "manager" || len(got.People[0].Roles) != 0 ||
				got.People[1].ID != "sam" || got.People[1].Name != "Sam" || got.People[1].Email != "sam@example.test" || got.People[1].Place != "member" || !slices.Equal(got.People[1].Roles, []named{{"hosts", "Hosts"}}) {
				t.Errorf("%s, %s: suspended are %+v", s.name, who, got.People)
			}
			for id, name := range map[string]string{"sam": "Sam", "max": "max@example.test"} {
				var person struct {
					Name, Email string
					Suspended   bool
				}
				err := answer(t, ctx, p, "teamPerson", map[string]any{"id": id}, &person)
				if s.role == auth.RoleAdmin && id == "max" && refusedAs(err) == "not allowed" {
					continue // a Manager sees to no other one
				}
				if err != nil || person.Name != name || person.Email != id+"@example.test" || !person.Suspended {
					t.Errorf("%s, %s: %s is %+v (%v)", s.name, who, id, person, err)
				}
			}
		}
	}
}

// Whoever was removed is among those the Engine answers, 500 at a time. When it cannot give the whole
// of it, the answer is a failure and never the first part. The stand-in for storage knows no next
// page, and gives the first one again.
func TestNobodySuspendedIsLeftOut(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	for removed, whole := range map[int]bool{3: true, 520: false} {
		rows := crowd(removed)
		for _, row := range rows {
			if row.Kind == "v1:identity:user" {
				row.Fields["active"] = false
			}
		}
		p, _ := aTeam(t, s, &approvals{}, rows...)
		got := struct{ People []named }{}
		err := answer(t, own(s), p, "teamSuspended", nil, &got)
		if whole && (err != nil || !slices.Equal(got.People, []named{{"sam", "Sam"}})) || !whole && !strings.HasPrefix(refusedAs(err), "failed: ") {
			t.Errorf("with %d who were removed: %+v (%v)", removed, got.People, err)
		}
	}
}

// Whoever makes a role is told which permissions there are, which of them a role can have, and what
// each needs. Money is in none.
func TestWhatARoleCanHave(t *testing.T) {
	withSales(t)
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleAdmin} {
		s := inCompany(role)
		p, _ := aTeam(t, s, &approvals{})
		var got struct {
			OK, MayChange bool
			Apps          []struct {
				App, AppName string
				Permissions  []struct {
					Permission, Says, Needs string
					ByRole, Money, MayGive  bool
				}
			}
		}
		if err := answer(t, own(s), p, "teamPermissions", nil, &got); err != nil || !got.OK || !got.MayChange {
			t.Fatalf("%s: %+v (%v)", s.name, got, err)
		}
		type is struct{ byRole, money bool }
		found := map[string]is{}
		for _, app := range got.Apps {
			if app.AppName == "" {
				t.Errorf("%s has no name", app.App)
			}
			for _, one := range app.Permissions {
				found[one.Permission] = is{one.ByRole, one.Money}
				if one.Says == "" {
					t.Errorf("%s has no words", one.Permission)
				}
			}
		}
		for permission, want := range map[string]is{"settings/automations": {true, false}, "people/manage": {false, false}, "commerce/sales": {false, true}} {
			if have, there := found[permission]; !there || have != want {
				t.Errorf("%s: %s is %+v (%t), want %+v", s.name, permission, have, there, want)
			}
		}
		if err := answer(t, own(s), p, "teamPermissions", map[string]any{"id": "vi"}, new(any)); refusedAs(err) != "invalid" {
			t.Errorf("%s with an input: %v", s.name, err)
		}
	}
}

// Whoever sees to the team reads beside each person whether they see the sales, and a member
// reads it of themselves alone.
func TestWhoSeesTheSales(t *testing.T) {
	withSales(t)
	sees := func(s setting) map[string]*bool {
		p, _ := aTeam(t, s, &approvals{}, discoverytest.Ticked("vi", "commerce/sales")...)
		var got struct {
			People []struct {
				ID        string
				SeesSales *bool
			}
		}
		if err := answer(t, own(s), p, "list", nil, &got); err != nil {
			t.Fatal(s.name, err)
		}
		out := map[string]*bool{}
		for _, m := range got.People {
			out[m.ID] = m.SeesSales
		}
		return out
	}
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleAdmin} {
		s := inCompany(role)
		for id, is := range sees(s) {
			if want := id == "vi" || id == me && role == auth.RoleOwner || id == "olive"; is == nil || *is != want {
				t.Errorf("%s: whether %s sees the sales is %v, want %t", s.name, id, is, want)
			}
		}
	}
	for id, is := range sees(inCompany(auth.RoleMember)) {
		if (is != nil) != (id == me) {
			t.Errorf("a member is told whether %s sees the sales", id)
		}
	}
	discoverytest.RolesDecide(t)
	for id, is := range sees(inCompany(auth.RoleOwner)) {
		if is != nil {
			t.Errorf("where roles decide the list says whether %s sees the sales", id)
		}
	}
}

// Nobody else reads or changes a role here, and a change is made by a person in their own session.
func TestWhoSeesToTheTeam(t *testing.T) {
	calls := map[string]map[string]any{
		"teamRoles": nil, "teamPermissions": nil, "teamSuspended": nil, "teamPerson": {"id": "vi"},
		"teamRoleCheck": {"change": "delete", "id": "hosts"}, "teamRoleSave": {"name": "New", "permissions": []any{"people/see"}},
		"teamRoleReset": {"id": "shipped-marketing", "revision": "r"}, "teamRoleDelete": {"id": "hosts", "revision": "r"},
		"teamPersonRolesCheck": {"id": "vi", "roles": []any{"hosts"}}, "teamPersonRolesSet": {"id": "vi", "roles": []any{"hosts"}, "revision": "r"},
		"teamPersonPermissionsCheck": {"id": "vi", "permissions": []any{}}, "teamPersonPermissionsSet": {"id": "vi", "permissions": []any{}, "revision": "r"},
		"teamInvite": {"email": "ana@example.test", "roles": "hosts"}, "teamInviteSays": {"email": "ana@example.test", "roles": "hosts"},
		"teamRemoved": nil, "teamLog": nil, "teamRemoveCheck": {"id": "vi"}, "teamRemove": {"id": "vi", "revision": "r"}, "teamKeep": {"people": []any{"vi"}},
		"teamBringBack": {"id": "gia", "roles": []any{"hosts"}, "revision": "r"}, "teamErasingGoOn": {"since": "2026-01-01T00:00:00Z"},
	}
	for method := range teamWords {
		calls[method+says] = calls[method]
	}
	if want := len(teamReads) + len(teamAsks) + len(teamWords) + 2; len(calls) != want {
		t.Errorf("%d calls are asked, and there are %d", len(calls), want)
	}
	member, manager := inCompany(auth.RoleMember), inCompany(auth.RoleAdmin)
	badge := discoverytest.CallIn(auth.RoleAdmin, "self", map[string]any{"class": "badge"})
	for method, args := range calls {
		p, asked := aTeam(t, member, &approvals{})
		for who, ctx := range map[string]context.Context{"a member": own(member), "their agent provider": member.assistant()} {
			if err := answer(t, ctx, p, method, args, new(any)); refusedAs(err) != "not allowed" {
				t.Errorf("%s to %s: %v", method, who, err)
			}
		}
		p, asked = aTeam(t, manager, &approvals{})
		if err := answer(t, badge, p, method, args, new(any)); refusedAs(err) != "not allowed" {
			t.Errorf("%s to a badge: %v", method, err)
		}
		of, asks := teamAsks[method]
		if !asks {
			continue
		}
		if err := answer(t, own(manager), p, method, map[string]any{"other": "x"}, new(any)); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s with another input: %v", method, err)
		}
		if strings.HasSuffix(method, "Check") {
			continue // which an agent provider asks too
		}
		*asked = nil
		ctx := discoverytest.AssistantIn(manager.role, manager.account)
		if err := answer(t, ctx, p, method, args, new(any)); refusedAs(err) != "not allowed" {
			t.Errorf("%s to a Manager's agent provider, and nobody approved it: %v", method, err)
		}
		for _, statement := range *asked {
			if strings.Contains(statement, "builtin "+of.run) {
				t.Errorf("%s asked the Engine %s though nobody approved it", method, statement)
			}
		}
	}
	// Erasing goes on for good, so the Owner says it in their own session, approval or not.
	owner := inCompany(auth.RoleOwner)
	p, _ := aTeam(t, owner, &approvals{})
	if err := answer(t, owner.assistant(), p, "teamErasingGoOn", calls["teamErasingGoOn"], new(any)); refusedAs(err) != "not allowed" {
		t.Errorf("erasing goes on through an agent provider: %v", err)
	}
}

// A check answers what the Engine says of a change, and a refusal keeps its code and its words.
func TestAChangeOfARoleIsShownFirst(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	p, _ := aTeam(t, s, &approvals{})
	ask := func(method string, args map[string]any) (got struct {
		OK                      bool
		Code, Message, Revision string
		RolesRevision           string
		Gains, Loses            []allowance
		SameAs                  []named
		People                  []struct {
			ID, Name     string
			Gains, Loses []allowance
		}
	}) {
		t.Helper()
		if err := answer(t, own(s), p, method, args, &got); err != nil {
			t.Fatal(method, err)
		}
		return got
	}
	got := ask("teamRoleCheck", map[string]any{"change": "save", "id": "guides", "name": "Guides", "permissions": []any{"people/see", "people/manage"}})
	if got.OK || got.Code != "permission_not_given" || got.Message == "" {
		t.Errorf("a role to manage people: %+v", got)
	}
	got = ask("teamRoleCheck", map[string]any{"change": "save", "id": "hosts", "name": "Hosts", "permissions": []any{}, "drop": []any{"gone/away"}})
	if got.OK || got.Code != "role_empty" || got.Message == "" {
		t.Errorf("a role without permissions: %+v", got)
	}
	// A permission that somebody gets beside their roles is looked at first too, and saved as it was then.
	alone := ask("teamPersonPermissionsCheck", map[string]any{"id": "mo", "permissions": []any{"settings/automations"}})
	if !alone.OK || alone.RolesRevision == "" || len(alone.Gains) != 0 || len(alone.Loses) != 0 {
		t.Errorf("what Mo has by a role is ticked too: %+v", alone)
	}
	if alone = ask("teamPersonPermissionsCheck", map[string]any{"id": "vi", "permissions": []any{}}); !alone.OK || len(alone.Loses) != 0 {
		t.Errorf("what Vi has by a role is ticked no more: %+v", alone)
	}
	if alone = ask("teamPersonPermissionsCheck", map[string]any{"id": "tim", "permissions": []any{"settings/automations"}}); !alone.OK || len(alone.Gains) != 1 || alone.Gains[0].AppName != "Settings" || alone.Gains[0].Says == "" {
		t.Errorf("what Tim gains: %+v", alone)
	}
	for _, args := range []map[string]any{{"id": "tim", "permissions": []any{"settings/automations"}, "revision": "before"}, {"id": "tim", "permissions": []any{"settings/automations"}, "revision": ""}} {
		if late := ask("teamPersonPermissionsSet", args); late.OK || late.Code != "roles_look_again" {
			t.Errorf("a save after a look from before (%q): %+v", args["revision"], late)
		}
	}
	got = ask("teamPersonRolesCheck", map[string]any{"id": "vi", "roles": []any{}})
	if got.OK || got.Code != "roles_last" {
		t.Errorf("nobody loses their last role: %+v", got)
	}
}

// Where roles decide none of these calls answers, and the catalogue and the lists have nothing of them.
func TestTheTeamsRolesAreOnlyWherePlacesDecide(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	discoverytest.RolesDecide(t)
	p, _ := aTeam(t, s, &approvals{}, bringing("vic"))
	for _, method := range []string{"teamRoles", "teamPermissions", "teamSuspended", "teamLog", "teamRoleCheck", "teamInvite"} {
		args := map[string]map[string]any{"teamRoleCheck": {"change": "save", "name": "New"}, "teamInvite": {"email": "ana@example.test", "roles": "hosts"}}[method]
		if err := answer(t, own(s), p, method, args, new(any)); !errors.Is(err, memql.ErrNoPermissionsHere) {
			t.Errorf("%s: %v", method, err)
		}
	}
	for _, method := range []string{"list", "invitations"} {
		nodes, err := p.run(own(s), method, nil)
		if err != nil || strings.Contains(string(nodes[0].Payload), `"roles"`) || strings.Contains(string(nodes[0].Payload), `"lapsed"`) {
			t.Errorf("%s: %v, %s", method, err, nodes[0].Payload)
		}
	}
	for _, m := range discovery.Marks() {
		if strings.HasPrefix(m.Operation, "team") {
			t.Errorf("%s is offered", m.Operation)
		}
	}
}

// Somebody is invited with roles. Who approves it reads the address and all that each role gives.
func TestSomebodyIsInvitedWithRoles(t *testing.T) {
	s := inCompany(auth.RoleAdmin)
	kept := &approvals{}
	p, _ := aTeam(t, s, kept, bringing("old"), bringing("new", "guides"), bringing("twice"), func() discoverytest.Row {
		row := bringing("again", "hosts")
		row.Fields["inviteeEmail"] = "twice@example.test"
		return row
	}())
	said := func(email, roles string) (got words, err error) {
		err = answer(t, s.assistant(), p, "teamInviteSays", map[string]any{"email": email, "roles": roles}, &got)
		return got, err
	}
	got, err := said("Ana@example.test", "guides, hosts")
	if err != nil {
		t.Fatal(err)
	}
	read := strings.Join(got.Details, "\n")
	if !strings.Contains(got.Says, "ana@example.test") || !strings.Contains(got.Says, "these 2 roles") {
		t.Errorf("says %q", got.Says)
	}
	for _, needs := range []string{"Role “Guides”:", "Role “Hosts”:", followsRoles} {
		if !strings.Contains(read, needs) {
			t.Errorf("the details have no %q: %s", needs, read)
		}
	}
	for _, c := range []struct{ email, roles, code string }{
		{"ana@example.test", " , ", "people_roles_missing"}, {"ana@example.test", "nothing", "people_role_unknown"},
		{"mo@example.test", "guides", "people_address_in_company"}, {"new@example.test", "guides", "people_address_invited"},
		{"old@example.test", "guides", ""}, {"ana", "guides", "people_address_malformed"},
	} {
		if _, err := said(c.email, c.roles); refusedAs(err) != c.code {
			t.Errorf("%s with %q: %v, want %q", c.email, c.roles, err, c.code)
		}
	}
	var list struct {
		Invitations []struct {
			ID     string
			Roles  []named
			Lapsed bool
			May    []string
		}
	}
	if err := answer(t, s.assistant(), p, "invitations", nil, &list); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, i := range list.Invitations {
		seen[i.ID] = true
		if lapsed := i.ID == "old"; i.Lapsed != lapsed || slices.Contains(i.May, "invite") != lapsed || !slices.Contains(i.May, "callOff") || lapsed != (len(i.Roles) == 0) {
			t.Errorf("the invitation %+v", i)
		}
	}
	if !seen["old"] || !seen["new"] || !seen["again"] || seen["twice"] {
		t.Errorf("listed are %v", seen)
	}
}
