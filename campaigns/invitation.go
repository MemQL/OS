package campaigns

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/email"
)

// invitation.go -- the email that invites a buyer to review what they bought
// (reviewdue.Mailer). It is neither of the app's other two kinds: the buyer
// asked for nothing, as with a confirmation, and is on no list. Their order is
// the reason for the message, and it goes to that order's address alone.
//
// It is sent as a step's email is, with everything that makes list mail
// lawful: the organization's published template and sender, the opt-outs read
// at the point of send, the one-click unsubscribe, this node's pace, and a
// receipt that keeps it from going twice. The subscription is not asked. No
// recipient and no delivery row is written, so no later email reaches the
// buyer through this one and their address is kept nowhere. A bounce still
// becomes the organization's opt-out of the mailbox (delivery_report.go).

// invitationTags are what the template must carry, in each of its parts: a
// buyer cannot write a review without them.
var invitationTags = []string{"{{fields.productHandle}}", "{{fields.reviewToken}}"}

// invitationFields are the fields.* an invitation fills (the deployables app's
// Dispatch). Another goes out as written, and the preferences, view and confirm
// links come out empty, as a buyer is on no list: invitationLeaves finds the
// first such tag.
var invitationFields = map[string]bool{"productTitle": true, "productHandle": true, "reviewToken": true, "expiresOn": true}

func invitationLeaves(t Template) string {
	for _, part := range []string{t.Subject, t.Preheader, t.TextBody, t.HTMLBody} {
		for _, m := range unresolvedTagPattern.FindAllStringSubmatch(part, -1) {
			key, field := strings.CutPrefix(m[1], mergeFieldsPrefix)
			if field && !invitationFields[key] || m[1] == tagPreferencesURL || m[1] == tagViewURL || m[1] == tagConfirmURL {
				return m[0]
			}
		}
	}
	return ""
}

// invitationSend is the invitation as a send under its receipt. The recipient
// exists for this send alone, under an id made from the request.
func invitationSend(m reviewdue.Mail) (map[string]any, *singleSendReceipt, singleSend, error) {
	digest := EmailDigest(m.Address)
	if digest == "" {
		return nil, nil, singleSend{}, refusal("campaigns: the order carries no usable address")
	}
	fields := make(map[string]any, len(m.Fields))
	for key, value := range m.Fields {
		fields[key] = value
	}
	opts := singleSend{emailDigest: digest, buyer: &Recipient{ID: "order-" + sha256Hex(m.Request)[:24], AccountID: m.Account, Email: strings.TrimSpace(m.Address), Fields: fields}}
	args := map[string]any{"templateId": m.Template, "recipientId": opts.buyer.ID, "senderIdentityId": m.Sender, "requestId": m.Request}
	receipt, err := singleSendReceiptFor(m.Owner, args, opts)
	return args, receipt, opts, err
}

// InvitationAllowed asks of whoever turns a store's invitations on what
// switching a series on asks: from then on they send without anybody.
func (w *Worker) InvitationAllowed(ctx context.Context, account string) error {
	return w.requirePart(ctx, account, sendPart)
}

// InvitationReady reads the template, the sender and the host of the opt-out
// link as the send will: as the app's own work.
func (w *Worker) InvitationReady(ctx context.Context, m reviewdue.Mail) (string, error) {
	ctx = forOrganization(memql.ContextWithFreshRead(ctx), "invitations", m.Owner, m.Account)
	if w.mail == nil {
		return "", errNoEmailSender
	}
	if err := w.requireSendAuthority(ctx, m.Account); err != nil {
		return "", err
	}
	tmpl, found, err := w.store.TemplateByID(ctx, bare(m.Template))
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", templateUnreadable{id: m.Template}
	case !sameOrganization(tmpl.AccountID, m.Account):
		return "", refusal("the template and the store must belong to the same organization")
	case tmpl.Transactional():
		return "", sendHeld{reason: errTransactionalTemplate.Error()}
	case tmpl.Status != "ready":
		return "", templateHeld(tmpl)
	}
	for _, tag := range invitationTags {
		if !strings.Contains(tmpl.TextBody, tag) || tmpl.HTMLBody != "" && !strings.Contains(tmpl.HTMLBody, tag) {
			return "", refusal("the template needs " + tag + " in each of its parts, or a buyer cannot open the review form")
		}
	}
	if tag := invitationLeaves(tmpl); tag != "" {
		return "", refusal("the template has " + tag + ", which an invitation does not fill: take it out")
	}
	if err := w.mail.Connected(ctx); errors.Is(err, email.ErrNotConfigured) {
		return "", refusal(noConnectionReason)
	} else if err != nil {
		return "", err
	}
	identity, refused := w.resolveSendIdentityFor(ctx, m.Account, bare(m.Sender))
	if refused.refused() {
		return "", refusal(refused.Reason)
	}
	if _, err := w.messageLinks(ctx, linkRequest{OwnerUserID: m.Owner, RecipientID: "order", AccountID: m.Account, EmailDigest: sha256Hex("order"), TemplateID: tmpl.ID, TemplateRevision: tmpl.Revision}); err != nil {
		return "", err
	}
	return tmpl.Revision + " " + identity.SendAs.Address, nil
}

// InvitationSuppressed asks the lists a send asks. A read that fails never
// reads as "not suppressed".
func (w *Worker) InvitationSuppressed(ctx context.Context, m reviewdue.Mail) (bool, error) {
	digest := EmailDigest(m.Address)
	if digest == "" {
		return false, refusal("campaigns: the order carries no usable address")
	}
	_, suppressed, err := w.store.SuppressionForSend(forOrganization(memql.ContextWithFreshRead(ctx), "invitations", m.Owner, m.Account), m.Account, digest)
	return suppressed, err
}

// SendInvitation sends the invitation, or answers what became of it when it was
// handed over before.
func (w *Worker) SendInvitation(ctx context.Context, m reviewdue.Mail) (string, error) {
	return w.invitation(ctx, m, true)
}

// InvitationOutcome asks what became of the invitation, and sends nothing.
func (w *Worker) InvitationOutcome(ctx context.Context, m reviewdue.Mail) (string, error) {
	return w.invitation(ctx, m, false)
}

// invitation is a hand-over, or only its question, under the receipt's lock.
//
// What a hand-over that did not end well means is read off the receipt, never
// off the error: it is written before the message goes, so without one nothing
// was attempted, and one that says so was refused by the provider. Both may be
// sent again. Any other is in doubt until the provider's own record says how it
// ended (reconcileAttempt), and "" says that.
func (w *Worker) invitation(ctx context.Context, m reviewdue.Mail, send bool) (string, error) {
	args, receipt, opts, err := invitationSend(m)
	if err != nil {
		return "", err
	}
	hold, err := w.hold(context.WithoutCancel(ctx), singleSendLock(receipt.id))
	if err != nil {
		return "", err
	}
	defer hold.Release()
	receipt.hold = hold
	ctx = forOrganization(memql.ContextWithFreshRead(ctx), "invitations", m.Owner, m.Account)
	var refused error // what stopped this hand-over
	if send {
		nodes, err := w.sendToRecipientHeld(ctx, args, receipt, opts)
		refused = err
		if err == nil {
			return sendState(nodes), nil
		}
		w.logSend(slog.LevelWarn, "campaigns: a review invitation did not go out", "receipt", receipt.id, "template", bare(m.Template), "account", bare(m.Account), "error", errorClass(err))
	}
	rows, err := w.store.serverRows(ctx, "campaignSingleSendById", map[string]any{"receiptId": receipt.id})
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return notTaken(refused), nil
	}
	switch str(rows[0], "status") {
	case receiptComplete:
		return "sent", nil
	case receiptFailed:
		return notTaken(refused), nil
	}
	nodes, err := w.reconcileAttempt(ctx, rows[0], receipt, args)
	if errors.Is(err, errPriorSendNotAccepted) {
		return "failed", nil
	}
	return sendState(nodes), err
}

// notTaken is the state of an invitation the provider did not take: "throttled"
// when it said to wait, "refused" when it will never take this one, or "failed".
// Only a 400 is about the message itself. A refused key, a sender or a resource
// that is not there, and no connection are put right without writing anybody off.
func notTaken(err error) string {
	if _, throttled := email.IsThrottled(err); throttled {
		return "throttled"
	}
	var refusal *email.SendError
	if errors.As(err, &refusal) && refusal.Permanent && refusal.StatusCode == http.StatusBadRequest {
		return "refused"
	}
	return "failed"
}
