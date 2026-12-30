//go:build live

package live

// people_live_test.go -- a person manages the people and groups of their company
// through their assistant, on running nodes. They see everybody, the groups and an
// open invitation without its link, and make, change and archive a group. What
// gives somebody access waits for their touch, and what they would not be asked about
// is refused. The Engine records each change as theirs. A member is
// shown nobody and changes nothing. Of hundreds of people nobody is left out.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/OS/discovery"
	_ "github.com/MemQL/OS/people" // for the nodes that tests of this package start
)

func TestPeopleLive(t *testing.T) {
	signIn, api := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM")
	if signIn == "" || api == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	logs := scriptLogs(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	owner := instanceOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	const member, viewer = "ana-people", "ben-people"
	ana := enrolAs(t, ctx, signIn, owner, member, "user")
	ben := enrolAs(t, ctx, signIn, owner, viewer, "viewer")
	giveRole(t, ctx, owner, member, "member")
	giveRole(t, ctx, owner, viewer, "viewer")
	access, _ := connectAssistant(t, ctx, owner)
	door := openDoor(t, ctx, access)
	access, _ = connectAssistant(t, ctx, ana)
	anasDoor := openDoor(t, ctx, access)

	type row struct {
		ID     string
		Fields struct {
			Name, Email, Role, Kind, Says, Expires string
			Me                                     bool
			HoldsBack, Delivery                    *string
			People, Groups, May                    []string
		}
	}
	list := func(t *testing.T, door *doorClient, task string) []row {
		t.Helper()
		var raw json.RawMessage
		door.tell(t, ctx, "read_data", fm{"app": "people", "task": task}, &raw)
		var told struct{ Rows []row }
		if err := json.Unmarshal(raw, &told); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s answers %s", task, raw)
		return told.Rows
	}
	find := func(t *testing.T, task, id string) (row, bool) {
		t.Helper()
		rows := list(t, door, task)
		if at := slices.IndexFunc(rows, func(r row) bool { return r.ID == id }); at >= 0 {
			return rows[at], true
		}
		return row{}, false
	}
	type approval struct {
		ID, Says, URL string
		Details       []string
		key           string // what the browser of the touch reads a link with
	}
	inputs := func(task, record string, in fm) fm {
		asked := fm{"app": "people", "task": task, "inputs": in, "request": "look after our people", "surface": "chat"}
		if record != "" {
			asked["record"] = record
			asked["recordType"] = map[bool]string{true: "group", false: "person"}[strings.HasPrefix(task, "peopleGroup")]
			if task == "peopleCallOff.callOff" {
				asked["recordType"] = "invitation"
			}
		}
		return asked
	}
	// act has an assistant ask for a change. When there were too many in a minute, it
	// waits as long as the door says, and asks again.
	act := func(t *testing.T, door *doorClient, asked fm, value any) (refused string) {
		t.Helper()
		var raw json.RawMessage
		for refused = "try_again"; refused == "try_again"; {
			if refused = door.ask(t, ctx, "run_action", asked, &raw); refused == "try_again" {
				var wait struct{ RetryAfterSeconds int }
				if json.Unmarshal(raw, &wait) != nil || wait.RetryAfterSeconds < 1 || wait.RetryAfterSeconds > 60 {
					t.Fatalf("the door says to try again, and not when: %s", raw)
				}
				time.Sleep(time.Duration(wait.RetryAfterSeconds) * time.Second)
			}
		}
		if err := json.Unmarshal(raw, value); err != nil {
			t.Fatal(err)
		}
		return refused
	}
	// does has the assistant make a change that needs no touch.
	does := func(t *testing.T, task, record string, in fm) {
		t.Helper()
		var told toldAction
		if code := act(t, door, inputs(task, record, in), &told); !told.Done {
			t.Fatalf("%s is answered %+v, refused %q", task, told, code)
		}
	}
	// asks has the assistant ask for one that does, and the person approve it. It
	// returns what they read, and the call that is to be sent again.
	asks := func(t *testing.T, task, record string, in fm) (approval, fm) {
		t.Helper()
		var told struct {
			Done     *bool
			Approval approval
		}
		if code := act(t, door, inputs(task, record, in), &told); told.Done == nil || *told.Done || told.Approval.ID == "" {
			t.Fatalf("%s is answered %+v, refused %q, want it to wait for the person", task, told, code)
		}
		connectionSecret("approval", told.Approval.ID)
		if page := fromSignIn(t, ctx, http.MethodGet, strings.TrimPrefix(told.Approval.URL, liveOrigin), nil); page.status != http.StatusOK {
			t.Fatalf("the page to approve on: %d", page.status)
		}
		answer := touch(t, ctx, owner, map[string]string{"purpose": "approve", "request": told.Approval.ID})
		if !answer.Approved {
			t.Fatal("the touch does not count as the approval")
		}
		connectionSecret("link key", answer.LinkKey)
		told.Approval.key = answer.LinkKey
		again := inputs(task, record, in)
		again["approval"] = told.Approval.ID
		return told.Approval, again
	}
	approved := func(t *testing.T, task, record string, in fm, says string) (details []string) {
		t.Helper()
		read, again := asks(t, task, record, in)
		if read.Says != says {
			t.Errorf("%s asks to approve %q, want %q", task, read.Says, says)
		}
		t.Logf("%s asks: %s %q", task, read.Says, read.Details)
		var told toldAction
		if code := act(t, door, again, &told); !told.Done {
			t.Fatalf("%s is answered %+v after the touch, refused %q", task, told, code)
		}
		return read.Details
	}
	refused := func(t *testing.T, door *doorClient, code string, asked fm) {
		t.Helper()
		if got := act(t, door, asked, new(any)); got != code {
			t.Errorf("%v is answered %q, want %q", asked, got, code)
		}
	}
	company := fmt.Sprint(owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "self"}))[0]["accountName"])
	anaIs := `"` + member + `" (` + member + `@example.test)`
	var group string

	t.Run("the owner sees the people, the roles and the groups", func(t *testing.T) {
		if got, ok := find(t, "peopleList.list", member); !ok || got.Fields.Role != "member" || got.Fields.Email != member+"@example.test" || !slices.Contains(got.Fields.May, "setRole") {
			t.Errorf("the member is listed as %+v", got)
		}
		for _, r := range list(t, door, "peopleList.list") {
			if r.Fields.Me != (r.Fields.Role == "owner") || r.Fields.Me && len(r.Fields.May) != 0 {
				t.Errorf("the owner's list has %+v", r)
			}
		}
		if roles := list(t, door, "peopleRoles.list"); len(roles) != 4 || roles[0].ID != "developer" {
			t.Errorf("the owner may give %+v", roles)
		}
		if groups := list(t, door, "peopleGroups.list"); !slices.ContainsFunc(groups, func(r row) bool {
			return r.Fields.Kind == "company" && len(r.Fields.May) == 0 && slices.Contains(r.Fields.People, member)
		}) {
			t.Errorf("the groups are %+v", groups)
		}
	})

	t.Run("a group is made, gets somebody and another name, loses them and is archived", func(t *testing.T) {
		does(t, "peopleGroupCreate.create", "", fm{"name": "Night shift"})
		groups := list(t, door, "peopleGroups.list")
		at := slices.IndexFunc(groups, func(r row) bool { return r.Fields.Name == "Night shift" })
		if at < 0 {
			t.Fatalf("the new group is not in %+v", groups)
		}
		group = groups[at].ID
		approved(t, "peopleGroupAdd.add", group, fm{"person": member}, `Put `+anaIs+` into the group "Night shift" of "`+company+`".`)
		if got, _ := find(t, "peopleGroups.list", group); !slices.Equal(got.Fields.People, []string{member}) {
			t.Errorf("in the group are %q", got.Fields.People)
		}
		// Not the inputs of somebody who is in it, and not a second group of its name.
		refused(t, door, "invalid_input", inputs("peopleGroupAdd.add", group, fm{"person": member}))
		refused(t, door, "invalid_input", inputs("peopleGroupCreate.create", "", fm{"name": "night SHIFT"}))
		approved(t, "peopleGroupRename.rename", group, fm{"name": "Early shift"}, `Rename the group "Night shift" of "`+company+`" to "Early shift".`)
		does(t, "peopleGroupRemove.takeOut", group, fm{"person": member})
		if got, _ := find(t, "peopleGroups.list", group); got.Fields.Name != "Early shift" || len(got.Fields.People) != 0 {
			t.Errorf("the group is %+v", got)
		}
		// Somebody else archives it between the touch and the change.
		_, late := asks(t, "peopleGroupAdd.add", group, fm{"person": viewer})
		approved(t, "peopleGroupArchive.archive", group, nil, `Archive the group "Early shift" of "`+company+`". It cannot be brought back here. Its people stay in the company.`)
		if got, still := find(t, "peopleGroups.list", group); still {
			t.Errorf("the archived group is listed as %+v", got)
		}
		refused(t, door, "not_allowed", late)
	})

	t.Run("a role is given once the owner approved it", func(t *testing.T) {
		approved(t, "peopleSetRole.setRole", viewer, fm{"role": "admin"}, `Make "`+viewer+`" (`+viewer+`@example.test) an admin of "`+company+`".`)
		if got, _ := find(t, "peopleList.list", viewer); got.Fields.Role != "admin" {
			t.Errorf("they are %q now", got.Fields.Role)
		}
	})

	// Whoever leaves this group gets back what it holds back, and nobody is asked. So
	// the assistant is told that its person can do it.
	t.Run("nobody is taken out of a group that holds something back, but by a person", func(t *testing.T) {
		does(t, "peopleGroupCreate.create", "", fm{"name": "Quiet room"})
		groups := list(t, door, "peopleGroups.list")
		quiet := groups[slices.IndexFunc(groups, func(r row) bool { return r.Fields.Name == "Quiet room" })].ID
		for resource, effect := range map[string]string{"app:work": "allow", "app:fleet": "deny"} {
			set := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "group", "subjectId": quiet, "verb": "read", "resourceType": resource, "effect": effect}))[0]
			if set["ok"] != true {
				t.Fatalf("the grant for %s: %v", resource, set)
			}
		}
		details := approved(t, "peopleGroupAdd.add", quiet, fm{"person": viewer}, `Put "`+viewer+`" (`+viewer+`@example.test) into the group "Quiet room" of "`+company+`".`)
		if !slices.Contains(details, "The group gives: Work.") || !slices.Contains(details, "The group holds back from them: Fleet.") {
			t.Errorf("the words of adding somebody say %q", details)
		}
		if got, _ := find(t, "peopleGroups.list", quiet); got.Fields.HoldsBack == nil || *got.Fields.HoldsBack != "Fleet" || slices.Contains(got.Fields.May, "takeOut") {
			t.Errorf("the group is listed as %+v", got)
		}
		// Ben is an administrator by now, and could leave another group.
		access, _ := connectAssistant(t, ctx, ben)
		bensDoor := openDoor(t, ctx, access)
		for who, door := range map[string]*doorClient{"the owner": door, "whoever is in it": bensDoor} {
			var why struct{ Message string }
			if code := act(t, door, inputs("peopleGroupRemove.takeOut", quiet, fm{"person": viewer}), &why); code != "not_allowed" || !strings.Contains(why.Message, "nobody can be taken out") || !strings.Contains(why.Message, "holds something back") {
				t.Errorf("the assistant of %s is answered %q, %q", who, code, why.Message)
			}
		}
		before := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "self"}))[0]
		owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", fm{"accountId": "self", "operation": "groupMembers", "groupId": quiet,
			"userIds": []string{viewer}, "remove": true, "revision": before["revision"]}))
		if got, _ := find(t, "peopleGroups.list", quiet); len(got.Fields.People) != 0 {
			t.Errorf("after the owner took them out, in the group are %q", got.Fields.People)
		}
		// What holds nothing back can be left.
		does(t, "peopleGroupCreate.create", "", fm{"name": "Open room"})
		groups = list(t, door, "peopleGroups.list")
		room := groups[slices.IndexFunc(groups, func(r row) bool { return r.Fields.Name == "Open room" })].ID
		approved(t, "peopleGroupAdd.add", room, fm{"person": viewer}, `Put "`+viewer+`" (`+viewer+`@example.test) into the group "Open room" of "`+company+`".`)
		var told toldAction
		if code := act(t, bensDoor, inputs("peopleGroupRemove.takeOut", room, fm{"person": viewer}), &told); !told.Done {
			t.Errorf("leaving a group is answered %+v, refused %q", told, code)
		}
		if got, _ := find(t, "peopleGroups.list", room); len(got.Fields.People) != 0 {
			t.Errorf("after they left it, in the group are %q", got.Fields.People)
		}
	})

	t.Run("an invitation is listed without its link, and called off", func(t *testing.T) {
		does(t, "peopleGroupCreate.create", "", fm{"name": "Guests"})
		groups := list(t, door, "peopleGroups.list")
		guests := groups[slices.IndexFunc(groups, func(r row) bool { return r.Fields.Name == "Guests" })].ID
		// The Engine issues one to the owner's own session alone.
		invite := func(email, role string, in ...string) string {
			t.Helper()
			reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
				RequestId: "invite-" + email,
				Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
					Email: email, Role: role, AccountId: "self", GroupIds: in}}}}})
			if err != nil || !reply.GetIdentityAdminResult().GetOk() {
				t.Fatalf("inviting %s: %v", email, err)
			}
			link, err := url.Parse(reply.GetIdentityAdminResult().GetInvitationUrl())
			if err != nil {
				t.Fatal("the link of an invitation does not parse")
			}
			secret := ""
			for _, values := range link.Query() {
				if len(values[0]) > len(secret) {
					secret = values[0]
				}
			}
			if len(secret) < 20 {
				t.Fatal("the link of an invitation holds no token")
			}
			connectionSecret("invitation", secret)
			return secret
		}
		links := []string{invite("carl-people@example.test", "viewer", guests), invite("dina-people@example.test", "admin"), invite("eli-people@example.test", "developer")}
		var raw json.RawMessage
		door.tell(t, ctx, "read_data", fm{"app": "people", "task": "peopleInvitations.list"}, &raw)
		for _, secret := range append(links, liveOrigin) {
			if strings.Contains(string(raw), secret) {
				t.Error("the list of invitations holds a link")
			}
		}
		ids := map[string]string{}
		for _, r := range list(t, door, "peopleInvitations.list") {
			ids[r.Fields.Email+" "+r.Fields.Role] = r.ID
			// No page and no email: the link was in the answer to the owner alone.
			if !slices.Equal(r.Fields.May, []string{"callOff"}) || r.Fields.Delivery != nil || r.Fields.Expires == "" || (len(r.Fields.Groups) > 0) != (r.Fields.Role == "viewer") {
				t.Errorf("an invitation is listed as %+v", r)
			}
		}
		if len(ids) != 3 || ids["dina-people@example.test admin"] == "" {
			t.Fatalf("the invitations are %v", ids)
		}
		// One into a group, and one that gives a role on the whole instance.
		for _, who := range []string{"carl-people@example.test viewer", "eli-people@example.test developer"} {
			does(t, "peopleCallOff.callOff", ids[who], nil)
			if got, still := find(t, "peopleInvitations.list", ids[who]); still || ids[who] == "" {
				t.Errorf("the invitation is still listed as %+v", got)
			}
			refused(t, door, "not_allowed", inputs("peopleCallOff.callOff", ids[who], nil))
		}
		approved(t, "peopleGroupArchive.archive", guests, nil, `Archive the group "Guests" of "`+company+`". It cannot be brought back here. Its people stay in the company.`)
	})

	// The person approves whom they invite, and gets the link themselves, on the page where
	// they did. Whoever opens it accepts there and comes in as what was approved.
	t.Run("somebody is invited and comes in, and the assistant never has the link", func(t *testing.T) {
		const finn, gus, there = "finn-people@example.test", "gus-people@example.test", "outside-people"
		var said json.RawMessage
		var app struct {
			Actions []struct {
				Task   string
				Inputs []struct {
					Name    string
					Choices []any
				}
			}
		}
		door.tell(t, ctx, "describe_app", fm{"app": "people"}, &said)
		if err := json.Unmarshal(said, &app); err != nil {
			t.Fatal(err)
		}
		t.Logf("People is described in %d bytes", len(said))
		var choices []any
		for _, task := range app.Actions {
			for _, in := range task.Inputs {
				if task.Task == "peopleInvite.invite" && in.Name == "role" {
					choices = in.Choices
				}
			}
		}
		// Whoever looks after the instance itself does not come by a link.
		roles := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "self"}))[0]["invites"]
		if fmt.Sprint(roles) != "[member viewer]" || fmt.Sprint(choices) != fmt.Sprint(roles) {
			t.Fatalf("the owner is offered the roles %v to invite to, and the Engine names %v", choices, roles)
		}
		// What cannot be is refused before anybody is asked to approve it. A role that is no
		// choice is refused by the door itself.
		refused(t, door, "invalid_input", inputs("peopleInvite.invite", "", fm{"email": finn, "role": "admin"}))
		owner.mustRows(t, ctx, "createUser", call(t, "mutation createUser", fm{"userId": there, "displayName": there, "primaryEmail": there + "@example.test", "role": "user"}))
		for id, says := range map[string]string{there: "Somebody uses this address here already", member: "Somebody in this company has this address already"} {
			var why struct{ Message string }
			if code := act(t, door, inputs("peopleInvite.invite", "", fm{"email": id + "@example.test", "role": "viewer"}), &why); code != "invalid_input" || !strings.Contains(why.Message, says) {
				t.Errorf("inviting %s is answered %q, %q", id, code, why.Message)
			}
		}
		// The owner may invite in their own session too, and is refused the same role there.
		var reply *client.QueryError
		for role, want := range map[string]string{"admin": "role_not_by_link", "viewer": ""} {
			if _, err := owner.queries.ExecuteNamed(ctx, "personInviteCheck", call(t, "builtin personInviteCheck", fm{"accountId": "self", "email": finn, "role": role})); want == "" && err != nil || want != "" && (!errors.As(err, &reply) || reply.ProtocolCode != want) {
				t.Errorf("asked about inviting as %s by the owner, signed in, the Engine says %v, want %s", role, err, want)
			}
		}

		does(t, "peopleGroupCreate.create", "", fm{"name": "New here"})
		groups := list(t, door, "peopleGroups.list")
		team := groups[slices.IndexFunc(groups, func(r row) bool { return r.Fields.Name == "New here" })].ID
		listed := func(email string) (row, bool) {
			t.Helper()
			rows := list(t, door, "peopleInvitations.list")
			at := slices.IndexFunc(rows, func(r row) bool { return r.Fields.Email == email })
			if at < 0 {
				return row{}, false
			}
			return rows[at], true
		}
		// page is the page that a link opens.
		page := func(link *url.URL) shellAnswer {
			t.Helper()
			return fromSignIn(t, ctx, http.MethodGet, link.Path+"?"+link.RawQuery, nil)
		}
		// invites has the owner invite somebody through their assistant, and answers the
		// link that the page of the approval has for them.
		invites := func(in fm, says string, details ...string) *url.URL {
			t.Helper()
			read, again := asks(t, "peopleInvite.invite", "", in)
			t.Logf("inviting asks: %s %q", read.Says, read.Details)
			if read.Says != says || !slices.Equal(read.Details, details) {
				t.Errorf("inviting asks to approve %q %q", read.Says, read.Details)
			}
			var raw json.RawMessage
			if code := act(t, door, again, &raw); code != "" {
				t.Fatalf("inviting is refused after the touch: %q", code)
			}
			var left struct{ Link struct{ URL, For string } }
			fromPage(t, ctx, "/approve/link", map[string]string{"request": read.ID, "key": read.key}, &left)
			link, err := url.Parse(left.Link.URL)
			if err != nil || left.Link.For != in["email"] || len(link.Query().Get("code")) < 20 || link.Scheme+"://"+link.Host != liveOrigin {
				t.Fatal("the page of the approval has no link for them")
			}
			code := link.Query().Get("code")
			connectionSecret("invitation", code)
			var lists json.RawMessage
			door.tell(t, ctx, "read_data", fm{"app": "people", "task": "peopleInvitations.list"}, &lists)
			for _, said := range []string{string(raw), string(lists)} {
				if strings.Contains(said, code) || strings.Contains(said, liveOrigin) {
					t.Error("the assistant is told the link")
				}
			}
			if got, ok := listed(fmt.Sprint(in["email"])); !ok || got.Fields.Role != in["role"] || got.Fields.Delivery == nil || *got.Fields.Delivery != "page" || !slices.Equal(got.Fields.May, []string{"callOff"}) {
				t.Errorf("the invitation is listed as %+v", got)
			}
			// One approval invites one person once, and an address has one open invitation.
			refused(t, door, "approval_ended", again)
			refused(t, door, "invalid_input", inputs("peopleInvite.invite", "", in))
			return link
		}

		link := invites(fm{"email": finn, "role": "member", "group": team}, `Invite "`+finn+`" as a member of "`+company+`", and into the group "New here".`,
			"Member here, but not at the company's clients: works in the apps that are open to them, and manages nobody.", "They get what is shared with the whole company and the group, now and later.")
		if shown := page(link); shown.status != http.StatusOK || !strings.Contains(string(shown.body), "as a member.") || !strings.Contains(string(shown.body), finn) {
			t.Fatalf("the page of the invitation: %d", shown.status)
		}
		var accepted struct{ EnrolmentCode, Email string }
		fromPage(t, ctx, "/invitation/accept", map[string]string{"code": link.Query().Get("code")}, &accepted)
		connectionSecret("enrolment", accepted.EnrolmentCode)
		if accepted.Email != finn || accepted.EnrolmentCode == "" {
			t.Fatalf("the invitation of %q lets nobody in", accepted.Email)
		}
		// Whoever broke off here has the same link to go on with. With a passkey it is over.
		if shown := page(link); shown.status != http.StatusOK {
			t.Errorf("once it was accepted, and without a passkey, the page of the invitation is answered %d", shown.status)
		}
		new := &livePerson{passkey: newPasskey(t, owner.passkey.origin)}
		if status, _ := new.register(t, signIn, "Enrolment "+accepted.EnrolmentCode); status != http.StatusOK {
			t.Fatalf("whoever accepted adds their passkey: %d", status)
		}
		if shown := page(link); shown.status != http.StatusNotFound {
			t.Errorf("once they have a passkey, the page of the invitation is answered %d", shown.status)
		}
		new.signIn(t, ctx, signIn, "finn")
		people := list(t, door, "peopleList.list")
		at := slices.IndexFunc(people, func(r row) bool { return r.Fields.Email == finn })
		if at < 0 || people[at].Fields.Role != "member" || !slices.Contains(people[at].Fields.May, "setRole") {
			t.Fatalf("whoever accepted is not in %+v as a member", people)
		}
		if got, _ := find(t, "peopleGroups.list", team); !slices.Equal(got.Fields.People, []string{people[at].ID}) {
			t.Errorf("in the group are %q", got.Fields.People)
		}
		// They came in by a link and have shown nothing of the address. Who gives them another
		// role reads it, and of the others, whose words are held above, nothing.
		called := finn
		if name := people[at].Fields.Name; name != finn {
			called = `"` + name + `" (` + finn + ")"
		}
		// Also when somebody who knows them makes them an admin, they manage nobody until they
		// have signed in in a way that shows it. Their assistant is told so before anybody is
		// asked to approve anything. They can still leave a group. No letter is sent here, so
		// what they can do afterwards is not in this test.
		approved(t, "peopleSetRole.setRole", people[at].ID, fm{"role": "admin"}, "Make "+called+` an admin of "`+company+`". `+discovery.AddressNotShown)
		access, _ := connectAssistant(t, ctx, new)
		theirs := openDoor(t, ctx, access)
		for _, asked := range []fm{inputs("peopleInvite.invite", "", fm{"email": gus, "role": "viewer"}), inputs("peopleGroupCreate.create", "", fm{"name": "Of an admin"}),
			inputs("peopleSetRole.setRole", member, fm{"role": "viewer"}), inputs("peopleGroupAdd.add", team, fm{"person": member})} {
			var why struct{ Message string }
			if code := act(t, theirs, asked, &why); code != "not_allowed" || !strings.HasPrefix(why.Message, "Sign in once by email or with your work account first") {
				t.Errorf("%v is answered %q, %q", asked, code, why.Message)
			}
		}
		var left toldAction
		if code := act(t, theirs, inputs("peopleGroupRemove.takeOut", team, fm{"person": people[at].ID}), &left); !left.Done {
			t.Errorf("leaving a group is refused %q", code)
		}
		approved(t, "peopleSetRole.setRole", people[at].ID, fm{"role": "viewer"}, "Make "+called+` a viewer of "`+company+`". `+discovery.AddressNotShown)
		if got, still := listed(finn); still {
			t.Errorf("the accepted invitation is still listed as %+v", got)
		}

		link = invites(fm{"email": gus, "role": "viewer"}, `Invite "`+gus+`" as a viewer of "`+company+`".`,
			"Viewer here, but not at the company's clients: looks at the apps that are open to them, and manages nobody.", "They get what is shared with everybody in the company, and join no other group.")
		if shown := page(link); shown.status != http.StatusOK {
			t.Errorf("the page of the invitation: %d", shown.status)
		}
		open, _ := listed(gus)
		does(t, "peopleCallOff.callOff", open.ID, nil)
		if got, still := listed(gus); still {
			t.Errorf("the invitation is still listed as %+v", got)
		}
		if shown := page(link); shown.status != http.StatusNotFound {
			t.Errorf("once it was called off, the page of the invitation is answered %d", shown.status)
		}
		if answer := fromSignIn(t, ctx, http.MethodPost, "/invitation/accept", map[string]string{"code": link.Query().Get("code")}); answer.status != http.StatusNotFound {
			t.Errorf("once it was called off, accepting it is answered %d", answer.status)
		}
	})

	t.Run("a member is shown nobody and changes nothing", func(t *testing.T) {
		for _, task := range []string{"peopleList.list", "peopleGroups.list", "peopleInvitations.list", "peopleRoles.list"} {
			if rows := list(t, anasDoor, task); len(rows) != 0 {
				t.Errorf("%s shows a member %+v", task, rows)
			}
		}
		refused(t, anasDoor, "not_allowed", inputs("peopleGroupCreate.create", "", fm{"name": "Mine"}))
		refused(t, anasDoor, "not_allowed", inputs("peopleSetRole.setRole", member, fm{"role": "admin"}))
	})

	// A role is on the audit trail. Somebody's place in a group says itself who put
	// them there and who took them out.
	t.Run("the Engine records the changes as the owner's", func(t *testing.T) {
		me := memql.BareShortId(fmt.Sprint(owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]))
		roles := 0
		for _, event := range owner.mustRows(t, ctx, "auditEventsByTarget", call(t, "query auditEventsByTarget", fm{"targetId": viewer})) {
			detail := fmt.Sprint(event["detail"])
			if event["action"] == "user_role_changed" && strings.Contains(detail, "admin") && memql.BareShortId(fmt.Sprint(event["actorUserId"])) == me {
				roles++
			}
		}
		if roles != 1 {
			t.Errorf("the change of the role is %d times on the audit trail as the owner's", roles)
		}
		rows := owner.mustRows(t, ctx, "membership", `concept==v1:identity:groupMembership && row.id=="v1:identity:groupMembership:`+group+"-"+member+`"`)
		// The group itself comes with it.
		at := slices.IndexFunc(rows, func(row map[string]any) bool { return row["addedBy"] != nil })
		if at < 0 {
			t.Fatalf("the member's place in the group is not in %v", rows)
		}
		if place := rows[at]; place["status"] != "removed" || place["addedBy"] != me || place["removedBy"] != nil {
			t.Errorf("the member's place in the group is on record as %v", place)
		}
		// Who took them out stays on the server.
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
		defer db.Close()
		var by string
		if err := db.QueryRowContext(ctx, `SELECT coalesce(payload->>'removedBy', '') FROM "MemoryNodes" WHERE id = $1 ORDER BY "createdAt" DESC LIMIT 1`,
			"v1:identity:groupMembership:"+group+"-"+member).Scan(&by); err != nil || by != me {
			t.Errorf("the member was taken out of the group by %q: %v", by, err)
		}
	})

	// The Engine answers 500 rows at once. The people and the invitations beyond them
	// are written as copies, since inviting so many takes minutes.
	t.Run("of hundreds of people and invitations none is left out", func(t *testing.T) {
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
		defer db.Close()
		gone := func() {
			if _, err := db.Exec(`DELETE FROM "MemoryNodes" WHERE id LIKE '%crowd-%'`); err != nil {
				t.Error(err)
			}
		}
		defer gone()
		const many = 520
		copies := func(of string, each int, rows string) {
			t.Helper()
			made, err := db.ExecContext(ctx, `INSERT INTO "MemoryNodes" (id, "createdAt", "createdBy", schema, payload, metadata, "type", concept, provenance)
				SELECT CASE WHEN position($1::text IN id) > 0 THEN replace(id, $1::text, one) ELSE id || one END, "createdAt", "createdBy", schema, replace(payload::text, $1::text, one)::jsonb, metadata, "type", concept, provenance
				FROM (SELECT DISTINCT ON (id) * FROM "MemoryNodes" WHERE `+rows+` ORDER BY id, "createdAt" DESC) latest,
					(SELECT 'crowd-' || lpad(n::text, 4, '0') AS one FROM generate_series(1, $2::int) n) names`, of, many)
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := made.RowsAffected(); n != int64(each*many) {
				t.Fatalf("%d copies of the rows of %s", n, of)
			}
		}
		for _, task := range []string{"peopleInvitations.list", "peopleList.list"} {
			if task == "peopleInvitations.list" {
				copies("dina-people", 1, `concept = 'v1:identity:invitation' AND payload->>'inviteeEmail' = 'dina-people@example.test'`)
			} else {
				gone()
				copies(member, 2, `id LIKE '%user:`+member+`' AND concept = 'v1:identity:user' OR id LIKE '%acct-self-`+member+`' AND concept = 'v1:identity:groupMembership'`)
			}
			var emails []string
			pages, after := 0, ""
			for more := true; more; pages++ {
				in := fm{"app": "people", "task": task}
				if after != "" {
					in["after"] = after
				}
				var told struct {
					Rows []row
					Next string
					Cut  bool
				}
				door.tell(t, ctx, "read_data", in, &told)
				if told.Cut || len(told.Rows) == 0 || len(told.Rows) > 200 || pages > 10 {
					t.Fatalf("page %d of %s has %d rows, cut %t", pages, task, len(told.Rows), told.Cut)
				}
				for _, r := range told.Rows {
					if strings.HasPrefix(r.Fields.Email, "crowd-") {
						emails = append(emails, r.Fields.Email)
						if task == "peopleList.list" && (r.Fields.Role != "member" || !slices.Contains(r.Fields.May, "setRole")) {
							t.Fatalf("somebody is listed as %+v", r)
						}
					}
				}
				after, more = told.Next, told.Next != ""
			}
			if once := len(slices.Compact(slices.Clone(emails))); len(emails) != many || once != many || !slices.IsSorted(emails) || pages < 3 {
				t.Errorf("%s has %d of the %d, %d of them once, on %d pages", task, len(emails), many, once, pages)
			}
		}
		var told struct{ Approval approval }
		code := act(t, door, inputs("peopleSetRole.setRole", "crowd-0520", fm{"role": "admin"}), &told)
		connectionSecret("approval", told.Approval.ID)
		if told.Approval.Says != `Make "crowd-0520" (crowd-0520@example.test) an admin of "`+company+`".` {
			t.Errorf("about the last of them the door asks %q, refused %q", told.Approval.Says, code)
		}
	})

	nothingLogged(t, logs...)
}
