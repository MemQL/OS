package campaigns

import (
	"context"
	"errors"
)

// mailbox.go -- which rows of an audience hold one mailbox, and what a public
// form does about them.
//
// A mailbox is not one row. The same address can sit in an audience under two
// recipient ids (a manual add beside an earlier row, a race), in different
// spellings and in different subscription states. Every recipient row carries
// the digest of its address, which addRecipient stamps, so the rows of one
// mailbox are found by that digest; and the rule that matters holds over all of
// them: ANY row that opted out, opts the mailbox out.

// digestWindow mirrors the `paginate` on recipientInAudienceByDigest. A full
// page is refused because it can hide an opted-out duplicate. Kept so a reader
// comparing the Go and the DSL finds one value, and held to it by a test.
const digestWindow = 50

// ErrMailboxUndecidable is what MailboxMembers returns when it cannot rule out
// that a mailbox opted out: its digest lookup filled a page. The caller must
// not read it as "no such mailbox" -- a public form says it cannot take the
// subscription for now.
var ErrMailboxUndecidable = errors.New("campaigns: cannot rule out an earlier opt-out for this address")

// MailboxMembers returns every row of the audience that holds this mailbox,
// oldest first: the rows that carry the digest of the address, each believed
// only when its OWN address is the mailbox. A digest is a key, not proof, and a
// row for someone else is neither a member nor a reason to refuse. The read is
// fresh: it decides a write.
func (s *Store) MailboxMembers(ctx context.Context, audienceID, address string) ([]Recipient, error) {
	want := NormalizeEmail(address)
	digest := EmailDigest(address)
	if want == "" || digest == "" {
		return nil, nil
	}
	stamped, err := s.RecipientsInAudienceByDigest(ctx, audienceID, digest)
	if err != nil {
		return nil, err
	}
	return holdingMailbox(stamped, want), nil
}

// holdingMailbox keeps the rows whose own address normalizes to want.
func holdingMailbox(rows []Recipient, want string) []Recipient {
	var out []Recipient
	for _, r := range rows {
		if NormalizeEmail(r.Email) == want {
			out = append(out, r)
		}
	}
	return out
}

// optedOut reports whether a recipient row is in any state but subscribed. A
// row with no state at all is subscribed, as everywhere else in this package.
func (r Recipient) optedOut() bool {
	return r.SubscriptionStatus != "" && r.SubscriptionStatus != "subscribed"
}

// mailboxVerdict is what a public form does about the rows a mailbox holds:
// refuse when ANY of them opted out (unsubscribed, bounced or complained),
// otherwise use the first -- the oldest -- as the member, and when there are none
// the mailbox is new.
func mailboxVerdict(members []Recipient) (member Recipient, found, refuse bool) {
	for _, r := range members {
		if r.optedOut() {
			return r, true, true
		}
	}
	if len(members) > 0 {
		return members[0], true, false
	}
	return Recipient{}, false, false
}
