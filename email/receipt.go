package email

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
)

// acsOperation is a delivery's receipt. It is written BEFORE the network call. A
// submitting/unknown receipt can only be reconciled by GET; it never grants
// permission to repeat the POST. Content and credentials are deliberately absent.
// The digest binds a retry to the encoded message without retaining a second copy
// of its private contents.
type acsOperation struct {
	ID, AccountID, Endpoint, Digest, Intent   string
	DeliveryID, RecipientDigest, SenderDigest string
	Status, Detail                            string
	SubmittedAt, CheckedAt, NextPollAt        time.Time
	// Refusal is what kind of refusal Azure's answer to the latest POST was, as
	// the receipt recorded it when it marked itself rejected or throttled:
	// "client" (a 4xx other than 408, 409 and 429: the request itself was
	// refused), "throttle" (429), "unreached" (no connection was made, so there
	// is no answer) or "server" (5xx, which can follow a request Azure took).
	// Empty for any other answer and on a receipt written before refusals had a
	// class. A new submission clears it, but a later change of status can leave
	// it in place, so it is read only together with a refused status
	// (acsTookNothing).
	Refusal        string               `json:",omitempty"`
	DeliveryStatus string               `json:",omitempty"`
	DeliveryAt     time.Time            `json:",omitzero"`
	DeliveryEvents map[string]time.Time `json:",omitempty"`
	// Untaken is the proof that EVERY POST made under the receipt's current
	// Operation-Id provably took nothing. Minting an id sets it (nothing has been
	// posted under it); a client refusal, a throttle or no connection keeps it;
	// any other outcome clears it for good, until the next id: an acceptance, a
	// server error, a timeout or lost answer, a 409, anything learned or concluded
	// from Azure's record of the operation (notfound included). A receipt written
	// before the proof existed reads as not proven.
	Untaken bool `json:",omitempty"`
	// HeldSubmittedAt is when the submission Azure holds under the id was made,
	// once a later POST under the same id drew a 409 (Azure holds an earlier
	// submission): the time that submission's acceptance is dated by (heldSince).
	// SubmittedAt stays the latest POST's, and the window for asking Azure about
	// the operation is measured from it. Zero otherwise.
	HeldSubmittedAt time.Time
}

// heldSince is when the submission Azure holds under the receipt's id was made:
// the earlier one a 409 named, else the receipt's own.
func (op acsOperation) heldSince() time.Time {
	if !op.HeldSubmittedAt.IsZero() {
		return op.HeldSubmittedAt
	}
	return op.SubmittedAt
}

// acsOperationGate is a receipt's lock, held: it can say whether it is still
// held (Verify) and be given up (Release).
type acsOperationGate interface {
	Release()
	Verify(context.Context) error
}

// acsOperationStore keeps the receipts, each under its key, and the lock that
// serializes a delivery's receipts across nodes. pending lists, by their keys,
// the receipts still to be settled that are due by dueBefore, the oldest first:
// the first 50.
type acsOperationStore interface {
	lock(ctx context.Context, key string) (acsOperationGate, error)
	read(ctx context.Context, key string) (acsOperation, time.Time, bool, error)
	write(ctx context.Context, key string, op acsOperation, prior time.Time) (time.Time, error)
	pending(ctx context.Context, dueBefore time.Time) ([]string, error)
}

// sendAccount is the account whose receipts a send is kept among: the caller's,
// as a bare id, or "self" when it names none.
func sendAccount(as SendAs) string {
	if account := memql.BareShortId(as.AccountID); account != "" {
		return account
	}
	return "self"
}

// operationKey is the receipt's key for a delivery: the account and the message's
// intent.
func operationKey(account, intent string) string {
	return emailStateID("acs-send:" + account + ":" + intent)
}

// emailStateID is the id of the row the email app keeps under a key.
func emailStateID(key string) string {
	return string(id.NewUntracked().FromString("email-state:" + key))
}

// acsMessageKey carries, in a context, what a receipt records of the message it
// covers (acsMessageIdentity): the caller's delivery id and digests of the
// recipient's and the sender's mailboxes, never the addresses themselves.
type acsMessageKey struct{}
type acsMessageIdentity struct{ DeliveryID, RecipientDigest, SenderDigest string }

func azureMailboxDigest(address string) string {
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(address))))
	return hex.EncodeToString(sum[:])
}
func withACSMessage(ctx context.Context, message Message, sender string) context.Context {
	recipient, _ := mail.ParseAddress(message.To)
	value := acsMessageIdentity{DeliveryID: message.DeliveryID, SenderDigest: azureMailboxDigest(sender)}
	if recipient != nil {
		value.RecipientDigest = azureMailboxDigest(recipient.Address)
	}
	return context.WithValue(ctx, acsMessageKey{}, value)
}

// refusalClass is what kind of refusal Azure's answer was, as a receipt records it
// (acsOperation.Refusal): "client" for a 4xx that refused the request itself (any
// but 408, 409 and 429), "throttle" for a 429, "unreached" for no connection,
// "server" for a 5xx. "" for any other answer.
func refusalClass(err error) string {
	var se *SendError
	if !errors.As(err, &se) {
		return ""
	}
	switch code := se.StatusCode; {
	case se.Unreached:
		return "unreached"
	case code == http.StatusTooManyRequests:
		return "throttle"
	case code >= 500:
		return "server"
	case code >= 400 && code != http.StatusRequestTimeout && code != http.StatusConflict:
		return "client"
	}
	return ""
}

// acsTookNothing says whether a receipt's latest answer proves Azure took nothing
// from that POST: it refused the request itself, throttled it, or was never
// reached. A server error can follow a request Azure took, and a receipt that
// recorded no class (written before refusals had one) proves nothing either way.
// Whether every earlier POST under the id took nothing too is
// acsOperation.Untaken.
func acsTookNothing(op acsOperation) bool {
	return op.Status == "rejected" && (op.Refusal == "client" || op.Refusal == "unreached") || op.Status == "throttled" && op.Refusal == "throttle"
}

// acsMaySubmitAgain says whether a delivery whose receipt has this status was
// definitely not accepted, so it may be submitted again: Azure refused the request
// (rejected, throttled), has no record of the operation (notfound), or took it and
// could not process it (failed, canceled).
func acsMaySubmitAgain(status string) bool {
	switch status {
	case "rejected", "throttled", "notfound", "failed", "canceled":
		return true
	}
	return false
}

// deliveryOutcome reads what a delivery's receipt says (DeliveryOutcomes). It
// submits nothing and takes no lock: the receipt is written under the delivery's
// lock, and a read that misses a newer version only waits for the next.
//
// A delivery with no receipt is unknown, not "not accepted": a receipt is looked up
// by the account the caller names, and one asked for under another account would
// be missing for a message that went. A receipt that names another account than
// the caller's reads as missing, as a send checks. A sender with no receipt
// storage keeps no record at all (OutcomeUnrecorded).
//
// A receipt that may be submitted again reads not accepted, unless another
// resource than the connection's may hold it (heldElsewhere): it reads unknown, as
// the sender holds it. Only for a receipt that may be held is endpoint called, for
// the endpoint of the connection now, "" when there is none; a call that fails is
// the answer's error. Every other receipt answers with no connection.
func deliveryOutcome(ctx context.Context, ops acsOperationStore, msg Message, as SendAs, endpoint func(context.Context) (string, error)) (Outcome, error) {
	if ops == nil {
		return OutcomeUnrecorded, nil
	}
	if msg.IntentID == "" {
		return OutcomeUnknown, nil
	}
	account := sendAccount(as)
	op, _, found, err := ops.read(ctx, operationKey(account, msg.IntentID))
	switch {
	case err != nil:
		return OutcomeUnknown, err
	case !found || op.AccountID != account:
		return OutcomeUnknown, nil
	case acsAccepted(op.Status):
		return OutcomeAccepted, nil
	case !acsMaySubmitAgain(op.Status):
		return OutcomeUnknown, nil
	case !heldElsewhere(op, ""):
		// Held at no resource, whichever is connected.
		return OutcomeNotAccepted, nil
	}
	connected, err := endpoint(ctx)
	switch {
	case err != nil:
		return OutcomeUnknown, err
	case heldElsewhere(op, connected):
		return OutcomeUnknown, nil
	}
	return OutcomeNotAccepted, nil
}

// acceptedAt is when a delivery's receipt says the message was submitted, for a
// message the receipt records as accepted (AcceptanceTimes): when the submission
// Azure holds was made. Zero when it was not accepted, the receipt does not say,
// or it names another account than the caller's. Like deliveryOutcome it submits
// nothing and takes no lock.
func acceptedAt(ctx context.Context, ops acsOperationStore, msg Message, as SendAs) (time.Time, error) {
	if ops == nil || msg.IntentID == "" {
		return time.Time{}, nil
	}
	account := sendAccount(as)
	op, _, found, err := ops.read(ctx, operationKey(account, msg.IntentID))
	if err != nil || !found || op.AccountID != account || !acsAccepted(op.Status) {
		return time.Time{}, err
	}
	return op.heldSince(), nil
}

// acsAccepted says whether a receipt with this status records a message Azure
// accepted.
func acsAccepted(status string) bool {
	return status == "accepted" || status == "running" || status == "succeeded"
}

// operationSendOutcome is what a send answers for a delivery whose receipt it
// does not submit again.
func operationSendOutcome(op acsOperation) error {
	if acsAccepted(op.Status) {
		return nil
	}
	return unconfirmedSend("Azure acceptance is being confirmed; this delivery is not submitted again meanwhile")
}
