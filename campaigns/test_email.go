package campaigns

// test_email.go -- campaignTestEmail: one of an organization's emails, sent
// once to one address the caller types, before it goes to anybody else. From
// the source's test_send.go, without the campaign it hung on: the template and
// the sender are named, and no person of a list lends their data.
//
// It is the email a list would get, as the send renders it, with four
// differences a person can see: the subject says [Test], the name is a made-up
// one, a tag only a person's own data fills is left as it is written and told
// in the answer, and its links open nobody's subscription. A draft can be
// tried. Nothing is written: no person, no consent, no delivery.

import (
	"context"
	"errors"
	"log/slog"
	"net/mail"
	"slices"
	"strings"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

const (
	testSubjectPrefix = "[Test] "
	testDisplayName   = "Test Recipient"

	// inertToken is what a test email's links carry in place of a sealed
	// token. No key signed it, so the link pages answer it as any link that is
	// not valid: a real one would name a real person, and opening it out of
	// curiosity would unsubscribe or confirm them.
	inertToken = "test-email-link-not-valid"

	testNeedsOneAddress = "Name the one address the test goes to, like you@example.com."
	testAddressBlocked  = "This address may not be mailed: it bounced, complained or was blocked. Use another one."
	testHandedOver      = "The test was handed over. If it does not arrive, ask somebody who may see who gets the emails."
	testNotSent         = "The test was not sent: "
	testMayHaveGone     = "The provider did not answer, so the test may have gone. Look for it before you send it again."
	testTooFast         = "This instance is sending as much email as it may now. Try again in a minute."
)

// commandReply is a command's answer. os-deploy prints a builtin's error as a
// reference and nothing else, so a refusal the caller can act on is an answer,
// {reason: "refused", message}, as campaignSetLinkHost answers its own. A
// permission the caller does not hold, and a failure, stay errors.
func commandReply(kind string, reply map[string]any, err error) ([]memorynodes.MemoryNode, error) {
	var no refusal
	var held sendHeld
	var fault templateFault
	if errors.As(err, &no) || errors.As(err, &held) || errors.As(err, &fault) {
		return resultNode(kind, map[string]any{"reason": "refused", "message": err.Error()})
	}
	if err != nil {
		return nil, err
	}
	reply["reason"] = "ok"
	return resultNode(kind, reply)
}

// requireEmailPart asks what turning an automation on asks: a part of the app
// and the right to send in the organization, and then that it is active. An
// Admin of the organization reads none of its account's row, so its status is
// read as the instance, after the caller's own rights are.
func (w *Worker) requireEmailPart(ctx context.Context, account, part string) error {
	if err := w.requirePart(ctx, account, part); err != nil {
		return err
	}
	return w.requireJourneyOrganization(ctx, account)
}

// handleTestEmail is campaignTestEmail.
func (w *Worker) handleTestEmail(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.testEmail(memql.ContextWithFreshRead(ctx), argString(args, "templateId"), argString(args, "senderIdentityId"), argString(args, "to"))
	return commandReply("campaignTestEmailSent", reply, err)
}

// testEmail sends the test and answers what it was: the template and its
// revision and status, the subject, the mailbox it went out as, and unfilled,
// the tags nothing filled in. The address is in no answer, error or log line.
//
// Somebody who may not see who gets the emails (seesPeople) is answered alike from the
// moment the address is looked up: whether it may be mailed, and however the sending ends,
// for only an address that may be mailed is sent to. The log says why it failed.
func (w *Worker) testEmail(ctx context.Context, templateID, senderID, to string) (map[string]any, error) {
	to = strings.TrimSpace(to)
	if parsed, err := mail.ParseAddress(to); err != nil || parsed.Address != to || !plausibleAddress(NormalizeEmail(to)) {
		return nil, refusal(testNeedsOneAddress)
	}
	to = NormalizeEmail(to)
	if w.mail == nil {
		return nil, errNoEmailSender
	}
	tmpl, found, err := w.store.TemplateByID(ctx, templateID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, refusal("There is no email template " + bare(templateID) + ".")
	}
	account := tmpl.AccountID
	if err := w.requireEmailPart(ctx, account, sendPart); err != nil {
		return nil, err
	}
	if tmpl.Transactional() {
		return nil, errTransactionalTemplate
	}
	if tmpl.Status == "archived" {
		return nil, templateHeld(tmpl)
	}
	identity, err := w.commandSender(ctx, account, senderID)
	if err != nil {
		return nil, err
	}
	host, refused, err := w.linkHost(ctx, account)
	if err != nil {
		return nil, err
	}
	if refused != "" {
		return nil, refusal(refused)
	}
	sees, err := w.seesPeople(ctx, account)
	if err != nil {
		return nil, err
	}
	if !sees {
		// Said before the address is looked up, or only an address that may be mailed would say it.
		if connected, _, _, err := w.connection(ctx); err != nil {
			return nil, err
		} else if !connected {
			return nil, sendHeld{reason: noConnectionReason}
		}
	}
	// An unsubscribe does not stop it: the person asked for this one. A dead
	// address, a complaint and an operator's block stop every message.
	_, blocked, err := w.store.BlockingSuppression(ctx, account, EmailDigest(to))
	if err != nil {
		return nil, err
	}
	if blocked && sees {
		return nil, refusal(testAddressBlocked)
	}
	accountName, err := w.store.AccountName(ctx, account)
	if err != nil {
		return nil, err
	}
	msg, err := trialMessage(tmpl, identity, accountName, host.Hostname, to)
	if err != nil {
		return nil, refusal(testNotSent + err.Error())
	}
	msg.Subject = testSubjectPrefix + msg.Subject
	// The same pace as every other email of this node.
	if !w.limiter.Allow() {
		return nil, refusal(testTooFast)
	}
	reply := map[string]any{
		"templateId": tmpl.ID, "revision": tmpl.Revision, "templateStatus": tmpl.Status, "subject": msg.Subject,
		"sender": identity.SendAs.Address, "unfilled": tagsIn(msg.Subject, msg.TextBody, msg.HTMLBody),
	}
	if !sees {
		reply["note"] = testHandedOver
	}
	if blocked {
		return reply, nil
	}
	sendCtx, cancel := context.WithTimeout(ctx, w.sendTimeout)
	defer cancel()
	err = w.mail.Send(sendCtx, msg, identity.SendAs)
	if err != nil && !sees {
		why := testFailure(err)
		w.logSend(slog.LevelWarn, "campaigns: a test email was not sent", "account", account, "template", tmpl.ID, "by", callerUserID(ctx), "why", why)
		return reply, nil
	}
	switch {
	case errors.Is(err, email.ErrNotConfigured):
		return nil, sendHeld{reason: noConnectionReason}
	case email.IsNotAccepted(err):
		return nil, refusal(testNotSent + err.Error())
	case err != nil:
		return nil, refusal(testMayHaveGone)
	}
	w.logSend(slog.LevelInfo, "campaigns: a test email was sent", "account", account, "template", tmpl.ID, "by", callerUserID(ctx))
	return reply, nil
}

// testFailure is the class of a sending that failed, for the log.
func testFailure(err error) string {
	_, throttled := email.IsThrottled(err)
	switch {
	case errors.Is(err, email.ErrNotConfigured):
		return "no_connection"
	case email.IsKeyRefused(err):
		return "key_refused"
	case throttled:
		return "throttled"
	case email.IsNotAccepted(err):
		return "refused"
	}
	return "unconfirmed"
}

// trialMessage is the email as a list would get it, made out to somebody made
// up, with links no page takes. Its error says why nobody could be sent it.
func trialMessage(tmpl Template, identity resolvedIdentity, accountName, hostname, to string) (email.Message, error) {
	page := func(path string) string { return "https://" + hostname + path + "?token=" + inertToken }
	msg, err := renderMessage(tmpl, Recipient{Email: to, DisplayName: testDisplayName}, RenderOptions{
		ReplyTo: identity.ReplyTo, AccountName: accountName, SenderName: identity.SendAs.FromName, CampaignName: strings.TrimSpace(tmpl.Subject),
		Links: MessageLinks{Unsubscribe: page(UnsubscribePath), Preferences: page(PreferencesPath), View: page(ViewPath), Confirm: page(ConfirmPath)},
	})
	if err != nil {
		return msg, err
	}
	return msg, sendable(msg)
}

// commandSender is the mailbox a command sends as, or the sentence that says
// why it cannot be.
func (w *Worker) commandSender(ctx context.Context, account, senderID string) (resolvedIdentity, error) {
	identity, refused := w.resolveSendIdentityFor(ctx, account, bare(senderID))
	switch {
	case refused.Held != "":
		return identity, sendHeld{reason: refused.Held}
	case refused.Terminal:
		return identity, refusal("The sender cannot be used: " + refused.Reason + ".")
	case refused.refused():
		return identity, errors.New("campaigns: " + refused.Reason)
	}
	return identity, nil
}

// tagsIn are the merge tags still written in the parts of a rendered message,
// each once.
func tagsIn(parts ...string) []string {
	tags := []string{}
	for _, part := range parts {
		for _, tag := range unresolvedTagPattern.FindAllString(part, -1) {
			if !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
	}
	return tags
}
