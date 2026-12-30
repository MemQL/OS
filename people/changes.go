package people

// changes.go -- each change of this app: whether it may be made, what the Engine is
// asked for, and the words that its person approves. One judgement answers all
// three, so nobody approves something else than is done.

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// change is one that whoever asks may make.
type change struct {
	run     string         // the Engine's operation, or "" for accountAccessUpdate
	checks  string         // the one that says whether it would be made, or ""
	ask     map[string]any // its arguments
	makes   string         // what the Engine calls the id of what it made, or ""
	says    string
	details []string
	// brings says that the check answers what else the person has to read: each role of an
	// invitation with all that it gives.
	brings bool
}

// judge decides about a change of the company, by its inputs.
type judge = func(*directory, map[string]any) (change, error)

var changes = map[string]judge{"callOff": callOff, "setRole": setRole, "add": add, "takeOut": takeOut, "create": create, "rename": rename, "archive": archive, "invite": invite, "teamInvite": teamInvite}

// touched are the changes that the person approves each time: what gives somebody
// access, what cannot be taken back, and another name for a group, because the name
// is what they read the next time that they approve something about it.
var touched = map[string]bool{"setRole": true, "add": true, "rename": true, "archive": true, "invite": true, "teamInvite": true}

// What this app refuses for a reason of its own, which the person is told.
var (
	groupHoldsBack = discovery.OfferedRefusal{Code: "people_group_holds_back", As: discovery.NotPossible,
		Says: "This group holds something back from whoever is in it, and leaving it could give them that, so nobody can be taken out of it here."}
	changedMeanwhile = discovery.OfferedRefusal{Code: "people_changed_meanwhile", As: discovery.TryAgain,
		Says: "Others were changing the people of this company just now, and nothing was changed."}
	// The Engine refuses it as address_not_shown. No task here changes an owner, so it is
	// always the address of whoever asks.
	ownAddress = discovery.OfferedRefusal{Code: "people_own_address_not_shown", As: discovery.NotPossible,
		Says: "Sign in once by email or with your work account first: until then you can't invite people or change what others may do."}
	notCalledOff = discovery.OfferedRefusal{Code: "people_not_called_off", As: discovery.TryAgain,
		Says: "It is not certain that the invitation was called off, so look at the list again, and try once more if it is still there."}
)

// errNotSaid is why nothing is done about a group whose Engine does not say what it
// does: to go on would be to say that it does nothing.
var errNotSaid = errors.New("people: the Engine did not say whether a group has a list of apps")

func invalid(why string) error { return fmt.Errorf("%w: %s", memql.ErrInvalidArgument, why) }

// The codes of gRPC for a refusal, and for what cannot be answered just now. The Engine
// takes them by number.
const (
	invalidArgument    = 3
	permissionDenied   = 7
	failedPrecondition = 9
	unavailable        = 14
)

// refusal refuses for one of this app's own reasons. It was refused before anything was
// changed, and the status says so.
func refusal(own discovery.OfferedRefusal) error {
	status := map[string]int32{discovery.WrongInput: invalidArgument, discovery.TryAgain: failedPrecondition}[own.As]
	return &memql.BuiltinRefusal{Status: cmp.Or(status, permissionDenied), Code: own.Code, Sentence: own.Says}
}

// inputs are these inputs of a call, in this order. Each is a text, and there is no
// other.
func inputs(args map[string]any, names ...string) ([]string, error) {
	out := make([]string, len(names))
	for i, name := range names {
		value, ok := args[name].(string)
		if !ok || value == "" {
			return nil, invalid(name + " is missing")
		}
		out[i] = value
	}
	if len(args) != len(names) {
		return nil, invalid("an input that this change does not take")
	}
	return out, nil
}

// judged is a judgement, for whoever asks as they are now. As long as nobody has shown that
// their address is theirs, the Engine lets them leave a group and call an invitation off, and
// nothing else. What they could not do anyway is refused for its own reason.
func (d *directory) judged(judge judge, args map[string]any) (change, error) {
	c, err := judge(d, args)
	if err == nil && d.notShown && c.run != callsOff && c.ask["operation"] != "leave" {
		return change{}, refusal(ownAddress)
	}
	return c, err
}

func callOff(d *directory, args map[string]any) (change, error) {
	in, err := inputs(args, "id")
	if err != nil {
		return change{}, err
	}
	at := slices.IndexFunc(d.invitations, func(i invitation) bool { return i.ID == in[0] })
	if at < 0 || len(d.mayCall(d.invitations[at])) == 0 {
		return change{}, memql.ErrCapabilityNotHeld
	}
	return change{run: callsOff, ask: map[string]any{"invitationId": in[0]}}, nil
}

func setRole(d *directory, args map[string]any) (change, error) {
	in, err := inputs(args, "id", "role")
	if err != nil {
		return change{}, err
	}
	m, known := d.member(in[0])
	role := auth.AccountRole(in[1])
	switch {
	case !auth.ValidAccountRole(role):
		return change{}, invalid("there is no such role")
	case !known || !d.below(m):
		return change{}, memql.ErrCapabilityNotHeld
	case d.has(m, role):
		return change{}, invalid("they have this role already")
	case !slices.Contains(d.roles(m), role):
		return change{}, memql.ErrCapabilityNotHeld
	}
	now := "Role now: " + string(m.Role) + "."
	if held := d.held[m.ID]; d.byInstance {
		if _, exactly := accountRole(held); !exactly {
			now = "Role now: " + discovery.Quoted(held, 40) + ", a role that was made here."
		}
	}
	details := []string{now, allowed(role, "")}
	if d.byInstance {
		details = append(details, "The role is for this company and the whole system here. It gives them no role in its clients' companies.")
	}
	if d.endsMachines(m, role) {
		details = append(details, "Machines that they connected may stop working here, for them as well.")
	} else if d.byInstance && m.Role == auth.AccountDeveloper {
		// Only a developer or an owner of the instance lends one.
		details = append(details, "Machines that they lent to others may stop working for those.")
	}
	says := "Make " + called(m) + " " + article[role] + " " + string(role) + " of " + d.company() + "."
	if m.notShown {
		says += " " + discovery.AddressNotShown
	}
	return change{ask: map[string]any{"operation": "members", "userIds": []string{m.ID}, "role": string(role)}, says: says, details: details}, nil
}

// endsMachines says that somebody can lose the machines that they connected, with this
// role: Fleet asks whether its owner may still have one. Whether they connected any is
// not known here.
func (d *directory) endsMachines(m member, role auth.AccountRole) bool {
	if d.primary {
		// Where the two owner roles are separate their role on the instance stays, and a
		// viewer of the company only looks all the same.
		return role == auth.AccountViewer
	}
	// Whoever manages a client's company has all its apps, and a member those that a
	// list names, but for the instance's staff.
	manages := auth.AccountRoleRank(m.Role) >= auth.AccountRoleRank(auth.AccountAdmin)
	return d.fleet && (role == auth.AccountViewer || role == auth.AccountMember && manages && !m.staff)
}

// allows is what each role that can be given allows, for people.
var allows = map[auth.AccountRole]string{
	auth.AccountDeveloper: "Builds the company's apps, and manages everybody but its owner and its other developers.",
	auth.AccountAdmin:     "Runs the company's apps, and manages its members and viewers.",
	auth.AccountMember:    "Works in the apps that are open to them, and manages nobody.",
	auth.AccountViewer:    "Looks at the apps that are open to them, and manages nobody.",
}

// allowed is the line of what a role allows, and where it counts.
func allowed(role auth.AccountRole, where string) string {
	name, what := string(role), allows[role]
	return strings.ToUpper(name[:1]) + name[1:] + where + ": " + strings.ToLower(what[:1]) + what[1:]
}

var article = map[auth.AccountRole]string{auth.AccountDeveloper: "a", auth.AccountAdmin: "an", auth.AccountMember: "a", auth.AccountViewer: "a"}

// membership is the group and the person that a change of who is in a group names,
// and whether they are in it. may says whom whoever asks may make the change for.
func (d *directory) membership(args map[string]any, may func(member) bool) (g team, m member, in bool, err error) {
	named, err := inputs(args, "id", "person")
	if err != nil {
		return g, m, false, err
	}
	g, isGroup := d.team(named[0])
	m, known := d.member(named[1])
	if !isGroup || !known || !may(m) {
		return g, m, false, memql.ErrCapabilityNotHeld
	}
	return g, m, slices.Contains(g.UserIDs, m.ID), nil
}

// What the words say of the groups that somebody comes into. Whoever accepts an invitation
// is in the company's own at once, with another group or without.
const (
	gets     = "They get what is shared with the group, now and later."
	getsAnd  = "They get what is shared with the group, now and later, and: "
	heldBack = "The group holds back from them: "

	invitedGets    = "They get what is shared with everybody in the company, and join no other group."
	invitedGetsToo = "They get what is shared with the whole company and the group, now and later."
	invitedGetsAnd = "They get what is shared with the whole company and the group, now and later, and: "
)

func add(d *directory, args map[string]any) (change, error) {
	g, m, in, err := d.membership(args, d.below)
	if err != nil {
		return change{}, err
	}
	switch {
	case in:
		return change{}, invalid("they are in this group already")
	case d.hides(g):
		return change{}, errNotSaid
	}
	first, gives, list := gets, g.gives("The group gives: "), d.binds(g, m)
	if list != "" {
		first, gives = cmp.Or(g.gives(getsAnd), gets), ""
	}
	details := lines(first, d.which(g), gives, g.denies(heldBack), list)
	if m.notShown {
		// This has a line of its own, so the others say in one what the group gives and in
		// one what it holds back.
		details = lines(discovery.AddressNotShown, cmp.Or(g.gives(getsAnd), gets), d.which(g), d.heldFrom(g, m))
	}
	return change{ask: map[string]any{"operation": "groupMembers", "groupId": g.ID, "userIds": []string{m.ID}},
		says:    "Put " + called(m) + " into the group " + discovery.Quoted(g.Name, discovery.LongestGroup) + " of " + d.company() + ".",
		details: details}, nil
}

func takeOut(d *directory, args map[string]any) (change, error) {
	g, m, in, err := d.membership(args, d.mayLeave)
	if err != nil {
		return change{}, err
	}
	if !in {
		return change{}, invalid("they are not in this group")
	}
	if d.hides(g) {
		return change{}, errNotSaid
	}
	if d.keeps(g) {
		return change{}, refusal(groupHoldsBack)
	}
	if m.ID == d.me {
		return change{ask: map[string]any{"operation": "leave", "groupId": g.ID}}, nil
	}
	return change{ask: map[string]any{"operation": "groupMembers", "groupId": g.ID, "userIds": []string{m.ID}, "remove": true}}, nil
}

func create(d *directory, args map[string]any) (change, error) {
	in, err := inputs(args, "name")
	if err != nil {
		return change{}, err
	}
	if !d.manages {
		return change{}, memql.ErrCapabilityNotHeld
	}
	name, err := d.newName(in[0], "")
	return change{ask: map[string]any{"operation": "createGroup", "name": name}, makes: "groupId"}, err
}

func rename(d *directory, args map[string]any) (change, error) {
	in, err := inputs(args, "id", "name")
	if err != nil {
		return change{}, err
	}
	g, ok := d.team(in[0])
	if !ok {
		return change{}, memql.ErrCapabilityNotHeld
	}
	name, err := d.newName(in[1], g.ID)
	if err != nil {
		return change{}, err
	}
	if name == g.Name {
		return change{}, invalid("the group has this name already")
	}
	return change{ask: map[string]any{"operation": "updateGroup", "groupId": g.ID, "name": name},
		says:    "Rename the group " + discovery.Quoted(g.Name, discovery.LongestGroup) + " of " + d.company() + " to " + discovery.Quoted(name, discovery.LongestGroup) + ".",
		details: lines("Who is in it and what is shared with it stay the same.", d.which(g))}, nil
}

func archive(d *directory, args map[string]any) (change, error) {
	in, err := inputs(args, "id")
	if err != nil {
		return change{}, err
	}
	g, ok := d.team(in[0])
	if !ok {
		return change{}, memql.ErrCapabilityNotHeld
	}
	if d.hides(g) {
		return change{}, errNotSaid
	}
	loses := cmp.Or(g.gives("They lose what is shared with the group, and: "), "They lose what is shared with the group.")
	back := g.denies("They get back what the group holds back: ")
	if lists, _ := d.lists(g); lists {
		// Another list of theirs, or their role, can still keep it from them.
		back = d.holdsBack(g, "They may get back: ")
	}
	return change{ask: map[string]any{"operation": "archiveGroup", "groupId": g.ID},
		says:    "Archive the group " + discovery.Quoted(g.Name, discovery.LongestGroup) + " of " + d.company() + ". It cannot be brought back here. Its people stay in the company.",
		details: lines(loses, d.which(g), back, d.inside(g))}, nil
}

// newName is the name that a group is given. No two groups of a company have the
// same one, whatever their case is: somebody who approves a change of one of them
// reads its name. It also tells a group that is created a second time by mistake.
// group is the one that is renamed.
func (d *directory) newName(sent, group string) (string, error) {
	name := strings.Join(strings.FieldsFunc(sent, func(r rune) bool { return unicode.Is(unicode.Zs, r) }), " ")
	switch {
	case name == "" || discovery.Shown(name) != name:
		return "", invalid("a name has characters that can be read, on one line")
	case utf8.RuneCountInString(name) > discovery.LongestGroup:
		return "", invalid("a name has at most 100 characters")
	case slices.ContainsFunc(d.groups, func(g team) bool { return g.ID != group && strings.EqualFold(discovery.Shown(g.Name), name) }):
		return "", invalid("another group has this name")
	}
	return name, nil
}
