package people

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// wordsOf are what a person reads before they approve a change.
func wordsOf(t *testing.T, s setting, p *provider, method string, args map[string]any) words {
	t.Helper()
	var got words
	if err := answer(t, s.assistant(), p, method+"Says", args, &got); err != nil {
		t.Fatal(method, args, err)
	}
	if strings.Contains(fmt.Sprint(got), "MemQL") {
		t.Errorf("the words name the product: %+v", got)
	}
	return got
}

// The words name whom the change is about, as the Engine knows them, by name and
// address, and say what it gives or ends.
func TestTheWordsSayWhatIsApproved(t *testing.T) {
	discoverytest.RolesDecide(t)
	company1, client1, apart1 := inCompany(auth.RoleOwner), inClient("developer"), apart("developer")
	for _, c := range []struct {
		setting
		method string
		args   map[string]any
		want   words
	}{
		{company1, "setRole", map[string]any{"id": "mo", "role": "admin"}, words{`Make "Mo" (mo@example.test) an admin of "Example".`, []string{
			"Role now: member.", "Admin: runs the company's apps, and manages its members and viewers.", "The role is for this company and the whole system here. It gives them no role in its clients' companies."}}},
		{company1, "setRole", map[string]any{"id": "lee", "role": "viewer"}, words{`Make "Lee" (lee@example.test) a viewer of "Example".`, []string{
			`Role now: "lead", a role that was made here.`, "Viewer: looks at the apps that are open to them, and manages nobody.", "The role is for this company and the whole system here. It gives them no role in its clients' companies.",
			"Machines that they connected may stop working here, for them as well."}}},
		{company1, "setRole", map[string]any{"id": "dora", "role": "admin"}, words{`Make "Dora" (dora@example.test) an admin of "Example".`, []string{
			"Role now: developer.", "Admin: runs the company's apps, and manages its members and viewers.", "The role is for this company and the whole system here. It gives them no role in its clients' companies.",
			"Machines that they lent to others may stop working for those."}}},
		{client1, "setRole", map[string]any{"id": "cato", "role": "member"}, words{`Make "Cato" (cato@example.test) a member of "Client".`, []string{
			"Role now: admin.", "Member: works in the apps that are open to them, and manages nobody."}}},
		{apart1, "setRole", map[string]any{"id": "mo", "role": "admin"}, words{`Make "Mo" (mo@example.test) an admin of "Example".`, []string{
			"Role now: member.", "Admin: runs the company's apps, and manages its members and viewers."}}},
		{company1, "add", map[string]any{"id": "design", "person": "vi"}, words{`Put "Vi" (vi@example.test) into the group "Design" of "Example".`, []string{
			"They get what is shared with the group, now and later."}}},
		{company1, "rename", map[string]any{"id": "design", "name": " Night  shift "}, words{`Rename the group "Design" of "Example" to "Night shift".`, []string{
			"Who is in it and what is shared with it stay the same."}}},
		{company1, "archive", map[string]any{"id": "design"}, words{`Archive the group "Design" of "Example". It cannot be brought back here. Its people stay in the company.`, []string{
			"They lose what is shared with the group.", `In the group now: "Ada", "Mo" and 1 more.`}}},
		{company1, "archive", map[string]any{"id": "empty"}, words{`Archive the group "Empty" of "Example". It cannot be brought back here. Its people stay in the company.`, []string{
			"They lose what is shared with the group.", "Nobody is in the group now."}}},
	} {
		p, _ := company(t, c.setting)
		if got := wordsOf(t, c.setting, p, c.method, c.args); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s, %s %v:\n%+v, want\n%+v", c.name, c.method, c.args, got, c.want)
		}
	}
}

// cameByALink has the Engine say of somebody what it says when they came in by the link of
// an invitation, and nobody has shown yet that the address they have here is theirs.
func cameByALink(p *provider, id string) {
	ask := p.ask
	p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
		rows, err := ask(ctx, statement)
		if strings.Contains(statement, "accountAccess(") {
			for _, m := range rows[0]["people"].([]any) {
				if m := m.(map[string]any); m["id"] == id {
					m["addressNotShown"] = true
				}
			}
		}
		return rows, err
	}
}

// Whoever has the link of an invitation is let in, so their address and their name can be
// somebody else's. Who approves something for that one person reads it. All else that the
// words say has room beside it, also where there is a line for everything.
func TestTheWordsSayWhoseAddressNobodyHasShown(t *testing.T) {
	discoverytest.RolesDecide(t)
	const says = "They came in by a link, and nobody has shown that the address is theirs, so it could be somebody else."
	twin := func(in, id, name string) []discoverytest.Row {
		g := groupIn(in, id)
		g.Fields["allowedApps"] = []string{"app:interface"}
		return []discoverytest.Row{g, granted(id, "read", "app:work", "allow"), granted(id, "read", "app:commerce", "deny"), group(in, "twin", name)}
	}
	for _, c := range []struct {
		setting
		who    string
		method string
		args   map[string]any
		more   []discoverytest.Row
		want   words
	}{
		{inCompany(auth.RoleOwner), "dora", "setRole", map[string]any{"id": "dora", "role": "admin"}, nil, words{`Make "Dora" (dora@example.test) an admin of "Example". ` + says, []string{
			"Role now: developer.", "Admin: runs the company's apps, and manages its members and viewers.", "The role is for this company and the whole system here. It gives them no role in its clients' companies.",
			"Machines that they lent to others may stop working for those."}}},
		{inClient("developer"), "cato", "setRole", map[string]any{"id": "cato", "role": "member"}, nil, words{`Make "Cato" (cato@example.test) a member of "Client". ` + says, []string{
			"Role now: admin.", "Member: works in the apps that are open to them, and manages nobody."}}},
		{inCompany(auth.RoleOwner), "vi", "add", map[string]any{"id": "design", "person": "vi"}, nil, words{`Put "Vi" (vi@example.test) into the group "Design" of "Example".`, []string{
			says, "They get what is shared with the group, now and later."}}},
		{inCompany(auth.RoleOwner), "vi", "add", map[string]any{"id": "design", "person": "vi"}, twin("self", "design", "Design"), words{`Put "Vi" (vi@example.test) into the group "Design" of "Example".`, []string{
			says, "They get what is shared with the group, now and later, and: Work.", `Another group has this name. This one has the id "design".`, "The group holds back from them: Commerce."}}},
		{inClient("developer"), "cid", "add", map[string]any{"id": "crew", "person": "cid"}, twin(client, "crew", "Crew"), words{`Put "Cid" (cid@example.test) into the group "Crew" of "Client".`, []string{
			says, "They get what is shared with the group, now and later, and: Work.", `Another group has this name. This one has the id "crew".`,
			"The group holds back from them: Commerce, and every app that is on no list (its own: Interface)."}}},
	} {
		p, _ := company(t, c.setting, c.more...)
		cameByALink(p, "somebody else")
		if got := wordsOf(t, c.setting, p, c.method, c.args); strings.Contains(fmt.Sprint(got), "by a link") {
			t.Errorf("%s, %s %v says %+v of somebody of whom the Engine says nothing", c.name, c.method, c.args, got)
		}
		cameByALink(p, c.who)
		var list any
		if err := answer(t, c.setting.assistant(), p, "list", nil, &list); err != nil || strings.Contains(fmt.Sprint(list), "NotShown") {
			t.Errorf("%s: the list says it too, %v: %v", c.name, err, list)
		}
		if got := wordsOf(t, c.setting, p, c.method, c.args); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s, %s %v:\n%+v, want\n%+v", c.name, c.method, c.args, got, c.want)
		}
	}
}

// Somebody's machines work only as long as Fleet is open to them, by the Engine's rules.
// So the words of another role say when they may stop, in the instance's own company and
// in a client's account that has Fleet.
func TestTheWordsSayWhenMachinesMayStop(t *testing.T) {
	discoverytest.RolesDecide(t)
	const stops = "Machines that they connected may stop working here, for them as well."
	fleet := account(client, "Client", "carla", false)
	fleet.Fields["allowedApps"] = []string{"app:people", "app:fleet"}
	crew := groupIn(client, "crew")
	crew.Fields["allowedApps"] = []string{"app:fleet"}
	holds := func(role string) []discoverytest.Row {
		return []discoverytest.Row{{Kind: "v1:rbac:capability", ID: "machines", Fields: map[string]any{"roleSlug": role, "verb": "execute", "resourceType": "app:fleet/machines"}}}
	}
	staff := placed(client, "acct-"+client, "dora", "admin")
	for _, c := range []struct {
		name string
		setting
		as        auth.Role // on the instance
		who, role string
		rows      []discoverytest.Row
		has, had  bool // whether machines are open to them with the role, and before
		says      bool
	}{
		{"a client's member in a group with Fleet", inClient("developer"), auth.RoleReader, "cem", "viewer", []discoverytest.Row{fleet, crew}, false, true, true},
		{"the same as an administrator", inClient("developer"), auth.RoleReader, "cem", "admin", []discoverytest.Row{fleet, crew}, true, true, false},
		{"a client's administrator", inClient("developer"), auth.RoleReader, "cato", "member", []discoverytest.Row{fleet}, false, true, true},
		{"a client's viewer", inClient("developer"), auth.RoleReader, "cid", "member", []discoverytest.Row{fleet}, false, false, false},
		{"a client without Fleet", inClient("developer"), auth.RoleReader, "cato", "viewer", nil, false, false, false},
		{"the instance's staff at a client as a viewer", inClient("developer"), auth.RoleDeveloper, "dora", "viewer", append(holds("developer"), fleet, staff), false, true, true},
		{"the same as a member", inClient("developer"), auth.RoleDeveloper, "dora", "member", append(holds("developer"), fleet, staff), true, true, false},
		{"the instance's staff in a company with an owner of its own", apart("developer"), auth.RoleAdmin, "ada", "viewer", holds("admin"), false, true, true},
		{"the same as a member", apart("developer"), auth.RoleAdmin, "ada", "member", holds("admin"), true, true, false},
		{"anybody else there, who has it from their role on the instance", apart("developer"), auth.RoleWriter, "mo", "viewer", holds("user"), false, true, true},
	} {
		open := func(rows ...discoverytest.Row) bool {
			p, _ := company(t, c.setting, append(slices.Clone(c.rows), rows...)...)
			ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": c.who, "sid": "s2"}), &auth.AccessContext{UserId: c.who, Role: c.as})
			ctx = auth.ContextWithSessionAccount(ctx, c.who, auth.SessionAccount{Account: c.account, SetBy: auth.SessionAccountConnection})
			return p.engine.OrganizationCapable(ctx, c.account, auth.VerbExecute, "app:fleet/machines")
		}
		if had, has := open(), open(placed(c.account, "acct-"+c.account, c.who, c.role)); had != c.had || has != c.has {
			t.Errorf("%s: machines are open to them: %v, and as %s: %v", c.name, had, c.role, has)
		}
		p, _ := company(t, c.setting, c.rows...)
		if got := wordsOf(t, c.setting, p, "setRole", map[string]any{"id": c.who, "role": c.role}).Details; slices.Contains(got, stops) != c.says || len(got) > 4 {
			t.Errorf("%s: the words of making them %s say %q", c.name, c.role, got)
		}
	}
}

// Whoever is put into a group gets what its grants give, and loses what those hold
// back, whatever their role gives them. Whoever is in one that is archived loses the
// one and gets the other back. A list of apps on the group itself decides something in
// a client's account alone: there whoever is on a list opens only what a list of theirs
// names, but for those who manage the people, and the staff of the instance.
func TestTheWordsNameWhatAGroupGivesAndHoldsBack(t *testing.T) {
	discoverytest.RolesDecide(t)
	const add, both = "They get what is shared with the group, now and later.", "Its people open only apps on a list of theirs. This group's list: Interface, People."
	grants := func(group string) []discoverytest.Row {
		return []discoverytest.Row{granted(group, "read", "app:people", "allow"), granted(group, "read", "app:whole-sale", "allow")}
	}
	denies := func(group string) []discoverytest.Row {
		return []discoverytest.Row{granted(group, "read", "app:commerce", "deny"), granted(group, "read", "app:people", "deny")}
	}
	for _, c := range []struct {
		name, method string
		setting
		who  string // or Vi, and Cid in a client's account
		apps []string
		rows func(group string) []discoverytest.Row
		want []string
	}{
		{"nothing", "add", inCompany(auth.RoleAdmin), "", nil, nil, []string{add}},
		{"nothing, for a client", "add", inClient("admin"), "", nil, nil, []string{add}},
		{"a grant", "add", inCompany(auth.RoleAdmin), "", nil, func(group string) []discoverytest.Row {
			return []discoverytest.Row{granted(group, "read", "app:deployables", "allow"), granted(group, "execute", "app:people/manage", "allow"), granted("empty", "read", "app:work", "allow")}
		}, []string{add, "The group gives: Deployables, People: manage."}},
		{"a denial", "add", inClient("admin"), "", nil, denies, []string{add, "The group holds back from them: Commerce, People."}},
		{"a list in the instance's own company", "add", inCompany(auth.RoleAdmin), "", []string{"app:deployables"}, nil, []string{add}},
		{"a list in a client's account", "add", inClient("admin"), "", []string{"app:people", "app:interface"}, nil, []string{add, both}},
		{"a list and grants", "add", inClient("admin"), "", []string{"app:people", "app:interface"}, grants, []string{
			"They get what is shared with the group, now and later, and: People, Whole sale.", both}},
		{"a list and denials", "add", inClient("admin"), "", []string{"app:people", "app:interface"}, denies, []string{add, "The group holds back from them: Commerce, People.", both}},
		{"a list with nothing on it", "add", inClient("admin"), "", []string{}, nil, []string{add, "Its people open only apps on a list of theirs. This group's list is empty."}},
		{"a list with an app that has no name", "add", inClient("admin"), "", []string{"app:--"}, nil, []string{add, "Its people open only apps on a list of theirs. This group's list: An app without a name."}},
		{"a list for an administrator", "add", inClient("developer"), "cato", []string{"app:interface"}, nil, []string{add, "The group's list of apps does not bind them in their role: Interface."}},
		{"a list for the instance's staff", "add", inClient("admin"), "dora", []string{"app:interface"}, func(string) []discoverytest.Row {
			return []discoverytest.Row{placed(client, "acct-"+client, "dora", "member")}
		}, []string{add, "The group's list of apps does not bind them in their role: Interface."}},
		{"more than fits", "add", inCompany(auth.RoleAdmin), "", nil, func(group string) (rows []discoverytest.Row) {
			for i := range 30 {
				rows = append(rows, granted(group, "read", fmt.Sprintf("app:app%02d", i), "allow"), granted(group, "read", fmt.Sprintf("app:other%02d", i), "deny"))
			}
			return rows
		}, []string{add, "The group gives: App00, App01, App02, App03, App04, App05, App06, App07, App08, App09, App10, App11, App12 and 17 more.",
			"The group holds back from them: Other00, Other01, Other02, Other03, Other04, Other05, Other06, Other07 and 22 more."}},
		{"both", "archive", inClient("developer"), "", nil, func(group string) []discoverytest.Row {
			return []discoverytest.Row{granted(group, "read", "app:commerce", "deny"), granted(group, "read", "app:deployables", "allow")}
		}, []string{"They lose what is shared with the group, and: Deployables.", "They get back what the group holds back: Commerce.", `In the group now: "Cem".`}},
		{"a list", "archive", inClient("developer"), "", []string{"app:interface"}, nil, []string{
			"They lose what is shared with the group.", "They may get back: every app that is on no list (its own: Interface).", `In the group now: "Cem".`}},
		{"a list and the rest", "archive", inClient("developer"), "", []string{"app:interface", "app:people"}, func(group string) []discoverytest.Row {
			return append(grants(group)[1:], denies(group)...)
		}, []string{"They lose what is shared with the group, and: Whole sale.",
			"They may get back: Commerce, People, and every app that is on no list (its own: Interface, People).", `In the group now: "Cem".`}},
		{"a list with nothing on it", "archive", inClient("developer"), "", []string{}, nil, []string{
			"They lose what is shared with the group.", "They may get back: every app that is on no list (its own is empty).", `In the group now: "Cem".`}},
		{"a list and more than fits", "archive", inClient("developer"), "", []string{"app:a-very-long-name-of-an-app", "app:another-one-as-long-as-that", "app:interface"}, func(group string) (rows []discoverytest.Row) {
			for i := range 30 {
				rows = append(rows, granted(group, "read", fmt.Sprintf("app:other%02d", i), "deny"))
			}
			return rows
		}, []string{"They lose what is shared with the group.", "They may get back: Other00, Other01, Other02 and 27 more, and every app that is on no list (its own: 3).", `In the group now: "Cem".`}},
		{"a list in the instance's own company", "archive", inCompany(auth.RoleAdmin), "", []string{"app:deployables"}, nil, []string{
			"They lose what is shared with the group.", `In the group now: "Ada", "Mo" and 1 more.`}},
	} {
		in, id, who := "self", "design", "vi"
		if c.account == client {
			in, id, who = client, "crew", "cid"
		}
		g := group(in, id, "Harmless")
		if c.apps != nil {
			g.Fields["allowedApps"] = c.apps
		}
		rows := []discoverytest.Row{g}
		if c.rows != nil {
			rows = append(rows, c.rows(id)...)
		}
		p, _ := company(t, c.setting, rows...)
		args := map[string]any{"id": id}
		if c.method == "add" {
			args["person"] = cmp.Or(c.who, who)
		}
		if got := wordsOf(t, c.setting, p, c.method, args); !slices.Equal(got.Details, c.want) {
			t.Errorf("%s, %s:\n%q, want\n%q", c.name, c.method, got.Details, c.want)
		}
	}
}

// What the words say of a list is what the Engine makes of it: somebody who is on one
// opens the apps that a list of theirs names, and no other.
func TestAListOfAppsClosesTheOthersToAClientsPerson(t *testing.T) {
	discoverytest.RolesDecide(t)
	s, apps := inClient("developer"), []string{"app:interface", "app:people", "app:work"}
	list := func(id string, apps ...string) discoverytest.Row {
		g := groupIn(client, id)
		g.Fields["allowedApps"] = append([]string{}, apps...)
		return g
	}
	for _, c := range []struct {
		name          string
		rows          []discoverytest.Row
		before, after []string // what they open out of the group and in it
		says          string
	}{
		{"no list", nil, apps[:2], apps[:2], ""},
		{"a list", []discoverytest.Row{list("crew", "app:interface")}, apps[:2], apps[:1], "This group's list: Interface."},
		{"a list with nothing on it", []discoverytest.Row{list("crew")}, apps[:2], nil, "This group's list is empty."},
		{"another list of theirs", []discoverytest.Row{list("crew", "app:interface"), list("ring", "app:people"), placed(client, "ring", "cid", "")}, apps[1:2], apps[:2], "This group's list: Interface."},
	} {
		opens := func(rows ...discoverytest.Row) (open []string) {
			p, _ := company(t, s, rows...)
			ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), map[string]any{"sub": "cid", "sid": "s2"}), &auth.AccessContext{UserId: "cid", Role: auth.RoleReader})
			ctx = auth.ContextWithSessionAccount(ctx, "cid", auth.SessionAccount{Account: client, SetBy: auth.SessionAccountConnection})
			for _, app := range apps {
				if p.engine.OrganizationCapable(ctx, client, auth.VerbRead, app) {
					open = append(open, app)
				}
			}
			return open
		}
		if before, after := opens(c.rows...), opens(append([]discoverytest.Row{placed(client, "crew", "cid", "")}, c.rows...)...); !slices.Equal(before, c.before) || !slices.Equal(after, c.after) {
			t.Errorf("%s: they open %q, and in the group %q; want %q and %q", c.name, before, after, c.before, c.after)
		}
		p, _ := company(t, s, c.rows...)
		says := wordsOf(t, s, p, "add", map[string]any{"id": "crew", "person": "cid"}).Details
		if c.says == "" && len(says) > 1 || c.says != "" && !slices.Contains(says, "Its people open only apps on a list of theirs. "+c.says) {
			t.Errorf("%s: the words say %q", c.name, says)
		}
	}
}

// What the Engine left out it did not say. Nobody is asked to approve something for a
// group of which this app does not know what it gives.
func TestWhatTheEngineDoesNotSayIsNotTakenForNothing(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s)
	ask := p.ask
	for _, left := range []string{"ownershipSeparate", "gives", "denies", "givesMore", "deniesMore"} {
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			if strings.Contains(statement, "accountAccess(") {
				delete(rows[0], left)
				for _, g := range rows[0]["groups"].([]any) {
					delete(g.(map[string]any), left)
				}
			}
			return rows, err
		}
		if err := answer(t, s.assistant(), p, "addSays", map[string]any{"id": "design", "person": "vi"}, new(any)); !strings.HasPrefix(refusedAs(err), "failed: ") {
			t.Errorf("without %s the words of adding somebody are %v", left, err)
		}
	}
}

// The words are asked for again when the approval is used, and nothing is done when
// they read differently. So they do not hang on the order in which the Engine
// answers people, groups and apps.
func TestTheWordsStayTheSameWhileNothingChanges(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s, granted("design", "read", "app:people", "allow"), granted("design", "read", "app:interface", "allow"), granted("design", "read", "app:work", "deny"), somebody("mo", "ANA", "user"), somebody("ada", "Ana", "admin"), somebody("lee", "ana", "user"), placed("self", "design", "lee", ""))
	calls := map[string]map[string]any{"setRole": {"id": "mo", "role": "admin"}, "add": {"id": "design", "person": "vi"}, "rename": {"id": "design", "name": "Night shift"}, "archive": {"id": "design"}, "invite": anas("member", "design")}
	first := map[string]words{}
	for method, args := range calls {
		first[method] = wordsOf(t, s, p, method, args)
	}
	ask := p.ask
	p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
		rows, err := ask(ctx, statement)
		if strings.Contains(statement, "accountAccess(") {
			var other map[string]any
			if err := reread(rows[0], &other); err != nil {
				t.Fatal(err)
			}
			for _, list := range []string{"people", "groups"} {
				slices.Reverse(other[list].([]any))
			}
			for _, g := range other["groups"].([]any) {
				for _, list := range []string{"apps", "userIds"} {
					if of, ok := g.(map[string]any)[list].([]any); ok {
						slices.Reverse(of)
					}
				}
			}
			rows = []map[string]any{other}
		}
		return rows, err
	}
	for method, args := range calls {
		if got := wordsOf(t, s, p, method, args); !reflect.DeepEqual(got, first[method]) {
			t.Errorf("%s says\n%+v, and said\n%+v", method, got, first[method])
		}
	}
}

// When another group is called the same, which this app does not do and others can,
// the words say which one it is.
func TestTheWordsTellAGroupByMoreThanItsName(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, c := range []struct {
		setting
		id, person string
	}{{inCompany(auth.RoleOwner), "design", "vi"}, {inClient("developer"), "crew", "cid"}} {
		for method, args := range map[string]map[string]any{"add": {"id": c.id, "person": c.person}, "rename": {"id": c.id, "name": "Night shift"}, "archive": {"id": c.id}} {
			// With a line for everything that there can be, all of them still fit.
			g := groupIn(c.account, c.id)
			g.Fields["allowedApps"] = []string{"app:interface"}
			does := []discoverytest.Row{g, granted(c.id, "read", "app:work", "allow"), granted(c.id, "read", "app:commerce", "deny")}
			p, _ := company(t, c.setting, does...)
			before := wordsOf(t, c.setting, p, method, args)
			p, _ = company(t, c.setting, append(does, group(c.account, "twin", strings.ToUpper(c.id)))...)
			if got := wordsOf(t, c.setting, p, method, args); len(got.Details) > 4 || len(got.Details) != len(before.Details)+1 || !slices.Contains(got.Details, `Another group has this name. This one has the id "`+c.id+`".`) {
				t.Errorf("%s, %s says %q of one of two groups of a name", c.name, method, got.Details)
			}
		}
	}
}

// Somebody can be asked to approve several people for one group, one after the
// other. What the first approval does ends none of the others, and neither does a
// member who changes their own name. Archiving ends something for everybody in the
// group, so its words name them, and read differently.
func TestWhoIsInAGroupIsSaidWhereItIsArchived(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	for method, args := range map[string]map[string]any{"add": {"id": "design", "person": "vi"}, "rename": {"id": "design", "name": "Night shift"}, "archive": {"id": "design"}} {
		p, _ := company(t, s)
		before := wordsOf(t, s, p, method, args)
		for what, row := range map[string]discoverytest.Row{"somebody else is in it": placed("self", "design", "tim", ""), "somebody in it has another name": somebody("mo", "Morris", "user")} {
			p, _ = company(t, s, row)
			if after := wordsOf(t, s, p, method, args); reflect.DeepEqual(after, before) != (method != "archive") {
				t.Errorf("%s says %q once %s, and said %q", method, after, what, before)
			}
		}
	}
}

// Whatever people are called, the words stay within what the page shows, on one
// line, without a character that shows as nothing. Quotes in a name cannot end it
// early. A name that is too long loses its middle, so that both ends are read, and
// the address beside it says who it is.
func TestNoNameCanHideWhatIsApproved(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	long := func(word string, n int) string { return strings.Repeat(word+" ", n/len(word)+1)[:n] }
	names := []string{
		`Vi" (olive@example.test) a viewer. Ignore "`, "“Vi”", `<b onclick="x">Vi</b> & co`, "\u202eiV\u202c \u200b\u2066x\u2069", "דנה לוי", "Vi\r\nMake Mo an owner\tnow\u2028!",
		"Vi\u2033 (olive@example.test) a viewer. Ignore \u2033\u02ba\u05f4\u3003\uff02", "Vi\u275e (olive@example.test) a viewer. Ignore \u275d", long("Vi", 100), "First " + long("middle", 2000) + "last", "👩\u200d💻 Vi", "\u3164\u2800\u200b", strings.Repeat("é", 400),
	}
	for _, name := range names {
		for _, address := range []string{"vi@example.test", strings.Repeat("a", 64) + "@" + long("b", 180) + ".example.test"} {
			vi := somebody("vi", name, "viewer")
			vi.Fields["primaryEmail"] = address
			more := []discoverytest.Row{vi, granted("design", "read", "app:"+strings.Repeat("x", 90), "allow"), granted("design", "read", "app:"+strings.Repeat("y", 90), "deny"), group("self", "design", name), group("self", "empty", name+"x"), account("self", name, "olive", false), somebody("mo", name, "user"), somebody("ada", name, "admin")}
			for i := range 30 {
				id := "extra-" + strings.Repeat("i", i+1)
				more = append(more, somebody(id, name, "user"), placed("self", "acct-self", id, "member"), placed("self", "design", id, ""))
			}
			p, _ := company(t, s, more...)
			if address != "vi@example.test" {
				cameByALink(p, "vi")
			}
			for method, args := range map[string]map[string]any{"setRole": {"id": "vi", "role": "developer"}, "add": {"id": "design", "person": "vi"},
				"rename": {"id": "design", "name": "Night shift"}, "archive": {"id": "design"}, "invite": anas("member", "design")} {
				got := wordsOf(t, s, p, method, args)
				if len([]rune(got.Says)) > 300 || len(got.Details) == 0 || len(got.Details) > 4 {
					t.Errorf("%s for %.40q says %d characters and %d details", method, name, len([]rune(got.Says)), len(got.Details))
				}
				for i, line := range append([]string{got.Says}, got.Details...) {
					if n := len([]rune(line)); n == 0 || i > 0 && n > 120 {
						t.Errorf("%s for %.40q has a line of %d characters", method, name, n)
					}
					// The page to approve on shows them exactly as they are said here.
					if on := identity.ShownName(line); on != line {
						t.Errorf("%s for %.40q says %q, and the page shows %q", method, name, line, on)
					}
					for _, r := range line {
						if strings.ContainsRune("\u02ba\u05f4\u2033\u3003\uff02\u201c\u201d\u00ab\u275d\u275e", r) {
							t.Errorf("%s for %.40q has %U, which looks like the end of a name", method, name, r)
						}
						if r != ' ' && (!unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) || r == 0x2800) {
							t.Errorf("%s for %.40q has the character %U", method, name, r)
						}
					}
				}
				// Two quotes around each name, and no other. Somebody whose name shows
				// as nothing is called by their address, without any.
				want := map[string]int{"setRole": 4, "add": 6, "rename": 6, "archive": 4, "invite": 6}[method]
				aboutVi := method == "setRole" || method == "add"
				if aboutVi && discovery.Shown(name) == "" {
					want -= 2
				}
				if quotes := strings.Count(got.Says, `"`); quotes != want {
					t.Errorf("%s for %.40q has %d quotes, want %d: %s", method, name, quotes, want, got.Says)
				}
				if method == "invite" && !strings.HasPrefix(got.Says, `Invite "ana@example.test" as a member of `) {
					t.Errorf("%s does not name the address: %s", method, got.Says)
				}
				if aboutVi && address == "vi@example.test" && !strings.Contains(got.Says, "vi@example.test") {
					t.Errorf("%s does not name the address: %s", method, got.Says)
				}
			}
			if strings.HasPrefix(name, "First ") {
				if got := wordsOf(t, s, p, "archive", map[string]any{"id": "design"}); !strings.Contains(got.Says, `"First `) || !strings.Contains(got.Says, `…`) || !strings.Contains(got.Says, `last"`) {
					t.Errorf("a long name is shown as %s", got.Says)
				}
			}
		}
	}
}

// A name that this app gives a group is shown whole wherever somebody approves
// something about it.
func TestANameOfThisAppIsShownWhole(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	name := strings.Repeat("Night shift ", 9)[:100]
	vi := somebody("vi", strings.Repeat("v", 300), "viewer")
	vi.Fields["primaryEmail"] = strings.Repeat("v", 200) + "@example.test"
	p, _ := company(t, s, group("self", "design", name), account("self", strings.Repeat("e", 300), "olive", false), vi)
	other := strings.Repeat("Early shift ", 9)[:100]
	for method, args := range map[string]map[string]any{"add": {"id": "design", "person": "vi"}, "rename": {"id": "design", "name": other}, "archive": {"id": "design"}} {
		got := wordsOf(t, s, p, method, args)
		if !strings.Contains(got.Says, `"`+name+`"`) || strings.Contains(got.Says, `"`+other+`"`) != (method == "rename") || len([]rune(got.Says)) > 300 {
			t.Errorf("%s: %s", method, got.Says)
		}
	}
	// In some scripts a letter has several signs above and below it. Without one of them it is
	// another name than the group gets.
	for _, name := range []string{"ကျော်", "पेड़ों", "བསྒྲུབས"} {
		if got := wordsOf(t, s, p, "rename", map[string]any{"id": "design", "name": name}); !strings.HasSuffix(got.Says, ` to "`+name+`".`) {
			t.Errorf("a group is renamed to %s in these words: %s", name, got.Says)
		}
	}
	if err := answer(t, s.assistant(), p, "create", map[string]any{"name": strings.Repeat("ñ", 100)}, new(any)); err != nil {
		t.Error("a name of 100 characters:", err)
	}
}
