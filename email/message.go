// Package email sends a message through Azure Communication Services once and
// settles what became of it. Its messages, identities and outcomes name no
// vendor, so a caller hands over a Message and learns an Outcome without
// knowing which service carried it.
package email

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sender delivers a single email message. Implementations are expected to be
// safe for concurrent use.
type Sender interface {
	Send(ctx context.Context, msg Message, as SendAs) error
}

// Reserver is implemented by a Sender that must take a lock of its own before it
// can begin delivering a message, and whose lock can be refused for being busy.
//
// A caller that records "an attempt has begun" before it hands the message
// over reserves first. A refusal then means nothing was attempted, and the
// caller may try again later. The same refusal after the record would leave a
// message that is never sent again and never went out.
//
// Reserve takes what the sender needs for msg and returns the context to Send
// with and the function that gives the reservation back, which the caller
// calls when the delivery is over, whatever its outcome. A Send whose context
// carries no reservation takes what it needs itself.
type Reserver interface {
	Reserve(ctx context.Context, msg Message, as SendAs) (context.Context, func(), error)
}

// Outcome is what a Sender's own record says became of a message it was handed
// earlier (DeliveryOutcomes).
type Outcome int

const (
	// OutcomeUnknown: the record does not say yet, there is no record to ask, or
	// the message went to the provider through a connection the sender no longer
	// has, and may be held there. The message may have been accepted, and is not
	// submitted again.
	OutcomeUnknown Outcome = iota
	// OutcomeAccepted: the provider accepted the message.
	OutcomeAccepted
	// OutcomeNotAccepted: the provider never took the message, or took it and
	// could not process it. It may be submitted again.
	OutcomeNotAccepted
	// OutcomeUnrecorded: the sender keeps no record of its submissions, so what
	// became of the message will never be known from it. It may have been
	// accepted, and is not submitted again.
	OutcomeUnrecorded
)

// DeliveryOutcomes is implemented by a Sender that keeps a durable record of
// every submission and can say, without submitting anything, what became of a
// message whose outcome its caller could not tell: the answer was lost, or the
// connection dropped after the request went out.
//
// The caller asks with the message's IntentID and the identity it was sent as;
// nothing else of the message is read. A sender with no such record does not
// implement it, and its caller reads that as OutcomeUnrecorded.
type DeliveryOutcomes interface {
	DeliveryOutcome(ctx context.Context, msg Message, as SendAs) (Outcome, error)
}

// AcceptanceTimes is implemented by a DeliveryOutcomes sender whose record also
// says when the provider took a message it accepted. The zero time means the
// record does not say, or the message was not accepted; a caller then dates the
// acceptance by when it learned of it. A sender that cannot say does not
// implement it.
type AcceptanceTimes interface {
	AcceptedAt(ctx context.Context, msg Message, as SendAs) (time.Time, error)
}

// SendAs names the mailbox a message leaves from.
//
// It is a parameter of every send, not a field on Message. Message carries no
// From: a caller-supplied From header is refused, because an arbitrary From is a
// sender the connection did not authenticate as. An identity is a mailbox the
// transport must actually be able to send as, a fact about the transport, so it
// travels beside the message.
//
// Nothing here validates that the address is a mailbox the connection may send
// as. It cannot: that is the provider's state, and the honest check is the
// provider's own refusal.
type SendAs struct {
	// AccountID carries the account authorized by the caller's stored identity.
	// It is routing authority, never a user-supplied header.
	AccountID string
	// Address is the mailbox to send as, the address half of the From header.
	Address string
	// FromName is the display name half of the From header. Validate checks it
	// as it checks the address. It names no mailbox: a SendAs with no Address is
	// refused when it is sent, whatever its FromName. The ACS sender never sends
	// it; ACS shows the name registered for the address.
	FromName string
}

// Validate rejects an identity that cannot be put on a header line.
//
// Called by every Sender before the wire, as Message.Validate is: the display
// name is caller-influenced, and a structured payload does not pass through any
// other header-injection barrier.
func (s SendAs) Validate() error {
	if headerUnsafe(s.Address) {
		return errors.New("email: SendAs.Address contains illegal control characters (header injection)")
	}
	if headerUnsafe(s.FromName) {
		return errors.New("email: SendAs.FromName contains illegal control characters (header injection)")
	}
	addr := strings.TrimSpace(s.Address)
	if addr != "" && !strings.Contains(addr, "@") {
		return fmt.Errorf("email: SendAs.Address %q is not a valid mailbox address", s.Address)
	}
	return nil
}

// Message is a rendered email ready to go on the wire.
type Message struct {
	// IntentID is a stable internal delivery identity, never an email header.
	// A transport can reconcile a lost response without submitting it again.
	// An empty IntentID gets a fresh receipt on every Send, so a send retried
	// without one is sent again: every caller that may retry a send sets one.
	IntentID string
	// DeliveryID binds authenticated provider feedback to the caller's ledger.
	// It is internal metadata, never an email header or provider argument.
	DeliveryID string
	// Revised says this message is not the one an earlier submission under the
	// same IntentID carried: its caller changed what the delivery sends (another
	// sender or template) after the provider definitely did not accept the
	// earlier one. A transport that keeps a record per IntentID submits it under a
	// fresh provider operation, never under the id that named the message it
	// replaces, and still never while the provider may have accepted the earlier
	// one. Internal metadata, never an email header.
	Revised bool
	// RetriesUnreached says the caller hands this delivery over again by itself,
	// for as long as it takes, when the provider could not be reached. Such a send
	// then reads as not accepted, since nothing left the instance. To a caller that
	// does not say so it reads as in doubt, like any lost answer, and the
	// provider's own record decides it: one that gives up after a few attempts
	// would lose the message to an outage of minutes. Internal metadata, never an
	// email header.
	RetriesUnreached bool
	// Tracked lets the provider record whether the message was opened and which
	// of its links were followed, where the sender's domain does. False says no
	// for this message, whatever the domain does.
	Tracked bool
	To      string
	Subject string
	// TextBody is the plain-text alternative. Required.
	TextBody string
	// HTMLBody is optional. Its inline pictures travel as attachments
	// (ExtractImages).
	HTMLBody string
	// Headers carries additional headers, such as the one-click pair
	// List-Unsubscribe and List-Unsubscribe-Post. Names a message composes
	// itself (From, To, Subject, MIME-Version, Content-Type) are refused rather
	// than overridden: an overridden From is a sender the connection did not
	// authenticate as.
	Headers map[string]string
}

// headerUnsafe reports whether v carries a character that would let a caller
// break out of a single header line and inject additional headers or
// recipients: CR, LF, NUL, or any other C0 control except tab. To and Subject
// are written into headers, so both must pass this before a Send. Bodies are
// exempt: they live after the header/body boundary and legitimately contain
// newlines.
func headerUnsafe(v string) bool {
	return strings.IndexFunc(v, func(r rune) bool {
		return r == '\r' || r == '\n' || r == 0x00 || (r < 0x20 && r != '\t')
	}) >= 0
}

// Validate reports missing or obviously malformed fields.
func (m Message) Validate() error {
	if _, _, err := ExtractImages(m.HTMLBody); err != nil {
		return err
	}
	if strings.TrimSpace(m.To) == "" {
		return errors.New("email: To is required")
	}
	if !strings.Contains(m.To, "@") {
		return fmt.Errorf("email: To %q is not a valid address", m.To)
	}
	if headerUnsafe(m.To) {
		return errors.New("email: To contains illegal control characters (header injection)")
	}
	if strings.TrimSpace(m.Subject) == "" {
		return errors.New("email: Subject is required")
	}
	if headerUnsafe(m.Subject) {
		return errors.New("email: Subject contains illegal control characters (header injection)")
	}
	if strings.TrimSpace(m.TextBody) == "" {
		return errors.New("email: TextBody is required")
	}
	// Extra headers are validated here so a caller that checks a message before
	// queueing it learns of a header problem then, not at the wire boundary,
	// where the only report is a failed send.
	return ValidateExtraHeaders(m.Headers)
}

// reservedHeaders are the header names a message composes itself. A
// caller-supplied header of the same name is refused rather than overriding or
// duplicating, because both of the other options are silently wrong: a
// duplicate To is a second recipient, and an override of From is a sender the
// connection did not authenticate as.
var reservedHeaders = map[string]struct{}{
	"from":         {},
	"to":           {},
	"subject":      {},
	"mime-version": {},
	"content-type": {},
}

// headerNameUnsafe reports whether a header name is outside the RFC 5322
// field-name grammar (printable US-ASCII except colon). A name is
// caller-derived, and a name carrying a colon or a newline splits the header
// exactly as a value would.
func headerNameUnsafe(name string) bool {
	if strings.TrimSpace(name) == "" {
		return true
	}
	for _, r := range name {
		if r <= 0x20 || r >= 0x7f || r == ':' {
			return true
		}
	}
	return false
}

// ValidateExtraHeaders reports the first problem with a caller-supplied header
// set: an unsafe name, an unsafe value, or a reserved name. It is exported so a
// caller can refuse early with a message naming the header.
func ValidateExtraHeaders(headers map[string]string) error {
	for name, value := range headers {
		if headerNameUnsafe(name) {
			return fmt.Errorf("email: header name %q is not a valid RFC 5322 field name", name)
		}
		if _, reserved := reservedHeaders[strings.ToLower(name)]; reserved {
			return fmt.Errorf("email: header %q is composed by the sender and may not be supplied by a caller", name)
		}
		if headerUnsafe(value) {
			return fmt.Errorf("email: header %q contains illegal control characters (header injection)", name)
		}
	}
	return nil
}
