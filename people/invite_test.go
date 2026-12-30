package people

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity/adminops"
	invitationlink "github.com/MemQL/Engine/component/identity/invitation"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// anas are the inputs of an invitation of somebody new.
func anas(role string, more ...string) map[string]any {
	args := map[string]any{"email": "ana@example.test", "role": role}
	if len(more) > 0 {
		args["group"] = more[0]
	}
	return args
}

// Somebody is invited in the words that their approval was given for: the Engine finds
// the address in them. It is asked once, for the account of the session, and what is
// answered is the invitation and where its link went.
func TestSomebodyIsInvited(t *testing.T) {
	discoverytest.RolesDecide(t)
	type done struct {
		OK           bool
		ID, Delivery string
	}
	for _, c := range []struct {
		setting
		args map[string]any
		mail bool
		want string
	}{
		{inCompany(auth.RoleOwner), anas("viewer"), false, `accountId: "self", email: "ana@example.test", role: "viewer"`},
		{inCompany(auth.RoleAdmin), anas("member", "design"), true, `accountId: "self", email: "ana@example.test", groupId: "design", role: "member"`},
		{inClient("developer"), anas("admin", "crew"), false, `accountId: "c1", email: "ana@example.test", groupId: "crew", role: "admin"`},
		{inClient("admin"), map[string]any{"email": "Ana@Example.TEST", "role": "viewer", "group": ""}, true, `accountId: "c1", email: "ana@example.test", role: "viewer"`},
	} {
		kept := &approvals{mail: c.mail}
		p, asked := companyWith(t, c.setting, kept)
		kept.says = wordsOf(t, c.setting, p, "invite", c.args).Says
		if made := changesAsked(*asked); len(made) != 0 {
			t.Errorf("%s: the words had the Engine asked %q", c.name, made)
		}
		var got done
		err := answer(t, c.assistant(), p, "invite", c.args, &got)
		how := map[bool]string{true: "email", false: "page"}[c.mail]
		if err != nil || !got.OK || got.ID == "" || got.Delivery != how || !slices.Equal(changesAsked(*asked), []string{"builtin personInvite(" + c.want + ")"}) {
			t.Errorf("%s: %+v, %v, and the Engine was asked %q", c.name, got, err, changesAsked(*asked))
		}
		if len(kept.links()) != 1 {
			t.Errorf("%s: %d links went out", c.name, len(kept.links()))
		}
	}
}

// Whoever has the link of an invitation can come in. So nothing that this app answers,
// says, asks for or refuses has it in it or the code that it ends in, and nothing is on a
// log or on the audit trail, however the invitation went.
func TestTheLinkOfAnInvitationIsNowhere(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	for name, kept := range map[string]*approvals{"by email": {mail: true}, "on the page": {}, "to nobody": {lost: true}, "by email, which is away": {mail: true, away: true}} {
		var logged bytes.Buffer
		before := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
		p, asked := companyWith(t, s, kept)
		kept.says = wordsOf(t, s, p, "invite", anas("member", "design")).Says
		// An Engine that answers more than it says it does.
		ask := p.ask
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			for _, row := range rows {
				if row["given"] != nil {
					row["invitationUrl"] = kept.links()[0]
				}
			}
			return rows, err
		}
		nodes, err := p.run(s.assistant(), "invite", anas("member", "design"))
		if (err != nil) != kept.lost {
			t.Errorf("%s: %v", name, err)
		}
		seen := []string{kept.says, fmt.Sprintf("%v %#v", err, err), strings.Join(*asked, "\n"), fmt.Sprintf("%+v", kept.trail)}
		for _, node := range nodes {
			seen = append(seen, fmt.Sprintf("%s %s", node.ID, node.Payload))
		}
		for _, method := range []string{"invitations", "list", "groups"} {
			rows, err := p.run(s.assistant(), method, nil)
			if err != nil {
				t.Fatal(err)
			}
			seen = append(seen, string(rows[0].Payload))
		}
		slog.SetDefault(before)
		seen = append(seen, logged.String(), kept.logged.String())
		links := kept.links()
		if len(links) == 0 {
			t.Fatalf("%s: there was no link", name)
		}
		for _, link := range links {
			at, err := url.Parse(link)
			if err != nil || len(at.Query().Get("code")) < 20 {
				t.Fatalf("%s: the link has no code: %v", name, err)
			}
			for _, text := range seen {
				if strings.Contains(text, link) || strings.Contains(text, at.Query().Get("code")) || strings.Contains(text, invitationlink.Hash(at.Query().Get("code"))) {
					t.Errorf("%s: the link is in %s", name, text)
				}
			}
		}
	}
}

// An address that nobody could be invited by, or whom it would be of no use to, is refused
// before anybody approves anything, and the person is told why.
func TestAnAddressIsRefusedBeforeItIsApproved(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, asked := company(t, s, invited("self", "vic", "viewer", "viewer", "design"))
	long := func(n int) string { return strings.Repeat("a", n-len("@example.test")) + "@example.test" }
	for address, want := range map[string]string{
		"ana":                         "people_address_malformed",
		"ana@example.test, bo@x.test": "people_address_malformed",
		"Ana <ana@example.test>":      "people_address_malformed",
		"<ana@example.test>":          "people_address_malformed",
		" ana@example.test":           "people_address_malformed",
		"ana@example.test\n":          "people_address_malformed",
		"аna@example.test":            "people_address_malformed", // a Cyrillic letter
		"ana@exämple.test":            "people_address_malformed",
		"'ana@example.test":           "people_address_malformed", // it could be read without the sign
		"`ana@example.test":           "people_address_malformed",
		`"ana b"@example.test`:        "people_address_malformed",
		long(101):                     "people_address_too_long",
		long(300):                     "people_address_too_long",
		"mo@example.test":             "people_address_in_company",
		"MO@example.test":             "people_address_in_company",
		"Vic@example.test":            "people_address_invited",
		long(100):                     "",
		"o'neil+x_y-z@example.test":   "",
	} {
		args := map[string]any{"email": address, "role": "member", "group": "design"}
		err := answer(t, s.assistant(), p, "inviteSays", args, new(any))
		if refusedAs(err) != want {
			t.Errorf("the words of %q: %v, want %q", address, err, want)
		}
		if want == "" {
			continue
		}
		if err := answer(t, s.assistant(), p, "invite", args, new(any)); refusedAs(err) != want {
			t.Errorf("%q: %v, want %q", address, err, want)
		}
		if refusal := (*memql.BuiltinRefusal)(nil); errors.As(err, &refusal) && strings.Contains(address, "@") && strings.Contains(refusal.Sentence, address) {
			t.Errorf("the refusal of %q names it: %s", address, refusal.Sentence)
		}
	}
	if made := changesAsked(*asked); len(made) != 0 {
		t.Errorf("the Engine was asked %q", made)
	}
}

// What the Engine would refuse an invitation for, it is asked before the person approves
// anything. They hear it in the words, and the change says the same. The question is the
// one that the change asks, and leaves nothing behind.
func TestTheEngineIsAskedBeforeAnybodyApproves(t *testing.T) {
	discoverytest.RolesDecide(t)
	to := func(address string) map[string]any {
		return map[string]any{"email": address, "role": "viewer", "group": "design"}
	}
	s := inCompany(auth.RoleOwner)
	for _, c := range []struct {
		what string
		kept *approvals
		args map[string]any
		want string
	}{
		{"somebody new", &approvals{}, to("ana@example.test"), ""},
		{"somebody of a client", &approvals{}, to("Carla@example.test"), "people_address_in_use"},
		{"somebody suspended", &approvals{}, to("sam@example.test"), "people_address_suspended"},
		{"a domain that is not let in", &approvals{domains: []string{"example.org"}}, to("ana@example.test"), "people_address_not_admitted"},
		{"a domain that is let in", &approvals{domains: []string{"example.test"}}, to("ana@example.test"), ""},
		{"no way to hand over a link", &approvals{keyless: true}, to("ana@example.test"), "people_inviting_no_way"},
	} {
		p, asked := companyWith(t, s, c.kept)
		if err := answer(t, s.assistant(), p, "inviteSays", c.args, new(any)); refusedAs(err) != c.want {
			t.Errorf("%s: the words: %v, want %q", c.what, err, c.want)
		}
		var questions []string
		for _, statement := range *asked {
			if strings.Contains(statement, "personInvite") {
				questions = append(questions, statement)
			}
		}
		want := fmt.Sprintf(`builtin personInviteCheck(accountId: "self", email: %q, groupId: "design", role: "viewer")`, strings.ToLower(c.args["email"].(string)))
		if !slices.Equal(questions, []string{want}) || len(c.kept.trail)+len(c.kept.links()) != 0 {
			t.Errorf("%s: the Engine was asked %q, and has on record %+v", c.what, questions, c.kept.trail)
		}
		c.kept.says = fmt.Sprintf("Invite %q as a viewer.", c.args["email"])
		*asked = nil
		if err := answer(t, s.assistant(), p, "invite", c.args, new(any)); refusedAs(err) != c.want {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
		if made := changesAsked(*asked); !slices.Equal(made, []string{strings.Replace(want, "Check(", "(", 1)}) {
			t.Errorf("%s: the change had the Engine asked %q", c.what, made)
		}
	}
}

// Who else is on the instance is nothing that a client's managers are told. Before the touch
// nothing is different about such an address. After it the person hears that it cannot be,
// and it is the same whether somebody is active or suspended.
func TestAClientsManagerIsNotToldWhoElseIsHere(t *testing.T) {
	discoverytest.RolesDecide(t)
	for _, s := range []setting{inClient("developer"), inClient("admin")} {
		for _, address := range []string{"mo@example.test", "sam@example.test"} {
			kept := &approvals{}
			p, _ := companyWith(t, s, kept)
			args := map[string]any{"email": address, "role": "viewer", "group": "crew"}
			said, new := wordsOf(t, s, p, "invite", args), wordsOf(t, s, p, "invite", anas("viewer", "crew"))
			if new.Says = strings.Replace(new.Says, "ana@example.test", address, 1); !reflect.DeepEqual(said, new) {
				t.Errorf("%s: the words for %s are %+v", s.name, address, said)
			}
			kept.says = said.Says
			_, err := p.run(s.assistant(), "invite", args)
			var refusal *memql.BuiltinRefusal
			if !errors.As(err, &refusal) || refusal.Code != "people_address_not_possible" || refusal.Status != invalidArgument ||
				refusal.Sentence != "This address cannot be invited to this company." || len(kept.links()) != 0 {
				t.Errorf("%s: %s is refused with %#v", s.name, address, err)
			}
		}
	}
}

// The Engine invites nobody unless the role stands in the approved words as well, as a word
// of its own. It does for every role, and an approval for another one is of no use.
func TestTheRoleIsInTheWords(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inClient("owner")
	for _, role := range givable {
		kept := &approvals{}
		p, _ := companyWith(t, s, kept, account(client, "Client", me, false))
		args := anas(string(role))
		said := wordsOf(t, s, p, "invite", args).Says
		for _, other := range givable {
			kept.says = strings.Replace(said, " "+string(role)+" of ", " "+string(other)+" of ", 1)
			want := map[bool]string{false: "failed: people: the Engine invited nobody: approval_for_another"}[other == role]
			if err := answer(t, s.assistant(), p, "invite", args, new(any)); refusedAs(err) != want {
				t.Errorf("a %s by %q: %v, want %q", role, kept.says, err, want)
			}
		}
	}
}

// Nobody is invited to a role or into a group that whoever asks could not give, nor with
// an input that is none.
func TestWhatNobodyIsInvitedTo(t *testing.T) {
	discoverytest.RolesDecide(t)
	// Whoever looks after the instance itself is not let in by a link, and the person is
	// told how they get there.
	for _, s := range []setting{inCompany(auth.RoleOwner), managers[7]} {
		p, asked := company(t, s)
		for role, want := range map[string]string{"owner": "not allowed", "developer": "people_role_not_by_link", "admin": "people_role_not_by_link", "member": ""} {
			if s.role == auth.RoleAdmin && role == "developer" {
				want = "not allowed" // they could not give that one either
			}
			if err := answer(t, s.assistant(), p, "inviteSays", anas(role), new(any)); refusedAs(err) != want {
				t.Errorf("%s: a %s: %v, want %q", s.name, role, err, want)
			}
		}
		if made := changesAsked(*asked); len(made) != 0 {
			t.Errorf("%s had the Engine asked %q", s.name, made)
		}
	}
	for _, s := range []setting{inCompany(auth.RoleAdmin), inClient("admin")} {
		p, asked := company(t, s)
		with := func(more map[string]any) map[string]any {
			args := anas("viewer")
			maps.Copy(args, more)
			return args
		}
		other := map[string]string{"self": "crew", client: "design"}[s.account]
		for _, c := range []struct {
			args map[string]any
			want string
		}{
			{with(map[string]any{"role": "owner"}), "not allowed"}, {with(map[string]any{"role": "developer"}), "not allowed"}, {with(map[string]any{"role": "admin"}), "not allowed"},
			{with(map[string]any{"role": "captain"}), "invalid"}, {with(map[string]any{"role": ""}), "invalid"}, {with(map[string]any{"email": 7}), "invalid"},
			{map[string]any{"role": "viewer"}, "invalid"}, {with(map[string]any{"accountId": "self"}), "invalid"}, {with(map[string]any{"group": 7}), "invalid"},
			{with(map[string]any{"group": other}), "not allowed"}, {with(map[string]any{"group": "old"}), "not allowed"}, {with(map[string]any{"group": "nothing"}), "not allowed"},
			{with(map[string]any{"group": "acct-" + s.account}), "not allowed"},
		} {
			for _, method := range []string{"invite", "inviteSays"} {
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

// What the Engine refuses is told in a sentence of this app where the person can do
// something about it, and as what they may not where it is that. Everything else is a
// failure, without the Engine's text: it was written with the link at hand.
func TestWhyTheEngineInvitedNobody(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, _ := company(t, s)
	ask := p.ask
	const text = "identity.personInvite: https://identity.example.test/invitation?code=secret (audit 1)"
	for code, want := range map[string]string{
		"malformed_email":                 "people_address_malformed",
		"domain_not_allowed":              "people_address_not_admitted",
		"invitation_page_missing":         "people_inviting_no_page",
		"role_not_by_link":                "people_role_not_by_link",
		"address_in_use":                  "people_address_in_use",
		"address_invited":                 "people_address_invited",
		"account_suspended":               "people_address_suspended",
		"address_not_possible":            "people_address_not_possible",
		"address_not_shown":               "people_own_address_not_shown",
		"invitation_delivery_unavailable": "people_inviting_no_way",
		"identity_base_url_unusable":      "people_inviting_no_way",
		"invitation_not_delivered":        "people_not_invited",
		"approval_ended":                  "people_not_invited",
		"account_access_unavailable":      "people_not_invited",
		"group_read_failed":               "people_not_invited",
		"group_not_found":                 "people_changed_meanwhile",
		"group_not_active":                "people_changed_meanwhile",
		"invitation_group_other_account":  "people_changed_meanwhile",
		"role_above_inviter":              "not allowed",
		"role_cannot_admit":               "not allowed",
		"account_invitation_role_refused": "not allowed",
		"client_invitation_refused":       "not allowed",
		"invitee_rank_not_below_inviter":  "not allowed",
		"approval_required":               "failed: people: the Engine invited nobody: approval_required",
		"approval_for_another":            "failed: people: the Engine invited nobody: approval_for_another",
		"connection_in_another_account":   "failed: people: the Engine invited nobody: connection_in_another_account",
		"account_required":                "failed: people: the Engine invited nobody: account_required",
	} {
		status := int32(permissionDenied)
		switch code {
		case "account_required":
			status = invalidArgument
		case "account_access_unavailable", "group_read_failed":
			status = unavailable
		}
		p.ask = failing(ask, "personInvite", &memql.BuiltinRefusal{Status: status, Code: code, Sentence: text})
		if err := answer(t, s.assistant(), p, "invite", anas("member"), new(any)); refusedAs(err) != want || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s is passed on as %v", code, err)
		}
	}
	for said, want := range map[error]string{
		memql.ErrCapabilityNotHeld:                           "not allowed",
		errors.New(text):                                     "failed: people: the Engine did not say whether somebody is invited",
		fmt.Errorf("%s: %w", text, context.DeadlineExceeded): "failed: " + context.DeadlineExceeded.Error(),
	} {
		for method, operation := range map[string]string{"invite": "personInvite", "inviteSays": "personInviteCheck"} {
			p.ask = failing(ask, operation, said)
			if err := answer(t, s.assistant(), p, method, anas("member"), new(any)); refusedAs(err) != want {
				t.Errorf("%s: %v is passed on as %v", method, said, err)
			}
		}
	}
}

// The Engine names the roles that somebody can be invited to. The catalogue has these and
// no other, in their order, and never one that this app has no words for.
func TestTheRolesToInviteToAreTheEngines(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inClient("owner")
	p, _ := company(t, s, account(client, "Client", me, false))
	ask := p.ask
	for _, c := range []struct{ named, want []any }{
		{[]any{"member", "viewer"}, []any{"member", "viewer"}}, {[]any{"viewer"}, []any{"viewer"}}, {[]any{"developer", "viewer"}, []any{"developer", "viewer"}},
		{[]any{"owner", "captain", "member"}, []any{"member"}}, {[]any{"owner"}, nil}, {[]any{}, nil}, {nil, nil},
	} {
		p.ask = func(ctx context.Context, statement string) ([]map[string]any, error) {
			rows, err := ask(ctx, statement)
			if err == nil && strings.Contains(statement, "accountAccess(") {
				rows[0]["invites"] = c.named
			}
			return rows, err
		}
		found, err := discovery.Read(s.assistant(), p.engine, "appForMe", map[string]any{"app": "people"})
		if err != nil {
			t.Fatal(err)
		}
		var got []any
		for _, task := range found.App.Tasks {
			for _, in := range task.Inputs {
				if task.Intent == "invite" && in.Name == "role" {
					got = in.Choices
				}
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("the Engine names %v, and the catalogue has %v", c.named, got)
		}
		for _, role := range []string{"owner", "developer", "admin", "member", "viewer"} {
			if err := answer(t, s.assistant(), p, "inviteSays", anas(role), new(any)); (err == nil) != slices.Contains(c.want, any(role)) {
				t.Errorf("the Engine names %v, and the words for a %s are %v", c.named, role, err)
			}
		}
	}
}

// The link of an invitation opens a page of the instance. The Engine names no role where
// that page is missing. Then nobody is offered to invite, and nobody is invited. Calling
// off goes on.
func TestNobodyIsInvitedWithoutThePageToAcceptOn(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inCompany(auth.RoleOwner)
	p, asked := companyWith(t, s, &approvals{closed: true}, invited("self", "vic", "viewer", "viewer", "design"))
	for _, target := range []map[string]any{{"app": "people"}, {"app": "people", "recordId": "vic", "recordType": "invitation"}} {
		found, err := discovery.Read(s.assistant(), p.engine, "appForMe", target)
		if err != nil || slices.ContainsFunc(found.App.Tasks, func(task discovery.Task) bool { return task.Intent == "invite" }) {
			t.Errorf("%v: inviting is offered, or %v", target, err)
		}
	}
	for _, method := range []string{"invite", "inviteSays"} {
		if err := answer(t, s.assistant(), p, method, anas("member"), new(any)); refusedAs(err) != "not allowed" {
			t.Errorf("%s: %v", method, err)
		}
	}
	if made := changesAsked(*asked); len(made) != 0 {
		t.Errorf("the Engine was asked %q", made)
	}
	if err := answer(t, s.assistant(), p, "callOff", map[string]any{"id": "vic"}, new(any)); err != nil {
		t.Error("calling off:", err)
	}
}

// The words name the address, the role and what it allows, and the group with what it
// does. Whoever accepts is in the company's own group at once, so they say what that gives,
// with another group and without. Where the role counts for the whole instance they say so,
// and that the companies of its clients are no part of that.
func TestTheWordsOfAnInvitation(t *testing.T) {
	discoverytest.RolesDecide(t)
	listed := func(apps ...string) discoverytest.Row {
		crew := group(client, "crew", "Crew")
		crew.Fields["allowedApps"] = apps
		return crew
	}
	twin, holds := group("self", "design2", "Design"), []discoverytest.Row{granted("design", "read", "app:work", "allow"), granted("design", "read", "app:commerce", "deny")}
	onCrew := granted("crew", "read", "app:commerce", "deny")
	owned := []discoverytest.Row{account(client, "Client", me, false)}
	for _, c := range []struct {
		setting
		args map[string]any
		more []discoverytest.Row
		want words
	}{
		{inClient("owner"), anas("developer"), owned, words{`Invite "ana@example.test" as a developer of "Client".`, []string{
			"Developer: builds the company's apps, and manages everybody but its owner and its other developers.", "They get what is shared with everybody in the company, and join no other group."}}},
		{managers[7], anas("member"), nil, words{`Invite "ana@example.test" as a member of "Example".`, []string{
			"Member here, but not at the company's clients: works in the apps that are open to them, and manages nobody.", "They get what is shared with everybody in the company, and join no other group."}}},
		{inCompany(auth.RoleOwner), anas("viewer", "design"), nil, words{`Invite "ana@example.test" as a viewer of "Example", and into the group "Design".`, []string{
			"Viewer here, but not at the company's clients: looks at the apps that are open to them, and manages nobody.", "They get what is shared with the whole company and the group, now and later."}}},
		{inCompany(auth.RoleOwner), anas("viewer", "design"), append(holds, twin), words{`Invite "ana@example.test" as a viewer of "Example", and into the group "Design".`, []string{
			"Viewer here, but not at the company's clients: looks at the apps that are open to them, and manages nobody.", "They get what is shared with the whole company and the group, now and later, and: Work.",
			`Another group has this name. This one has the id "design".`, "The group holds back from them: Commerce."}}},
		{inClient("developer"), anas("member", "crew"), []discoverytest.Row{listed("app:interface")}, words{`Invite "ana@example.test" as a member of "Client", and into the group "Crew".`, []string{
			"Member: works in the apps that are open to them, and manages nobody.", "They get what is shared with the whole company and the group, now and later.",
			"Its people open only apps on a list of theirs. This group's list: Interface."}}},
		{inClient("developer"), anas("member", "crew"), []discoverytest.Row{listed("app:interface"), onCrew}, words{`Invite "ana@example.test" as a member of "Client", and into the group "Crew".`, []string{
			"Member: works in the apps that are open to them, and manages nobody.", "They get what is shared with the whole company and the group, now and later.",
			"The group holds back from them: Commerce, and every app that is on no list (its own: Interface)."}}},
		{inClient("developer"), anas("admin", "crew"), []discoverytest.Row{listed("app:interface"), onCrew}, words{`Invite "ana@example.test" as an admin of "Client", and into the group "Crew".`, []string{
			"Admin: runs the company's apps, and manages its members and viewers.", "They get what is shared with the whole company and the group, now and later.",
			"The group holds back from them: Commerce."}}},
	} {
		p, _ := company(t, c.setting, c.more...)
		if got := wordsOf(t, c.setting, p, "invite", c.args); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %v:\n%+v, want\n%+v", c.name, c.args, got, c.want)
		}
	}
}

// Whatever a group and a company are called, and however long an address is that can be
// invited, the words have it whole. The Engine invites nobody whose address is not in
// them.
func TestTheWholeAddressIsInTheWords(t *testing.T) {
	discoverytest.RolesDecide(t)
	s := inClient("owner")
	address := strings.Repeat("a", longestInvited-len("@example.test")) + "@example.test"
	name := strings.Repeat("Night shift ", 9)[:discovery.LongestGroup]
	kept := &approvals{}
	p, _ := companyWith(t, s, kept, group(client, "crew", name), account(client, strings.Repeat("e", 300), me, false))
	args := map[string]any{"email": address, "role": "developer", "group": "crew"}
	said := wordsOf(t, s, p, "invite", args)
	if !strings.Contains(said.Says, `"`+address+`"`) || !strings.Contains(said.Says, `"`+name+`"`) || len([]rune(said.Says)) > 300 {
		t.Errorf("the words are %s", said.Says)
	}
	kept.says = said.Says
	if err := answer(t, s.assistant(), p, "invite", args, new(any)); err != nil {
		t.Error("with those words the Engine says", err)
	}
	// The stand-in for the approval says nothing by itself.
	kept.says = "Something else."
	if err := answer(t, s.assistant(), p, "invite", args, new(any)); refusedAs(err) != "failed: people: the Engine invited nobody: approval_for_another" {
		t.Error("with other words:", err)
	}
}

// links are all that went out, whoever has them.
func (a *approvals) links() (links []string) {
	for _, left := range a.left {
		links = append(links, left.URL)
	}
	for _, sent := range a.sent {
		links = append(links, sent.LinkURL)
	}
	return links
}

func (a *approvals) send(_ context.Context, mail adminops.InvitationEmail) error {
	a.sent = append(a.sent, mail)
	if a.away {
		return errors.New("the mail server is away: " + mail.LinkURL)
	}
	return nil
}
