package campaigns

// send_to_recipient.go -- one step's email to one person: the checks that make
// list mail lawful, the links and the render, this node's pace, and the
// hand-over to the instance's email app under the step's receipt, with what
// became of it on the delivery ledger.
//
// A step sends a TEMPLATE to a MEMBER of an audience, never a subject and a
// body to an address: every message goes to somebody already on a list, with
// copy somebody already wrote. Everything that makes list mail lawful comes
// with it: the suppression lists read at the point of send, the one-click
// unsubscribe pair, a sender the organization named, and an outcome on the
// ledger.
//
// The person is read by id, among those of the organization the step sends for.
// One of another organization is not found, in the same words as one that does
// not exist: the send never says which people exist.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// errCampaignRateLimited is a send this node's pace refused: nothing was
// reserved or written, and the send is made again shortly.
var errCampaignRateLimited error = refusal("campaigns.sendToRecipient: the send-rate limit is exhausted; try again shortly")

// errNoEmailSender is a send on a node that was given no email app.
var errNoEmailSender = errors.New("campaigns.sendToRecipient: no email sender is registered on this node")

// templateUnreadable is a send whose template is not among its organization's:
// there is none, or it is another's. It is a refusal.
type templateUnreadable struct{ id string }

func (e templateUnreadable) Error() string {
	return fmt.Sprintf("campaigns.sendToRecipient: template %q is not readable", e.id)
}

// Is makes an unreadable template memql.ErrInvalidArgument to errors.Is.
func (templateUnreadable) Is(target error) bool { return target == memql.ErrInvalidArgument }

// undecidedSend is an error that says nothing about the message. Something the
// send needed -- a read, the record that an attempt began -- failed or was cut
// short before the attempt began: a statement timed out, a lock was lost.
// Nothing was attempted, and the same send, made again, may well go out. A
// step waits and sends again; a send refused on its merits is a verdict. The
// text is the wrapped error's, unchanged.
type undecidedSend struct{ error }

func (e undecidedSend) Unwrap() error { return e.error }

// undecided marks err as a failure that decided nothing about the send.
func undecided(err error) error {
	if err == nil {
		return nil
	}
	return undecidedSend{err}
}

// isUndecided reports whether err says nothing about the message
// (undecidedSend).
func isUndecided(err error) bool {
	var u undecidedSend
	return errors.As(err, &u)
}

// templateHeld is the hold of a send whose template is not published. It names
// the template, by its name or else its subject, or calls it "this template".
func templateHeld(t Template) error {
	name := strings.TrimSpace(t.Name)
	if name == "" {
		name = strings.TrimSpace(t.Subject)
	}
	quoted, subject := "this template", "This template"
	if name != "" {
		quoted = "“" + name + "”"
		subject = quoted
	}
	if t.Status == "archived" {
		return sendHeld{reason: subject + " is archived. Restore and publish it to send this email."}
	}
	return sendHeld{reason: "Publish " + quoted + " to send this email."}
}

// uncertainSend is a send whose outcome is not known: the provider may have
// accepted the message although nothing said so -- no answer came back, or the
// connection dropped after the request went out. Its receipt keeps saying that
// an attempt began, so nothing hands it over again until the provider's own
// record of it says it was not accepted (reconcileAttempt). The text is the
// wrapped error's. recorded says whether there is such a record to ask.
type uncertainSend struct {
	error
	recorded bool
}

func (e uncertainSend) Unwrap() error { return e.error }

// uncertain is err, a send whose receipt keeps saying an attempt began, as an
// uncertainSend that says whether there is a record to ask.
func (w *Worker) uncertain(ctx context.Context, receipt *singleSendReceipt, err error) error {
	return uncertainSend{error: err, recorded: w.priorOutcome(ctx, receipt) != email.OutcomeUnrecorded}
}

// singleSendIntent is the intent a send under a receipt is handed over under:
// what the provider's record of the submission is kept by, the same for every
// attempt of the send.
func singleSendIntent(receiptID string) string { return "campaign-single:" + receiptID }

// noConnectionReason is what a step held for want of an email connection says.
const noConnectionReason = "This instance has no email connection. Connect one with os-deploy email-connection, and see os-deploy email-status."

// keyRefusedReason is what a step held for a key Azure does not take says.
const keyRefusedReason = "Azure refused this instance's access key, so no email goes. Connect the key in use now with os-deploy email-connection, and see os-deploy email-status."

// singleSend is what only the step itself says about its send, never an
// argument from outside. The zero value is an ordinary step.
type singleSend struct {
	// emailDigest, when set, is the digest of the address consent was given
	// for; the send is refused if the person's address has changed since.
	emailDigest string
	// buyer, when set, is who the send is for in place of a person on a list:
	// the buyer of one order, invited to review it (invitation.go). It names no
	// row, so nothing is read of them and they have no preferences page and no
	// copy of the email to open.
	buyer *Recipient
	// confirm makes the email a confirmation: it carries the link that
	// confirms the subscription, and goes to a person still pending.
	confirm bool
	// beforeAttempt, when set, is asked right before the attempt is recorded
	// and the message handed over, under the caller's locks. An error stops
	// the send with nothing attempted: an automation that was paused sends
	// nothing.
	beforeAttempt func(context.Context) error
	// newsletter, when set, is the newsletter the email is of, kept on the
	// ledger. Its template is sent as it stood at revision, whatever was saved
	// since, and only from the sender sentAs describes, at the pace of the
	// bucket pace. tracked lets the provider record opens and followed links.
	newsletter, revision, sentAs string
	tracked                      bool
	pace                         *rateLimiter
}

// maxSendRequest is the most a request to the provider may carry: the parts of
// a message as JSON, with its images inline.
const maxSendRequest = 10 << 20

// sendable is why the sender would refuse msg: its own checks, and the size the
// provider takes.
func sendable(msg email.Message) error {
	if err := msg.Validate(); err != nil {
		return err
	}
	size, err := sendRequestSize(msg)
	if err == nil && size > maxSendRequest {
		err = fmt.Errorf("the message is larger than the %d MiB the provider takes", maxSendRequest>>20)
	}
	return err
}

// sendRequestSize is how much of a request to the provider msg's own parts
// already take: its subject, text and HTML as JSON strings, and the images its
// HTML carries inline, base64. The request holds more than these (the
// addresses, the headers), so a message under maxSendRequest here may still be
// refused when it is handed over; one over it would be refused for certain.
func sendRequestSize(msg email.Message) (int, error) {
	html, images, err := email.ExtractImages(msg.HTMLBody)
	if err != nil {
		return 0, err
	}
	size := 0
	for _, part := range []string{msg.Subject, msg.TextBody, html} {
		encoded, err := json.Marshal(part)
		if err != nil {
			return 0, err
		}
		size += len(encoded)
	}
	for _, image := range images {
		size += base64.StdEncoding.EncodedLen(len(image.Data))
	}
	return size, nil
}

// sendToRecipient sends one step's email under receipt, whose lock its caller
// holds (sendToRecipientHeld). In order: the ids; the template, which must be
// readable, for a list and published; the person, read by id; whether a send may
// be made in the person's organization, which the template and the sender must
// be of too; the suppression lists and the person's subscription, which skip
// the send and say so on the ledger; the links and the render, checked as the
// sender checks a message; this node's pace; and the hand-over.
func (w *Worker) sendToRecipient(ctx context.Context, args map[string]any, receipt *singleSendReceipt, opts singleSend) ([]memorynodes.MemoryNode, error) {
	templateID := bare(strings.TrimSpace(argString(args, "templateId")))
	recipientID := bare(strings.TrimSpace(argString(args, "recipientId")))
	senderIdentityID := bare(strings.TrimSpace(argString(args, "senderIdentityId")))
	if templateID == "" || recipientID == "" {
		return nil, refusal("campaigns.sendToRecipient: templateId and recipientId are both required")
	}
	owner := strings.TrimSpace(recordedOwner(ctx))
	if owner == "" {
		return nil, errors.New("campaigns.sendToRecipient: a send needs its owner, on whose record it stays")
	}
	if w.mail == nil {
		return nil, errNoEmailSender
	}

	tmpl, found, err := w.store.TemplateByID(ctx, templateID)
	if err != nil {
		return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
	}
	if !found {
		return nil, templateUnreadable{id: templateID}
	}
	// A template about one person's own request has no unsubscribe, so no
	// list is mailed with it: held until the step is given another.
	if tmpl.Transactional() {
		return nil, sendHeld{reason: errTransactionalTemplate.Error()}
	}
	if opts.revision != "" && tmpl.Status != "archived" && tmpl.Revision != opts.revision {
		if tmpl, found, err = w.store.TemplateAtRevision(ctx, templateID, templateTime(opts.revision)); err != nil {
			return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
		}
		if !found || tmpl.Revision != opts.revision {
			return nil, sendHeld{reason: newsletterEmailGone}
		}
	}
	if tmpl.Status != "ready" {
		return nil, templateHeld(tmpl)
	}

	var recipient Recipient
	if opts.buyer != nil {
		recipient, found = *opts.buyer, opts.buyer.ID == recipientID
	} else if recipient, found, err = w.store.RecipientByID(ctx, recipientID); err != nil {
		return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
	}
	if !found {
		// "No such person" and "not in this organization" are one answer,
		// deliberately: the read decides it, and an error that said which would
		// tell anybody who can send which people exist. Neither names the
		// person: a step's error is logged, and a person's id may be a hash of
		// their address.
		return nil, refusal("campaigns.sendToRecipient: the recipient is not readable")
	}
	if opts.emailDigest != "" && EmailDigest(recipient.Email) != opts.emailDigest {
		return nil, refusal("campaigns.sendToRecipient: the recipient address changed after signup; the original consent does not cover the new address")
	}
	if err := w.requireWork(ctx, recipient.AccountID, sendPart); err != nil {
		return nil, err
	}
	if !sameOrganization(tmpl.AccountID, recipient.AccountID) {
		return nil, refusal("campaigns.sendToRecipient: template and recipient must belong to the same organization")
	}
	identity, refused := w.resolveSendIdentityFor(ctx, recipient.AccountID, senderIdentityID)
	if refused.refused() {
		switch {
		case refused.Held != "":
			return nil, sendHeld{reason: refused.Held}
		case refused.Terminal:
			return nil, refusal("campaigns.sendToRecipient: " + refused.Reason)
		}
		// The sender could not be read, which decides nothing about it.
		return nil, undecided(errors.New("campaigns.sendToRecipient: " + refused.Reason))
	}
	if opts.sentAs != "" && identity.sentAs() != opts.sentAs {
		return nil, sendHeld{reason: newsletterSender + opts.sentAs}
	}

	// The suppression lists are read at the point of send, before anything is
	// rendered: an address added again after a bounce has a row that says
	// subscribed, and the lists are what still refuse it.
	digest := EmailDigest(recipient.Email)
	if digest == "" {
		return nil, refusal("campaigns.sendToRecipient: the recipient has no usable address")
	}
	ledger := Delivery{
		RequestID: argString(args, "requestId"), RecipientID: recipient.ID, Email: recipient.Email, AccountID: recipient.AccountID,
		TemplateID: tmpl.ID, TemplateRevision: tmpl.Revision, SenderIdentityID: senderIdentityID, JourneyID: opts.newsletter,
	}
	suppression, suppressed, err := w.store.SuppressionForSend(ctx, recipient.AccountID, digest)
	if err != nil {
		// A failed read never reads as "not suppressed": a delayed message is
		// recoverable, one sent to somebody who opted out is not.
		return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: the suppression list could not be consulted, "+
			"so this send is refused rather than made: %w", err))
	}
	if suppressed {
		return w.skipSend(ctx, receipt, ledger, suppression.Reason)
	}
	status := recipient.SubscriptionStatus
	if status != "" && status != "subscribed" && (!opts.confirm || status != "pending") {
		return w.skipSend(ctx, receipt, ledger, status)
	}

	accountName, err := w.store.AccountName(ctx, recipient.AccountID)
	if err != nil {
		w.logSend(slog.LevelDebug, "campaigns.sendToRecipient: the organization's name could not be read", "account", recipient.AccountID, "error", errorClass(err))
	}
	// The footer names the sender's display name, else the organization's.
	// The campaign name is the template's subject, cut to the length the view
	// link carries.
	renderOpts := RenderOptions{
		ReplyTo:      identity.ReplyTo,
		AccountName:  accountName,
		SenderName:   identity.SendAs.FromName,
		CampaignName: clipRunes(strings.TrimSpace(tmpl.Subject), maxCampaignNameRunes),
	}
	links, err := w.messageLinks(ctx, linkRequest{
		OwnerUserID: owner, RecipientID: recipient.ID, AccountID: recipient.AccountID, EmailDigest: digest,
		TemplateID: tmpl.ID, TemplateRevision: tmpl.Revision,
		CampaignName: renderOpts.CampaignName, SenderName: footerSender(renderOpts), Confirm: opts.confirm,
	})
	if err != nil {
		var held linkRefusal
		var unread linkReadFailure
		switch {
		case errors.As(err, &held):
			return nil, sendHeld{reason: string(held)}
		case errors.As(err, &unread):
			return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
		}
		return nil, fmt.Errorf("campaigns.sendToRecipient: cannot mint the links for the message: %w", err)
	}
	if opts.buyer != nil {
		links, renderOpts.Buyer = MessageLinks{Unsubscribe: links.Unsubscribe}, true
	}
	renderOpts.Links = links
	msg, err := renderMessage(tmpl, recipient, renderOpts)
	if err != nil {
		return nil, fmt.Errorf("campaigns.sendToRecipient: %w", err)
	}
	msg.Tracked = opts.tracked
	// Before anything is reserved: a message the sender would refuse is judged
	// as the render's.
	if err := sendable(msg); err != nil {
		return nil, fmt.Errorf("campaigns.sendToRecipient: %w", err)
	}

	if opts.pace != nil && !opts.pace.Allow() || !w.limiter.Allow() {
		return nil, errCampaignRateLimited
	}
	return w.handOver(ctx, args, receipt, opts, identity, msg, ledger)
}

// sendState is a send's result in one word: sent, skipped, or "" while it is in
// doubt.
func sendState(nodes []memorynodes.MemoryNode) string {
	var result struct{ Sent, Skipped bool }
	if len(nodes) != 1 || json.Unmarshal(nodes[0].Payload, &result) != nil {
		return ""
	}
	switch {
	case result.Sent:
		return "sent"
	case result.Skipped:
		return "skipped"
	}
	return ""
}

// skipSend ledgers a send that was not made for the person's own state (an
// opt-out, a bounce, a subscription that is not live) and answers why.
func (w *Worker) skipSend(ctx context.Context, receipt *singleSendReceipt, ledger Delivery, reason string) ([]memorynodes.MemoryNode, error) {
	ledger.Status, ledger.SkipReason = "skipped", reason
	w.recordOutcome(ctx, receipt, ledger)
	return resultNode("campaignRecipientSend", map[string]any{"sent": false, "skipped": true, "reason": reason, "recipientId": ledger.RecipientID})
}

// handOver is the last part of a send: the message is reserved, the attempt is
// recorded, the message is handed to the instance's email app, and the outcome
// is ledgered. Everything that can refuse the message has already run.
//
// The message goes under the receipt's intent, the same for every attempt of
// the send, with the delivery row's id. The reservation comes before the
// attempt is recorded, so a send refused there attempted nothing and leaves no
// receipt; after the record, a timeout or a lost node is in doubt, and the
// receipt keeps the message from being handed over again.
func (w *Worker) handOver(ctx context.Context, args map[string]any, receipt *singleSendReceipt, opts singleSend, identity resolvedIdentity, msg email.Message, ledger Delivery) ([]memorynodes.MemoryNode, error) {
	msg.IntentID = singleSendIntent(receipt.id)
	msg.Revised = receipt.revised
	if !receipt.unledgered {
		msg.DeliveryID = singleDeliveryRowID(argString(args, "requestId"), ledger.RecipientID)
	}
	receipt.accountID = ledger.AccountID
	reserved, giveBack, err := w.mail.Reserve(ctx, msg, identity.SendAs)
	if err != nil {
		switch {
		case errors.Is(err, email.ErrNotConfigured):
			return nil, sendHeld{reason: noConnectionReason}
		case email.IsPermanent(err) && !email.IsNotAccepted(err):
			// The intent is held where an earlier attempt went, on a connection
			// that has moved since: that attempt may have been accepted there.
			// The send is in doubt since the attempt its receipt records, spends
			// no attempt, and rewrites nothing.
			attemptedAt := receipt.prior
			if attemptedAt.IsZero() {
				attemptedAt = w.nowUTC()
			}
			return inDoubt(attemptedAt, ledger.RecipientID, true)
		}
		return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
	}
	defer giveBack()
	ctx = reserved
	// The caller's last word, under its locks, right before the attempt: an
	// automation reads again whether it is still on.
	if opts.beforeAttempt != nil {
		if err := opts.beforeAttempt(ctx); err != nil {
			return nil, err
		}
	}
	if err := w.recordAttempt(ctx, receipt); err != nil {
		return nil, undecided(err)
	}
	now := w.nowUTC()
	sendCtx, cancel := context.WithTimeout(ctx, w.sendTimeout)
	sendErr := w.mail.Send(sendCtx, msg, identity.SendAs)
	cancel()

	if sendErr != nil {
		// A provider that holds an earlier submission of the delivery took
		// nothing now (email.HeldEarlier): the row keeps describing the earlier
		// one, whose outcome decides the delivery.
		// A refused key says nothing of this delivery either: it waits.
		if !email.HeldEarlier(sendErr) && !email.IsKeyRefused(sendErr) {
			failed := ledger
			failed.Status, failed.Attempts, failed.LastError = "failed", 1, sendErr.Error()
			w.recordOutcome(ctx, receipt, failed)
		}
		err := fmt.Errorf("campaigns.sendToRecipient: %w", sendErr)
		// Only a definite non-acceptance lets the receipt say so, and the next
		// attempt hand the message over again. Anything else may follow an
		// acceptance nobody heard about: the receipt keeps saying an attempt
		// began, and the provider's record decides.
		if !email.IsNotAccepted(sendErr) {
			return nil, w.uncertain(ctx, receipt, err)
		}
		if markErr := w.saveReceiptHeld(ctx, receipt, receiptFailed, nil); markErr != nil {
			w.logSend(slog.LevelWarn, "campaigns.sendToRecipient: a refused send could not be recorded as refused; the provider's record decides it", "receipt", receipt.id, "error", errorClass(markErr))
			return nil, w.uncertain(ctx, receipt, err)
		}
		if errors.Is(sendErr, email.ErrNotConfigured) {
			return nil, sendHeld{reason: noConnectionReason}
		}
		if email.IsKeyRefused(sendErr) {
			// The next person's would be refused too.
			w.restNewsletters(journeyHeldRetry)
			return nil, sendHeld{reason: keyRefusedReason}
		}
		return nil, err
	}

	sent := ledger
	sent.Status, sent.Attempts, sent.SentAt = "sent", 1, now
	w.recordOutcome(ctx, receipt, sent)
	return resultNode("campaignRecipientSend", map[string]any{
		"sent": true, "skipped": false, "recipientId": ledger.RecipientID, "sentAs": identity.SendAs.Address,
	})
}

// recordAttempt writes the receipt that says an attempt began. It is the write
// the receipt's lock exists to protect -- a replica that took the lock after
// this one gave it up, and read no receipt, would hand the message over again
// -- so it is made only while the lock is held (GateHold.Verify, on the
// caller's context), and on detachedWrite, so it commits while the lock is
// held or does not start.
//
// An error means no attempt was recorded and nothing was handed over. (The
// write may still have reached the server; a later send then finds a receipt
// that says an attempt began and does not hand it over, which is the safe
// side.)
func (w *Worker) recordAttempt(ctx context.Context, receipt *singleSendReceipt) error {
	if receipt.hold == nil {
		return errors.New("campaigns.sendToRecipient: the send does not hold its receipt's lock, so its attempt is not recorded")
	}
	if err := receipt.hold.Verify(ctx); err != nil {
		return fmt.Errorf("campaigns.sendToRecipient: the send's lock is not held, so its attempt is not recorded: %w", err)
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.saveSingleSendReceipt(write, receipt, receiptAttempting, nil)
	})
}

// saveReceiptHeld writes what became of an attempt as recordAttempt writes that
// it began: only while the receipt's lock is held, and on detachedWrite. A
// receipt written after the lock was given back could land beside another
// replica's.
func (w *Worker) saveReceiptHeld(ctx context.Context, receipt *singleSendReceipt, status string, result map[string]any) error {
	if receipt.hold == nil {
		return errors.New("campaigns.sendToRecipient: the send does not hold its receipt's lock, so its receipt is not written")
	}
	if err := receipt.hold.Verify(ctx); err != nil {
		return fmt.Errorf("campaigns.sendToRecipient: the send's lock is not held, so its receipt is not written: %w", err)
	}
	return detachedWrite(ctx, func(write context.Context) error {
		return w.saveSingleSendReceipt(write, receipt, status, result)
	})
}

// recordOutcome ledgers what became of a send, on the record of the owner the
// step sends for: only while the receipt's lock is held, and on detachedWrite.
// It is best effort: the outcome is what happened whatever becomes of its row,
// and a failed write must not turn a sent email into an error the step sends
// again. It is logged instead, since a send that is not on the ledger is seen
// nowhere else.
func (w *Worker) recordOutcome(ctx context.Context, receipt *singleSendReceipt, d Delivery) {
	if receipt.unledgered {
		return
	}
	if receipt.hold != nil {
		if err := receipt.hold.Verify(ctx); err != nil {
			w.logSend(slog.LevelWarn, "campaigns.sendToRecipient: a send's outcome was not ledgered: its lock is not held",
				"receipt", receipt.id, "template", d.TemplateID, "account", d.AccountID, "status", d.Status, "error", errorClass(err))
			return
		}
	}
	if err := detachedWrite(ctx, func(write context.Context) error { return w.store.RecordDelivery(write, d) }); err != nil {
		w.logSend(slog.LevelWarn, "campaigns.sendToRecipient: could not record the delivery outcome",
			"receipt", receipt.id, "template", d.TemplateID, "account", d.AccountID, "status", d.Status, "error", errorClass(err))
	}
}
