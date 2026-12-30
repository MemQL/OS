package people

// team_invite.go -- somebody new is invited onto the team, where places decide: with the roles that
// they have from the first moment. Whoever approves it reads the address and each role with all that
// it gives, in the Engine's own lines. The Engine lets nobody in by an approval that has others.

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// Why nobody is invited with these roles.
var (
	noRoles = discovery.OfferedRefusal{Code: "people_roles_missing", As: discovery.WrongInput,
		Says: "Whoever is invited needs at least one role."}
	roleGone = discovery.OfferedRefusal{Code: "people_role_unknown", As: discovery.WrongInput,
		Says: "One of these roles does not exist here, so choose from the list of roles as it is now."}
	roleNotTheirs = discovery.OfferedRefusal{Code: "people_role_not_yours_to_give", As: discovery.WrongInput,
		Says: "One of these roles gives something that you do not have, so only somebody who has it can invite with it."}
	tooMuchToRead = discovery.OfferedRefusal{Code: "people_roles_too_many", As: discovery.WrongInput,
		Says: "These roles give more than one approval can show, so invite with fewer of them and give the others later."}
)

// invitesToTeam says that whoever asks invites people onto the team.
func (d *directory) invitesToTeam() bool { return d.admits && d.primary && !d.notShown }

// followsRoles is under the lines of the roles.
const followsRoles = "What they can do follows these roles, also when one of them is changed later."

func teamInvite(d *directory, args map[string]any) (change, error) {
	if discovery.NeedsDataRight() {
		return change{}, memql.ErrNoPermissionsHere
	}
	in, err := inputs(args, "email", "roles")
	if err != nil {
		return change{}, err
	}
	if !d.admits || !d.primary {
		return change{}, memql.ErrCapabilityNotHeld
	}
	address, roles := in[0], []string{}
	for _, role := range strings.Split(in[1], ",") {
		if role = memql.BareShortId(strings.TrimSpace(role)); role != "" && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	unknown := func(id string) bool {
		return !slices.ContainsFunc(d.teamRoles, func(role memql.RoleInUse) bool { return role.ID == id })
	}
	switch {
	case len(address) > longestInvited:
		return change{}, refusal(addressTooLong)
	case !plain(address):
		return change{}, refusal(notAnAddress)
	case len(roles) == 0:
		return change{}, refusal(noRoles)
	case slices.ContainsFunc(roles, unknown):
		return change{}, refusal(roleGone)
	}
	address = strings.ToLower(address)
	if slices.ContainsFunc(d.people, func(m member) bool { return strings.EqualFold(m.Email, address) }) {
		return change{}, refusal(isHere)
	}
	if slices.ContainsFunc(d.invitations, func(i invitation) bool { return strings.EqualFold(i.Email, address) && !d.lapsed(i) }) {
		return change{}, refusal(isInvited)
	}
	with := "this role"
	if len(roles) > 1 {
		with = "these " + strconv.Itoa(len(roles)) + " roles"
	}
	return change{run: invites, checks: checksInvite, makes: "invitationId", ask: map[string]any{"accountId": d.account, "email": address, "roleIds": roles},
		says: "Invite " + discovery.Quoted(address, longestInvited) + " to the team of " + d.company() + " with " + with + ".", details: []string{followsRoles}, brings: true}, nil
}

// approvalOf is what the person reads of the roles, line by line as the Engine has it, and then
// what is ours to say.
func approvalOf(rows []map[string]any, more []string) ([]string, error) {
	var checked struct{ Approval []string }
	if len(rows) == 1 {
		if err := reread(rows[0], &checked); err != nil {
			return nil, err
		}
	}
	if len(checked.Approval) == 0 {
		return nil, errors.New("people: the Engine did not say what the roles of the invitation give")
	}
	lines := discovery.Lines(append(checked.Approval, more...))
	if len(lines) > identity.MostApprovalLines {
		return nil, refusal(tooMuchToRead)
	}
	return lines, nil
}
