package people

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/offeredtest"
)

// Everything an assistant can do here, and whether its person approves each time.
// None of it is about ownership, a sign-in, a token or a passkey. What gives
// somebody access or cannot be taken back is approved.
func TestWhatIsOfferedToAnAssistant(t *testing.T) {
	discoverytest.BothWays(t, testWhatIsOfferedToAnAssistant)
}

func testWhatIsOfferedToAnAssistant(t *testing.T) {
	want := map[string]string{
		"peopleList.list": "read", "peopleGroups.list": "read", "peopleInvitations.list": "read", "peopleRoles.list": "read",
		"peopleInvite.invite": ", touch peopleInviteSays", "peopleCallOff.callOff": "invitation", "peopleSetRole.setRole": "person, touch peopleSetRoleSays", "peopleGroupAdd.add": "group, touch peopleGroupAddSays",
		"peopleGroupRemove.takeOut": "group", "peopleGroupCreate.create": "", "peopleGroupRename.rename": "group, touch peopleGroupRenameSays", "peopleGroupArchive.archive": "group, touch peopleGroupArchiveSays",
	}
	if auth.PlacesDecide() {
		maps.Copy(want, map[string]string{"teamRoles.list": "read", "teamRoles.withoutRole": "read", "teamSuspended.list": "read", "teamPerson.look": "read", "teamInvite.invite": ", touch teamInviteSays",
			"teamPermissions.list": "read", "teamRoleCheck.check": "read", "teamPersonRolesCheck.check": "read", "teamPersonPermissionsCheck.check": "read", "teamRemoveCheck.check": "read",
			"teamRemoved.list": "read", "teamLog.list": "read", "teamMine.look": "read", "ownerFirstLook.look": "read", "teamRemoved.leaving": "read", "teamRoleSave.save": ", touch teamRoleSaveSays", "teamRoleReset.reset": ", touch teamRoleResetSays", "teamRoleDelete.delete": ", touch teamRoleDeleteSays",
			"teamPersonRolesSet.set": ", touch teamPersonRolesSetSays", "teamPersonPermissionsSet.set": ", touch teamPersonPermissionsSetSays",
			"teamRemove.remove": ", touch teamRemoveSays", "teamKeep.keep": ", touch teamKeepSays", "teamBringBack.bringBack": ", touch teamBringBackSays"})
	}
	got := map[string]string{}
	for _, m := range discovery.Marks() {
		if m.App != "people" {
			continue
		}
		how := "read"
		if a := m.Offered.Action; a != nil {
			if how = ""; m.RequiresRecord {
				how = m.RecordType
			}
			if a.Touch != "" {
				how += ", touch " + a.Touch
			}
		}
		got[m.Operation+"."+m.Intent] = how
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("offered is\n%v, want\n%v", got, want)
	}
	// Of the Engine's changes to an account, these are the ones asked for.
	asked := map[string]bool{}
	d := &directory{me: "a", account: "c", role: auth.AccountOwner, manages: true, invites: []auth.AccountRole{auth.AccountViewer},
		people:      []member{{ID: "b", Role: auth.AccountMember}, {ID: "c", Role: auth.AccountMember}},
		groups:      []team{{ID: "g", Name: "G", Kind: "custom", UserIDs: []string{"b"}, Gives: []string{}, GivesMore: new(int), Denies: []string{}, DeniesMore: new(int), ListsApps: new(bool)}},
		invitations: []invitation{{ID: "i"}}}
	for method, args := range map[string]map[string]any{"callOff": {"id": "i"}, "setRole": {"id": "b", "role": "viewer"}, "add": {"id": "g", "person": "c"},
		"takeOut": {"id": "g", "person": "b"}, "create": {"name": "H"}, "rename": {"id": "g", "name": "H"}, "archive": {"id": "g"}, "invite": anas("viewer")} {
		c, err := changes[method](d, args)
		if err != nil {
			t.Fatal(method, err)
		}
		operation, _ := c.ask["operation"].(string)
		asked[cmp.Or(c.run, operation)] = true
	}
	for operation := range asked {
		if !slices.Contains([]string{"members", "groupMembers", "createGroup", "updateGroup", "archiveGroup", "personInvite", "personInvitationCallOff"}, operation) {
			t.Errorf("the Engine is asked for %q", operation)
		}
	}
	if len(changes) != 9 || len(asked) != 7 { // both ways to invite are one of the Engine's
		t.Errorf("there are %d changes, of %d kinds", len(changes), len(asked))
	}
}

// Whatever this app refuses for a reason of its own is told in its own sentence. No
// screen of Interface and no page of the sign-in manages people or groups. So nothing
// here says that the person can do it somewhere else, in a refusal or in a mark. A page
// that shows these sentences has the company's own name on it, and so none has the
// product's.
func TestWhatIsRefusedHereSaysWhy(t *testing.T) {
	for _, m := range discovery.Marks() {
		if m.App != "people" || m.Offered.Action == nil {
			continue
		}
		want := map[string]string{"people_changed_meanwhile": discovery.TryAgain, "people_own_address_not_shown": discovery.NotPossible}
		if m.Intent == "takeOut" {
			want["people_group_holds_back"] = discovery.NotPossible
		}
		if m.Intent == "callOff" {
			want["people_not_called_off"] = discovery.TryAgain
		}
		if m.Intent == "invite" {
			maps.Copy(want, map[string]string{"people_address_malformed": discovery.WrongInput, "people_address_in_company": discovery.WrongInput, "people_address_invited": discovery.WrongInput,
				"people_role_not_by_link": discovery.WrongInput, "people_address_in_use": discovery.WrongInput, "people_address_suspended": discovery.WrongInput, "people_address_not_possible": discovery.WrongInput, "people_address_not_admitted": discovery.WrongInput, "people_address_too_long": discovery.WrongInput,
				"people_inviting_no_page": discovery.NotPossible, "people_inviting_no_way": discovery.NotPossible, "people_not_invited": discovery.TryAgain})
		}
		if m.Operation == "teamInvite" {
			delete(want, "people_role_not_by_link")
			maps.Copy(want, map[string]string{"people_roles_missing": discovery.WrongInput, "people_role_unknown": discovery.WrongInput, "people_role_not_yours_to_give": discovery.WrongInput, "people_roles_too_many": discovery.WrongInput})
		}
		if teamWords[m.Operation] != nil {
			want = map[string]string{"people_own_address_not_shown": discovery.NotPossible, "people_look_again": discovery.WrongInput, "people_role_needs_replacement": discovery.WrongInput,
				"people_role_needed": discovery.WrongInput, "people_role_unknown": discovery.WrongInput, "people_change_too_long": discovery.WrongInput, "people_owner_alone": discovery.NotPossible,
				"people_money_owner_alone": discovery.NotPossible, "people_own_access": discovery.NotPossible, "people_manager_not_here": discovery.NotPossible, "people_change_refused": discovery.NotPossible}
		}
		got := map[string]string{}
		for _, own := range m.Offered.Action.Refusals {
			got[own.Code] = own.As
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s has the refusals %v, want %v", m.Operation, got, want)
		}
	}
	for _, m := range discovery.Marks() {
		if said := fmt.Sprintf("%+v", m); m.App == "people" {
			if m.Offered.Read != nil {
				said += fmt.Sprintf(" %+v", *m.Offered.Read)
			}
			if m.Offered.Action != nil {
				said += fmt.Sprintf(" %+v", *m.Offered.Action)
			}
			for _, elsewhere := range []string{"signed in", "yourself", "themselves", "settings", "MemQL", discovery.NeedsPerson} {
				if strings.Contains(said, elsewhere) {
					t.Errorf("%s sends somebody elsewhere or names the product, with %q: %s", m.Operation, elsewhere, said)
				}
			}
		}
	}
	if !strings.Contains(addressTooLong.Says, strconv.Itoa(longestInvited)+" characters") {
		t.Errorf("an address of more than %d characters is refused with %q", longestInvited, addressTooLong.Says)
	}
}

// The catalogue offers a task about a record exactly when its row says so, with the
// roles that can be given. Somebody who manages nobody has the lists alone.
func TestTheCatalogueOffersWhatTheRowsSay(t *testing.T) {
	discoverytest.RolesDecide(t)
	tasks := func(p *provider, s setting, kind, id string) map[string][]any {
		t.Helper()
		args := map[string]any{"app": "people"}
		if id != "" {
			args["recordId"], args["recordType"] = id, kind
		}
		found, err := discovery.Read(s.assistant(), p.engine, "appForMe", args)
		if err != nil {
			t.Fatal(s.name, kind, id, err)
		}
		out := map[string][]any{}
		for _, task := range found.App.Tasks {
			out[task.Intent] = nil
			for _, in := range task.Inputs {
				if in.Name == "role" {
					out[task.Intent] = in.Choices
				}
			}
		}
		delete(out, "list")
		return out
	}
	for _, s := range append(slices.Clone(managers), inCompany(auth.RoleWriter), inClient("member")) {
		p, _ := company(t, s, invited(client, "ike", "member", "viewer", "acct-"+client), invited("self", "vic", "viewer", "viewer", "design"), invited("self", "ann", "member", "user"))
		manages := slices.ContainsFunc(managers, func(m setting) bool { return m.name == s.name })
		if _, creates := tasks(p, s, "", "")["create"]; creates != manages {
			t.Errorf("%s can create a group: %t", s.name, creates)
		}
		// An invitation to the instance's own company lets somebody into the instance. Who
		// manages the company alone, while it has an owner of its own, cannot do that.
		if _, invites := tasks(p, s, "", "")["invite"]; invites != (manages && s.role != auth.RoleWriter) {
			t.Errorf("%s can invite somebody: %t", s.name, invites)
		}
		check := func(kind, id string, may []string) {
			t.Helper()
			got := tasks(p, s, kind, id)
			delete(got, "create")
			delete(got, "invite")
			// Being put into a group and taken out are tasks of the group.
			want := slices.DeleteFunc(slices.Clone(may), func(intent string) bool { return kind == "person" && intent != "setRole" })
			for _, intent := range want {
				if _, ok := got[intent]; !ok || len(got) != len(want) {
					t.Errorf("%s: with the %s %s: %v, and its row says %q", s.name, kind, id, got, may)
				}
			}
			if len(want) == 0 && len(got) != 0 {
				t.Errorf("%s: with the %s %s: %v, and its row says %q", s.name, kind, id, got, may)
			}
		}
		for _, row := range read(t, s, p, "list").People {
			check("person", row.ID, row.May)
		}
		for _, row := range read(t, s, p, "groups").Groups {
			check("group", row.ID, row.May)
		}
		for _, row := range read(t, s, p, "invitations").Invitations {
			check("invitation", row.ID, row.May)
		}
		for _, kind := range []string{"person", "group", "invitation"} {
			check(kind, "missing", nil)
		}
	}
	s := inCompany(auth.RoleAdmin)
	p, _ := company(t, s)
	if got := tasks(p, s, "person", "vi")["setRole"]; !reflect.DeepEqual(got, []any{"member"}) {
		t.Errorf("an administrator can make a viewer %v", got)
	}
	// The app is there for everybody who has a grant to read it, as others are.
	for _, s := range []setting{inCompany(auth.RoleWriter), inCompany(discoverytest.Viewer)} {
		p, _ := company(t, s)
		found, err := discovery.Read(s.assistant(), p.engine, "myApps", nil)
		if err != nil || !slices.ContainsFunc(found.Apps, func(a discovery.Summary) bool { return a.ID == "people" }) {
			t.Errorf("%s has the apps %v, %v", s.name, found.Apps, err)
		}
	}
}

// Where places decide a role and a group give nobody anything, and the Engine changes neither.
// So the app offers its lists and what somebody reads of themselves, and to the Owner and a Manager to look at somebody, to invite with
// roles of the team and to call off an invitation, and no other change.
func TestNoRoleOrGroupIsOfferedWherePlacesDecide(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleManager, auth.RoleMember} {
		s := inCompany(role)
		rows := []discoverytest.Row{invited("self", "ann", "member", "user")}
		if role != auth.RoleOwner {
			rows = append(rows, discoverytest.OnTheTeam(discoverytest.Person, auth.Place(role))...)
		}
		p, asked := company(t, s, rows...)
		for _, record := range [][2]string{{}, {"person", "mo"}, {"group", "design"}, {"invitation", "ann"}} {
			args := map[string]any{"app": "people"}
			if record[1] != "" {
				args["recordType"], args["recordId"] = record[0], record[1]
			}
			found, err := discovery.Read(s.assistant(), p.engine, "appForMe", args)
			if err != nil {
				t.Fatal(role, record, err)
			}
			callsOff := false
			for _, task := range found.App.Tasks {
				if task.Intent == "callOff" {
					callsOff = true
				} else if sees := task.ID == "teamMine.look" || role != auth.RoleMember && strings.HasPrefix(task.ID, "team") || role == auth.RoleOwner && task.ID == "ownerFirstLook.look"; task.Intent != "list" && !sees {
					t.Errorf("the %s is offered %s for %q", role, task.ID, record)
				}
			}
			if want := role != auth.RoleMember && record[0] == "invitation"; callsOff != want {
				t.Errorf("the %s is offered to call off %q: %v", role, record, callsOff)
			}
		}
		if role == auth.RoleMember {
			err := answer(t, s.assistant(), p, "callOff", map[string]any{"id": "ann"}, new(any))
			if refusedAs(err) != "not allowed" {
				t.Errorf("a member calls an invitation off: %v", err)
			}
			continue
		}
		*asked = nil
		err, want := answer(t, s.assistant(), p, "callOff", map[string]any{"id": "ann"}, new(any)), `builtin personInvitationCallOff(invitationId: "ann")`
		if err != nil || !slices.Contains(*asked, want) {
			t.Errorf("the %s calls an invitation off: %v, asked %q", role, err, *asked)
		}
	}
}

// A company whose people could not be read has no tasks that are missing for it:
// the question fails.
func TestTheCatalogueSaysWhenTheCompanyCouldNotBeRead(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleAdmin)
	e := discoverytest.Instance(t, s.role, false, "", everybody(s)...)
	if err := e.RegisterIntegration(newProvider(e)); err != nil {
		t.Fatal(err)
	}
	// The four lists and a new group, and then somebody's role as well.
	for _, c := range []struct {
		record map[string]any
		tasks  int
	}{{map[string]any{"app": "people"}, 5}, {map[string]any{"app": "people", "recordId": "mo", "recordType": "person"}, 6}} {
		discoverytest.NeverRefused(t, "the tasks", s.assistant(), func(ctx context.Context) error {
			found, err := discovery.Read(ctx, e, "appForMe", c.record)
			if err == nil && len(found.App.Tasks) != c.tasks {
				t.Errorf("%v has %d tasks", c.record, len(found.App.Tasks))
			}
			return err
		})
	}
}

// What somebody may do is read before each list and each change, and before the words
// of one. When a read fails there, nothing was changed: they are told to try again, and
// not that they may not, or that it failed perhaps halfway.
func TestWhoeverCouldNotBeReadIsToldToTryAgain(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleAdmin)
	p, _ := company(t, s)
	for method, args := range map[string]map[string]any{"list": nil, "groups": nil, "invitations": nil, "roles": nil,
		"addSays": {"id": "design", "person": "vi"}, "setRoleSays": {"id": "mo", "role": "viewer"}} {
		discoverytest.NeverRefused(t, method, s.assistant(), func(ctx context.Context) error {
			err := answer(t, ctx, p, method, args, new(any))
			if err != nil && ctx.Err() == nil && !discoverytest.TriesAgain(err) {
				t.Errorf("%s: whoever asked is not told to try again: %v", method, err)
			}
			return err
		})
	}
}

// The words of the marks that this app's tests show to be so.
func TestWhatTheFieldsAreSaidToBe(t *testing.T) {
	discoverytest.BothWays(t, testWhatTheFieldsAreSaidToBe)
}

func testWhatTheFieldsAreSaidToBe(t *testing.T) {
	who := "an empty list"
	if auth.PlacesDecide() {
		who = "a list of your person alone"
	}
	offeredtest.Says(t, "peopleList.list", "name", "their address", who)
	offeredtest.Says(t, "peopleList.list", "may", all...)
	if auth.PlacesDecide() {
		offeredtest.Says(t, "peopleList.list", "role", "owner", "manager", "member")
		offeredtest.Says(t, "peopleInvitations.list", "role", "member")
	} else {
		offeredtest.Says(t, "peopleList.list", "role", "owner", "developer", "admin", "member", "viewer")
	}
	offeredtest.Says(t, "peopleGroups.list", "kind", "company", "custom")
	offeredtest.Says(t, "peopleGroups.list", "may", "add", "takeOut", "rename", "archive")
	offeredtest.Says(t, "peopleGroups.list", "holdsBack", "takes away", "null", "nobody can be taken out")
	offeredtest.Says(t, "peopleInvitations.list", "may", "callOff")
	offeredtest.Says(t, "peopleInvitations.list", "delivery", "email", "page", "failed", "null")
}

// The door for assistants cuts these answers down to the fields of each mark. Its
// tests read them from files, so each file has to hold what this app answers. What
// there is where places decide is from there, and has every field.
func TestTheFilesTheDoorsTestsReadAreThisAppsAnswers(t *testing.T) {
	s := inCompany(auth.RoleAdmin)
	keeps := func(p *provider, operation, method string, args map[string]any) {
		nodes, err := p.run(s.assistant(), method, args)
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.ReadFile("testdata/assistant/" + operation + ".json")
		var kept, answered any
		if err == nil {
			err = json.Unmarshal(file, &kept)
		}
		if err != nil || json.Unmarshal(nodes[0].Payload, &answered) != nil || !reflect.DeepEqual(kept, answered) {
			t.Errorf("the file of %s does not hold what is answered (%v):\n%s", operation, err, nodes[0].Payload)
		}
	}
	withSales(t)
	p, _ := aTeam(t, s, &approvals{}, append(hasTeamRoles("sam", "hosts"), given("page", bringing("vic", "guides")))...)
	keeps(p, "peopleList", "list", nil)
	keeps(p, "peopleInvitations", "invitations", nil)
	keeps(p, "teamRoles", "teamRoles", nil)
	keeps(p, "teamPerson", "teamPerson", map[string]any{"id": "vi"})
	keeps(p, "teamSuspended", "teamSuspended", nil)
	keeps(p, "teamPermissions", "teamPermissions", nil)
	keeps(p, "teamRoleCheck", "teamRoleCheck", map[string]any{"change": "delete", "id": "guides"})
	keeps(p, "teamPersonRolesCheck", "teamPersonRolesCheck", map[string]any{"id": "vi", "roles": []any{"hosts"}})
	keeps(p, "teamPersonPermissionsCheck", "teamPersonPermissionsCheck", map[string]any{"id": "tim", "permissions": []any{"settings/automations"}})
	p, _ = aTeam(t, s, &approvals{}, whoWent()...)
	keeps(p, "teamRemoveCheck", "teamRemoveCheck", map[string]any{"id": "vi"})
	keeps(p, "teamRemoved", "teamRemoved", nil)
	invites := entry{ID: "a1", At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Action: "user_invitation_issued", ActorUserID: "olive", TargetEmail: "ana@example.test",
		Detail: map[string]any{"roles": []any{map[string]any{"roleId": "guides", "name": "Guides"}}}}
	log, err := logPage([]entry{invites}, reader{}, map[string]string{"olive": "Olive"})
	answered, _ := json.Marshal(log)
	if file, unread := os.ReadFile("testdata/assistant/teamLog.json"); err != nil || unread != nil || strings.TrimSpace(string(file)) != string(answered) {
		t.Errorf("the file of teamLog does not hold what is answered (%v, %v):\n%s", err, unread, answered)
	}
	for operation, answers := range map[string]any{
		"teamMine": ofOneself{Place: auth.PlaceMember, Roles: []heldRole{{named{"hosts", "Hosts"}, inWordsOfTheApps([]string{"settings/automations"})}}, Permissions: []allowance{}, Passkeys: 1,
			WaysBack: []memql.WayBack{}, Waits: []waiting{}},
		"ownerFirstLook": map[string]any{"members": []looked{{"vi", "Vi", "vi@example.test"}}, "elsewhere": []looked{}, "more": false, "manager": true},
	} {
		data, _ := json.Marshal(answers)
		if file, err := os.ReadFile("testdata/assistant/" + operation + ".json"); err != nil || strings.TrimSpace(string(file)) != string(data) {
			t.Errorf("the file of %s does not hold what is answered (%v):\n%s", operation, err, data)
		}
	}
	discoverytest.RolesDecide(t)
	p, _ = company(t, s)
	keeps(p, "peopleGroups", "groups", nil)
	keeps(p, "peopleRoles", "roles", nil)
}

// What the app is for has no word of roles that somebody has as a title, or of groups, where places
// decide.
func TestWhatPeopleIsFor(t *testing.T) {
	_, says, _ := discovery.Registered("people")
	if !strings.Contains(says, "your team") || strings.Contains(says, "group") || strings.Contains(says, "your role") {
		t.Errorf("People is for this: %s", says)
	}
	discoverytest.RolesDecide(t)
	if _, says, _ := discovery.Registered("people"); !strings.Contains(says, "groups") {
		t.Errorf("where roles decide People is for this: %s", says)
	}
}

// Each change with a touch has a builtin for its words, with the very inputs of the
// change.
func TestTheWordsTakeTheInputsOfTheChange(t *testing.T) {
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s)
	inputs := func(name string) (fields []string) {
		f, ok := p.engine.Functions().Lookup(name)
		if !ok || !strings.HasPrefix(f.Executor, "integration.people.") {
			t.Fatalf("there is no %s", name)
		}
		for _, field := range f.BuiltinArgs.Fields {
			said := *field
			said.Description = ""
			text, _ := json.Marshal(said)
			fields = append(fields, string(text))
		}
		return fields
	}
	for _, m := range discovery.Marks() {
		if m.App != "people" || m.Offered.Action == nil || m.Offered.Action.Touch == "" {
			continue
		}
		if m.Offered.Action.Touch != m.Operation+"Says" || !slices.Equal(inputs(m.Operation), inputs(m.Offered.Action.Touch)) {
			t.Errorf("%s has its words from %s", m.Operation, m.Offered.Action.Touch)
		}
	}
	// Every method that is declared is one that the app has, and the other way round.
	var declared, has []string
	for _, f := range p.engine.Functions().Snapshot() {
		if method, ours := strings.CutPrefix(f.Executor, "integration.people."); ours {
			declared = append(declared, method)
		}
	}
	for _, c := range p.Capabilities() {
		has = append(has, c.Name)
	}
	slices.Sort(declared)
	if slices.Sort(has); !slices.Equal(declared, has) {
		t.Errorf("declared are %q, and there are %q", declared, has)
	}
}
