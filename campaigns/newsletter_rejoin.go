package campaigns

// newsletter_rejoin.go -- a person who signs up again through a site's form
// after their membership's confirmation ran out: the new post starts the
// membership again, pending, once, and any other repeat stays as it is.

import (
	"context"
	"errors"

	"github.com/MemQL/Engine/component/memql"
)

// renewExpiredSignup is what a post of the form does for an address that
// signed up already, before the sign-up's locks: a new post, after the
// membership's confirmation ran out, starts the membership again, pending, as
// of now. The same post again, a post with no submission, a person no longer
// pending and a membership that has not expired start nothing, and the post
// is thanked as any repeat. It takes its own locks: the site's and the
// audience's (the one the post signs up to, signupAudience), as a sign-up
// does, then the person's and the mailbox's, as a confirmation and a person's
// preferences do, so none of them is written over.
// Under them it asks again for the binding, the person, the mailbox, the
// suppression lists and the membership, and writes only if all of them still
// say so. It answers as a sign-up does: locks it could not take in time, or
// lost, and a phase past its time are signupsBusy, and a mailbox that cannot
// be decided is errSignupUndecidable. A scan of the person's runs that cannot
// finish is signupsBusy as well, and is named in the node's log, for trying
// again does not clear it.
func (w *Worker) renewExpiredSignup(ctx context.Context, binding, args map[string]any, signupID, address string) error {
	signup, err := w.newsletterRow(ctx, "newsletterSignupById", "signupId", signupID)
	if err != nil || signup == nil {
		return err
	}
	submission := argString(args, "submissionId")
	if submission == "" || str(signup, "submissionId") == submission {
		return nil
	}
	recipientID := bare(str(signup, "recipientId"))
	recipient, found, err := w.store.RecipientByID(ctx, recipientID)
	if err != nil || !found || recipient.SubscriptionStatus != "pending" {
		return err
	}
	account, audienceID, siteID := str(binding, "accountId"), signupAudience(binding, args), bare(str(binding, "siteId"))
	// membershipExpired asks expiredMembership, which answers signupsBusy only
	// for a scan it could not finish. That one is named in the node's log, for
	// the person's runs fill more pages than a scan reads, and trying again
	// does not change that.
	membershipExpired := func(read context.Context, r Recipient) (bool, error) {
		expired, err := w.expiredMembership(read, r)
		if errors.Is(err, signupsBusy) {
			w.warnSignup("campaigns: a sign-up could not finish reading the person's journey runs in the pages a scan may read, so it was not taken; this is not contention, and trying again will not clear it",
				"site", siteID, "audience", audienceID, "pages", journeyDuePages)
		}
		return expired, err
	}
	if expired, err := membershipExpired(ctx, recipient); err != nil || !expired {
		return err
	}
	// The locks, taken as every sign-up takes them (holdSignupLocks).
	locks, err := w.holdSignupLocks(ctx, siteID, audienceID, signupGiveUps{
		busy: "campaigns: a sign-up could not take the locks to start its membership again in time, so it was not taken",
		lost: "campaigns: a sign-up's locks were gone, or its time under them was up, before it started its membership again, so it was not taken",
		late: "campaigns: a sign-up ran past its time under the locks to start its membership again, so it was not taken",
	}, newsletterLock("site", siteID), newsletterLock("audience", audienceID),
		"campaign-journey:recipient:"+recipientID, "campaign-email-mailbox:"+organizationSuppressionID(account, EmailDigest(address)))
	if err != nil {
		return err
	}
	defer locks.release()

	// Under the locks, for at most signupLockedPhase: fail answers what a read
	// under them met, and locks.write makes the one write.
	phase, fail := locks.phase, locks.fail
	current, err := w.subscribeBinding(phase, args, siteID)
	if err != nil {
		return fail(err)
	}
	if signupAudience(current, args) != audienceID || !sameOrganization(str(current, "accountId"), account) {
		return errSignupChanged
	}
	recipient, found, err = w.store.RecipientByID(phase, recipientID)
	if err != nil {
		return fail(err)
	}
	if !found || recipient.SubscriptionStatus != "pending" || recipient.AudienceID != audienceID ||
		!sameOrganization(recipient.AccountID, account) || NormalizeEmail(recipient.Email) != address {
		return nil
	}
	// The renewal's first look at the mailbox, answered as a sign-up's first
	// look is when the mailbox cannot be decided.
	members, err := w.store.MailboxMembers(phase, audienceID, address)
	if errors.Is(err, ErrMailboxUndecidable) {
		w.warnSignup("campaigns: a sign-up could not be checked against the audience's opt-outs, so its membership was not started again",
			"audience", audienceID, "error", err)
		return errSignupUndecidable
	}
	if err != nil {
		return fail(err)
	}
	for _, member := range members {
		if member.ID != recipientID {
			return nil
		}
	}
	_, suppressed, err := w.store.SuppressionForSend(phase, account, EmailDigest(address))
	if err != nil {
		return fail(err)
	}
	if suppressed {
		return nil
	}
	expired, err := membershipExpired(phase, recipient)
	if err != nil {
		return fail(err)
	}
	if !expired {
		return nil
	}
	return locks.write(func(write context.Context) error {
		return w.store.RejoinRecipient(write, recipientID, "pending", memql.VersionTimeAfter(recipient.JoinedAt, w.nowUTC()))
	})
}

// expiredMembership reports whether the person's current membership ran out
// waiting for its confirmation: one of its runs (each named by
// journeyEnrollmentID for the person and when the membership began) failed, or
// exited not confirmed, and none of them is active or waiting. A run of an
// earlier membership never counts, and a person with no joinedAt has no
// membership to tell apart. The runs are read as the instance, whose they
// are, whatever the post brought. A scan that cannot read them all in
// journeyDuePages pages decides nothing, and the person is told signupsBusy.
func (w *Worker) expiredMembership(ctx context.Context, recipient Recipient) (bool, error) {
	if recipient.JoinedAt.IsZero() {
		return false, nil
	}
	instance, err := asInstance(ctx, "journeys")
	if err != nil {
		return false, err
	}
	cursor, seen, expired := "", map[string]bool{}, false
	for range journeyDuePages {
		rows, next, err := w.store.serverPage(instance, "recipientJourneyEnrollments", map[string]any{"recipientId": recipient.ID}, cursor)
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			if bare(str(row, "id")) != journeyEnrollmentID(str(row, "journeyId"), recipient.ID, recipient.JoinedAt) {
				continue
			}
			status := str(row, "status")
			if status == "active" || status == "waiting" {
				return false, nil
			}
			if status == "failed" || status == "exited" && str(row, "exitReason") == "not confirmed" {
				expired = true
			}
		}
		if next == "" {
			return expired, nil
		}
		if seen[next] {
			return false, errors.New("membership scan repeated a cursor")
		}
		seen[next] = true
		cursor = next
	}
	return false, signupsBusy
}
