package campaigns

import (
	"context"
	"net/mail"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// sender.go -- saving one of an organization's sending identities, as the
// owner's files describe it (the campaignSaveSender builtin).
//
// A save states the sender whole: its mailbox, the name shown, the reply-to
// address and the notes, so a reply-to or notes left out are cleared. Its
// status is kept unless the save names one; a new sender is active. Only what
// differs from the stored sender is written, so the same save again writes
// nothing. Saving needs the right to send in the organization, since a sender
// decides where its mail comes from. One that a series that is on sends from is
// changed only by somebody who may send.

const maxSenderNameChars = 100

var (
	errChooseSender      = refusal("choose an organization and a sender id (up to 160 letters, digits, - and _)")
	errSenderAddress     = refusal("Use one email address, like news@example.test, as the sender's address.")
	errSenderName        = refusal("Name the sender.")
	errSenderNameTooLong = refusal("Use a sender name of 100 characters or fewer.")
	errSenderReplyTo     = refusal("Use one email address as the reply-to address, or leave it empty.")
	errSenderStatus      = refusal("choose the sender's status: active or disabled")
	errSenderOrgMoved    = refusal("a sender cannot move between organizations; create another instead")
	errSenderRunning     = forbidden("a series that is on sends from this sender, so changing it also needs the campaign send permission in this organization")
	errSenderLocked      = refusal("Someone else is saving this sender. Try again in a moment.")
)

// handleSaveSender implements integration.campaigns.saveSender.
func (w *Worker) handleSaveSender(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	id, account := bare(argString(args, "senderIdentityId")), bare(argString(args, "accountId"))
	if !templateIDPattern.MatchString(id) || account == "" || callerUserID(ctx) == "" {
		return nil, errChooseSender
	}
	address := strings.TrimSpace(argString(args, "address"))
	fromName := strings.TrimSpace(argString(args, "fromName"))
	replyTo := strings.TrimSpace(argString(args, "replyTo"))
	notes := strings.TrimSpace(argString(args, "notes"))
	status := argString(args, "status")
	switch {
	case !oneMailbox(address):
		return nil, errSenderAddress
	case fromName == "":
		return nil, errSenderName
	case utf8.RuneCountInString(fromName) > maxSenderNameChars || strings.IndexFunc(fromName, unicode.IsControl) >= 0:
		return nil, errSenderNameTooLong
	case replyTo != "" && !oneMailbox(replyTo):
		return nil, errSenderReplyTo
	case status != "" && status != "active" && status != "disabled":
		return nil, errSenderStatus
	}
	address = strings.ToLower(address)

	if err := w.requireOrganization(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return nil, err
	}
	if err := w.requirePart(ctx, account, setUpPart); err != nil {
		return nil, err
	}
	hold, err := w.takeGate(ctx, senderLock(id), errSenderLocked)
	if err != nil {
		return nil, err
	}
	defer hold.Release()
	stored, found, err := w.store.SenderIdentityByID(ctx, id)
	if err != nil {
		return nil, err
	}
	write := func(mutation string, values map[string]any) error {
		return w.lockedWrite(ctx, hold, mutation, id, account, values)
	}

	if !found {
		if err := w.requireNew(ctx, account, "senderIdentityById", "senderIdentityId", id); err != nil {
			return nil, err
		}
		values := map[string]any{"senderIdentityId": id, "address": address, "fromName": fromName, "accountId": accountRef(account)}
		if replyTo != "" {
			values["replyTo"] = replyTo
		}
		if notes != "" {
			values["notes"] = notes
		}
		if err := write("createSenderIdentity", values); err != nil {
			return nil, err
		}
		if status == "disabled" {
			if err := write("setSenderIdentityStatus", map[string]any{"senderIdentityId": id, "status": status}); err != nil {
				return nil, err
			}
			return senderReceipt(id, status, true)
		}
		return senderReceipt(id, "active", true)
	}

	if !sameOrganization(account, stored.AccountID) {
		return nil, errSenderOrgMoved
	}
	edits := stored.Address != address || stored.FromName != fromName || stored.ReplyTo != replyTo || stored.Notes != notes
	moves := status != "" && status != stored.Status
	// Asked before the first write, so a refused save changes nothing.
	if edits || moves {
		if err := w.requireSenderChange(ctx, account, id); err != nil {
			return nil, err
		}
	}
	saved := false
	if edits {
		if err := write("updateSenderIdentity", map[string]any{
			"senderIdentityId": id, "address": address, "fromName": fromName, "replyTo": replyTo, "notes": notes,
		}); err != nil {
			return nil, err
		}
		saved = true
	}
	target := stored.Status
	if moves {
		if err := write("setSenderIdentityStatus", map[string]any{"senderIdentityId": id, "status": status}); err != nil {
			return nil, err
		}
		target, saved = status, true
	}
	return senderReceipt(id, target, saved)
}

// requireSenderChange asks for sendPart too when a series that is on sends from the
// sender: whatever is saved of it, and turning it off or on, decides what goes out.
// A series is turned on under the sender's lock too (switchLocks).
func (w *Worker) requireSenderChange(ctx context.Context, account, senderID string) error {
	return w.requireRunningChange(ctx, account, errSenderRunning, func(j journeyRow) bool {
		return slices.ContainsFunc(j.Steps, func(s journeyStep) bool { return bare(s.SenderIdentityID) == senderID })
	})
}

// oneMailbox reports whether s is one bare mailbox, as a header carries it:
// an address with no name, comment or second address beside it.
func oneMailbox(s string) bool {
	parsed, err := mail.ParseAddress(s)
	return err == nil && parsed.Address == s
}

// senderReceipt is the answer to a sender's save: the sender, its status, and
// whether anything was written.
func senderReceipt(id, status string, saved bool) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignSenderSaved", map[string]any{"senderIdentityId": id, "status": status, "saved": saved})
}
