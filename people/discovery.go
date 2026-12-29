package people

import (
	"context"
	"slices"

	"github.com/MemQL/Engine/component/auth"

	"github.com/MemQL/OS/discovery"
)

func looks(method string) *discovery.Endpoint {
	return &discovery.Endpoint{Method: method, Verb: auth.VerbRead, Resource: resource}
}

func manages(method string) *discovery.Endpoint {
	return &discovery.Endpoint{Method: method, Verb: auth.VerbExecute, Resource: manageResource}
}

// reading is a task that reads one of the app's lists.
func reading(operation, method, subject, key string, fields ...discovery.OfferedField) discovery.Binding {
	of := reads[method]
	b := discovery.Binding{Channel: "builtin", Operation: operation, Endpoint: looks(method), Subject: subject, Intent: "list", Shape: "many", Outputs: []string{of.name},
		Offered: &discovery.Offered{Read: &discovery.OfferedRead{Rows: of.name, Key: key, Fields: fields}}}
	if of.pages {
		b.Inputs, b.Outputs = map[string]string{"after": discovery.Cursor}, append(b.Outputs, "next")
		b.Offered.Read.Next, b.Offered.Read.After = "next", "after"
	}
	return b
}

// changing is the offer of a change. All of them can come to nothing because others
// change the same company, or because whoever asks manages nobody yet.
func changing(refusals ...discovery.OfferedRefusal) *discovery.Offered {
	return &discovery.Offered{Action: &discovery.OfferedAction{Refusals: append(refusals, ownAddress, changedMeanwhile)}}
}

// onRecord is a change of one record. It is there for a record whose row says so. Its
// method and its intent have one name.
func onRecord(operation, kind, intent, effect string, affects []string, more ...string) discovery.Binding {
	b := discovery.Binding{Channel: "builtin", Operation: operation, Endpoint: manages(intent), Subject: kind, RecordType: kind, Intent: intent, Effect: effect, Shape: "one",
		ByRole: true, RequiresRecord: true, Check: open(intent), Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: affects,
		Offered: changing()}
	for _, input := range more {
		b.Inputs[input] = discovery.Person
	}
	// What the person approves they also have to confirm on a page of their own.
	if touched[intent] {
		b.Confirm, b.Offered.Action.Touch = true, operation+says
	}
	return b
}

// byRole is what there is only where roles decide.
func byRole(b discovery.Binding) discovery.Binding {
	b.ByRole = true
	return b
}

// byPlace gives some fields of a read other words where places decide, and adds some.
func byPlace(b discovery.Binding, says map[string]string, more ...discovery.OfferedField) discovery.Binding {
	b.Offered.Read.ByPlace, b.Offered.Read.OnTeam = says, more
	return b
}

// onTeam is a read of the roles, for whoever sees to the team where places decide.
func onTeam(operation, subject, intent, effect string, read discovery.OfferedRead, outputs ...string) discovery.Binding {
	return discovery.Binding{Channel: "builtin", Operation: operation, Endpoint: manages(operation), Subject: subject, Intent: intent, Effect: effect, Shape: "many", OnTeam: true,
		Outputs: outputs, Inputs: map[string]string{}, Check: seesToTeam, Offered: &discovery.Offered{Read: &read}}
}

func init() {
	field := func(name, says string) discovery.OfferedField { return discovery.OfferedField{Name: name, Says: says} }
	everything := []string{"peopleList", "peopleGroups"}
	setsRole := onRecord("peopleSetRole", "person", "setRole", "Give somebody in the company another role. It has to rank below that of whoever gives it.", []string{"peopleList"}, "role")
	setsRole.Variants = theirRoles
	takesOut := onRecord("peopleGroupRemove", "group", "takeOut", "Take somebody out of a group, or leave it. They stay in the company, and lose what is shared with the group.", everything, "person")
	takesOut.Offered = changing(groupHoldsBack)
	callsItOff := onRecord("peopleCallOff", "invitation", "callOff", "Call off an invitation that nobody has accepted yet. Its link stops working.", []string{"peopleInvitations"})
	callsItOff.Offered, callsItOff.ByRole = changing(notCalledOff), false
	itsRoles := onTeam("teamRoles", "role of the team", "list", "List the roles of the team, each with what it gives and who has it.", discovery.OfferedRead{
		Rows: "roles", Key: "id", Next: "next", After: "after", Fields: []discovery.OfferedField{
			field("name", "What the role is called."),
			field("permissions", "What it gives: each permission with its app in appName and its words in says; gives is false for one that gives nothing here."),
			field("people", "Who has it: the id and the name of each, and whether they are suspended."),
			field("sameAs", "The id and the name of each other role with exactly the same permissions."),
			field("shipped", "Whether the role comes with the program."),
			field("edited", "Whether a role that comes with the program was changed here."),
		}}, "roles", "next")
	itsRoles.Inputs["after"] = discovery.Cursor
	without := onTeam("teamRoles", "member without a role", "withoutRole", "List the members who have no role yet, and need one.", discovery.OfferedRead{
		Rows: "withoutRole", Key: "id", Fields: []discovery.OfferedField{
			field("name", "Their name."),
			field("suspended", "Whether they are suspended."),
		}}, "withoutRole")
	without.Inputs["after"] = discovery.Cursor // the members are the same on every page
	suspended := onTeam("teamSuspended", "suspended person", "list", "List who on the team is suspended, whom peopleList.list leaves out.", discovery.OfferedRead{
		Rows: "people", Key: "id", Next: "next", After: "after", Fields: []discovery.OfferedField{
			field("name", "Their name, or their address when they gave none."),
			field("email", "The address that they sign in with."),
			field("place", "What they are again when it ends: manager or member."),
			field("roles", "The id and the name of each role that they have again then."),
		}}, "people", "next")
	suspended.Inputs["after"] = discovery.Cursor
	onePerson := onTeam("teamPerson", "person", "look", "See the roles of somebody on the team, what they have beside them, and all that they can do.", discovery.OfferedRead{Fields: []discovery.OfferedField{
		field("place", "What they are on this team: owner, manager or member."),
		field("roles", "The id and the name of each of their roles."),
		field("broughtInBy", "The id and the name of who brought them in, both empty when not known."),
		field("suspended", "Whether they are suspended, and can do nothing until that ends."),
		field("apps", "The permissions of each app: held when they can use it, from names the roles that give it, ticked when it is given to them alone."),
	}}, "place", "roles", "broughtInBy", "suspended", "apps")
	onePerson.Shape, onePerson.RecordType, onePerson.RequiresRecord, onePerson.Inputs["id"] = "one", "person", true, discovery.Record
	onePerson.Check = open("look")
	discovery.Register(discovery.App{
		Protected: []discovery.Protected{
			{ID: "teamRoles", Title: "Make, change and delete roles", Operations: "teamPermissions teamRoleCheck teamRoleSave teamRoleReset teamRoleDelete", Check: seesToTeam},
			{ID: "personsRoles", Title: "Change what somebody on the team may do", Operations: "teamPersonRolesCheck teamPersonRolesSet teamPersonPermissionsCheck teamPersonPermissionsSet", Check: seesToTeam},
		},
		ID: "people", Domain: "people", Provider: pluginName, Name: "People",
		Purpose:  "See the people, groups and invitations of your company, and change them where your role allows it.",
		OnTeam:   "See who is on your team. The Owner and the Managers also see what each may do and who is invited, and change that.",
		Resource: resource, RecordType: "person", RecordTypes: []string{"person", "group", "invitation"}, Inspect: inspect,
		Tasks: []discovery.Binding{
			byPlace(reading("peopleList", "list", "person", "id",
				field("name", "Their name, or their address when they gave none; an empty list means that the people are shown to the company's managers alone."),
				field("email", "The address that they sign in with; it tells apart two people of one name."),
				field("role", "Their role in this company, from the highest on: owner, developer, admin, member or viewer."),
				field("me", "Whether this is the person that you work for."),
				field("may", "What your person can do about them: setRole, add (into a group) and takeOut (of a group); empty when nothing.")),
				map[string]string{"role": "What they are on this team: owner, manager or member."},
				field("roles", "The id and the name of each role that they have on the team; the Owner and a Manager have none and need none."),
				field("seesSales", "Whether they see the sales, which no role gives.")),
			byRole(reading("peopleGroups", "groups", "group", "id",
				field("name", "The group's name."),
				field("kind", "company for the company's own group, which holds everybody and stays as it is, or custom."),
				field("people", "The ids of the people in it, as peopleList.list has them; somebody who is suspended is left out."),
				field("holdsBack", "What it takes away from whoever is in it, or null when that is not known; while there is any, nobody can be taken out of it here."),
				field("may", "What your person can do with it: add, takeOut, rename and archive; empty when nothing."))),
			byPlace(reading("peopleInvitations", "invitations", "invitation", "id",
				field("email", "The address that was invited."),
				field("role", "The role that they get in this company when they accept."),
				field("groups", "The ids of the groups that they join when they accept, as peopleGroups.list has them."),
				field("expires", "When it ends by itself, in UTC."),
				field("delivery", "Where its link is: email when it was sent to that address, page when it was left on the page where it was approved, failed, or null when not known."),
				field("may", "callOff when your person can call it off here; when empty, that is not possible here.")),
				map[string]string{"role": "member, as whoever accepts an invitation is one.",
					"groups": "The ids of groups from before, which give nobody anything.",
					"may":    "callOff when your person can call it off here, and invite when it has lapsed and they can invite the address again."},
				field("roles", "The id and the name of each role that they have when they accept."),
				field("lapsed", "Whether nobody can accept it any more, because it brings no role; the address can be invited again then.")),
			byRole(reading("peopleRoles", "roles", "role", "name",
				field("name", "A role that your person may give, as peopleSetRole.setRole takes it."),
				field("says", "What the role allows."))),
			setsRole,
			{Channel: "builtin", Operation: "peopleInvite", Endpoint: manages("invite"), Subject: "invitation", Intent: "invite", Shape: "one", Confirm: true, ByRole: true,
				Inputs: map[string]string{"email": discovery.Person, "role": discovery.Person, "group": discovery.Person}, Outputs: []string{"ok", "id", "delivery"},
				Affects: []string{"peopleInvitations"}, Variants: rolesToInviteTo,
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "peopleInvite" + says, Refusals: []discovery.OfferedRefusal{
					notAnAddress, addressTooLong, isHere, isInvited, inUse, isSuspended, notPossible, notAdmitted, notByLink, noPage, noWay, notInvited, ownAddress, changedMeanwhile}}}},
			itsRoles, without, suspended, onePerson,
			{Channel: "builtin", Operation: "teamInvite", Endpoint: manages("teamInvite"), Subject: "somebody", Intent: "invite", Shape: "one", Confirm: true, OnTeam: true,
				Inputs: map[string]string{"email": discovery.Person, "roles": discovery.Person}, Outputs: []string{"ok", "id", "delivery"},
				Affects: []string{"peopleInvitations"}, Check: seesToTeam,
				Offered: &discovery.Offered{Action: &discovery.OfferedAction{Touch: "teamInvite" + says, Refusals: []discovery.OfferedRefusal{
					notAnAddress, addressTooLong, noRoles, roleGone, roleNotTheirs, tooMuchToRead, isHere, isInvited, inUse, isSuspended, notPossible, notAdmitted, noPage, noWay, notInvited, ownAddress, changedMeanwhile}}}},
			callsItOff,
			onRecord("peopleGroupAdd", "group", "add", "Put somebody of the company into a group. They get what is shared with it.", everything, "person"),
			takesOut,
			onRecord("peopleGroupRename", "group", "rename", "Give a group another name. Who is in it and what is shared with it stay the same.", []string{"peopleGroups"}, "name"),
			onRecord("peopleGroupArchive", "group", "archive", "Archive a group. Everybody in it leaves it and loses what is shared with it. They stay in the company.", append(everything, "peopleInvitations")),
			{Channel: "builtin", Operation: "peopleGroupCreate", Endpoint: manages("create"), Subject: "group", Intent: "create", Shape: "one", ByRole: true,
				Inputs: map[string]string{"name": discovery.Person}, Outputs: []string{"ok", "id"}, Affects: everything, Check: managesPeople,
				Offered: changing()},
		}})
}

// at is the company of a question to the catalogue, or nil when whoever asks does
// not hold the grant. What could not be read is noted.
func at(ctx context.Context, r discovery.Request) *directory {
	p, ok := r.Engine.IntegrationByName(pluginName).(*provider)
	if !ok {
		return nil
	}
	d, err := p.look(ctx, caller{person: r.Session.Person, account: r.Session.Account.AccountID}, auth.VerbExecute, manageResource)
	discovery.NoteReadFailure(ctx, err)
	if err != nil {
		return nil
	}
	return d
}

// selected is a record in its company: what its row says may be done, the roles that a
// person can be given, and those that somebody new can be invited to.
type selected struct {
	manages bool
	team    bool // whoever asks sees to the team
	may     []string
	roles   []any
	invited []any
}

func inspect(ctx context.Context, r discovery.Request) any {
	d, found := at(ctx, r), selected{}
	if d == nil {
		return found
	}
	found.manages, found.invited, found.team = d.manages, d.newRoles(), d.admits && d.primary
	// An assistant is offered what their own address alone stands in the way of, though no row
	// says that they may: the refusal says what to do. What is not offered is refused without it.
	d.notShown = false
	switch r.Target.Kind {
	case "person":
		if m, ok := d.member(r.Target.ID); ok {
			// Being put into a group is a task of the group.
			found.may = d.mayChange(m)
			if found.team {
				found.may = append(found.may, "look")
			}
			for _, role := range d.roles(m) {
				found.roles = append(found.roles, string(role))
			}
		}
	case "group":
		if g, ok := d.team(r.Target.ID); ok {
			found.may = d.mayDo(g)
			// An assistant is offered it all the same: the refusal says why it cannot.
			if d.keeps(g) {
				found.may = append(found.may, "takeOut")
			}
		}
	case "invitation":
		if i := slices.IndexFunc(d.invitations, func(i invitation) bool { return i.ID == r.Target.ID }); i >= 0 {
			found.may = d.mayCall(d.invitations[i])
		}
	}
	return found
}

func open(intent string) discovery.Check {
	return func(_ context.Context, r discovery.Request) bool {
		found, _ := r.Facts.(selected)
		return slices.Contains(found.may, intent)
	}
}

func theirRoles(_ context.Context, r discovery.Request) []discovery.Variant {
	found, _ := r.Facts.(selected)
	return []discovery.Variant{{Choices: map[string][]any{"role": found.roles}}}
}

// newRoles are the choices of a role for somebody who is invited.
func (d *directory) newRoles() (choices []any) {
	for _, role := range d.invites {
		choices = append(choices, string(role))
	}
	return choices
}

// rolesToInviteTo has inviting offered where there is a role to invite to, for a question
// about no record as well.
func rolesToInviteTo(ctx context.Context, r discovery.Request) []discovery.Variant {
	found, ok := r.Facts.(selected)
	if !ok {
		if d := at(ctx, r); d != nil {
			found.invited = d.newRoles()
		}
	}
	if len(found.invited) == 0 {
		return nil
	}
	return []discovery.Variant{{Choices: map[string][]any{"role": found.invited}}}
}

// managesPeople answers for a question about no record as well.
func managesPeople(ctx context.Context, r discovery.Request) bool {
	if found, ok := r.Facts.(selected); ok {
		return found.manages
	}
	d := at(ctx, r)
	return d != nil && d.manages
}

// seesToTeam says that whoever asks is the Owner or a Manager where places decide.
func seesToTeam(ctx context.Context, r discovery.Request) bool {
	if found, ok := r.Facts.(selected); ok {
		return found.team
	}
	d := at(ctx, r)
	return d != nil && d.admits && d.primary
}
