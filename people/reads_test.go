package people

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
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

var all = []string{"setRole", "add", "takeOut"}

// An owner sees everybody with their role, and may change whoever ranks below
// them. Nobody may change themselves. Somebody who is suspended is not listed.
func TestAManagerSeesThePeopleOfTheCompany(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleAdmin)
	p, _ := company(t, s)
	got := read(t, s, p, "list").People
	want := []person{
		{me, "A Person", "person@example.test", "admin", true, []string{}},
		{"ada", "Ada", "ada@example.test", "admin", false, []string{}},
		{"dora", "Dora", "dora@example.test", "developer", false, []string{}},
		{"lee", "Lee", "lee@example.test", "viewer", false, []string{}},
		{"mo", "Mo", "mo@example.test", "member", false, all},
		{"olive", "Olive", "olive@example.test", "owner", false, []string{}},
		{"tim", "Tim", "tim@example.test", "viewer", false, []string{"setRole", "add"}},
		{"una", "Una", "una@example.test", "viewer", false, []string{}},
		{"vi", "Vi", "vi@example.test", "viewer", false, []string{"setRole", "add"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("an administrator sees\n%+v, want\n%+v", got, want)
	}
}

// Where places decide there are the Owner, Managers and members, whatever title is stored, and
// nobody's role or groups are changed here.
func TestTheTeamIsListedByItsPlaces(t *testing.T) {
	dora := somebody("dora", "Dora", "developer")
	dora.Fields["place"] = "member"
	for _, c := range []struct {
		setting
		is, callsOff string
	}{{inCompany(auth.RoleOwner), "owner", "callOff"}, {inCompany(auth.RoleDeveloper), "manager", "callOff"}} {
		p, _ := company(t, c.setting, dora, invited("self", "ivy", "developer", "developer"))
		is := map[string]string{}
		for _, one := range read(t, c.setting, p, "list").People {
			if is[one.ID] = one.Role; len(one.May) != 0 || one.Me != (one.ID == me) {
				t.Errorf("%s is told of %+v", c.name, one)
			}
		}
		want := map[string]string{me: c.is, "olive": "owner", "dora": "member", "ada": "manager", "lee": "member", "mo": "member", "tim": "member", "una": "member", "vi": "member"}
		if !maps.Equal(is, want) {
			t.Errorf("%s sees %v, want %v", c.name, is, want)
		}
		for _, one := range read(t, c.setting, p, "groups").Groups {
			if len(one.May) != 0 {
				t.Errorf("%s may do %q with %s", c.name, one.May, one.ID)
			}
		}
		if got := read(t, c.setting, p, "invitations").Invitations; len(got) != 1 || got[0].Role != "member" || !slices.Equal(got[0].May, []string{c.callsOff, "invite"}) {
			t.Errorf("%s sees the invitations %+v", c.name, got)
		}
		if got := read(t, c.setting, p, "roles").Roles; len(got) != 0 {
			t.Errorf("%s may give %+v", c.name, got)
		}
	}
	s := inCompany(auth.RoleMember)
	p, _ := company(t, s)
	for method, name := range map[string]string{"list": "people", "groups": "groups", "invitations": "invitations", "roles": "roles"} {
		var got map[string][]any
		// Of the people, where places decide, they see themselves.
		sees := 0
		if method == "list" && auth.PlacesDecide() {
			sees = 1
		}
		if err := answer(t, s.assistant(), p, method, nil, &got); err != nil || got[name] == nil || len(got[name]) != sees {
			t.Errorf("a member is answered %s with %v, %v", method, got, err)
		}
	}
}

// Somebody without a name, or with one that shows as nothing, is listed by their
// address.
func TestSomebodyWithoutANameIsListedByTheirAddress(t *testing.T) {
	discoverytest.BothWays(t, testSomebodyWithoutANameIsListedByTheirAddress)
}

func testSomebodyWithoutANameIsListedByTheirAddress(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	for _, name := range []string{"", "  ", "\u200b\u2060"} {
		p, _ := company(t, s, somebody("mo", name, "user"))
		if mo := read(t, s, p, "list").person("mo"); mo.Name != "mo@example.test" {
			t.Errorf("with the name %q they are listed as %q", name, mo.Name)
		}
	}
}

// The groups are those of this company that are in use. The company's own holds
// everybody and nothing may be done with it here. Whoever is suspended is still in
// their group, and is no name that the list of people has.
func TestAManagerSeesTheGroupsOfTheCompany(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleDeveloper)
	p, _ := company(t, s)
	got := read(t, s, p, "groups").Groups
	for i := range got {
		slices.Sort(got[i].People)
	}
	nothing := new("")
	want := []aGroup{
		{"design", "Design", "custom", []string{"ada", "mo"}, nothing, []string{"add", "takeOut", "rename", "archive"}},
		{"empty", "Empty", "custom", []string{}, nothing, []string{"add", "rename", "archive"}},
		{"acct-self", "acct", "company", []string{"ada", "dora", "lee", "mo", "tim", me, "una", "vi"}, nothing, []string{}},
	}
	want[2].Name = "self" // the stand-in's name for it
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a developer sees\n%+v, want\n%+v", got, want)
	}
}

// Who manages nobody is shown nobody, by an empty list and never by a refusal, and
// changes nothing. What they may not do is refused before the Engine is asked.
func TestWhoeverMayNotSeeTheDirectoryIsShownNobody(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, s := range []setting{inCompany(auth.RoleWriter), inCompany(discoverytest.Viewer), inClient("member"), inClient("viewer"), apart("member"), apart("viewer")} {
		p, asked := company(t, s, invited("self", "ivy", "member", "user"), invited(client, "ike", "member", "viewer", "acct-"+client))
		for method, name := range map[string]string{"list": "people", "groups": "groups", "invitations": "invitations", "roles": "roles"} {
			var got map[string][]any
			if err := answer(t, s.assistant(), p, method, nil, &got); err != nil || len(got) != 1 || got[name] == nil || len(got[name]) != 0 {
				t.Errorf("%s is answered %s with %v, %v", s.name, method, got, err)
			}
		}
		for method, args := range sample(s.account) {
			if err := answer(t, s.assistant(), p, method, args, new(any)); refusedAs(err) != "not allowed" {
				t.Errorf("%s of %s: %v", method, s.name, err)
			}
		}
		if made := changesAsked(*asked); len(made) != 0 {
			t.Errorf("%s had the Engine asked %q", s.name, made)
		}
	}
}

// given is an invitation of which the Engine knows what became of its link.
func given(state string, invitation discoverytest.Row) discoverytest.Row {
	invitation.Fields["deliveryState"] = state
	return invitation
}

// sample is a call of each change that a manager of that account may make.
func sample(account string) map[string]map[string]any {
	in, other, group := "mo", "vi", "design"
	if account == client {
		in, other, group = "cem", "cid", "crew"
	}
	return map[string]map[string]any{
		"setRole": {"id": in, "role": "viewer"}, "setRoleSays": {"id": in, "role": "viewer"}, "add": {"id": group, "person": other}, "addSays": {"id": group, "person": other},
		"takeOut": {"id": group, "person": in}, "create": {"name": "New"}, "rename": {"id": group, "name": "Newer"}, "renameSays": {"id": group, "name": "Newer"}, "archive": {"id": group}, "archiveSays": {"id": group},
		"callOff": {"id": "none"}, "invite": {"email": "ana@example.test", "role": "viewer", "group": group}, "inviteSays": {"email": "ana@example.test", "role": "viewer", "group": group},
	}
}

// The roles are those that whoever asks may give, each in a sentence.
func TestTheRolesAreThoseThatTheViewerMayGive(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		setting
		want []string
	}{
		{inCompany(auth.RoleOwner), []string{"developer", "admin", "member", "viewer"}},
		{inCompany(auth.RoleDeveloper), []string{"admin", "member", "viewer"}},
		{inCompany(auth.RoleAdmin), []string{"member", "viewer"}},
		{inClient("developer"), []string{"admin", "member", "viewer"}},
		{inClient("admin"), []string{"member", "viewer"}},
		{apart("admin"), []string{"member", "viewer"}},
	} {
		p, _ := company(t, c.setting)
		var got []string
		for _, role := range read(t, c.setting, p, "roles").Roles {
			got = append(got, role.Name)
			if n := len([]rune(role.Says)); n == 0 || n > 120 || role.Says[len(role.Says)-1] != '.' {
				t.Errorf("%s is said to be %q", role.Name, role.Says)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s may give %q, want %q", c.name, got, c.want)
		}
	}
}

// In the instance's own company every open invitation to it is listed, whatever
// role it gives, and no other account's. It can be called off, and says where its link
// is, as far as the Engine knows.
func TestTheOpenInvitationsAreListedWithoutTheirLinks(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	late := invited("self", "late", "member", "user")
	late.Fields["expiresAt"] = "2020-01-01T00:00:00Z"
	gone := invited("self", "gone", "member", "user")
	gone.Fields["status"], gone.Fields["active"] = "accepted", false
	unnamed := invited("self", "unnamed", "", "writer")
	delete(unnamed.Fields, "accountRole")
	p, _ := company(t, s, late, gone, unnamed, given("sent", invited("self", "ann", "developer", "developer")), given("page", invited("self", "vic", "viewer", "viewer", "acct-self", "design")),
		given("failed", invited("self", "zoe", "member", "user", "design", "old")), given("not_attempted", invited("self", "zora", "member", "user")), invited(client, "ike", "member", "viewer", "acct-"+client),
		// They manage the client's people as well, and may see that invitation there.
		placed(client, "acct-"+client, me, "admin"))
	const end = "2099-01-01T00:00:00Z"
	want := []invitationRow{
		{"ann", "ann@example.test", "developer", end, []string{}, new("email"), []string{"callOff"}},
		{"unnamed", "unnamed@example.test", "member", end, []string{}, nil, []string{"callOff"}},
		{"vic", "vic@example.test", "viewer", end, []string{"acct-self", "design"}, new("page"), []string{"callOff"}},
		{"zoe", "zoe@example.test", "member", end, []string{"design"}, new("failed"), []string{"callOff"}},
		{"zora", "zora@example.test", "member", end, []string{}, nil, []string{"callOff"}},
	}
	if got := read(t, s, p, "invitations").Invitations; !reflect.DeepEqual(got, want) {
		t.Errorf("the owner sees\n%+v, want\n%+v", got, want)
	}
}

// A client's managers see the invitations into their account and no other. One
// that hands the account to a new owner is no business of this app.
func TestAClientsManagerSeesTheInvitationsIntoTheirAccount(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inClient("admin")
	p, _ := company(t, s, invited("self", "ann", "developer", "developer"), given("page", invited(client, "ike", "member", "viewer", "acct-"+client)),
		invited(client, "new-owner", "owner", "viewer", "acct-"+client))
	const end = "2099-01-01T00:00:00Z"
	want := []invitationRow{
		{"ike", "ike@example.test", "member", end, []string{"acct-" + client}, new("page"), []string{"callOff"}},
		{"new-owner", "new-owner@example.test", "owner", end, []string{"acct-" + client}, nil, []string{}},
	}
	if got := read(t, s, p, "invitations").Invitations; !reflect.DeepEqual(got, want) {
		t.Errorf("a client's administrator sees\n%+v, want\n%+v", got, want)
	}
	if err := answer(t, s.assistant(), p, "callOff", map[string]any{"id": "new-owner"}, new(any)); refusedAs(err) != "not allowed" {
		t.Error("calling off the invitation of a new owner:", err)
	}
}

// The Engine shows the people of a client to the owner of the instance, who can give
// the client another owner. In a place that manages nobody they are shown them here
// too, and can change nothing. A developer with such a place is shown nobody.
func TestTheOwnerOfTheInstanceSeesAClientsPeopleAndChangesNothing(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		role auth.Role
		sees int
	}{{auth.RoleOwner, 6}, {auth.RoleDeveloper, 0}} {
		s := setting{name: string(c.role), role: c.role, account: client, place: "viewer"}
		var more []discoverytest.Row
		if c.role == auth.RoleOwner {
			more = []discoverytest.Row{account("self", "Example", me, false), somebody("olive", "Olive", "admin")}
		}
		p, asked := company(t, s, append(more, invited(client, "ike", "member", "viewer", "acct-"+client))...)
		list, groups := read(t, s, p, "list").People, read(t, s, p, "groups").Groups
		for _, row := range read(t, s, p, "invitations").Invitations {
			if len(row.May) != 0 {
				t.Errorf("%s may do %q with the invitation %s", s.name, row.May, row.ID)
			}
		}
		if err := answer(t, s.assistant(), p, "callOff", map[string]any{"id": "ike"}, new(any)); refusedAs(err) != "not allowed" {
			t.Errorf("calling off an invitation as %s: %v", s.name, err)
		}
		if len(list) != c.sees || (len(groups) > 0) != (c.sees > 0) || len(read(t, s, p, "roles").Roles) != 0 {
			t.Errorf("%s sees %+v and %+v", s.name, list, groups)
		}
		for _, row := range list {
			if len(row.May) != 0 {
				t.Errorf("%s may do %q to %s", s.name, row.May, row.ID)
			}
		}
		for _, row := range groups {
			// The Engine tells them nothing of what a group does, which is not that it
			// does nothing.
			if len(row.May) != 0 || row.HoldsBack != nil {
				t.Errorf("%s may do %q with %s, which holds back %v", s.name, row.May, row.ID, row.HoldsBack)
			}
		}
		for method, args := range sample(client) {
			if err := answer(t, s.assistant(), p, method, args, new(any)); refusedAs(err) != "not allowed" {
				t.Errorf("%s of %s: %v", method, s.name, err)
			}
		}
		if made := changesAsked(*asked); len(made) != 0 {
			t.Errorf("%s had the Engine asked %q", s.name, made)
		}
	}
}

// Whoever manages the people is shown them, or is told that something could not be
// read. An empty list and a refusal would both be wrong then.
func TestAReadThatFailedIsNoEmptyList(t *testing.T) {
	discoverytest.BothWays(t, testAReadThatFailedIsNoEmptyList)
}

func testAReadThatFailedIsNoEmptyList(t *testing.T) {
	s := inCompany(auth.RoleAdmin)
	p, _ := company(t, s)
	unread := errors.New("not read")
	ask := p.ask
	for _, fails := range []string{"accountAccess", "searchUsers", "pendingUserInvitations"} {
		p.ask = failing(ask, fails, unread)
		method := "list"
		if fails == "pendingUserInvitations" {
			method = "invitations"
		}
		if fails == "searchUsers" && !discovery.NeedsDataRight() {
			continue // it says what may be done with somebody, which is nothing where places decide
		}
		if _, err := p.run(s.assistant(), method, nil); !errors.Is(err, unread) || errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("with %s unread: %v", fails, err)
		}
	}
}

// crowd is so many more members of the company, called so that they come first.
func crowd(n int) (rows []discoverytest.Row) {
	for i := range n {
		id := fmt.Sprintf("a%05d", i)
		rows = append(rows, somebody(id, "A "+id, "user"), placed("self", "acct-self", id, "member"))
	}
	return rows
}

// The Engine answers 500 rows at most, so what this app has to know of more people
// is asked for in parts. Whoever is left out of an answer would lose what may be done
// about them, and the one who asks everything, without a word. So that is a failure.
func TestNobodyOfALargeCompanyIsLeftOut(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, asked := company(t, s, crowd(520)...)
	for _, id := range []string{"a00000", "mo"} {
		if err := answer(t, s.assistant(), p, "setRoleSays", map[string]any{"id": id, "role": "viewer"}, new(words)); err != nil {
			t.Errorf("the words of another role for %s: %v", id, err)
		}
	}
	if roles := read(t, s, p, "roles").Roles; len(roles) != 4 {
		t.Errorf("the owner may give %+v", roles)
	}
	for _, statement := range *asked {
		if of := strings.Count(statement, "v1:identity:user:"); strings.Contains(statement, "searchUsers(") && (of > 250 || !strings.Contains(statement, `"v1:identity:user:`+me+`"`)) {
			t.Errorf("asked for %d people at once, or without the one who asks", of)
		}
	}
	ask := p.ask
	for missing, method := range map[string]string{me: "roles", "a00003": "setRole", "mo": "list"} {
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			return slices.DeleteFunc(rows, func(row map[string]any) bool { return row["id"] == "v1:identity:user:"+missing }), err
		}
		args := map[string]map[string]any{"setRole": {"id": "vi", "role": "member"}}[method]
		if err := answer(t, s.assistant(), p, method, args, new(any)); !strings.HasPrefix(refusedAs(err), "failed: ") {
			t.Errorf("%s without the role of %s: %v", method, missing, err)
		}
	}
}

// The open invitations of all accounts come in one list. When the Engine cannot
// give the whole of it, the answer is a failure and never the first part.
func TestNoInvitationIsLeftOut(t *testing.T) { discoverytest.BothWays(t, testNoInvitationIsLeftOut) }

func testNoInvitationIsLeftOut(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	// They manage the client's people as well, and may see its invitations.
	rows := []discoverytest.Row{placed(client, "acct-"+client, me, "admin")}
	for i := range 520 {
		rows = append(rows, invited(client, fmt.Sprintf("i%05d", i), "member", "viewer", "acct-"+client))
	}
	p, _ := company(t, s, append(rows, invited("self", "ann", "member", "user"))...)
	// The stand-in for storage knows no next page, and gives the first one again.
	if err := answer(t, s.assistant(), p, "invitations", nil, new(any)); !strings.HasPrefix(refusedAs(err), "failed: ") {
		t.Errorf("the invitations, of which not all could be read: %v", err)
	}
}

// A member reads their own row with their address, their roles and whether they see the sales, and
// a client's person does not have one.
func TestAMemberReadsTheirOwnRoles(t *testing.T) {
	withSales(t)
	s := inCompany(auth.RoleMember)
	p, _ := aTeam(t, s, &approvals{}, append(hasTeamRoles(me, "guides", "hosts"), discoverytest.Ticked(me, "commerce/sales")...)...)
	for who, ctx := range map[string]context.Context{"themselves": own(s), "through an agent provider": s.assistant()} {
		var got struct {
			People []struct {
				ID, Name, Email, Role string
				Me, SeesSales         bool
				Roles                 []named
				May                   []string
			}
		}
		if err := answer(t, ctx, p, "list", nil, &got); err != nil || len(got.People) != 1 {
			t.Fatalf("%s: %+v (%v)", who, got, err)
		}
		if me := got.People[0]; !me.Me || me.Email == "" || me.Name == "" || me.Role != "member" || !me.SeesSales || len(me.May) != 0 || !slices.Equal(me.Roles, []named{{"guides", "Guides"}, {"hosts", "Hosts"}}) {
			t.Errorf("%s they read %+v", who, me)
		}
	}
}

// Whoever only sees who is on the team reads nobody's address but their own. Whoever sees to the
// team, and everybody where roles decide, reads them as before.
func TestAddressesAreForWhoeverSeesToTheTeam(t *testing.T) {
	company := directory{me: "mo", primary: true, people: []member{{ID: "mo", Name: "Mo", Email: "mo@example.test"}, {ID: "vi", Name: "Vi", Email: "vi@example.test"},
		{ID: "tim", Name: "tim@example.test", Email: "tim@example.test"}}}
	shown := func(d directory) string {
		out, err := page("people", reads["list"].rows(&d), place{})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s", out["people"])
	}
	seesTo := company
	seesTo.admits = true
	if all := shown(seesTo); !strings.Contains(all, "mo@") || !strings.Contains(all, "vi@") || !strings.Contains(all, "tim@") {
		t.Errorf("a Manager reads %s", all)
	}
	if own := shown(company); !strings.Contains(own, "mo@") || strings.Contains(own, "vi@") || strings.Contains(own, "tim@") || !strings.Contains(own, `"Vi"`) {
		t.Errorf("a member reads %s", own)
	}
	discoverytest.RolesDecide(t)
	if all := shown(company); !strings.Contains(all, "vi@") || !strings.Contains(all, "tim@") {
		t.Errorf("where roles decide they read %s", all)
	}
}
