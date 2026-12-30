package deploycmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// fakePeople answers as an instance does for one signed-in person: the primary
// organization's roster, its changes, the instance's list of people and the
// grants. It holds the rules the engine holds about revisions and groups, so a
// command that forgets one is refused here too.
type fakePeople struct {
	me       string
	actor    string              // my role in the organization, "" for none
	runs     bool                // I run the instance: I may add people, grant and give links
	places   bool                // it goes by places, so nobody changes a title, a group or a grant
	how      string              // the code by which it refuses to say what I may do
	team     map[string][]string // the roles of the team that somebody has, by their ids
	ends     []any               // the money that ends for good with other roles
	revision int
	users    []rosterPerson // everybody with a sign-in; Role is their role here
	off      []string       // whose sign-in is switched off: no roster lists them
	broken   string         // a call that fails
	groups   []rosterGroup
	grants   map[string][]string
	changes  []string
}

func (f *fakePeople) user(id string) *rosterPerson {
	for i := range f.users {
		if f.users[i].ID == id {
			return &f.users[i]
		}
	}
	return nil
}

func (f *fakePeople) roster() []map[string]any {
	people, others := []rosterPerson{}, []rosterPerson{}
	for _, u := range f.users {
		if slices.Contains(f.off, u.ID) {
			continue
		}
		if u.Role != "" {
			people = append(people, u)
		} else {
			others = append(others, u)
		}
	}
	return []map[string]any{{"accountId": "self", "accountName": "Example Organization", "actorRole": f.actor, "ownerUserId": "boss",
		"canManageMembers": !f.places && (f.actor == "owner" || f.actor == "admin"), "seesPeople": f.actor == "owner" || f.actor == "admin",
		"revision": fmt.Sprint(f.revision), "people": people, "candidates": others, "groups": f.groups, "invitations": []any{}}}
}

// teamRoles are the roles that there are where places decide.
func (f *fakePeople) teamRoles() []map[string]any {
	role := func(id, name string, gives ...any) map[string]any {
		return map[string]any{"roleId": id, "name": name, "permissions": gives}
	}
	return []map[string]any{
		role("shipped-marketing", "Marketing", map[string]any{"permission": "campaigns/see", "says": "See campaigns", "gives": true}, map[string]any{"permission": "gone/away", "says": "", "gives": false}),
		role("shipped-developer", "Developer", map[string]any{"permission": "pipelines/connect", "says": "Connect a repository", "gives": true}),
		role("s1", "Sales, north", map[string]any{"permission": "campaigns/see", "says": "See campaigns", "gives": true}),
	}
}

var errRefused = errors.New("the instance refused or could not complete the operation; reference ERR-1")

func (f *fakePeople) call(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
	ids, _ := args["userIds"].([]string)
	if op == f.broken || f.places && (op == "builtin accountAccessUpdate" || op == "builtin grantSet" || op == "builtin grantRevoke") {
		return nil, errRefused
	}
	switch op {
	case "query currentUser":
		return []map[string]any{{"id": f.me}}, nil
	case "builtin accountAccess":
		if f.actor == "" || bareOf(args["accountId"].(string)) != "self" {
			return nil, errRefused
		}
		return f.roster(), nil
	case "builtin myPermissions":
		if f.how != "" {
			return nil, Refused{Code: f.how, Err: errRefused}
		}
		if !f.places {
			return nil, errRefused
		}
		return []map[string]any{{"place": place(f.actor)}}, nil
	case "query searchUsers":
		if !f.runs {
			return nil, errRefused
		}
		var found []map[string]any
		search, _ := args["search"].(string)
		members, named := args["memberIds"].([]string)
		for _, u := range f.users {
			if named && slices.Contains(members, "v1:identity:user:"+u.ID) || !named && strings.Contains(u.Email, strings.ToLower(search)) {
				found = append(found, map[string]any{"id": "v1:identity:user:" + u.ID, "displayName": u.Name, "primaryEmail": u.Email, "active": !slices.Contains(f.off, u.ID)})
			}
		}
		return found, nil
	case "query clientAccountById":
		if !f.runs || args["accountId"] != "v1:accounts:account:self" {
			return nil, errRefused
		}
		return []map[string]any{{"id": args["accountId"], "ownerUserId": "v1:identity:user:boss"}}, nil
	case "builtin rolesList":
		roles := []any{}
		for _, role := range f.teamRoles() {
			people := []any{}
			for _, u := range f.users {
				if slices.Contains(f.team[u.ID], role["roleId"].(string)) {
					people = append(people, map[string]any{"userId": u.ID, "name": u.Name})
				}
			}
			role["people"] = people
			roles = append(roles, role)
		}
		return []map[string]any{{"ok": true, "roles": roles, "withoutRole": []any{map[string]any{"userId": "dev", "name": "Dev"}}}}, nil
	case "builtin personRolesCheck", "builtin personRolesSet":
		who, roles := args["userId"].(string), args["roleIds"].([]string)
		if who == f.me {
			return []map[string]any{{"ok": false, "code": "roles_own", "message": "Nobody changes their own roles."}}, nil
		}
		if op == "builtin personRolesSet" {
			if args["revision"] != fmt.Sprint("r", f.revision) {
				return []map[string]any{{"ok": false, "code": "roles_look_again", "message": "Look again."}}, nil
			}
			f.revision++
			f.team[who] = roles
			f.changes = append(f.changes, fmt.Sprintf("roles of %s: %v", who, roles))
		}
		named := []any{}
		for _, role := range f.teamRoles() {
			if slices.Contains(roles, role["roleId"].(string)) {
				named = append(named, map[string]any{"roleId": role["roleId"], "name": role["name"]})
			}
		}
		return []map[string]any{{"ok": true, "roles": named, "rolesRevision": fmt.Sprint("r", f.revision), "gains": []any{map[string]any{"permission": "campaigns/see", "says": "See campaigns"}}, "loses": []any{}, "ends": f.ends}}, nil
	case "builtin personRemoveCheck", "builtin personRemove":
		if op == "builtin personRemove" {
			if args["revision"] != fmt.Sprint("r", f.revision) {
				return []map[string]any{{"ok": false, "code": "roles_look_again", "message": "Look again."}}, nil
			}
			f.changes = append(f.changes, fmt.Sprint("removed ", args["userId"]))
		}
		return []map[string]any{{"ok": true, "revision": fmt.Sprint("r", f.revision), "roles": []any{map[string]any{"roleId": "s1", "name": "Sales, north"}}, "permissions": []any{map[string]any{"permission": "commerce/sales", "says": "See the sales"}},
			"goesOn": []any{map[string]any{"app": "campaigns", "name": "Welcome", "says": "These automations go on sending, as the organization."}}, "daysToBringBack": float64(30),
			"namedIn":  []any{map[string]any{"kind": "campaigns", "id": "News"}, map[string]any{"kind": "v1:accounts:account", "id": "self"}, map[string]any{"kind": "v1:platform:globalVariable", "id": "REPORTS_TO"}},
			"sessions": float64(2), "connections": float64(1), "invitations": float64(3)}}, nil
	case "builtin peopleRemoved":
		return []map[string]any{{"ok": true, "people": []any{map[string]any{"userId": "gia", "name": "Gia", "address": "gia@example.test", "removedAt": "2026-01-02T03:04:05Z", "erasedAt": "2026-02-01T03:04:05Z", "revision": "g1"}},
			"leaving": []any{map[string]any{"userId": "ana", "name": "Ana", "leavesAt": "2026-01-09T03:04:05Z"}}}}, nil
	case "builtin personBringBack":
		if args["revision"] != "g1" {
			return []map[string]any{{"ok": false, "code": "return_look_again", "message": "Look again."}}, nil
		}
		f.changes = append(f.changes, fmt.Sprintf("back %s: %v", args["userId"], args["roleIds"]))
		return []map[string]any{{"ok": true, "userId": args["userId"], "roles": []any{map[string]any{"roleId": "s1", "name": "Sales, north"}}}}, nil
	case "mutation createUser":
		roles, _ := args["roleIds"].([]string)
		if !f.runs || f.places != (len(roles) > 0) {
			return nil, errRefused
		}
		if f.places {
			f.team[args["userId"].(string)] = roles
			f.changes = append(f.changes, fmt.Sprintf("has %v", roles))
		}
		f.users = append(f.users, rosterPerson{ID: args["userId"].(string), Name: args["displayName"].(string), Email: args["primaryEmail"].(string)})
		f.changes = append(f.changes, fmt.Sprintf("createUser %v as %v", args["primaryEmail"], args["role"]))
		return []map[string]any{{"id": args["userId"]}}, nil
	case "identity issueEnrolmentLink":
		if !f.runs || f.user(args["userId"].(string)) == nil {
			return nil, errRefused
		}
		f.changes = append(f.changes, fmt.Sprintf("link %v for %v", f.user(args["userId"].(string)).Email, args["ttlSeconds"]))
		return []map[string]any{{"link": "https://os.example.test/identity/enroll#code=c"}}, nil
	case "builtin grantSet":
		if !f.runs {
			return []map[string]any{{"ok": false, "code": "grant_caller_not_permitted", "message": "you may not"}}, nil
		}
		if args["effect"] != "allow" {
			return nil, errors.New("a grant that allows nothing")
		}
		id := args["subjectId"].(string)
		if (args["subjectKind"] == "user") != (f.user(id) != nil) {
			return nil, errors.New("a grant to the wrong kind of subject")
		}
		f.grants[id] = append(f.grants[id], fmt.Sprintf("%v %v", args["verb"], args["resourceType"]))
		return []map[string]any{{"ok": true, "code": "", "message": ""}}, nil
	case "query grantsForSubject":
		if !f.runs || (args["subjectKind"] == "user") != (f.user(args["subjectId"].(string)) != nil) {
			return nil, errRefused
		}
		var held []map[string]any
		for i, pair := range f.grants[args["subjectId"].(string)] {
			verb, resource, _ := strings.Cut(pair, " ")
			held = append(held, map[string]any{"id": fmt.Sprintf("v1:rbac:grant:%d", i), "verb": verb, "resourceType": resource, "effect": "allow"})
		}
		return held, nil
	case "builtin effectiveCapabilitiesForActor":
		entries := []any{map[string]any{"verb": "read", "resource": "app:people", "effect": "allow"}}
		if f.runs {
			entries = append(entries, map[string]any{"verb": "update", "resource": "principal", "effect": "allow"})
		}
		return []map[string]any{{"entries": entries}}, nil
	case "builtin grantRevoke":
		f.changes = append(f.changes, "revoke "+args["grantId"].(string))
		return []map[string]any{{"ok": true}}, nil
	case "builtin accountAccessUpdate":
		if f.actor == "" || args["revision"] != fmt.Sprint(f.revision) {
			return nil, errRefused
		}
		f.revision++
		remove := args["remove"] == true
		if args["operation"] == "members" {
			// Somebody suspended is only taken out, and by whoever stands above them.
			u, next := f.user(ids[0]), auth.AccountRole("")
			if !remove {
				next = auth.AccountRole(args["role"].(string))
			}
			if slices.Contains(f.off, u.ID) && !remove || !auth.MayManageAccountMember(auth.AccountRole(f.actor), auth.AccountRole(u.Role), next) {
				return nil, errRefused
			}
		}
		switch args["operation"] {
		case "createGroup":
			f.groups = append(f.groups, rosterGroup{ID: fmt.Sprintf("g%d", len(f.groups)+1), Name: args["name"].(string), Kind: "custom"})
			f.changes = append(f.changes, "createGroup "+args["name"].(string))
		case "groupMembers":
			for i := range f.groups {
				if g := &f.groups[i]; g.ID == args["groupId"] {
					if g.UserIDs = slices.DeleteFunc(g.UserIDs, func(id string) bool { return id == ids[0] }); !remove {
						g.UserIDs = append(g.UserIDs, ids[0])
					}
					f.changes = append(f.changes, fmt.Sprintf("%s: %s remove=%v", g.Name, ids[0], remove))
				}
			}
		case "members":
			role, _ := args["role"].(string)
			f.user(ids[0]).Role = role
			if remove {
				for i := range f.groups {
					f.groups[i].UserIDs = slices.DeleteFunc(f.groups[i].UserIDs, func(id string) bool { return id == ids[0] })
				}
			}
			f.changes = append(f.changes, fmt.Sprintf("members: %s %q remove=%v", ids[0], role, remove))
		}
		return f.roster(), nil
	}
	return nil, errors.New("unexpected " + op)
}

// anOrganization has an owner, two people in it, one outside it and the groups
// of the roles that open one app.
func anOrganization() *fakePeople {
	return &fakePeople{me: "boss", actor: "owner", grants: map[string][]string{}, users: []rosterPerson{
		{ID: "boss", Name: "Boss", Email: "boss@example.test", Role: "owner"},
		{ID: "dev", Name: "Dev", Email: "dev@example.test", Role: "developer"},
		{ID: "ana", Name: "Ana", Email: "ana@example.test", Role: "viewer"},
		{ID: "new", Name: "New", Email: "new@example.test"},
		{ID: "host", Name: "Host", Email: "host@example.test", PrimaryStaff: true},
	}, groups: []rosterGroup{
		{ID: "acct-self", Name: "Email only", Kind: "account", UserIDs: []string{"dev"}},
		{ID: "w", Name: "Wholesale only", Kind: "custom", UserIDs: []string{"ana"}},
		{ID: "r", Name: "Reviews only", Kind: "custom"},
		{ID: "e", Name: "Email only", Kind: "custom"},
		{ID: "x", Name: "Warehouse", Kind: "custom", UserIDs: []string{"ana"}},
	}}
}

func TestPeopleListsWhoIsInAndWhoIsNot(t *testing.T) {
	discoverytest.BothWays(t, testPeopleListsWhoIsInAndWhoIsNot)
}

func testPeopleListsWhoIsInAndWhoIsNot(t *testing.T) {
	out, err := People(context.Background(), anOrganization().call, "")
	want := map[string]any{"accountId": "self", "organization": "Example Organization", "yourRole": "owner", "people": []map[string]any{
		{"id": "boss", "name": "Boss", "email": "boss@example.test", "role": "owner"},
		{"id": "dev", "name": "Dev", "email": "dev@example.test", "role": "developer"},
		{"id": "ana", "name": "Ana", "email": "ana@example.test", "role": "wholesale", "otherGroups": []string{"Warehouse"}},
	}, "outside": []map[string]any{
		{"id": "new", "name": "New", "email": "new@example.test"},
		{"id": "host", "name": "Host", "email": "host@example.test"},
	}}
	if err != nil || !reflect.DeepEqual(out, want) {
		t.Fatalf("got  %v\nwant %v (%v)", out, want, err)
	}
}

// aTeam is the same company where places decide, as this person sees it.
func aTeam(actor string) *fakePeople {
	f := anOrganization()
	f.actor, f.runs, f.places, f.team = actor, true, true, map[string][]string{"ana": {"s1"}}
	if actor == "admin" {
		f.me = "dev"
	}
	return f
}

// Where the team has roles of its own, the commands list and give those, for the Owner and a
// Manager. What goes by the older ones changes nothing and says so.
func TestTheRolesOfTheTeamByCommand(t *testing.T) {
	ctx := t.Context()
	for _, actor := range []string{"owner", "admin"} {
		f := aTeam(actor)
		for name, c := range map[string]struct {
			run  func() (map[string]any, error)
			says error
		}{
			"person-roles by group": {func() (map[string]any, error) { return PersonRoles(ctx, f.call, map[string]string{"email": "e"}, "") }, errNoAppGroups},
			"owner-access on":       {func() (map[string]any, error) { return OwnerAccess(ctx, f.call, "boss@example.test", true) }, errOwnerHasAll},
			"owner-access off":      {func() (map[string]any, error) { return OwnerAccess(ctx, f.call, "ana@example.test", false) }, errOwnerHasAll},
		} {
			if out, err := c.run(); !errors.Is(err, c.says) {
				t.Errorf("%s by the %s answered %v, %v", name, actor, out, err)
			}
		}
		if len(f.changes) != 0 || len(f.grants) != 0 {
			t.Errorf("the %s changed %q and granted %v", actor, f.changes, f.grants)
		}
		out, err := People(ctx, f.call, "")
		dev := map[string]any{"id": "dev", "name": "Dev", "email": "dev@example.test", "place": "member", "roles": []string{}}
		want := map[string]any{"accountId": "self", "organization": "Example Organization", "yourPlace": map[string]string{"owner": "owner", "admin": "manager"}[actor], "people": []map[string]any{
			{"id": "boss", "name": "Boss", "email": "boss@example.test", "place": "owner"}, dev,
			{"id": "ana", "name": "Ana", "email": "ana@example.test", "place": "member", "roles": []string{"Sales, north"}},
		}, "removed": []map[string]any{{"id": "gia", "name": "Gia", "email": "gia@example.test", "removedAt": "2026-01-02T03:04:05Z", "erasedAt": "2026-02-01T03:04:05Z"}},
			"leaving": []map[string]any{{"id": "ana", "name": "Ana", "leavesAt": "2026-01-09T03:04:05Z"}}}
		if err != nil || !reflect.DeepEqual(out, want) {
			t.Errorf("people by the %s:\n%v\nwant\n%v (%v)", actor, out, want, err)
		}
		out, err = PersonRoles(ctx, f.call, nil, "")
		want = map[string]any{"withoutRole": []string{"Dev"}, "roles": []map[string]any{
			{"id": "shipped-marketing", "name": "Marketing", "gives": []string{"See campaigns"}, "people": []string{}},
			{"id": "shipped-developer", "name": "Developer", "gives": []string{"Connect a repository"}, "people": []string{}},
			{"id": "s1", "name": "Sales, north", "gives": []string{"See campaigns"}, "people": []string{"Ana"}},
		}}
		if err != nil || !reflect.DeepEqual(out, want) || len(f.changes) != 0 {
			t.Errorf("person-roles by the %s:\n%v\nwant\n%v (%v)", actor, out, want, err)
		}
		// Whoever lost a passkey gets a link as before.
		if out, err := PersonLink(ctx, f.call, "", "ana@example.test"); err != nil || out["link"] == nil {
			t.Errorf("person-link by the %s: %v, %v", actor, out, err)
		}
		f.changes = nil

		// Roles go by their names or ids, and take the place of the ones before.
		for role, ids := range map[string]string{"marketing": "[shipped-marketing]", " Sales, north": "[s1]", "s1, Marketing,marketing": "[s1 shipped-marketing]"} {
			f := aTeam(actor)
			out, err := PersonRole(ctx, f.call, "", "ana@example.test", role, false)
			if err != nil || !slices.Equal(f.changes, []string{"roles of ana: " + ids}) || !reflect.DeepEqual(out["was"], []string{"Sales, north"}) || !reflect.DeepEqual(out["gains"], []string{"See campaigns"}) {
				t.Errorf("person-role %q by the %s: %v (%v) after %q", role, actor, out, err, f.changes)
			}
		}
		for _, no := range []struct{ who, role, says string }{
			{"ana", "wholesale", `there is no role "wholesale". The roles are Marketing, Developer, Sales, north`}, {"ana", "", "there is no role"}, {"nobody@example.test", "marketing", "is not among the people"},
			{f.me, "marketing", "Nobody changes their own roles."},
		} {
			if out, err := PersonRole(ctx, f.call, "", no.who, no.role, false); err == nil || !strings.Contains(err.Error(), no.says) {
				t.Errorf("person-role %q of %s: %v, %v", no.role, no.who, out, err)
			}
		}

		// Somebody new has their roles from the first moment.
		for _, no := range []struct{ email, role, says string }{
			{"eve@example.test", "member", "there is no role"}, {"eve", "marketing", "one email address"}, {"ana@example.test", "marketing", "Ana is here already"},
		} {
			if out, err := PersonInvite(ctx, f.call, "", no.email, "", no.role); err == nil || !strings.Contains(err.Error(), no.says) {
				t.Errorf("person-invite %s as %q: %v, %v", no.email, no.role, out, err)
			}
		}
		if len(f.changes) != 0 {
			t.Errorf("the %s changed %q", actor, f.changes)
		}
		out, err = PersonInvite(ctx, f.call, "", "Eve@example.test", "Eve", "Marketing")
		if err != nil || out["added"] != true || out["link"] == nil || !reflect.DeepEqual(out["roles"], []string{"Marketing"}) ||
			!slices.Equal(f.changes, []string{"has [shipped-marketing]", "createUser eve@example.test as viewer", "link eve@example.test for 86400"}) {
			t.Errorf("person-invite by the %s: %v (%v) after %q", actor, out, err, f.changes)
		}
	}
	// A member manages nobody, there as elsewhere, and is told who does, whatever they typed.
	for _, actor := range []string{"member", ""} {
		f := aTeam(actor)
		f.me, f.runs = "ana", false
		for _, role := range []string{"member", "marketing"} {
			_, gives := PersonRole(ctx, f.call, "", "dev", role, false)
			_, invites := PersonInvite(ctx, f.call, "", "eve@example.test", "", role)
			_, lists := People(ctx, f.call, "")
			_, removes := PersonRemove(ctx, f.call, "", "dev", "", false)
			for what, err := range map[string]error{"gives": gives, "invites with": invites, "lists beside": lists, "removes beside": removes} {
				if !errors.Is(err, errNotTheirTeam) || strings.Contains(err.Error(), "Admin") || strings.Contains(err.Error(), "Instance Owner") {
					t.Errorf("a member %s %q: %v", what, role, err)
				}
			}
		}
		if len(f.changes) != 0 {
			t.Errorf("a member changed %q", f.changes)
		}
	}
}

// The team is that of the main organization, so there are no roles of it in another one.
func TestTheTeamIsOfTheMainOrganizationAlone(t *testing.T) {
	for _, actor := range []string{"owner", "admin", "member"} {
		for account, says := range map[string]error{"client-1": errOneTeam, "self": nil, "v1:accounts:account:self": nil} {
			f := aTeam(actor)
			_, gives := PersonRole(t.Context(), f.call, account, "ana", "marketing", false)
			_, invites := PersonInvite(t.Context(), f.call, account, "eve@example.test", "", "marketing")
			for what, err := range map[string]error{"person-role": gives, "person-invite": invites} {
				if want := says; actor == "member" && want == nil {
					if !errors.Is(err, errNotTheirTeam) {
						t.Errorf("%s in %s by a member: %v", what, account, err)
					}
				} else if !errors.Is(err, want) {
					t.Errorf("%s in %s by the %s: %v, want %v", what, account, actor, err, want)
				}
			}
			if says != nil && len(f.changes) != 0 {
				t.Errorf("in %s the %s changed %q", account, actor, f.changes)
			}
		}
	}
}

// A member is taken off the team and brought back with roles, and a look changes nothing. Whoever
// would take a Manager off it reads where the Owner does that.
func TestSomebodyIsTakenOffTheTeamAndBack(t *testing.T) {
	ctx := t.Context()
	for _, actor := range []string{"owner", "admin"} {
		f := aTeam(actor)
		look, err := PersonRemove(ctx, f.call, "", "Ana@example.test", "", true)
		if err != nil || look["removed"] != false || len(f.changes) != 0 {
			t.Fatalf("a look by the %s: %v (%v) after %q", actor, look, err, f.changes)
		}
		if !reflect.DeepEqual(look["was"], []string{"Sales, north"}) || !reflect.DeepEqual(look["loses"], []string{"See the sales"}) ||
			!reflect.DeepEqual(look["goesOn"], []string{"Welcome: These automations go on sending, as the organization."}) || look["daysToBringBack"] != float64(30) ||
			!reflect.DeepEqual(look["namedIn"], []string{"News (campaigns)", "the organization's own address", "REPORTS_TO"}) || look["signIns"] != float64(2) || look["connections"] != float64(1) || look["invitations"] != float64(3) {
			t.Errorf("a look says %v", look)
		}
		revision, _ := look["revision"].(string)
		if _, err := PersonRemove(ctx, f.call, "", "ana", "", false); !errors.Is(err, errLookFirst) || len(f.changes) != 0 {
			t.Errorf("without a look: %v after %q", err, f.changes)
		}
		if _, err := PersonRemove(ctx, f.call, "", "ana", revision+"-of-before", false); err == nil || len(f.changes) != 0 {
			t.Errorf("after an old look: %v after %q", err, f.changes)
		}
		if done, err := PersonRemove(ctx, f.call, "", "ana", revision, false); err != nil || !reflect.DeepEqual(done["namedIn"], look["namedIn"]) || done["signIns"] != float64(2) || done["removed"] != true || !slices.Equal(f.changes, []string{"removed ana"}) {
			t.Errorf("by the %s: %v (%v) after %q", actor, done, err, f.changes)
		}
		f = aTeam(actor)
		back, err := PersonReturn(ctx, f.call, "Gia@example.test", "Sales, north")
		if err != nil || back["returned"] != true || !reflect.DeepEqual(back["roles"], []string{"Sales, north"}) || back["note"] != nil || !slices.Equal(f.changes, []string{"back gia: [s1]"}) {
			t.Errorf("back by the %s: %v (%v) after %q", actor, back, err, f.changes)
		}
		if back, err := PersonReturn(ctx, aTeam(actor).call, "gia", "Developer"); err != nil || !strings.Contains(fmt.Sprint(back["note"]), "builds") {
			t.Errorf("back with a role that connects repositories: %v (%v)", back, err)
		}
		f = aTeam(actor)
		_, nobody := PersonReturn(ctx, f.call, "ana", "Marketing")
		_, noRole := PersonReturn(ctx, f.call, "gia", "Boss")
		_, unknown := PersonRemove(ctx, f.call, "", "eve@example.test", "", false)
		_, elsewhere := PersonRemove(ctx, f.call, "client-1", "ana", "", false)
		if nobody == nil || noRole == nil || unknown == nil || !errors.Is(elsewhere, errOneTeam) || len(f.changes) != 0 {
			t.Errorf("refused: %v, %v, %v, %v after %q", nobody, noRole, unknown, elsewhere, f.changes)
		}
	}
	f := aTeam("owner")
	f.user("dev").Role = "admin"
	if _, err := PersonRemove(ctx, f.call, "", "dev", "", false); !errors.Is(err, errManagerByPasskey) || !strings.Contains(err.Error(), "/identity/manager") || len(f.changes) != 0 {
		t.Errorf("a Manager: %v after %q", err, f.changes)
	}
	f = anOrganization()
	_, looks := PersonRemove(ctx, f.call, "", "ana", "", true)
	if _, err := PersonRemove(ctx, f.call, "", "ana", "r1", false); !errors.Is(err, errNoLook) {
		t.Errorf("a revision where roles decide: %v", err)
	}
	if _, back := PersonReturn(ctx, f.call, "ana", "viewer"); !errors.Is(back, errNobodyReturns) || !errors.Is(looks, errNoLook) || len(f.changes) != 0 {
		t.Errorf("where roles decide: %v, %v after %q", back, looks, f.changes)
	}
}

// Money that was given to somebody alone ends for good with what it needs. That is named first, and
// done only when whoever runs it says so.
func TestMoneyDoesNotEndUnasked(t *testing.T) {
	f := aTeam("owner")
	out, err := PersonRole(t.Context(), f.call, "", "ana", "marketing", false)
	if err != nil || !reflect.DeepEqual(out["ends"], []string{}) {
		t.Errorf("nothing ends: %v (%v)", out, err)
	}
	f = aTeam("owner")
	f.ends = []any{map[string]any{"permission": "commerce/sales", "says": "See the sales"}}
	if out, err := PersonRole(t.Context(), f.call, "", "ana", "marketing", false); err == nil || !strings.Contains(err.Error(), "See the sales") || !strings.Contains(err.Error(), "--let-money-end") || len(f.changes) != 0 {
		t.Errorf("unasked: %v (%v) after %q", out, err, f.changes)
	}
	out, err = PersonRole(t.Context(), f.call, "", "ana", "marketing", true)
	if err != nil || !reflect.DeepEqual(out["ends"], []string{"See the sales"}) || len(f.changes) != 1 {
		t.Errorf("as asked: %v (%v) after %q", out, err, f.changes)
	}
}

func TestPersonRoleReplacesWhatThePersonHad(t *testing.T) {
	discoverytest.BothWays(t, testPersonRoleReplacesWhatThePersonHad)
}

func testPersonRoleReplacesWhatThePersonHad(t *testing.T) {
	for _, tc := range []struct {
		who, role, was string
		changes        []string
	}{
		// What goes is taken away before anything is given.
		{"ana", "reviews", "wholesale", []string{"Wholesale only: ana remove=true", "Reviews only: ana remove=false"}},
		{"Ana@Example.test ", "wholesale, email", "wholesale", []string{"Email only: ana remove=false"}},
		{"ana", "wholesale", "wholesale", nil},
		{"ana", "viewer", "wholesale", []string{"Wholesale only: ana remove=true"}},
		{"ana", "admin", "wholesale", []string{"Wholesale only: ana remove=true", `members: ana "admin" remove=false`}},
		{"dev", "email", "developer", []string{`members: dev "viewer" remove=false`, "Email only: dev remove=false"}},
		{"new@example.test", "member", "", []string{`members: new "member" remove=false`}},
		{"new", "wholesale", "", []string{`members: new "viewer" remove=false`, "Wholesale only: new remove=false"}},
	} {
		f := anOrganization()
		out, err := PersonRole(context.Background(), f.call, "self", tc.who, tc.role, false)
		if err != nil {
			t.Errorf("%s to %s: %v", tc.who, tc.role, err)
			continue
		}
		if !reflect.DeepEqual(f.changes, tc.changes) {
			t.Errorf("%s to %s: did %q, want %q", tc.who, tc.role, f.changes, tc.changes)
		}
		if role := strings.ReplaceAll(tc.role, " ", ""); out["role"] != role || out["was"] != tc.was {
			t.Errorf("%s to %s: reported %v", tc.who, tc.role, out)
		}
		// Ana's other group stays, whatever her role becomes, and the answer says so.
		var stay any
		if strings.HasPrefix(strings.ToLower(tc.who), "ana") {
			stay = []string{"Warehouse"}
		}
		if !reflect.DeepEqual(out["otherGroups"], stay) {
			t.Errorf("%s to %s: other groups %v, want %v", tc.who, tc.role, out["otherGroups"], stay)
		}
		// A role above viewer may be one of the instance too, which lasts a while
		// where the person is signed in.
		if lasts := out["note"] != nil; lasts != (tc.was == "developer") {
			t.Errorf("%s to %s: noted %v", tc.who, tc.role, out["note"])
		}
	}
}

func TestPersonRoleRefusesInPlainWordsAndChangesNothing(t *testing.T) {
	discoverytest.BothWays(t, testPersonRoleRefusesInPlainWordsAndChangesNothing)
}

func testPersonRoleRefusesInPlainWordsAndChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		who, role, says string
		set             func(*fakePeople)
	}{
		"no such role":         {"ana", "boss", "the roles are admin, developer, member and viewer", nil},
		"owner is no role":     {"ana", "owner", "the roles are", nil},
		"two kinds together":   {"ana", "member,email", "the roles are", nil},
		"nobody":               {"nobody@example.test", "viewer", "nobody@example.test is not among the people you see here", nil},
		"the owner":            {"boss", "viewer", "Boss owns the organization", func(f *fakePeople) { f.me, f.actor = "adm", "admin" }},
		"yourself":             {"boss", "viewer", "your own role", nil},
		"somebody at my level": {"dev", "viewer", "you are its admin, so you can manage only people and roles below that", func(f *fakePeople) { f.me, f.actor, f.user("dev").Role = "adm", "admin", "admin" }},
		"a role at my level":   {"ana", "admin", "you are its admin", func(f *fakePeople) { f.me, f.actor = "adm", "admin" }},
		"runs the instance":    {"host", "wholesale", "Host helps run the instance itself", nil},
		"roles not set up":     {"ana", "reviews", "person-roles", func(f *fakePeople) { f.groups = f.groups[:2] }},
		"two groups of a name": {"ana", "reviews", `two groups named "Reviews only"`, func(f *fakePeople) { f.groups = append(f.groups, f.groups[2]) }},
		"only a member":        {"ana", "viewer", "its Owner or an Admin", func(f *fakePeople) { f.me, f.actor = "dev", "member" }},
		"outside":              {"ana", "viewer", "its Owner or an Admin", func(f *fakePeople) { f.me, f.actor = "host", "" }},
	} {
		f := anOrganization()
		if tc.set != nil {
			tc.set(f)
		}
		_, err := PersonRole(context.Background(), f.call, "self", tc.who, tc.role, false)
		if err == nil || !strings.Contains(err.Error(), tc.says) || len(f.changes) != 0 {
			t.Errorf("%s: %v after %q, want %q and no change", name, err, f.changes, tc.says)
		}
	}
	// A client's organization has none of the roles that open one app.
	if _, err := PersonRole(context.Background(), anOrganization().call, "client-1", "ana", "email", false); err == nil || !strings.Contains(err.Error(), "main organization") {
		t.Errorf("a client's organization: %v", err)
	}
}

func TestPersonRemoveTakesEverythingAway(t *testing.T) {
	f := anOrganization()
	out, err := PersonRemove(context.Background(), f.call, "", "ana@example.test", "", false)
	if err != nil || out["was"] != "wholesale" || out["id"] != "ana" || f.user("ana").Role != "" || len(f.groups[1].UserIDs)+len(f.groups[4].UserIDs) != 0 {
		t.Fatalf("%v, %v: left %v", out, err, f.groups)
	}
	for who, says := range map[string]string{"new": "is not in this organization", "boss": "your own role", "nobody": "is not among the people you see here"} {
		f := anOrganization()
		if _, err := PersonRemove(context.Background(), f.call, "", who, "", false); err == nil || !strings.Contains(err.Error(), says) || len(f.changes) != 0 {
			t.Errorf("%s: %v after %q, want %q", who, err, f.changes, says)
		}
	}
}

// TestPersonRemoveTakesOutSomebodySuspended: the instance leaves whoever is
// suspended off its lists, and in the organization's own group.
func TestPersonRemoveTakesOutSomebodySuspended(t *testing.T) {
	suspended := func(runs bool) *fakePeople {
		f := anOrganization()
		f.runs, f.off = runs, []string{"ana"}
		f.groups[0].UserIDs = []string{"dev", "ana"}
		return f
	}
	remove := func(f *fakePeople, who string) (map[string]any, error) {
		return PersonRemove(context.Background(), f.call, "", who, "", false)
	}
	// Whoever runs the instance names them by address or id. Somebody who only
	// manages the organization cannot look an address up, and has the id.
	for _, tc := range []struct {
		runs      bool
		who, name string
	}{{true, "Ana@example.test", "Ana"}, {true, "ana", "Ana"}, {false, "ana", ""}} {
		f := suspended(tc.runs)
		out, err := remove(f, tc.who)
		if err != nil || out["id"] != "ana" || out["name"] != tc.name || out["suspended"] != true || out["was"] != "wholesale" || out["role"] != "" {
			t.Errorf("%s: %v, %v", tc.who, out, err)
		}
		if note, _ := out["note"].(string); !strings.Contains(note, "stay suspended") {
			t.Errorf("%s: noted %q", tc.who, note)
		}
		if want := []string{`members: ana "" remove=true`}; !reflect.DeepEqual(f.changes, want) || slices.ContainsFunc(f.groups, func(g rosterGroup) bool { return slices.Contains(g.UserIDs, "ana") }) {
			t.Errorf("%s: did %q, left %v", tc.who, f.changes, f.groups)
		}
	}
	// No list shows their role, so an answer that does not know it does not say "none".
	f := suspended(true)
	f.groups[1].UserIDs = nil
	if out, err := remove(f, "ana"); err != nil || out["was"] != nil {
		t.Errorf("a role nobody shows: %v, %v", out, err)
	}
	for name, tc := range map[string]struct {
		runs bool
		who  string
		set  func(*fakePeople)
		says []string
	}{
		// Not found is not the same as not looked up.
		"an address nobody could look up": {false, "ana@example.test", func(*fakePeople) {}, []string{"is not among the people you see here", "If they are suspended", "the Instance Owner runs: person-remove --person ana@example.test", "ERR-1"}},
		"suspended and not in it":         {true, "ana@example.test", func(f *fakePeople) { f.groups[0].UserIDs = nil }, []string{"Ana is suspended and is not in this organization"}},
		"somebody at my level":            {true, "ana", func(f *fakePeople) { f.me, f.actor, f.user("ana").Role = "adm", "admin", "admin" }, []string{"Ana is suspended", "their role", "ERR-1"}},
		"nobody":                          {true, "nobody@example.test", func(*fakePeople) {}, []string{"is not among the people you see here"}},
	} {
		f := suspended(tc.runs)
		tc.set(f)
		_, err := remove(f, tc.who)
		if err == nil || len(f.changes) != 0 {
			t.Errorf("%s: %v after %q", name, err, f.changes)
			continue
		}
		for _, says := range tc.says {
			if !strings.Contains(err.Error(), says) {
				t.Errorf("%s: %v, want %q", name, err, says)
			}
		}
	}
}

func TestPersonInvite(t *testing.T) { discoverytest.BothWays(t, testPersonInvite) }

func testPersonInvite(t *testing.T) {
	const link = "https://os.example.test/identity/enroll#code=c"
	invite := func(f *fakePeople, email, role string) (map[string]any, error) {
		return PersonInvite(context.Background(), f.call, "", " "+email, "Eve Example", role)
	}
	// One person with both owner roles does it all in one go. The new sign-in is
	// a viewer of the instance, never more.
	f := anOrganization()
	f.runs = true
	out, err := invite(f, "Eve@Example.test", "wholesale")
	if err != nil || out["link"] != link || out["role"] != "wholesale" || out["next"] != nil {
		t.Fatalf("%v, %v", out, err)
	}
	id := f.users[len(f.users)-1].ID
	if want := []string{"createUser eve@example.test as viewer", `members: ` + id + ` "viewer" remove=false`, "Wholesale only: " + id + " remove=false", "link eve@example.test for 86400"}; !reflect.DeepEqual(f.changes, want) {
		t.Errorf("did %q, want %q", f.changes, want)
	}
	// The Instance Owner does it in one go too, where the organization has an owner of its own.
	f = anOrganization()
	f.me, f.runs = "host", true
	out, err = invite(f, "eve@example.test", "wholesale,email")
	if err != nil || out["link"] != link || out["role"] != "wholesale,email" || out["next"] != nil {
		t.Errorf("%v, %v", out, err)
	}
	// Somebody who runs the instance and does not manage the organization adds the
	// person, and says who gives the role.
	f = anOrganization()
	f.me, f.actor, f.runs = "host", "", true
	out, err = invite(f, "eve@example.test", "wholesale, email")
	if err != nil || out["link"] != link || out["role"] != "" || out["next"] != "somebody who manages the organization runs: person-role --person eve@example.test --role wholesale,email" {
		t.Errorf("%v, %v", out, err)
	}
	// The Organization Owner alone cannot add somebody new, and is told who can.
	f = anOrganization()
	if _, err = invite(f, "eve@example.test", "wholesale"); err == nil || !strings.Contains(err.Error(), "person-invite --email eve@example.test --role wholesale") || len(f.changes) != 0 {
		t.Errorf("%v after %q", err, f.changes)
	}
	// Somebody who has a sign-in gets the role, and no link that could sign in as them.
	f = anOrganization()
	f.runs = true
	out, err = invite(f, "new@example.test", "member")
	if err != nil || out["link"] != nil || out["role"] != "member" || !reflect.DeepEqual(f.changes, []string{`members: new "member" remove=false`}) {
		t.Errorf("%v, %v after %q", out, err, f.changes)
	}
	// Somebody who has a role keeps it: an invitation names the one they hold, or
	// it is refused with the command that changes it.
	for _, tc := range []struct{ email, role, held string }{
		{"dev@example.test", "member", "developer"}, {"dev@example.test", "wholesale", "developer"},
		{"ana@example.test", "email", "wholesale,email"}, {"ana@example.test", "viewer", "wholesale,email"}, {"ana@example.test", "admin", "wholesale,email"},
		{"dev@example.test", "developer", ""}, {"ana@example.test", "email, wholesale", ""},
	} {
		f = anOrganization()
		f.runs, f.groups[3].UserIDs = true, []string{"ana"}
		out, err := invite(f, tc.email, tc.role)
		if tc.held == "" {
			if err != nil || out["link"] != nil || out["added"] != false || out["note"] == nil || len(f.changes) != 0 {
				t.Errorf("%s as the %s they are: %v, %v after %q", tc.email, tc.role, out, err, f.changes)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "has the role "+tc.held+" already") || !strings.Contains(err.Error(), "person-role --person "+tc.email+" --role "+tc.role) || len(f.changes) != 0 {
			t.Errorf("%s, a %s, as %s: %v, %v after %q", tc.email, tc.held, tc.role, out, err, f.changes)
		}
	}
	for _, email := range []string{"eve", "Eve <eve@example.test>", "eve@example.test, bob@example.test"} {
		if _, err := invite(f, email, "member"); err == nil || !strings.Contains(err.Error(), "one email address") {
			t.Errorf("%q: %v", email, err)
		}
	}
	// A role that cannot be given leaves no new person behind.
	f = anOrganization()
	f.runs, f.groups = true, nil
	if _, err := invite(f, "eve@example.test", "email"); err == nil || len(f.changes) != 0 {
		t.Errorf("%v after %q", err, f.changes)
	}
}

func TestPersonLink(t *testing.T) {
	f := anOrganization()
	f.me, f.actor, f.runs = "host", "", true // somebody who runs the instance and sees no roster
	out, err := PersonLink(context.Background(), f.call, "", "ana@example.test")
	if err != nil || out["id"] != "ana" || out["link"] != "https://os.example.test/identity/enroll#code=c" || !reflect.DeepEqual(f.changes, []string{"link ana@example.test for 900"}) {
		t.Errorf("%v, %v after %q", out, err, f.changes)
	}
	f = anOrganization()
	if _, err = PersonLink(context.Background(), f.call, "", "ana"); err == nil || !strings.Contains(err.Error(), "person-link --person ana@example.test") {
		t.Errorf("the Organization Owner alone: %v", err)
	}
}

func TestPersonRolesSetsTheThreeRolesUp(t *testing.T) {
	grants := map[string][]string{
		"wholesale": {"read app:wholesale", "execute app:deployables/wholesale", "create data"},
		"reviews":   {"execute app:deployables/reviews", "update data"},
		"email":     {"read app:campaigns", "execute app:campaigns/write", "execute app:campaigns/send", "execute app:campaigns/set-up", "create data", "update data"},
	}
	// One person with both owner roles: everything, and a second run makes no more groups.
	f := anOrganization()
	f.runs, f.groups = true, f.groups[:2]
	f.groups[1].UserIDs = nil
	for range 2 {
		out, err := PersonRoles(context.Background(), f.call, nil, "")
		groups, _ := out["groups"].(map[string]string)
		if err != nil || out["ready"] != true || len(groups) != 3 || groups["wholesale"] != "w" {
			t.Fatalf("%v, %v", out, err)
		}
		for role, want := range grants {
			if !reflect.DeepEqual(f.grants[groups[role]], want) {
				t.Errorf("%s: granted %q, want %q", role, f.grants[groups[role]], want)
			}
		}
		f.grants = map[string][]string{}
	}
	if want := []string{"createGroup Reviews only", "createGroup Email only"}; !reflect.DeepEqual(f.changes, want) {
		t.Errorf("did %q, want %q", f.changes, want)
	}
	// Two owners: the Instance Owner does it all. The Organization Owner makes the groups and
	// says what the Instance Owner runs then.
	f = anOrganization()
	f.me, f.runs, f.groups[1].UserIDs = "host", true, nil
	if out, err := PersonRoles(context.Background(), f.call, nil, ""); err != nil || out["ready"] != true || !reflect.DeepEqual(f.grants["w"], grants["wholesale"]) {
		t.Errorf("the Instance Owner: %v, %v: %v", out, err, f.grants)
	}
	f = anOrganization()
	f.groups[1].UserIDs = nil
	out, err := PersonRoles(context.Background(), f.call, nil, "")
	if err != nil || out["ready"] != false || out["next"] != "the Instance Owner runs: person-roles --wholesale w --reviews r --email e" {
		t.Fatalf("%v, %v", out, err)
	}
	f.me, f.actor, f.runs = "host", "", true
	named := map[string]string{"wholesale": "w", "reviews": "r", "email": "e"}
	for _, groups := range []map[string]string{nil, named} {
		if _, err := PersonRoles(context.Background(), f.call, groups, ""); err == nil || !strings.Contains(err.Error(), "the Instance Owner") || len(f.grants) != 0 {
			t.Errorf("somebody who does not manage the organization, and cannot see who is in %v: %v", groups, err)
		}
	}
	f.actor = "owner" // as the Instance Owner always is
	if out, err = PersonRoles(context.Background(), f.call, named, ""); err != nil || out["ready"] != true || !reflect.DeepEqual(f.grants["r"], grants["reviews"]) {
		t.Errorf("%v, %v: %v", out, err, f.grants)
	}
	f.runs = false
	if _, err = PersonRoles(context.Background(), f.call, named, ""); err == nil || !strings.Contains(err.Error(), "Instance Owner") {
		t.Errorf("somebody else: %v", err)
	}
	// Everybody in the organization is in its own group: opening an app to it opens it to all.
	f.runs, f.grants = true, map[string][]string{}
	if _, err = PersonRoles(context.Background(), f.call, map[string]string{"wholesale": "w", "email": "acct-self"}, ""); err == nil || len(f.grants) != 0 {
		t.Errorf("the organization's own group: %v, granted %v", err, f.grants)
	}
}

// TestPersonRolesShowsWhoIsInAGroupItTakesOver: a group that is there already may
// have people in it, and what the role opens would be open to them. So the first
// run says who they are, and changes nothing.
func TestPersonRolesShowsWhoIsInAGroupItTakesOver(t *testing.T) {
	ana := map[string]any{"id": "ana", "name": "Ana", "email": "ana@example.test"}
	dev := map[string]any{"id": "dev", "name": "Dev", "email": "dev@example.test"}
	who := func(role string, people ...map[string]any) map[string][]map[string]any {
		return map[string][]map[string]any{role: people}
	}
	for name, tc := range map[string]struct {
		named  map[string]string
		role   string
		group  int
		opened int // the roles that are set up
	}{
		"found by its name": {nil, "wholesale", 1, 3},
		"given by its id":   {map[string]string{"email": "x"}, "email", 4, 1},
	} {
		f := anOrganization()
		f.runs, f.groups = true, slices.Delete(f.groups, 2, 3) // and the group for reviews is not made yet
		if tc.group > 2 {
			tc.group--
		}
		run := func(confirm string) (map[string]any, error) {
			return PersonRoles(context.Background(), f.call, tc.named, confirm)
		}
		untouched := func(step string) {
			t.Helper()
			if len(f.grants)+len(f.changes) != 0 {
				t.Errorf("%s, %s: granted %v, did %q", name, step, f.grants, f.changes)
			}
		}
		out, err := run("")
		confirm, _ := out["confirm"].(string)
		next, _ := out["next"].(string)
		if err != nil || out["ready"] != false || confirm == "" || !strings.Contains(next, "--confirm "+confirm) || !reflect.DeepEqual(out["people"], who(tc.role, ana)) {
			t.Fatalf("%s: %v, %v", name, out, err)
		}
		untouched("the first run")
		if again, err := run(""); err != nil || again["confirm"] != confirm {
			t.Errorf("%s: the value for the same people is %v, then %v (%v)", name, confirm, again["confirm"], err)
		}
		// The value stands for who was shown, and for nobody who came after.
		for _, step := range []string{"another value", "somebody more"} {
			given := confirm
			if step == "another value" {
				given = "0123456789abcdef"
			} else {
				f.groups[tc.group].UserIDs = []string{"dev", "ana"}
			}
			if out, err := run(given); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("%s, %s: %v, %v", name, step, out, err)
			}
			untouched(step)
		}
		out, err = run("")
		if err != nil || !reflect.DeepEqual(out["people"], who(tc.role, ana, dev)) || out["confirm"] == confirm {
			t.Errorf("%s: %v, %v", name, out, err)
		}
		confirm, _ = out["confirm"].(string)
		out, err = run(confirm)
		groups, _ := out["groups"].(map[string]string)
		if err != nil || out["ready"] != true || out["confirm"] != nil || len(groups) != tc.opened || len(f.grants) != tc.opened || !reflect.DeepEqual(out["people"], who(tc.role, ana, dev)) {
			t.Errorf("%s, confirmed: %v, %v: granted %v", name, out, err, f.grants)
		}
		// Whoever is in a group that opens the role already gets nothing by another run.
		if out, err = run(""); err != nil || out["ready"] != true || !reflect.DeepEqual(out["people"], who(tc.role, ana, dev)) {
			t.Errorf("%s, again: %v, %v", name, out, err)
		}
		// A group that opens a part of it would open the rest to them.
		f.grants[groups[tc.role]] = f.grants[groups[tc.role]][:1]
		if out, err = run(""); err != nil || out["ready"] != false || out["confirm"] == nil {
			t.Errorf("%s, with a part: %v, %v", name, out, err)
		}
	}
	// Whoever cannot open anything has nothing to confirm. They are shown the same
	// people, and somebody suspended, whom no list names, by their id.
	f := anOrganization()
	f.off, f.groups[1].UserIDs = []string{"dev"}, []string{"dev", "ana"}
	out, err := PersonRoles(context.Background(), f.call, nil, "")
	if err != nil || out["ready"] != false || out["confirm"] != nil || out["next"] != "the Instance Owner runs: person-roles --wholesale w --reviews r --email e" || !reflect.DeepEqual(out["people"], who("wholesale", ana, map[string]any{"id": "dev"})) {
		t.Errorf("the Organization Owner: %v, %v", out, err)
	}
	f.runs = true
	dev["suspended"] = true
	if out, err = PersonRoles(context.Background(), f.call, nil, ""); err != nil || !reflect.DeepEqual(out["people"], who("wholesale", ana, dev)) {
		t.Errorf("somebody suspended: %v, %v", out, err)
	}
	// Who is in a group nobody here can see is not shown, so it is not taken over.
	if _, err = PersonRoles(context.Background(), f.call, map[string]string{"email": "elsewhere"}, ""); err == nil || !strings.Contains(err.Error(), "elsewhere is not a group of the organization") || len(f.grants) != 0 {
		t.Errorf("a group of nobody here: %v, granted %v", err, f.grants)
	}
	// What cannot be read is not taken for nobody.
	for _, broken := range []string{"query grantsForSubject", "builtin effectiveCapabilitiesForActor"} {
		f.broken = broken
		if out, err := PersonRoles(context.Background(), f.call, nil, ""); err == nil || len(f.grants) != 0 {
			t.Errorf("%s fails: %v, granted %v", broken, out, f.grants)
		}
	}
}

// Nobody can put the Organization Owner in a group, so the Instance Owner opens
// the three apps to them by name, and closes them again without touching what
// else that person was granted.
func TestOwnerAccess(t *testing.T) {
	// Never a right to write data: an owner has that already.
	all := []string{"read app:wholesale", "execute app:deployables/wholesale", "execute app:deployables/reviews", "read app:campaigns", "execute app:campaigns/write", "execute app:campaigns/send", "execute app:campaigns/set-up"}
	f := anOrganization()
	f.me, f.actor, f.runs = "host", "", true
	out, err := OwnerAccess(context.Background(), f.call, "boss@example.test", true)
	if err != nil || out["id"] != "boss" || out["open"] != true || !reflect.DeepEqual(f.grants, map[string][]string{"boss": all}) {
		t.Errorf("%v, %v: granted %v", out, err, f.grants)
	}
	// The right that was one before it was three ends too, where it is still stored.
	f.grants["boss"] = []string{"read app:wholesale", "read app:fleet", "update data", "read app:campaigns", "execute app:campaigns/manage"}
	out, err = OwnerAccess(context.Background(), f.call, "boss@example.test", false)
	if want := []string{"revoke 0", "revoke 3", "revoke 4"}; err != nil || out["open"] != false || !reflect.DeepEqual(f.changes, want) {
		t.Errorf("%v, %v: did %q, want %q", out, err, f.changes, want)
	}
	// It is for whoever owns the organization, by their address or their id.
	// Closing it asks nothing of the person: they may own it no longer.
	f.grants, f.changes = map[string][]string{}, nil
	if _, err = OwnerAccess(context.Background(), f.call, "ana@example.test", true); err == nil || !strings.Contains(err.Error(), "Ana does not own the organization") || len(f.grants) != 0 {
		t.Errorf("somebody who is not the owner: %v, granted %v", err, f.grants)
	}
	if _, err = OwnerAccess(context.Background(), f.call, "boss", true); err != nil || len(f.grants["boss"]) != len(all) {
		t.Errorf("the owner by id: %v, granted %v", err, f.grants)
	}
	f.grants, f.off = map[string][]string{"ana": {"read app:campaigns"}}, []string{"ana"}
	if _, err = OwnerAccess(context.Background(), f.call, "ana@example.test", false); err != nil || !reflect.DeepEqual(f.changes, []string{"revoke 0"}) {
		t.Errorf("closing it to somebody else: %v, did %q", err, f.changes)
	}
	f.grants, f.off = map[string][]string{}, []string{"boss"}
	if _, err = OwnerAccess(context.Background(), f.call, "boss", true); err == nil || !strings.Contains(err.Error(), "switched off") || len(f.grants) != 0 {
		t.Errorf("an owner whose sign-in is off: %v, granted %v", err, f.grants)
	}
	f.off = nil
	for _, broken := range []string{"query searchUsers", "query clientAccountById"} {
		f.broken = broken
		if _, err = OwnerAccess(context.Background(), f.call, "boss@example.test", true); err == nil || strings.Contains(err.Error(), "has no sign-in") || !strings.Contains(err.Error(), "ERR-1") || len(f.grants) != 0 {
			t.Errorf("%s fails: %v, granted %v", broken, err, f.grants)
		}
	}
	f.broken = ""
	if _, err = OwnerAccess(context.Background(), f.call, "nobody@example.test", true); err == nil || !strings.Contains(err.Error(), "has no sign-in here") {
		t.Errorf("nobody: %v", err)
	}
	f.runs = false
	if _, err = OwnerAccess(context.Background(), f.call, "boss@example.test", true); err == nil || !strings.Contains(err.Error(), "only the Instance Owner") {
		t.Errorf("somebody else: %v", err)
	}
}

func TestMyAccessSaysWhatIsOpen(t *testing.T) {
	discoverytest.RolesDecide(t)
	entry := func(pair, account, effect string) map[string]any {
		verb, resource, _ := strings.Cut(pair, " ")
		return map[string]any{"verb": verb, "resource": resource, "accountId": account, "effect": effect}
	}
	answer := func(role string, everywhere, here []any) map[string]any {
		var seen []recorded
		out, err := MyAccess(context.Background(), fakeCall(map[string][]map[string]any{
			"query currentUser":                     {{"id": "ana", "primaryEmail": "ana@example.test"}},
			"builtin myAccounts":                    {{"accounts": []any{map[string]any{"accountId": "self", "name": "Example Organization", "role": "viewer"}}}},
			"builtin effectiveCapabilitiesForActor": {{"role": role, "entries": everywhere, "organizationEntries": here}},
		}, &seen))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := answer("viewer", []any{entry("read app:deployables", "", "allow"), entry("execute app:deployables/reviews", "", "deny")}, []any{
		entry("read app:wholesale", "self", "allow"), entry("execute app:deployables/wholesale", "self", "allow"), entry("create data", "self", "allow"),
		entry("read app:campaigns", "client-1", "allow"),
	})
	want := map[string]any{"email": "ana@example.test", "organizations": []map[string]any{{"id": "self", "name": "Example Organization", "role": "viewer"}},
		"opens": map[string]bool{"wholesale": true, "reviews": false, "email": false}}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("got  %v\nwant %v", out, want)
	}
	// Whoever helps run the instance decides nothing in the shop, whatever they hold.
	// Whoever owns it decides.
	all := []any{}
	here := func(entries []any) (held []any) {
		for _, e := range entries {
			held = append(held, entry(col(e.(map[string]any), "verb")+" "+col(e.(map[string]any), "resource"), "self", "allow"))
		}
		return held
	}
	for _, r := range appRoles {
		for _, pair := range r.grants {
			all = append(all, entry(pair, "", "allow"))
		}
	}
	for role, decides := range map[auth.Role]bool{auth.RoleOwner: true, auth.RoleDeveloper: false, auth.RoleAdmin: false} {
		if out := answer(string(role), all, here(all)); !reflect.DeepEqual(out["opens"], map[string]bool{"wholesale": decides, "reviews": decides, "email": true}) {
			t.Errorf("%s: %v", role, out["opens"])
		}
	}
	// Where the organization has an owner of its own, whoever helps run the instance
	// may do nothing in it, whatever they may do on the instance.
	if out := answer(string(auth.RoleDeveloper), all, nil); !reflect.DeepEqual(out["opens"], map[string]bool{"wholesale": false, "reviews": false, "email": false}) {
		t.Errorf("a developer of the instance, outside the organization: %v", out["opens"])
	}
}

// Where the instance goes by the permissions of each person, an app is open to whoever has its
// permissions. Nobody holds a right to data for it there, and the answer has no entries of an
// organization for whoever sees all of it.
func TestMyAccessGoesByThePermissions(t *testing.T) {
	var held []any
	for _, r := range appRoles {
		for _, pair := range r.grants {
			if verb, resource, _ := strings.Cut(pair, " "); strings.HasPrefix(resource, "app:") {
				held = append(held, map[string]any{"verb": verb, "resource": resource, "effect": "allow"})
			}
		}
	}
	denied := []any{}
	for _, e := range held {
		row := maps.Clone(e.(map[string]any))
		row["effect"] = "deny"
		denied = append(denied, row)
	}
	all, none := map[string]bool{"wholesale": true, "reviews": true, "email": true}, map[string]bool{"wholesale": false, "reviews": false, "email": false}
	for _, c := range []struct {
		place   string
		entries []any
		want    map[string]bool
	}{
		{"owner", held, all}, {"manager", held, all}, {"member", held, all}, {"member", denied, none}, {"member", nil, none},
		{"member", held[:2], map[string]bool{"wholesale": true, "reviews": false, "email": false}},
	} {
		var seen []recorded
		out, err := MyAccess(t.Context(), fakeCall(map[string][]map[string]any{
			"query currentUser":                     {{"id": "ana", "primaryEmail": "ana@example.test"}},
			"builtin myAccounts":                    {{"accounts": []any{map[string]any{"accountId": "self", "name": "Example Organization", "role": c.place}}}},
			"builtin effectiveCapabilitiesForActor": {{"role": c.place, "entries": c.entries, "organizationEntries": []any{}}},
			"builtin myPermissions":                 {{"place": c.place, "roles": []any{"Marketing"}, "permissions": []any{map[string]any{"permission": "campaigns/see", "says": "See campaigns"}}}},
		}, &seen))
		if err != nil || !reflect.DeepEqual(out["opens"], c.want) || out["place"] != c.place || !reflect.DeepEqual(out["roles"], []any{"Marketing"}) || !reflect.DeepEqual(out["may"], []string{"See campaigns"}) {
			t.Errorf("a %s with %d entries: %v (%v), want %v", c.place, len(c.entries), out["opens"], err, c.want)
		}
	}
}

// TestASwitchedOffSignInGetsNoLinkAndNoRole: the engine signs nobody in whose
// sign-in is switched off, so a link for them would never work.
func TestASwitchedOffSignInGetsNoLinkAndNoRole(t *testing.T) {
	for name, ask := range map[string]func(Call) (map[string]any, error){
		"person-link": func(c Call) (map[string]any, error) {
			return PersonLink(context.Background(), c, "", "ana@example.test")
		},
		"person-link by id": func(c Call) (map[string]any, error) {
			return PersonLink(context.Background(), c, "", "ana")
		},
		"person-invite": func(c Call) (map[string]any, error) {
			return PersonInvite(context.Background(), c, "", "ana@example.test", "", "member")
		},
	} {
		for _, actor := range []string{"owner", ""} { // of the organization too, or of the instance alone
			// A look-up that fails says nothing of whether they have a sign-in.
			g := anOrganization()
			g.runs, g.actor, g.off, g.broken = true, actor, []string{"ana"}, "query searchUsers"
			if out, err := ask(g.call); err == nil || !strings.Contains(err.Error(), "could not be looked up") || strings.Contains(err.Error(), "has no sign-in") || len(g.changes) != 0 {
				t.Errorf("%s as %q answered a failed look-up %v, %v after %q", name, actor, out, err, g.changes)
			}
			f := anOrganization()
			f.runs, f.actor, f.off = true, actor, []string{"ana"}
			if out, err := ask(f.call); err == nil || !strings.Contains(err.Error(), "switched off") || len(f.changes) != 0 {
				t.Errorf("%s as %q answered %v, %v after %q", name, actor, out, err, f.changes)
			}
		}
	}
}

// Whoever may not is told who may, by how the instance decides, and by both when it did not say.
func TestWhoMayIsNamedByHowTheInstanceDecides(t *testing.T) {
	for _, tc := range []struct {
		places       bool
		how          string
		links, shows string
	}{
		{true, "", linksTeam, errNotTheirTeam.Error()},
		{true, "no_place", linksTeam, errNotTheirTeam.Error()},
		{false, "permissions_not_used", linksRoles, refused},
		{false, "", linksEither, refusedEither},
	} {
		f := anOrganization()
		f.actor, f.places, f.how = "", tc.places, tc.how
		if _, err := PersonLink(t.Context(), f.call, "", "ana"); err == nil || !strings.Contains(err.Error(), tc.links+": person-link --person ana") {
			t.Errorf("%+v: the link: %v", tc, err)
		}
		if _, err := People(t.Context(), f.call, ""); err == nil || !strings.HasPrefix(err.Error(), tc.shows) {
			t.Errorf("%+v: the people: %v", tc, err)
		}
	}
}
