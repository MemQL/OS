package people

// invite.go -- somebody new is invited into the company. The Engine makes the invitation
// and hands over its link: by email, or on the page where the person approved it. Whoever
// has the link can come in. So this app never has it, and passes on nothing of what the
// Engine says about an invitation but its id, where the link went, and why there is none.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
)

// The Engine's operations on an invitation.
const (
	invites      = "personInvite"
	checksInvite = "personInviteCheck"
	callsOff     = "personInvitationCallOff"
)

// longestInvited is how long an address may be that is invited from here, in characters.
// The words of the approval have it whole, beside the names of a group and the company.
const longestInvited = 100

// Why nobody is invited, where the person can do something about it or should know.
var (
	notAnAddress = discovery.OfferedRefusal{Code: "people_address_malformed", As: discovery.WrongInput,
		Says: "Only a plain email address can be invited, such as ana@example.com."}
	addressTooLong = discovery.OfferedRefusal{Code: "people_address_too_long", As: discovery.WrongInput,
		Says: "An address can have at most 100 characters here, so that the approval shows all of it."}
	isHere = discovery.OfferedRefusal{Code: "people_address_in_company", As: discovery.WrongInput,
		Says: "Somebody in this company has this address already."}
	isInvited = discovery.OfferedRefusal{Code: "people_address_invited", As: discovery.WrongInput,
		Says: "This address has an open invitation already, which has to be called off or to end before there is another one."}
	inUse = discovery.OfferedRefusal{Code: "people_address_in_use", As: discovery.WrongInput,
		Says: "Somebody uses this address here already, so they can only be invited with another address of theirs."}
	isSuspended = discovery.OfferedRefusal{Code: "people_address_suspended", As: discovery.WrongInput,
		Says: "Whoever has this address is suspended here, and comes back when that is lifted, not by an invitation."}
	// The Engine says no more to a client's managers, and neither does this app: who else is
	// on the instance is not theirs to know.
	notPossible = discovery.OfferedRefusal{Code: "people_address_not_possible", As: discovery.WrongInput,
		Says: "This address cannot be invited to this company."}
	notAdmitted = discovery.OfferedRefusal{Code: "people_address_not_admitted", As: discovery.WrongInput,
		Says: "Only addresses of certain domains are let in here, and this one is of none of them."}
	notByLink = discovery.OfferedRefusal{Code: "people_role_not_by_link", As: discovery.WrongInput,
		Says: "Nobody is invited here as a developer or an admin, so invite them as a member and change their role once they have joined."}
	noPage = discovery.OfferedRefusal{Code: "people_inviting_no_page", As: discovery.NotPossible,
		Says: "Nobody can be invited from here yet, because there is no page on which an invitation is accepted."}
	noWay = discovery.OfferedRefusal{Code: "people_inviting_no_way", As: discovery.NotPossible,
		Says: "Nobody can be invited from here, because there is no way to hand over the link of an invitation."}
	notInvited = discovery.OfferedRefusal{Code: "people_not_invited", As: discovery.TryAgain,
		Says: "The invitation could not be handed over just now, and nobody was invited."}
)

// whyNobody are the Engine's own reasons for these.
var whyNobody = map[string]discovery.OfferedRefusal{
	"malformed_email": notAnAddress, "domain_not_allowed": notAdmitted, "role_not_by_link": notByLink, "invitation_page_missing": noPage,
	"address_in_use": inUse, "address_invited": isInvited, "account_suspended": isSuspended, "address_not_possible": notPossible,
	"role_missing": noRoles, "role_unknown": roleGone, "role_not_yours_to_give": roleNotTheirs,
	addressNotShown:                   ownAddress,
	"invitation_delivery_unavailable": noWay, "identity_base_url_unusable": noWay,
	"invitation_not_delivered": notInvited, "approval_ended": notInvited,
	"group_not_found": changedMeanwhile, "group_not_active": changedMeanwhile, "invitation_group_other_account": changedMeanwhile,
}

// ours are the reasons of the Engine that would be a mistake of this app or of the door.
var ours = []string{"approval_required", readAnother, "connection_in_another_account"}

// readAnother is the Engine's code when the approval does not say what is done.
const readAnother = "approval_for_another"

func invite(d *directory, args map[string]any) (change, error) {
	needed := maps.Clone(args)
	group, isText := args["group"].(string)
	if args["group"] != nil && !isText {
		return change{}, invalid("group is no text")
	}
	delete(needed, "group")
	in, err := inputs(needed, "email", "role")
	if err != nil {
		return change{}, err
	}
	address, role := in[0], auth.AccountRole(in[1])
	switch {
	case !auth.ValidAccountRole(role):
		return change{}, invalid("there is no such role")
	case !slices.Contains(d.invites, role):
		// Whoever has a link is let in. So nobody comes by one to look after the instance.
		if d.primary && len(d.invites) > 0 && auth.MayManageAccountMember(d.role, "", role) {
			return change{}, refusal(notByLink)
		}
		return change{}, memql.ErrCapabilityNotHeld
	case len(address) > longestInvited:
		return change{}, refusal(addressTooLong)
	case !plain(address):
		return change{}, refusal(notAnAddress)
	}
	address = strings.ToLower(address)
	if slices.ContainsFunc(d.people, func(m member) bool { return strings.EqualFold(m.Email, address) }) {
		return change{}, refusal(isHere)
	}
	if slices.ContainsFunc(d.invitations, func(i invitation) bool { return strings.EqualFold(i.Email, address) }) {
		return change{}, refusal(isInvited)
	}

	name, where := string(role), ""
	if d.primary {
		where = " here, but not at the company's clients"
	}
	c := change{run: invites, checks: checksInvite, makes: "invitationId", ask: map[string]any{"accountId": d.account, "email": address, "role": name},
		says: "Invite " + discovery.Quoted(address, longestInvited) + " as " + article[role] + " " + name + " of " + d.company()}
	if group == "" {
		c.says += "."
		c.details = []string{allowed(role, where), invitedGets}
		return c, nil
	}
	g, ok := d.team(group)
	switch {
	case !ok:
		return change{}, memql.ErrCapabilityNotHeld
	case d.hides(g):
		return change{}, errNotSaid
	}
	c.ask["groupId"] = g.ID
	c.says += ", and into the group " + discovery.Quoted(g.Name, discovery.LongestGroup) + "."
	c.details = lines(allowed(role, where), cmp.Or(g.gives(invitedGetsAnd), invitedGetsToo), d.which(g), d.heldFrom(g, member{Role: role}))
	return c, nil
}

// heldFrom is the one line of what a group holds back from somebody who comes into it, with
// its list of apps.
func (d *directory) heldFrom(g team, m member) string {
	denies, list := g.denies(heldBack), d.binds(g, m)
	if denies != "" && list != "" && d.bound(m) {
		return d.holdsBack(g, heldBack)
	}
	return cmp.Or(denies, list)
}

// plain says that a text is one email address, of visible ASCII characters, and stays the
// same when the signs around it are taken off. With one it could be read as another address,
// and the Engine takes most of them off to find it in the words.
func plain(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Address == address && !strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r > '~' }) &&
		strings.Trim(address, "\"'`()<>.,:;") == address
}

// stillOpen is why the Engine did not call an invitation off, as this app passes it on.
// Without a code nobody was refused, and the Engine does not say either that it could not
// read what this goes by. It is not known then whether the invitation is still open, and it
// can be called off once more either way.
func stillOpen(err error) error {
	known := engineUnread(err) != nil || refusalCode(err) != "" || errors.Is(err, memql.ErrCapabilityNotHeld)
	if known || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return refused(err)
	}
	return refusal(notCalledOff)
}

// uninvited is why the Engine invites nobody, as this app passes it on. The Engine's own
// text goes no further, because it was written with the link at hand.
func uninvited(err error) error {
	if engineUnread(err) != nil {
		return refusal(notInvited)
	}
	if errors.Is(err, memql.ErrCapabilityNotHeld) {
		return memql.ErrCapabilityNotHeld
	}
	for _, over := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, over) {
			return over
		}
	}
	var its *memql.BuiltinRefusal
	if !errors.As(err, &its) {
		return errors.New("people: the Engine did not say whether somebody is invited")
	}
	// The roles of an invitation changed after its person had read them.
	if its.Code == readAnother && !discovery.NeedsDataRight() {
		return refusal(changedMeanwhile)
	}
	if own, known := whyNobody[its.Code]; known {
		return refusal(own)
	}
	if its.Status == permissionDenied && !slices.Contains(ours, its.Code) {
		return memql.ErrCapabilityNotHeld
	}
	return fmt.Errorf("people: the Engine invited nobody: %s", its.Code)
}
