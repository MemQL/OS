package people

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

type asker = func(context.Context, string) ([]map[string]any, error)

// failing is ask, with each statement about what ending in err.
func failing(ask asker, what string, err error) asker {
	return func(ctx context.Context, statement string) ([]map[string]any, error) {
		if strings.Contains(statement, what+"(") || strings.Contains(statement, what+" ") {
			return nil, err
		}
		return ask(ctx, statement)
	}
}

// engineTakes is whether the Engine itself makes a change of the account for whoever
// calls.
func engineTakes(t *testing.T, s setting, p *provider, args map[string]any) error {
	t.Helper()
	args["accountId"], args["revision"] = s.account, "r1"
	return engineRuns(t, s, p, "accountAccessUpdate", args)
}

// engineRuns is whether it runs one of its operations for them.
func engineRuns(t *testing.T, s setting, p *provider, operation string, args map[string]any) error {
	t.Helper()
	text, err := parser.RenderCall("builtin "+operation, args)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.engine.Execute(s.assistant(), text)
	if refusal := (*memql.BuiltinRefusal)(nil); err != nil && !errors.As(err, &refusal) && !strings.HasPrefix(err.Error(), "account_") {
		t.Fatalf("%s: %v", text, err)
	}
	return err
}

var managers = []setting{inCompany(auth.RoleOwner), inCompany(auth.RoleDeveloper), inCompany(auth.RoleAdmin),
	inClient("developer"), inClient("admin"), apart("developer"), apart("admin"),
	// They are not told the account's own row, whose owner ranks above them on the instance.
	{name: "an administrator of the instance, developer of a company apart", role: auth.RoleAdmin, account: "self", place: "developer", separate: true}}

// What a row says may be done is what the Engine makes, for everybody who manages
// people, whomever and whichever role it is about. A page then offers nothing that
// is refused, and hides nothing that is not.
func TestWhatMayBeDoneIsWhatTheEngineMakes(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, s := range managers {
		// Whoever asks is in a group as well, which they may leave.
		p, _ := company(t, s, placed("self", "design", me, ""), placed(client, "crew", me, ""), invited(client, "ike", "member", "viewer", "acct-"+client), invited("self", "vic", "viewer", "viewer", "design"), invited("self", "ann", "member", "user"))
		list, groups := read(t, s, p, "list"), read(t, s, p, "groups").Groups
		taken, refused := 0, 0
		// same holds one change to the Engine's answer.
		same := func(what, method string, args, asked map[string]any) bool {
			t.Helper()
			said, takes := answer(t, s.assistant(), p, method, args, new(any)), error(nil)
			switch method {
			case "callOff":
				takes = engineRuns(t, s, p, "personInvitationCallOff", asked)
			case "invite":
				takes = engineRuns(t, s, p, "personInvite", asked)
			default:
				takes = engineTakes(t, s, p, asked)
			}
			if (said == nil) != (takes == nil) {
				t.Errorf("%s: %s: the app says %v, the Engine %v", s.name, what, said, takes)
			}
			// The words come from what this app judged alone, before the Engine is
			// asked. Nobody approves what is refused afterwards.
			if touched[method] {
				if worded := answer(t, s.assistant(), p, method+"Says", args, new(any)); (worded == nil) != (takes == nil) {
					t.Errorf("%s: %s: the words are %v, and the Engine says %v", s.name, what, worded, takes)
				}
			}
			if takes == nil {
				taken++
			} else {
				refused++
			}
			return takes == nil
		}
		for _, who := range list.People {
			opens := false
			for _, role := range []string{"owner", "developer", "admin", "member", "viewer"} {
				// The role they have is given to nobody again. Lee's, Tim's and
				// Una's only counts as a viewer's, so they can be made one.
				if role == who.Role && (s.account == client || s.separate || !slices.Contains([]string{"lee", "tim", "una"}, who.ID)) {
					continue
				}
				opens = same("make "+who.ID+" "+role, "setRole", map[string]any{"id": who.ID, "role": role},
					map[string]any{"operation": "members", "userIds": []string{who.ID}, "role": role}) || opens
			}
			if slices.Contains(who.May, "setRole") != opens {
				t.Errorf("%s: the row of %s says %q, and another role is open: %t", s.name, who.ID, who.May, opens)
			}
			adds, takes := false, false
			for _, g := range groups {
				in := slices.Contains(g.People, who.ID)
				args := map[string]any{"id": g.ID, "person": who.ID}
				asked := map[string]any{"operation": "groupMembers", "groupId": g.ID, "userIds": []string{who.ID}}
				if in {
					asked["remove"] = true
					// Leaving the company itself is no task of this app.
					if who.Me && g.Kind == "custom" {
						asked = map[string]any{"operation": "leave", "groupId": g.ID}
					}
					takes = same("take "+who.ID+" out of "+g.ID, "takeOut", args, asked) || takes
				} else {
					adds = same("add "+who.ID+" to "+g.ID, "add", args, asked) || adds
				}
			}
			if slices.Contains(who.May, "add") != adds || slices.Contains(who.May, "takeOut") != takes {
				t.Errorf("%s: the row of %s says %q; a group they can be added to: %t, or taken out of: %t", s.name, who.ID, who.May, adds, takes)
			}
		}
		for _, g := range groups {
			renamed := same("rename "+g.ID, "rename", map[string]any{"id": g.ID, "name": "Other"}, map[string]any{"operation": "updateGroup", "groupId": g.ID, "name": "Other"})
			archived := same("archive "+g.ID, "archive", map[string]any{"id": g.ID}, map[string]any{"operation": "archiveGroup", "groupId": g.ID})
			if slices.Contains(g.May, "rename") != renamed || slices.Contains(g.May, "archive") != archived {
				t.Errorf("%s: the row of the group %s says %q", s.name, g.ID, g.May)
			}
		}
		for _, i := range read(t, s, p, "invitations").Invitations {
			off := same("call off "+i.ID, "callOff", map[string]any{"id": i.ID}, map[string]any{"invitationId": i.ID})
			if slices.Contains(i.May, "callOff") != off {
				t.Errorf("%s: the row of the invitation %s says %q", s.name, i.ID, i.May)
			}
		}
		// The catalogue has the roles that somebody can be invited to.
		found, err := discovery.Read(s.assistant(), p.engine, "appForMe", map[string]any{"app": "people"})
		if err != nil {
			t.Fatal(err)
		}
		var choices []any
		for _, task := range found.App.Tasks {
			for _, in := range task.Inputs {
				if task.Intent == "invite" && in.Name == "role" {
					choices = in.Choices
				}
			}
		}
		for _, role := range []string{"owner", "developer", "admin", "member", "viewer"} {
			opens := same("invite a "+role, "invite", anas(role), map[string]any{"accountId": s.account, "email": "ana@example.test", "role": role})
			for _, g := range groups {
				if g.Kind == "custom" {
					in := same("invite a "+role+" into "+g.ID, "invite", anas(role, g.ID), map[string]any{"accountId": s.account, "email": "ana@example.test", "role": role, "groupId": g.ID})
					opens = opens && in
				}
			}
			if slices.Contains(choices, any(role)) != opens {
				t.Errorf("%s: the catalogue has the roles %v to invite to, and %s is open: %t", s.name, choices, role, opens)
			}
		}
		if taken < 5 || refused < 5 {
			t.Errorf("%s: only %d changes are made and %d refused, so this shows little", s.name, taken, refused)
		}
	}
}

// The Engine changes nothing in a company of which it does not know who owns it, so
// nothing is said to be open there, and no words ask for an approval.
func TestNothingIsOpenInACompanyWithoutAKnownOwner(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner) // as Olive is, so none of the two is the one
	nobodys := account("self", "Example", "", false)
	delete(nobodys.Fields, "ownerUserId")
	p, asked := company(t, s, nobodys, placed("self", "design", me, ""))
	for _, row := range read(t, s, p, "list").People {
		if len(row.May) != 0 {
			t.Errorf("%s may be changed: %q", row.ID, row.May)
		}
	}
	for _, row := range read(t, s, p, "groups").Groups {
		if len(row.May) != 0 {
			t.Errorf("the group %s may be changed: %q", row.ID, row.May)
		}
	}
	if roles := read(t, s, p, "roles").Roles; len(roles) != 0 {
		t.Errorf("the roles %+v may be given", roles)
	}
	// The Engine names roles to invite to all the same.
	if err := answer(t, s.assistant(), p, "inviteSays", anas("viewer"), new(any)); refusedAs(err) != "not allowed" {
		t.Error("inviting into no group:", err)
	}
	for method, args := range sample("self") {
		if err := answer(t, s.assistant(), p, method, args, new(any)); refusedAs(err) != "not allowed" {
			t.Errorf("%s: %v", method, err)
		}
	}
	if made := changesAsked(*asked); len(made) != 0 {
		t.Errorf("the Engine was asked %q", made)
	}
	if err := engineTakes(t, s, p, map[string]any{"operation": "createGroup", "name": "New"}); err == nil || !strings.HasPrefix(err.Error(), "account_owner_required") {
		t.Errorf("the Engine itself says %v", err)
	}
}

// Nobody changes themselves, but that they may leave a group, nor an owner or somebody
// who does not rank below them, and the company's own group stays as it is. The words that a person would
// approve are refused with the change, and the Engine is not asked for it.
func TestWhatNobodyMayDoIsRefusedWithItsWords(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, s := range []setting{inCompany(auth.RoleOwner), inCompany(auth.RoleAdmin)} {
		p, asked := company(t, s)
		for _, c := range []struct {
			method string
			args   map[string]any
			want   string
		}{
			{"setRole", map[string]any{"id": me, "role": "viewer"}, "not allowed"},
			{"setRole", map[string]any{"id": "olive", "role": "admin"}, "not allowed"},
			{"setRole", map[string]any{"id": "mo", "role": "owner"}, "not allowed"},
			{"setRole", map[string]any{"id": "mo", "role": "captain"}, "invalid"},
			{"setRole", map[string]any{"id": "mo", "role": "member"}, "invalid"},
			{"setRole", map[string]any{"id": "nobody", "role": "member"}, "not allowed"},
			{"setRole", map[string]any{"id": "sam", "role": "viewer"}, "not allowed"},
			{"setRole", map[string]any{"id": "carla", "role": "viewer"}, "not allowed"},
			{"setRole", map[string]any{"id": "mo"}, "invalid"},
			{"setRole", map[string]any{"id": "mo", "role": "viewer", "accountId": client}, "invalid"},
			{"add", map[string]any{"id": "design", "person": me}, "not allowed"},
			{"add", map[string]any{"id": "design", "person": "olive"}, "not allowed"},
			{"add", map[string]any{"id": "design", "person": "nobody"}, "not allowed"},
			{"add", map[string]any{"id": "design", "person": "mo"}, "invalid"},
			{"add", map[string]any{"id": "acct-self", "person": "vi"}, "not allowed"},
			{"add", map[string]any{"id": "old", "person": "vi"}, "not allowed"},
			{"add", map[string]any{"id": "crew", "person": "vi"}, "not allowed"},
			{"takeOut", map[string]any{"id": "design", "person": "vi"}, "invalid"},
			{"takeOut", map[string]any{"id": "acct-self", "person": "vi"}, "not allowed"},
			{"takeOut", map[string]any{"id": "acct-self", "person": me}, "not allowed"},
			{"takeOut", map[string]any{"id": "design", "person": me}, "invalid"},
			{"takeOut", map[string]any{"id": "design", "person": "olive"}, "not allowed"},
			{"takeOut", map[string]any{"id": "design", "person": "sam"}, "not allowed"},
			{"rename", map[string]any{"id": "acct-self", "name": "Ours"}, "not allowed"},
			{"rename", map[string]any{"id": "design", "name": "  "}, "invalid"},
			{"rename", map[string]any{"id": "design", "name": "empty"}, "invalid"},
			{"rename", map[string]any{"id": "design", "name": " Design"}, "invalid"},
			{"create", map[string]any{"name": " DESIGN "}, "invalid"},
			{"create", map[string]any{"name": "Des\u200bign"}, "invalid"},
			{"create", map[string]any{"name": "two\nlines"}, "invalid"},
			{"create", map[string]any{"name": strings.Repeat("x", 101)}, "invalid"},
			{"create", map[string]any{"name": 7}, "invalid"},
			{"archive", map[string]any{"id": "acct-self"}, "not allowed"},
			{"archive", map[string]any{"id": "old"}, "not allowed"},
			{"archive", map[string]any{"id": "crew"}, "not allowed"},
			{"callOff", map[string]any{"id": "nothing"}, "not allowed"},
		} {
			for _, method := range []string{c.method, c.method + "Says"} {
				if _, worded := touched[c.method]; !worded && method != c.method {
					continue
				}
				if err := answer(t, s.assistant(), p, method, c.args, new(any)); refusedAs(err) != c.want {
					t.Errorf("%s: %s %v: %v, want it %s", s.name, method, c.args, err, c.want)
				}
			}
		}
		if made := changesAsked(*asked); len(made) != 0 {
			t.Errorf("%s had the Engine asked %q", s.name, made)
		}
	}
}

// Whoever is taken out of a group, or leaves it, gets back what it holds back from
// them. That gives somebody access, and nobody approves it. So an assistant cannot do
// it there, and is told why. The person's own session can. In a client's account a group
// with a list of apps holds back every app that is not on it.
func TestAnAssistantTakesNobodyOutOfAGroupThatHoldsSomethingBack(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, s := range []setting{inCompany(auth.RoleOwner), inClient("admin")} {
		group, in := "design", "mo"
		if s.account == client {
			group, in = "crew", "cem"
		}
		over := granted(group, "read", "app:commerce", "deny")
		over.Fields["active"] = false
		var many []discoverytest.Row
		for i := range 25 {
			many = append(many, granted(group, "read", fmt.Sprintf("app:app%02d", i), "deny"))
		}
		list := func(apps ...string) discoverytest.Row {
			g := groupIn(s.account, group)
			g.Fields["allowedApps"] = append([]string{}, apps...)
			return g
		}
		for _, c := range []struct {
			what  string
			rows  []discoverytest.Row
			says  func(map[string]any) // changes what the Engine says of each group
			holds string
		}{
			{"a list of apps", []discoverytest.Row{list("app:people", "app:interface")}, nil, ofClient(s, "every app that is on no list (its own: Interface, People)")},
			{"a list of no apps", []discoverytest.Row{list()}, nil, ofClient(s, "every app that is on no list (its own is empty)")},
			{"a list and a denial", []discoverytest.Row{list("app:people", "app:interface"), granted(group, "read", "app:commerce", "deny")}, nil,
				cmp.Or(ofClient(s, "Commerce, and every app that is on no list (its own: Interface, People)"), "Commerce")},
			{"a denial", []discoverytest.Row{granted(group, "read", "app:commerce", "deny"), granted(group, "read", "app:work", "allow")}, nil, "Commerce"},
			{"many", many, nil, "App00, App01, App02, App03, App04, App05, App06, App07, App08, App09, App10, App11, App12, App13, App14 and 10 more"},
			{"some without a name", nil, func(g map[string]any) { g["deniesMore"] = 2 }, "2"},
			{"a denial that is over", []discoverytest.Row{over}, nil, ""},
			{"what it gives", []discoverytest.Row{granted(group, "read", "app:work", "allow")}, nil, ""},
		} {
			p, asked := company(t, s, append(c.rows, placed(s.account, group, me, ""))...)
			ask := p.ask
			p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
				rows, err := ask(ctx, statement)
				if c.says != nil && strings.Contains(statement, "accountAccess(") {
					for _, g := range rows[0]["groups"].([]any) {
						c.says(g.(map[string]any))
					}
				}
				return rows, err
			}
			held, args := c.holds != "", map[string]any{"id": group, "person": in}
			groups := read(t, s, p, "groups").Groups
			row := groups[slices.IndexFunc(groups, func(g aGroup) bool { return g.ID == group })]
			if row.HoldsBack == nil || *row.HoldsBack != c.holds || slices.Contains(row.May, "takeOut") == held || !slices.Contains(row.May, "archive") {
				t.Errorf("%s, %s: the group is %+v, want it to hold back %q", s.name, c.what, row, c.holds)
			}
			if may := read(t, s, p, "list").person(in).May; slices.Contains(may, "takeOut") == held {
				t.Errorf("%s, %s: the row of who is in it says %q", s.name, c.what, may)
			}
			want := map[bool]string{true: "people_group_holds_back", false: ""}[held]
			if err := answer(t, s.assistant(), p, "takeOut", args, new(any)); refusedAs(err) != want || (len(changesAsked(*asked)) == 0) != held {
				t.Errorf("%s, %s: taking somebody out: %v, and the Engine was asked %q", s.name, c.what, err, changesAsked(*asked))
			}
			// The assistant is offered it all the same, so that it is told why not.
			found, err := discovery.Read(s.assistant(), p.engine, "appForMe", map[string]any{"app": "people", "recordId": group, "recordType": "group"})
			if err != nil || !slices.ContainsFunc(found.App.Tasks, func(task discovery.Task) bool { return task.Intent == "takeOut" }) {
				t.Errorf("%s, %s: an assistant is offered %+v, %v", s.name, c.what, found.App, err)
			}
			// The person's own session does it.
			if err := answer(t, discoverytest.CallIn(s.role, s.account, nil), p, "takeOut", args, new(any)); err != nil {
				t.Errorf("%s, %s: the person, signed in: %v", s.name, c.what, err)
			}
			if err := answer(t, s.assistant(), p, "takeOut", map[string]any{"id": group, "person": me}, new(any)); refusedAs(err) != want {
				t.Errorf("%s, %s: leaving it: %v", s.name, c.what, err)
			}
			if may := read(t, s, p, "list").person(me).May; len(may) != map[bool]int{true: 0, false: 1}[held] {
				t.Errorf("%s, %s: their own row says %q", s.name, c.what, may)
			}
		}
	}
}

// ofClient is what holds in a client's account alone.
func ofClient(s setting, what string) string {
	if s.account == client {
		return what
	}
	return ""
}

// What the Engine left out of a client's group it did not say either: whether it has a
// list of apps, when it names none. So nobody is asked to approve something about the
// group, no assistant takes anybody out of it, and its row says that it is not known.
func TestAListThatTheEngineDoesNotSpeakOfIsNotKnown(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		setting
		group, in, out string
		apps           []string
		known          bool
	}{
		{inClient("developer"), "crew", "cem", "cid", nil, false},
		{inClient("developer"), "crew", "cem", "cid", []string{"app:interface"}, true},
		{inCompany(auth.RoleOwner), "design", "mo", "vi", nil, true},
	} {
		g := groupIn(c.account, c.group)
		if c.apps != nil {
			g.Fields["allowedApps"] = c.apps
		}
		p, asked := company(t, c.setting, g)
		ask := p.ask
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			if strings.Contains(statement, "accountAccess(") {
				for _, g := range rows[0]["groups"].([]any) {
					delete(g.(map[string]any), "listsApps")
				}
			}
			return rows, err
		}
		what := fmt.Sprintf("%s, %q", c.name, c.apps)
		groups := read(t, c.setting, p, "groups").Groups
		row := groups[slices.IndexFunc(groups, func(g aGroup) bool { return g.ID == c.group })]
		if (row.HoldsBack != nil) != c.known || slices.Contains(row.May, "add") != c.known || slices.Contains(row.May, "archive") != c.known || !slices.Contains(row.May, "rename") {
			t.Errorf("%s: the group's row is %+v", what, row)
		}
		if may := read(t, c.setting, p, "list").person(c.in).May; !c.known && slices.Contains(may, "takeOut") {
			t.Errorf("%s: the row of who is in it says %q", what, may)
		}
		for method, args := range map[string]map[string]any{"addSays": {"id": c.group, "person": c.out}, "archiveSays": {"id": c.group}} {
			if err := answer(t, c.assistant(), p, method, args, new(any)); (err == nil) != c.known || !c.known && !strings.HasPrefix(refusedAs(err), "failed: ") {
				t.Errorf("%s: %s: %v", what, method, err)
			}
		}
		if c.known {
			continue
		}
		args := map[string]any{"id": c.group, "person": c.in}
		if err := answer(t, c.assistant(), p, "takeOut", args, new(any)); !strings.HasPrefix(refusedAs(err), "failed: ") || len(changesAsked(*asked)) != 0 {
			t.Errorf("%s: an assistant takes somebody out: %v, and the Engine was asked %q", what, err, changesAsked(*asked))
		}
		if err := answer(t, discoverytest.CallIn(c.role, c.account, nil), p, "takeOut", args, new(any)); err != nil {
			t.Errorf("%s: the person takes somebody out, signed in: %v", what, err)
		}
	}
}

// The Engine is asked for exactly the change, in the account of the session, with
// the revision that it was judged by. Words ask it for none.
func TestTheEngineIsAskedForExactlyTheChange(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, asked := company(t, s, invited("self", "vic", "viewer", "viewer", "design"))
	for _, c := range []struct {
		method string
		args   map[string]any
		want   string
	}{
		{"setRole", map[string]any{"id": "mo", "role": "admin"}, `operation: "members", revision: "r1", role: "admin", userIds: ["mo"]`},
		{"add", map[string]any{"id": "design", "person": "vi"}, `groupId: "design", operation: "groupMembers", revision: "r1", userIds: ["vi"]`},
		{"takeOut", map[string]any{"id": "design", "person": "mo"}, `groupId: "design", operation: "groupMembers", remove: true, revision: "r1", userIds: ["mo"]`},
		{"create", map[string]any{"name": " Night  shift "}, `name: "Night shift", operation: "createGroup", revision: "r1"`},
		{"rename", map[string]any{"id": "design", "name": "design"}, `groupId: "design", name: "design", operation: "updateGroup", revision: "r1"`},
		{"archive", map[string]any{"id": "design"}, `groupId: "design", operation: "archiveGroup", revision: "r1"`},
	} {
		*asked = nil
		var done struct {
			ID string
			OK bool
		}
		err := answer(t, s.assistant(), p, c.method, c.args, &done)
		want := []string{`builtin accountAccessUpdate(accountId: "self", ` + c.want + `)`}
		if err != nil || !done.OK || (done.ID != "") != (c.method == "create") || !slices.Equal(changesAsked(*asked), want) {
			t.Errorf("%s: %+v, %v, and the Engine was asked %q, want %q", c.method, done, err, changesAsked(*asked), want)
		}
		if _, worded := touched[c.method]; !worded {
			continue
		}
		*asked = nil
		if err := answer(t, s.assistant(), p, c.method+"Says", c.args, new(words)); err != nil || len(changesAsked(*asked)) != 0 {
			t.Errorf("the words of %s: %v, and the Engine was asked %q", c.method, err, changesAsked(*asked))
		}
	}
}

// An invitation is called off by its id. The Engine reaches none of another account, and
// needs no revision for it. One that is gone by then is refused as any other that is not
// there.
func TestAnInvitationIsCalledOff(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		setting
		open discoverytest.Row
	}{
		{inCompany(auth.RoleOwner), invited("self", "vic", "viewer", "viewer", "design")},
		{inCompany(auth.RoleAdmin), invited("self", "vic", "developer", "developer")},
		{inClient("admin"), invited(client, "vic", "admin", "viewer", "acct-"+client)},
	} {
		kept := &approvals{}
		p, asked := companyWith(t, c.setting, kept, c.open)
		err, want := answer(t, c.assistant(), p, "callOff", map[string]any{"id": "vic"}, new(any)), []string{`builtin personInvitationCallOff(invitationId: "vic")`}
		if err != nil || !slices.Equal(changesAsked(*asked), want) || len(kept.trail) == 0 {
			t.Errorf("%s: %v, the Engine was asked %q, and has on record %+v", c.name, err, changesAsked(*asked), kept.trail)
		}
		ask := p.ask
		for _, code := range []string{"invitation_not_found", "account_owner_invitation_refused"} {
			p.ask = failing(ask, "personInvitationCallOff", &memql.BuiltinRefusal{Status: 5, Code: code})
			if err := answer(t, c.assistant(), p, "callOff", map[string]any{"id": "vic"}, new(any)); refusedAs(err) != "not allowed" {
				t.Errorf("%s: %s is passed on as %v", c.name, code, err)
			}
		}
		// Without a code it is not known whether it was called off. Nobody is told then
		// that they may not, or that it is done.
		for said, want := range map[error]string{
			errors.New("identity.personInvitationCallOff: the storage is away (audit 1)"): "people_not_called_off",
			context.DeadlineExceeded: "failed: " + context.DeadlineExceeded.Error(),
			context.Canceled:         "failed: " + context.Canceled.Error(),
		} {
			p.ask = failing(ask, "personInvitationCallOff", said)
			if err := answer(t, c.assistant(), p, "callOff", map[string]any{"id": "vic"}, new(any)); refusedAs(err) != want || strings.Contains(err.Error(), "storage") {
				t.Errorf("%s: %v is passed on as %v", c.name, said, err)
			}
		}
		// Where the Engine says itself that it could not read what this goes by, the
		// invitation is as it was, and they are told to try again.
		for _, said := range []error{
			&memql.BuiltinRefusal{Status: 14, Code: "account_access_unavailable", Sentence: "the storage is away"},
			&memql.BuiltinRefusal{Status: 14, Code: "group_read_failed", Sentence: "the storage is away"},
			&verifier.StandingUnavailableError{Err: errors.New("the storage is away")},
		} {
			p.ask = failing(ask, "personInvitationCallOff", said)
			if err := answer(t, c.assistant(), p, "callOff", map[string]any{"id": "vic"}, new(any)); !discoverytest.TriesAgain(err) || refusedAs(err) != "failed: "+err.Error() {
				t.Errorf("%s: %v is passed on as %v", c.name, said, err)
			}
		}
	}
}

// Before it changes who may do what, the Engine asks whether whoever calls still has their
// session. When that cannot be read it changes nothing. They are told that, for every
// change that this app makes, and not that it failed or that nobody knows.
func TestWhoseSessionCouldNotBeReadIsToldThatNothingWasDone(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleAdmin)
	kept := &approvals{mail: true}
	p, _ := companyWith(t, s, kept, invited("self", "vic", "viewer", "viewer"))
	away := auth.ContextWithCredentialStanding(s.assistant(), discoverytest.Person, func() error {
		return &verifier.StandingUnavailableError{Err: errors.New("the storage is away")}
	})
	for name, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"peopleGroupAdd":    {map[string]any{"id": "design", "person": "vi"}, ""},
		"peopleGroupCreate": {map[string]any{"name": "Printing"}, ""},
		"peopleSetRole":     {map[string]any{"id": "mo", "role": "viewer"}, ""},
		"peopleCallOff":     {map[string]any{"id": "vic"}, ""},
		// The Engine's own words are kept back, as the link could be in them.
		"peopleInvite": {map[string]any{"email": "ana@example.test", "role": "viewer"}, "people_not_invited"},
	} {
		if _, err := discoverytest.Builtin(away, p.engine, name, c.args); err == nil || c.want == "" && !discoverytest.TriesAgain(err) || c.want != "" && refusedAs(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
		// Nothing else is in the way.
		if _, err := discoverytest.Builtin(s.assistant(), p.engine, name, c.args); err != nil {
			t.Errorf("%s, with the session there: %v", name, err)
		}
	}
}

// Somebody else can change the company between the look at it and the change. It is
// looked at again then, and judged again. When that goes on, nothing was changed,
// and whoever asked is told so.
func TestAChangeIsJudgedAgainWhenTheCompanyChanged(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, asked := company(t, s)
	ask := p.ask
	args := map[string]any{"id": "design", "person": "vi"}
	busy := func(times int, meanwhile func(map[string]any)) asker {
		return func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			if strings.Contains(statement, "accountAccessUpdate(") && times > 0 {
				times--
				return nil, errors.New("account_access_changed: refresh before saving this change")
			}
			if strings.Contains(statement, "accountAccess(") && len(changesAsked(*asked)) > 0 && meanwhile != nil {
				meanwhile(rows[0])
			}
			return rows, err
		}
	}
	p.ask = busy(1, nil)
	if err := answer(t, s.assistant(), p, "add", args, new(any)); err != nil || len(changesAsked(*asked)) != 2 {
		t.Errorf("after one change of somebody else: %v, asked %q", err, changesAsked(*asked))
	}
	*asked = nil
	p.ask = busy(1, func(roster map[string]any) { roster["canManageMembers"], roster["actorRole"] = false, "member" })
	if err := answer(t, s.assistant(), p, "add", args, new(any)); refusedAs(err) != "not allowed" || len(changesAsked(*asked)) != 1 {
		t.Errorf("after they lost their role: %v, asked %q", err, changesAsked(*asked))
	}
	*asked = nil
	p.ask = busy(100, nil)
	if err := answer(t, s.assistant(), p, "add", args, new(any)); refusedAs(err) != "people_changed_meanwhile" || len(changesAsked(*asked)) > 5 {
		t.Errorf("while it goes on changing: %v, asked %d times", err, len(changesAsked(*asked)))
	}
}

// What the Engine refuses is refused, since it changed nothing then. What it could
// not do is a failure, and an assistant is not told that it may not.
func TestWhatTheEngineRefusesIsRefused(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s)
	ask := p.ask
	broken := errors.New("the storage is away")
	for said, want := range map[error]string{
		errors.New("account_member_refused: you can manage only roles below your own"): "not allowed",
		errors.New("account_access_refused: this person is not active"):                "not allowed",
		errors.New("account_group_refused"):                                            "not allowed",
		errors.New("account_member_unavailable: select an active person"):              "not allowed",
		memql.ErrCapabilityNotHeld:                                                     "not allowed",
		broken:                                                                         "failed: " + broken.Error(),
		fmt.Errorf("account_access: recording a changed role: %w", broken):             "failed: account_access: recording a changed role: " + broken.Error(),
	} {
		p.ask = failing(ask, "accountAccessUpdate", said)
		if err := answer(t, s.assistant(), p, "add", map[string]any{"id": "design", "person": "vi"}, new(any)); refusedAs(err) != want || discoverytest.TriesAgain(err) {
			t.Errorf("%q is passed on as %v", said, err)
		}
	}
	// Where the Engine says itself that it could not read what a change goes by, it
	// made none, and whoever asked is told to try again.
	for _, code := range []string{"account_access_unavailable", "membership_read_failed"} {
		said := &memql.BuiltinRefusal{Status: 14, Code: code, Sentence: "the account could not be read just now; try again: " + broken.Error()}
		for _, operation := range []string{"accountAccess", "accountAccessUpdate"} {
			p.ask = failing(ask, operation, said)
			if err := answer(t, s.assistant(), p, "add", map[string]any{"id": "design", "person": "vi"}, new(any)); !discoverytest.TriesAgain(err) || refusedAs(err) != "failed: "+err.Error() {
				t.Errorf("%s of %s is passed on as %v", code, operation, err)
			}
		}
	}
}

// byALink is whoever asks as the Engine keeps somebody whom the link of an invitation let
// in, and whose address nobody has shown to be theirs yet.
func byALink(s setting) discoverytest.Row {
	row := somebody(me, "A Person", string(s.role))
	row.Fields["letInBy"] = "an-invitation"
	return row
}

// Somebody who came in by the link of an invitation, and whose address nobody has shown to
// be theirs yet, manages nobody. The Engine refuses them every change of others, and they are
// told in one sentence what to do about it, before anybody approves anything. It lets them
// leave a group and call an invitation off, and so does this app.
func TestWhoeverHasNotShownTheirAddressIsToldWhatToDo(t *testing.T) {
	discoverytest.RolesDecide(t)
	const says = "Sign in once by email or with your work account first: until then you can't invite people or change what others may do."
	for _, s := range managers {
		calls := sample(s.account)
		group := calls["add"]["id"].(string)
		p, asked := company(t, s, byALink(s), placed(s.account, group, me, ""), invited(s.account, "vic", "viewer", "viewer", group))
		calls["callOff"] = map[string]any{"id": "vic"}
		told := func(what string, err error) {
			t.Helper()
			var refusal *memql.BuiltinRefusal
			if !errors.As(err, &refusal) || refusal.Code != "people_own_address_not_shown" || refusal.Status != permissionDenied || refusal.Sentence != says {
				t.Errorf("%s, %s: the refusal is passed on as %#v", s.name, what, err)
			}
		}
		// Who has no role on the instance that lets people in could not invite afterwards either.
		admits := s.account == client || s.role != auth.RoleWriter
		for method, args := range calls {
			_, err := p.run(s.assistant(), method, args)
			switch {
			case method == "callOff":
				if err != nil {
					t.Errorf("%s: calling off: %v", s.name, err)
				}
			case strings.HasPrefix(method, "invite") && !admits:
				if refusedAs(err) != "not allowed" {
					t.Errorf("%s, %s: %v", s.name, method, err)
				}
			default:
				told(method, err)
			}
		}
		if made := changesAsked(*asked); !slices.Equal(made, []string{`builtin personInvitationCallOff(invitationId: "vic")`}) || slices.ContainsFunc(*asked, func(s string) bool { return strings.Contains(s, "personInviteCheck") }) {
			t.Errorf("%s: the Engine was asked %q", s.name, made)
		}
		if err := answer(t, s.assistant(), p, "takeOut", map[string]any{"id": group, "person": me}, new(any)); err != nil {
			t.Errorf("%s: leaving a group: %v", s.name, err)
		}
		// What they could not do anyway is refused as before: signing in would not help.
		for method, args := range map[string]map[string]any{"setRoleSays": {"id": "olive", "role": "viewer"}, "inviteSays": anas("owner"), "archiveSays": {"id": "acct-" + s.account}} {
			if err := answer(t, s.assistant(), p, method, args, new(any)); refusedAs(err) != "not allowed" {
				t.Errorf("%s, %s %v: %v", s.name, method, args, err)
			}
		}
		if err := answer(t, s.assistant(), p, "renameSays", map[string]any{"id": group, "name": ""}, new(any)); refusedAs(err) != "invalid" {
			t.Errorf("%s: a group without a name: %v", s.name, err)
		}

		// When it did not say of them that it is so, as while it changes, its own refusal is
		// heard, in the same sentence and not in its text.
		ask := p.ask
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			if err == nil && strings.Contains(statement, "accountAccess(") {
				for _, m := range rows[0]["people"].([]any) {
					delete(m.(map[string]any), "addressNotShown")
				}
				rows[0]["invites"] = []any{"member", "viewer"}
			}
			return rows, err
		}
		for method, args := range calls {
			// The other words ask the Engine nothing about the change.
			if asks := !strings.HasSuffix(method, "Says") || method == "inviteSays"; asks && method != "callOff" && (admits || !strings.HasPrefix(method, "invite")) {
				_, err := p.run(s.assistant(), method, args)
				told(method+" without the mark", err)
			}
		}
	}
	s := inCompany(auth.RoleOwner) // as Olive is, so nobody knows which of the two it is
	nobodys := account("self", "Example", "", false)
	delete(nobodys.Fields, "ownerUserId")
	p, _ := company(t, s, nobodys, byALink(s))
	if err := answer(t, s.assistant(), p, "inviteSays", anas("viewer"), new(any)); refusedAs(err) != "not allowed" {
		t.Errorf("inviting where nobody knows the owner: %v", err)
	}
}

// The Engine marks such a person among the people of the company, which every question
// reads anyway. So no row says that they may do what would be refused, and nothing more is
// read for that. The catalogue offers them all the same what it offers without the mark, with
// the same roles to invite to: what it leaves out is refused before this app is asked, and
// nobody would hear what to do.
func TestWhoeverHasNotShownTheirAddressIsOfferedWhatSaysWhy(t *testing.T) {
	discoverytest.RolesDecide(t)
	// The instance can have made a role itself. One below an administrator's may let people into
	// it, and one above may not, whoever has it.
	greeter, planner := apart("admin"), apart("admin")
	greeter.name, greeter.role = "an admin of a company apart, who may let people into the instance", "greeter"
	planner.name, planner.role = "an admin of a company apart, who may not", "planner"
	its := []discoverytest.Row{ownRole("greeter", 150), ownRole("planner", 250), permitted("greeter", "create", "admission")}
	for _, role := range []string{"greeter", "planner"} {
		its = append(its, permitted(role, "read", "data"), permitted(role, "create", "data"), permitted(role, "read", "app:interface"),
			permitted(role, "read", "app:people"), permitted(role, "execute", "app:people/manage"))
	}
	for _, s := range append(slices.Clone(managers), greeter, planner) {
		in := sample(s.account)["setRole"]["id"].(string)
		group := sample(s.account)["add"]["id"].(string)
		rows := append(slices.Clone(its), placed(s.account, group, me, ""), invited(s.account, "vic", "viewer", "viewer", group))
		offered := func(p *provider) (found []string) {
			t.Helper()
			for _, target := range []map[string]any{{"app": "people"}, {"app": "people", "recordType": "person", "recordId": in}, {"app": "people", "recordType": "group", "recordId": group}, {"app": "people", "recordType": "invitation", "recordId": "vic"}} {
				answer, err := discovery.Read(s.assistant(), p.engine, "appForMe", target)
				if err != nil {
					t.Fatal(err)
				}
				for _, task := range answer.App.Tasks {
					of := fmt.Sprint(target["recordId"], " ", task.ID)
					for _, in := range task.Inputs {
						of += fmt.Sprint(" ", in.Choices)
					}
					found = append(found, of)
				}
			}
			return found
		}
		p, asked := company(t, s, rows...)
		without := offered(p)
		if s.account == client && !slices.ContainsFunc(without, func(of string) bool { return strings.Contains(of, "peopleInvite.invite") }) || !slices.ContainsFunc(without, func(of string) bool { return strings.Contains(of, "peopleGroupCreate.create") }) {
			t.Fatalf("%s: without the mark %q is offered, so this shows little", s.name, without)
		}
		if invites := slices.ContainsFunc(without, func(of string) bool { return strings.Contains(of, "peopleInvite.invite") }); s.role == greeter.role && !invites || s.role == planner.role && invites {
			t.Fatalf("%s: without the mark %q is offered", s.name, without)
		}
		*asked = nil
		read(t, s, p, "list")
		read(t, s, p, "groups")
		reads := slices.Clone(*asked)

		p, asked = company(t, s, append(rows, byALink(s))...)
		if with := offered(p); !slices.Equal(with, without) {
			t.Errorf("%s: with the mark they are offered\n%q, and without it\n%q", s.name, with, without)
		}
		*asked = nil
		people, groups := read(t, s, p, "list").People, read(t, s, p, "groups").Groups
		if !slices.Equal(*asked, reads) {
			t.Errorf("%s: with the mark the Engine is asked %q, and without it %q", s.name, *asked, reads)
		}
		for _, row := range people {
			if want := map[bool][]string{true: {"takeOut"}, false: {}}[row.ID == me]; !slices.Equal(row.May, want) {
				t.Errorf("%s: %s says %q, want %q", s.name, row.ID, row.May, want)
			}
		}
		for _, row := range groups {
			if want := map[bool][]string{true: {"takeOut"}, false: {}}[row.ID == group]; !slices.Equal(row.May, want) {
				t.Errorf("%s: the group %s says %q, want %q", s.name, row.ID, row.May, want)
			}
		}
		if roles := read(t, s, p, "roles").Roles; len(roles) != 0 {
			t.Errorf("%s: they may give %+v", s.name, roles)
		}
		if rows := read(t, s, p, "invitations").Invitations; len(rows) != 1 || !slices.Equal(rows[0].May, []string{"callOff"}) {
			t.Errorf("%s: the invitations are %+v", s.name, rows)
		}
		// Nor may they leave a group that holds something back, or of which nobody knows that.
		for what, says := range map[string]func(map[string]any){"holds something back": func(g map[string]any) { g["denies"] = []any{"Commerce"} }, "is not known": func(g map[string]any) { delete(g, "listsApps") }} {
			if what == "is not known" && s.account != client {
				continue // there a list of apps decides nothing
			}
			p, _ = company(t, s, append(rows, byALink(s))...)
			ask := p.ask
			p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
				rows, err := ask(ctx, statement)
				if strings.Contains(statement, "accountAccess(") {
					for _, g := range rows[0]["groups"].([]any) {
						says(g.(map[string]any))
					}
				}
				return rows, err
			}
			for _, row := range read(t, s, p, "groups").Groups {
				if len(row.May) != 0 {
					t.Errorf("%s: the group %s says %q (%s)", s.name, row.ID, row.May, what)
				}
			}
		}
		// Of somebody else it says nothing about what whoever asks may do.
		p, _ = company(t, s, its...)
		cameByALink(p, in)
		if row := read(t, s, p, "list").person(in); !slices.Contains(row.May, "setRole") {
			t.Errorf("%s: with the mark on somebody else, they say %q", s.name, row.May)
		}
	}
}

// Every method answers a person, and an assistant of theirs where a task is
// offered. A badge, the cluster itself and a try of somebody else's role get
// nothing from any.
func TestNobodyButAPersonIsAnswered(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	// Without an approval the link of an invitation goes by email alone.
	p, asked := companyWith(t, s, &approvals{mail: true})
	calls := sample("self")
	for _, method := range []string{"list", "groups", "invitations", "roles"} {
		calls[method] = nil
	}
	// What is there only where places decide is asked beside these: TestWhoSeesToTheTeam,
	// TestOnlyTheOwnerIsToldWhoCameOver, TestWhoReadsOfThemselves.
	delete(calls, "teamInvite")
	if len(calls)+len(teamReads)+len(teamAsks)+len(teamWords)+4 != len(p.Capabilities()) {
		t.Fatalf("%d methods are tried, and there are %d", len(calls), len(p.Capabilities()))
	}
	for method, args := range calls {
		if _, err := p.run(discoverytest.CallIn(s.role, "self", nil), method, args); err != nil && method != "callOff" {
			t.Errorf("%s of the person: %v", method, err)
		}
	}
	*asked = nil
	for who, ctx := range map[string]context.Context{
		"a badge":     discoverytest.CallIn(s.role, "self", map[string]any{"class": "badge"}),
		"a role test": discoverytest.CallIn(s.role, "self", map[string]any{"class": auth.RoleTestClass}),
		"the cluster": auth.ContextWithSystemActor(discoverytest.CallIn(s.role, "self", nil), "test"),
		"nobody":      context.Background(),
	} {
		for method, args := range calls {
			if _, err := p.run(ctx, method, args); refusedAs(err) != "not allowed" {
				t.Errorf("%s of %s: %v", method, who, err)
			}
		}
	}
	if len(*asked) != 0 {
		t.Errorf("the Engine was asked %q", *asked)
	}
}
