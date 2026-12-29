package campaigns

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// people_add.go -- a person added to an audience by hand (campaignAddPerson).
// Nobody can state another person's consent here: the person is added as one
// who has not confirmed, the list's own automation asks them, and what records
// their consent is their own confirmation. So a list that asks for none, or
// whose automation is off, takes nobody by hand.

const (
	addNeedsAddress      = "Name one address, like person@example.com, and a name of 120 characters at most."
	addNeedsConfirmation = "This list does not ask people to confirm, so there would be no proof that they agreed. Only a list with confirmation required takes a person by hand."
	addNeedsAutomation   = "No automation that is on asks this list's new people to confirm, so they would never be asked. Turn it on first."
	addOptedOut          = "This address unsubscribed, bounced or complained, so nobody can add it. Somebody who unsubscribed can come back themselves, with the preferences link of an email they got."
	addListFull          = "This list is full."
	// addTaken is told of every address to somebody who may not see who is on a list.
	addTaken = "They are asked to confirm. Somebody who is on the list already, or may not be mailed, stays as they are."
)

// handleAddPerson is campaignAddPerson.
func (w *Worker) handleAddPerson(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.addPerson(memql.ContextWithFreshRead(ctx), argString(args, "audienceId"), NormalizeEmail(argString(args, "email")), strings.TrimSpace(argString(args, "displayName")))
	return commandReply("campaignAddPerson", reply, err)
}

// addPerson adds address to the audience, waiting to confirm, by the id its own
// sign-up would have, so the form and this command never make two people of it.
// Somebody on the list already is answered as they stand and nothing is
// written. The address is in no log line.
//
// Whoever may not see who gets the emails (seesPeople) is told the same of every
// address. What the list itself is refused for is asked first, and what the address
// would be refused for is left unsaid.
func (w *Worker) addPerson(ctx context.Context, audienceID, address, name string) (map[string]any, error) {
	if !plausibleAddress(address) || len(address) > 320 || len(name) > 120 || strings.IndexFunc(address+name, unicode.IsControl) >= 0 {
		return nil, refusal(addNeedsAddress)
	}
	audience, found, err := w.store.AudienceByID(ctx, audienceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, refusal("There is no audience " + bare(audienceID) + ".")
	}
	account := audience.AccountID
	if err := w.requireEmailPart(ctx, account, writePart); err != nil {
		return nil, err
	}
	if w.hold == nil {
		return nil, errSignupUncoordinated
	}
	sees, err := w.seesPeople(ctx, account)
	if err != nil {
		return nil, err
	}
	taken := map[string]any{"audienceId": audience.ID, "message": addTaken}

	// The audience's lock, as a sign-up takes it, then the mailbox's, as an
	// opt-out does.
	locks, err := w.holdSignupLocks(ctx, "", audience.ID, signupGiveUps{
		busy: "campaigns: a person could not be added by hand, for the audience's locks were not taken in time",
		lost: "campaigns: a person was not added by hand, for the audience's locks were gone",
		late: "campaigns: a person was not added by hand, for the time under the audience's locks was up",
	}, newsletterLock("audience", audience.ID), mailboxLock(account, address))
	if err != nil {
		return nil, err
	}
	defer locks.release()

	reading, err := asInstanceByPlace(locks.phase, "people")
	if err != nil {
		return nil, err
	}
	if !sees {
		if err := w.addListTakes(locks.phase, reading, audience.ID); err != nil {
			return nil, locks.fail(err)
		}
	}
	reply, err := w.addDecision(locks.phase, reading, audience.ID, address)
	var no refusal
	if !sees && (reply != nil || errors.As(err, &no)) {
		return taken, nil
	}
	if err != nil {
		return nil, locks.fail(err)
	}
	if reply != nil {
		return reply, nil
	}
	id := newsletterRecipientID(newsletterSignupID(audience.ID, address))
	if err := w.requireNew(locks.phase, account, "recipientById", "recipientId", id); errors.Is(err, errNotNew) && !sees {
		return taken, nil
	} else if err != nil {
		return nil, locks.fail(err)
	}
	if err := locks.write(func(ctx context.Context) error {
		return w.store.AddRecipient(ctx, id, audience.ID, address, name, "manual", account, "pending", nil)
	}); err != nil {
		return nil, err
	}
	if !sees {
		return taken, nil
	}
	return map[string]any{"audienceId": audience.ID, "recipientId": id, "added": true, "stands": standsPending}, nil
}

// addListTakes refuses for what the list is, whoever would be added: under the locks,
// its people counted as reading.
func (w *Worker) addListTakes(ctx, reading context.Context, audienceID string) error {
	audience, err := w.addAudience(ctx, audienceID)
	if err != nil {
		return err
	}
	return w.addRoom(ctx, reading, audience)
}

// addAudience is the list, when it is one that takes a person by hand.
func (w *Worker) addAudience(ctx context.Context, audienceID string) (Audience, error) {
	audience, found, err := w.store.AudienceByID(ctx, audienceID)
	switch {
	case err != nil:
		return audience, err
	case !found || audience.Status == "archived":
		return audience, errNewsletterAudience
	case audience.Confirmation != "required":
		return audience, refusal(addNeedsConfirmation)
	}
	return audience, nil
}

// addRoom refuses a list that asks nobody to confirm, or is full.
func (w *Worker) addRoom(ctx, reading context.Context, audience Audience) error {
	if asks, err := w.asksToConfirm(ctx, audience); err != nil {
		return err
	} else if !asks {
		return refusal(addNeedsAutomation)
	}
	size, err := w.store.RosterSize(reading, audience.ID)
	if err != nil {
		return err
	}
	if size >= w.maxAudience {
		return refusal(addListFull)
	}
	return nil
}

// addDecision says, under the locks, why the person is not added: a refusal, or
// how the one who is on the list already stands. Neither is a person to add. The
// people of the list are read as reading.
func (w *Worker) addDecision(ctx, reading context.Context, audienceID, address string) (map[string]any, error) {
	audience, err := w.addAudience(ctx, audienceID)
	if err != nil {
		return nil, err
	}
	if _, blocked, err := w.store.SuppressionForSend(ctx, audience.AccountID, EmailDigest(address)); err != nil {
		return nil, err
	} else if blocked {
		return nil, refusal(addOptedOut)
	}
	members, err := w.store.MailboxMembers(reading, audience.ID, address)
	if err != nil {
		return nil, err
	}
	for _, member := range members {
		if member.optedOut() && member.SubscriptionStatus != "pending" {
			return nil, refusal(addOptedOut)
		}
	}
	if len(members) > 0 {
		state, _ := members[0].stands(nil)
		return map[string]any{"audienceId": audience.ID, "recipientId": members[0].ID, "added": false, "stands": state}, nil
	}
	return nil, w.addRoom(ctx, reading, audience)
}

// asksToConfirm reports whether an automation that is on asks the people who
// join the audience to confirm.
func (w *Worker) asksToConfirm(ctx context.Context, audience Audience) (bool, error) {
	rows, err := w.store.rows(ctx, "journeys", map[string]any{"accountId": audience.AccountID, "status": "active"})
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		j, err := journeyFromRow(row)
		if err != nil {
			return false, err
		}
		if j.Status == "active" && j.Trigger.Kind == "joined" && bare(j.Trigger.AudienceID) == audience.ID &&
			slices.ContainsFunc(j.Steps, func(s journeyStep) bool { return s.Kind == "confirm" }) {
			return true, nil
		}
	}
	return false, nil
}
