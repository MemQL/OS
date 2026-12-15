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
// audience's, as a sign-up does, then the person's and the mailbox's, as a
// confirmation and a person's preferences do, so none of them is written over.
// Under them it asks again for the binding, the person, the mailbox, the
// suppression lists and the membership, and writes only if all of them still
// say so. It answers as a sign-up does: locks it could not take in time, or
// lost, and a phase past its time are signupsBusy, and a mailbox that cannot
// be decided is errSignupUndecidable.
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
	if expired, err := w.expiredMembership(ctx, recipient); err != nil || !expired {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The locks are taken on a context the request's end does not reach, as
	// the sign-up's are: a person who leaves while the write runs must not end
	// the transaction that holds them.
	account, audienceID, siteID := str(binding, "accountId"), bare(str(binding, "audienceId")), bare(str(binding, "siteId"))
	hold, err := w.hold(context.WithoutCancel(ctx), newsletterLock("site", siteID), newsletterLock("audience", audienceID),
		"campaign-journey:recipient:"+recipientID, "campaign-email-mailbox:"+organizationSuppressionID(account, EmailDigest(address)))
	if errors.Is(err, memql.ErrWriteGateBusy) {
		w.warnSignup("campaigns: a sign-up could not take the locks to start its membership again in time, so it was not taken",
			"site", siteID, "audience", audienceID)
		return signupsBusy
	}
	if err != nil {
		return err
	}
	defer hold.Release()

	// Under the locks, for at most signupLockedPhase, as a sign-up's are: a
	// phase past its time, or locks gone before the write, while the person is
	// still there, is signupsBusy.
	phase, endPhase := context.WithTimeout(ctx, signupLockedPhase)
	defer endPhase()
	fail := func(err error) error {
		if !signupContextEnded(ctx) && signupContextEnded(phase) {
			w.warnSignup("campaigns: a sign-up ran past its time under the locks to start its membership again, so it was not taken",
				"site", siteID, "audience", audienceID, "limit", signupLockedPhase.String())
			return signupsBusy
		}
		return err
	}
	current, err := w.subscribeBinding(phase, args, siteID)
	if err != nil {
		return fail(err)
	}
	if bare(str(current, "audienceId")) != audienceID || !sameOrganization(str(current, "accountId"), account) {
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
	expired, err := w.expiredMembership(phase, recipient)
	if err != nil {
		return fail(err)
	}
	if !expired {
		return nil
	}
	if err := hold.Verify(phase); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.warnSignup("campaigns: a sign-up's locks were gone, or its time under them was up, before it started its membership again, so it was not taken",
			"site", siteID, "audience", audienceID, "error", err)
		return signupsBusy
	}
	if err := detachedWrite(phase, func(write context.Context) error {
		return w.store.RejoinRecipient(write, recipientID, "pending", memql.VersionTimeAfter(recipient.JoinedAt, w.nowUTC()))
	}); err != nil {
		return fail(err)
	}
	return nil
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
