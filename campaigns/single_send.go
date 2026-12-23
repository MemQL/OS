package campaigns

// single_send.go -- one step's email is one message, handed over at most once.
// The step's receipt, kept under a key its owner and its request derive, says
// whether an attempt began and how it ended, and every send of the step asks
// it first, under its lock. Only the provider's own record of a submission can
// end an attempt whose answer never came; until it does, nothing hands the
// message over again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// singleSendRequestPattern is the form of a request id, the one a delivery
// row's requestId takes (recordCampaignDelivery).
var singleSendRequestPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,160}$`)

// completeReceiptLimit bounds the write of the receipt that records an accepted
// send. The message is out whatever becomes of it, so it is written on a
// context the caller's end does not reach, for at most this long.
const completeReceiptLimit = 5 * time.Second

// What a receipt says about its send. An attempt that began says "attempting"
// until it is known how it ended: "complete" (the provider accepted it, and its
// result is replayed) or "failed" (the provider did not accept it, and the next
// attempt hands it over again, under the same intent). An attempting receipt
// is never handed over again while the provider's record of it says nothing
// (reconcileAttempt).
const (
	receiptAttempting = "attempting"
	receiptComplete   = "complete"
	receiptFailed     = "failed"
)

// singleSendReceipt is one send's receipt as the send holds it.
type singleSendReceipt struct {
	id, fingerprint, accountID string
	// prior is the stored version this send replaces -- a receipt that failed,
	// or one whose attempt is being settled -- so the next version is written
	// after it; for a receipt that failed it is also when its attempt began.
	// revision is the version this send wrote, zero until it writes one: a
	// send whose revision is set began.
	prior, revision time.Time
	// revised says the stored receipt is a failed attempt at a different
	// message: the message changed after the provider refused it. This send is
	// the changed message's, and tells the sender so (email.Message.Revised).
	revised bool
	// unledgered is a send to somebody on no list (singleSend.buyer): the ledger
	// names a recipient of the organization, so it has no row there, and the
	// address is kept nowhere. The receipt still says whether it went.
	unledgered bool
	// hold is the gate holding this receipt's lock (singleSendLock of id), set
	// by whoever took it before the send is made. Every write about the send is
	// made only while the hold says its lock is still held.
	hold gateHold
}

// singleSendReceiptID is the id of one send's receipt, and of the lock that
// serializes it: its owner, bare, and its request. A step knows both before it
// starts, so it names the lock up front and takes it with its others.
func singleSendReceiptID(owner, requestID string) string {
	return sha256Hex("campaign-single-send\x00" + owner + "\x00" + requestID)
}

// singleSendLock is the key of one send's receipt.
func singleSendLock(receiptID string) string { return "campaign-single-send:" + receiptID }

// singleSendReceiptFor derives a send's receipt from its owner and its
// arguments: its id from the owner, bare, and the request; its fingerprint
// from the message the arguments name, so a request names one message.
func singleSendReceiptFor(owner string, args map[string]any, opts singleSend) (*singleSendReceipt, error) {
	owner, requestID := bare(strings.TrimSpace(owner)), argString(args, "requestId")
	if owner == "" || !singleSendRequestPattern.MatchString(requestID) {
		return nil, errors.New("campaigns.sendToRecipient: a send needs its owner and a request identifier")
	}
	values := map[string]string{}
	for _, key := range []string{"templateId", "recipientId", "senderIdentityId"} {
		values[key] = bare(strings.TrimSpace(argString(args, key)))
	}
	if opts.emailDigest != "" {
		values["emailDigest"] = opts.emailDigest
	}
	if opts.confirm {
		values["confirm"] = "true"
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	return &singleSendReceipt{id: singleSendReceiptID(owner, requestID), fingerprint: sha256Hex(string(encoded)), unledgered: opts.buyer != nil}, nil
}

// ownerActorContext borrows a row's owner: ctx as the owner, a writer, for the
// account the row is in, and marked as work the instance does for that
// account (auth.ContextWithUnattendedAccount), in that order, since the mark
// holds only for the person the context carries when it is set. The writes
// made on it keep the owner as their writer, and the owner's reads reach the
// row's own account even after the owner has left it. A blank owner borrows
// nobody: ctx comes back as it is.
//
// The owner is borrowed exactly as the row names it, never re-spelled: a
// receipt is stamped with its writer's id as given and read by that exact id,
// and the links carry it as given, so every borrower of one owner spells it
// alike.
//
// It is the one function that borrows an owner. Its callers, and the row each
// owner and account are read off: the owner's retry of a failed run
// (retryReceipt), the run's owner with the automation's account; the person
// who asked for the retry was judged first, by their own read of the
// automation. The unsubscribe page (unsubscribeMailbox), the owner and the
// account its link's token seals; the token was opened first, and names the
// site's account.
//
// A step of an automation's run (advanceEnrollment) borrows the run's owner, as
// the run stores it, with the automation's account; the step has read the run
// and the automation again first, as the instance, under the run's keys, and
// the run's owner is the automation's.
//
// A pass of the drain (enrollJourney) borrows an automation's owner, as the
// automation stores it, with its account, to enroll its new people: the runs it
// writes keep that writer, so the steps borrow the same spelling. The pass has
// read the automation again first, as the instance, under its key, and runs
// nothing for an automation that names no owner.
//
// The confirm, preferences and view pages (serveLink) borrow the owner and the
// account their link's token seals, as the unsubscribe page does; the token
// was opened first, and names the site's account. A confirmation's nudge of a
// run that waits on it (nudgeEnrollment) borrows the run's owner, as the run
// stores it, with the automation's account; it has read the run and the
// automation again first, as the instance, under the run's keys, and the
// run's owner is the automation's.
//
// The move of a person from another instance (handleMovePerson) borrows the
// newsletter's owner, as its binding stores it, with the binding's account,
// for the person, the sign-up and the consent events, as the form writes them;
// each automation's owner, as the automation stores it, for its runs, as the
// drain enrolls them; and a person's own owner, as their row stores it, for
// the opt-out it moves onto that row. The caller was judged first, as a
// signed-in instance owner who may send and manage email in that account, and
// the binding and the automations were read again under the move's keys.
//
// An invitation to review an order (invitation.go) borrows the person who
// turned the store's invitations on, as the store's review policy names them,
// with the store's account; deployables judged that person's membership and
// rights in it right before. A new caller is named here.
func ownerActorContext(ctx context.Context, owner, account string) context.Context {
	if strings.TrimSpace(owner) == "" {
		return ctx
	}
	ctx = auth.ContextWithCallAccount(auth.ContextWithUserActor(ctx, owner), bare(account))
	return auth.ContextWithUnattendedAccount(ctx, bare(account))
}

// sendToRecipientHeld sends one step's email under its receipt, for a caller
// that holds the receipt's lock (singleSendLock of receipt.id), taken with its
// others, and has set receipt.hold to the gate that holds it.
//
// The receipt is read first, fresh. A request names one message: another one
// under the same request is refused, unless the receipt failed, when the
// provider took nothing and the changed message goes as the request's own
// (Revised). Then the right to send in the receipt's organization is asked
// again. A complete receipt replays its result; a failed one sends again under
// the same receipt; an attempting one is reconciled with the provider's record.
func (w *Worker) sendToRecipientHeld(ctx context.Context, args map[string]any, receipt *singleSendReceipt, opts singleSend) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	rows, err := w.store.serverRows(ctx, "campaignSingleSendById", map[string]any{"receiptId": receipt.id})
	if err != nil {
		// The receipt could not be read: that decides nothing about the message.
		return nil, undecided(fmt.Errorf("campaigns.sendToRecipient: %w", err))
	}
	if len(rows) > 0 {
		row := rows[0]
		if str(row, "fingerprint") != receipt.fingerprint {
			if str(row, "status") != receiptFailed {
				return nil, refusal("campaigns.sendToRecipient: this request identifier already names a different message")
			}
			receipt.revised = true
		}
		if err := w.requireSendAuthority(ctx, str(row, "accountId")); err != nil {
			return nil, err
		}
		switch str(row, "status") {
		case receiptComplete:
			result := objectField(row, "result")
			if result == nil || result["sent"] != true {
				return nil, errors.New("campaigns.sendToRecipient: saved send receipt is unreadable; refusing to resubmit")
			}
			result["replayed"] = true
			return resultNode("campaignRecipientSend", result)
		case receiptFailed:
			receipt.prior = templateTime(row["createdAt"])
		default:
			return w.reconcileAttempt(ctx, row, receipt, args)
		}
	}
	nodes, err := w.sendToRecipient(ctx, args, receipt, opts)
	if err != nil || len(nodes) != 1 || receipt.revision.IsZero() {
		// Only a send that began wrote a receipt; a skip, a refusal and a send
		// in doubt before its attempt wrote none, and leave the stored one as
		// it is.
		return nodes, err
	}
	var result map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &result); err != nil {
		return nil, err
	}
	// The one receipt write made without asking the hold (hold.Verify):
	// complete is the receipt's last state, and the provider took the
	// message. Whoever holds the lock now, should this send's have been lost,
	// reconciles the attempt with the provider's record and writes complete
	// too once it reads accepted, and nothing else meanwhile; written late,
	// this write says the same.
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), completeReceiptLimit)
	defer cancel()
	if err := w.saveSingleSendReceipt(persist, receipt, receiptComplete, result); err != nil {
		// The provider accepted the message, and nothing can make it unsent;
		// the attempting receipt keeps it from being handed over again.
		w.logSend(slog.LevelError, "campaigns: an accepted send's receipt could not be completed", "receipt", receipt.id, "error", errorClass(err))
	}
	return nodes, nil
}

// uncertainSendReason is what a send that may have reached the provider says
// while the provider's record of it says nothing.
const uncertainSendReason = "The previous send may have reached the provider. It is not sent again until the provider says whether it accepted it."

// errPriorSendNotAccepted is a previous attempt the provider's record says it
// did not accept. It is a failed attempt: the next one hands the message over
// again, under the same intent.
var errPriorSendNotAccepted = errors.New("campaigns.sendToRecipient: the provider did not accept the previous attempt; the next attempt sends it again")

// reconcileAttempt settles a receipt that says an attempt began and never said
// how it ended: its answer was lost, or so was the node that waited for it.
// Only the provider's own record of the submission can say, and nothing is
// handed over again while it says nothing.
//
// Accepted: the receipt is completed, the delivery row says sent, and the send
// replays as sent. Not accepted: the receipt says so, and the next attempt
// hands the message over again (errPriorSendNotAccepted). Otherwise the send is
// in doubt, as it was (inDoubt).
func (w *Worker) reconcileAttempt(ctx context.Context, row map[string]any, receipt *singleSendReceipt, args map[string]any) ([]memorynodes.MemoryNode, error) {
	receipt.prior, receipt.accountID = templateTime(row["createdAt"]), str(row, "accountId")
	recipientID := bare(strings.TrimSpace(argString(args, "recipientId")))
	outcome := w.priorOutcome(ctx, receipt)
	switch outcome {
	case email.OutcomeAccepted:
		result := map[string]any{"sent": true, "skipped": false, "recipientId": recipientID}
		if err := w.saveReceiptHeld(ctx, receipt, receiptComplete, result); err != nil {
			// The provider has the message whatever becomes of this write, and
			// a receipt that still says an attempt began never hands it over.
			w.logSend(slog.LevelWarn, "campaigns: an accepted send could not be recorded as complete", "receipt", receipt.id, "error", errorClass(err))
		}
		w.settleAcceptedDelivery(ctx, receipt, argString(args, "requestId"), recipientID)
		result["replayed"] = true
		return resultNode("campaignRecipientSend", result)
	case email.OutcomeNotAccepted:
		if err := w.saveReceiptHeld(ctx, receipt, receiptFailed, nil); err != nil {
			return nil, undecided(err)
		}
		return nil, errPriorSendNotAccepted
	}
	return inDoubt(receipt.prior, recipientID, outcome != email.OutcomeUnrecorded)
}

// inDoubt is the answer of a send whose email may have reached the provider:
// it is not handed over again until the provider's record says whether it was
// accepted. It says when the attempt in doubt began (attemptedAt), so a caller
// can stop waiting for an answer that will not come, and whether there is a
// record to wait for at all (recorded).
func inDoubt(attemptedAt time.Time, recipientID string, recorded bool) ([]memorynodes.MemoryNode, error) {
	return resultNode("campaignRecipientSend", map[string]any{
		"sent": false, "skipped": false, "uncertain": true, "replayed": true,
		"reason": uncertainSendReason, "attemptedAt": attemptedAt.UTC().Format(time.RFC3339Nano),
		"recorded": recorded, "recipientId": recipientID,
	})
}

// priorOutcome asks the instance's email app what became of the attempt a
// receipt records, handing nothing over. A node with no email app keeps no
// record (OutcomeUnrecorded); a record that cannot be read now says nothing
// yet.
func (w *Worker) priorOutcome(ctx context.Context, receipt *singleSendReceipt) email.Outcome {
	if w.mail == nil {
		return email.OutcomeUnrecorded
	}
	outcome, err := w.mail.DeliveryOutcome(ctx, email.Message{IntentID: singleSendIntent(receipt.id)}, email.SendAs{AccountID: bare(receipt.accountID)})
	if err != nil {
		w.logSend(slog.LevelWarn, "campaigns: the provider's record of a send could not be read; it is asked again on the next attempt", "receipt", receipt.id, "error", errorClass(err))
		return email.OutcomeUnknown
	}
	return outcome
}

// priorAcceptedAt is when the provider took the message a receipt's attempt
// handed over, as its record says; the zero time when it does not say.
func (w *Worker) priorAcceptedAt(ctx context.Context, receipt *singleSendReceipt) time.Time {
	if w.mail == nil {
		return time.Time{}
	}
	at, err := w.mail.AcceptedAt(ctx, email.Message{IntentID: singleSendIntent(receipt.id)}, email.SendAs{AccountID: bare(receipt.accountID)})
	if err != nil {
		w.logSend(slog.LevelWarn, "campaigns: the provider's record of when it accepted a send could not be read; the ledger dates it when the acceptance was learned", "receipt", receipt.id, "error", errorClass(err))
		return time.Time{}
	}
	return at
}

// settleAcceptedDelivery moves the delivery row of a send the provider's own
// record says it accepted to sent. The row was written failed when the send's
// answer was lost, and would say so for good. It is dated when the provider
// took the message, if its record says, else now, when the record was read; a
// row that already says sent is left alone, and a row already dated keeps its
// date. The row is read and written as the instance, since its writer may have
// left the organization since; the write is made under the receipt's lock,
// like every write about the send, and is best effort: the email went whatever
// becomes of the row.
func (w *Worker) settleAcceptedDelivery(ctx context.Context, receipt *singleSendReceipt, requestID, recipientID string) {
	if requestID == "" || recipientID == "" {
		return
	}
	id := singleDeliveryRowID(requestID, recipientID)
	row, err := w.store.providerDelivery(ctx, id)
	if err != nil {
		w.logSend(slog.LevelWarn, "campaigns: an accepted send's delivery row could not be read; it keeps what it says", "receipt", receipt.id, "error", errorClass(err))
		return
	}
	if row == nil || str(row, "status") == "sent" {
		return
	}
	now := w.nowUTC()
	values := map[string]any{
		"deliveryId": id, "status": "sent", "lastError": "", "skipReason": "",
		// Every send of a step ledgers one attempt (handOver), so a settled row
		// says one. The row as read here carries no count of its own.
		"attempts":    max(1, integer(row, "attempts")),
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), now).Format(time.RFC3339Nano),
	}
	if templateTime(row["sentAt"]).IsZero() {
		sentAt := w.priorAcceptedAt(ctx, receipt)
		if sentAt.IsZero() {
			sentAt = now
		}
		values["sentAt"] = sentAt.UTC().Format(time.RFC3339Nano)
	}
	if receipt.hold != nil {
		if err := receipt.hold.Verify(ctx); err != nil {
			w.logSend(slog.LevelWarn, "campaigns: an accepted send's delivery row was not settled: the send's lock is not held", "receipt", receipt.id, "error", errorClass(err))
			return
		}
	}
	if err := detachedWrite(ctx, func(write context.Context) error {
		return w.store.settleDelivery(write, id, str(row, "accountId"), values)
	}); err != nil {
		w.logSend(slog.LevelWarn, "campaigns: an accepted send's delivery row could not be settled; it keeps what it says", "receipt", receipt.id, "error", errorClass(err))
	}
}

// saveSingleSendReceipt writes the receipt as the caller, whose actor the row
// keeps and who alone reads it, as a version after both the one it replaces
// and the last this send wrote.
func (w *Worker) saveSingleSendReceipt(ctx context.Context, receipt *singleSendReceipt, status string, result map[string]any) error {
	after := receipt.revision
	if receipt.prior.After(after) {
		after = receipt.prior
	}
	revision := memql.VersionTimeAfter(after, w.nowUTC())
	if result == nil {
		result = map[string]any{}
	}
	err := w.store.write(ctx, "recordCampaignSingleSend", receipt.id, receipt.accountID, map[string]any{
		"receiptId": receipt.id, "accountId": accountRef(receipt.accountID), "fingerprint": receipt.fingerprint,
		"status": status, "result": result, "versionTime": revision.Format(time.RFC3339Nano),
	})
	if err == nil {
		receipt.revision = revision
	}
	return err
}

// logSend logs a line about a send at level. No line names the person or
// their address: a send is named by its receipt, its template and its
// organization. An error is logged by its class (errorClass), never by its
// text, which may name a row.
func (w *Worker) logSend(level slog.Level, msg string, args ...any) {
	if w.logger != nil {
		w.logger.Log(context.Background(), level, msg, args...)
	}
}
