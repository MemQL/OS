package campaigns

// suppression.go -- the do-not-mail lists: the one every organization shares,
// and each organization's own opt-outs. Only the instance reads or writes them:
// every read and write here runs as system:campaigns:suppression, whatever
// context the caller passes, so no organization's authority decides whether a
// list applies to it. Each read is fresh, because the opt-out may have been
// recorded by another node, and a read that fails is an error, never "not
// suppressed".

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// organizationSuppressionID is the row id of an organization's opt-out of one
// address, derived from the two: a retry writes the same row, and one
// organization's opt-out is never another's.
func organizationSuppressionID(accountID, digest string) string {
	sum := sha256.Sum256([]byte("campaigns/organization-suppression\x00" + bare(accountID) + "\x00" + digest))
	return hex.EncodeToString(sum[:])
}

// SuppressionForSend is the read for mail from a list: the shared list first,
// whose every reason stops it, then the organization's opt-outs. A lifted
// opt-out stops nothing.
func (s *Store) SuppressionForSend(ctx context.Context, accountID, digest string) (Suppression, bool, error) {
	if accountID == "" || digest == "" {
		return Suppression{}, false, errors.New("campaigns: a suppression read needs the organization and the address digest")
	}
	shared, found, err := s.SuppressionByDigest(ctx, digest)
	if found || err != nil {
		return shared, found, err
	}
	r, err := s.organizationSuppression(ctx, accountID, digest)
	if err != nil || r == nil || str(r, "liftedAt") != "" {
		return Suppression{}, false, err
	}
	return Suppression{Digest: digest, Reason: str(r, "reason"), SuppressedAt: parseTime(str(r, "suppressedAt"))}, true, nil
}

// BlockingSuppression is the read for a message about one person's own
// request, which is not mail from a list: an unsubscribe, from every
// organization or from the organization, does not stop it; an address that
// bounced, complained, or that an operator blocked does. It reads both rows,
// the shared one first, and answers the first whose reason blocks. A lifted
// organization row blocks nothing.
func (s *Store) BlockingSuppression(ctx context.Context, accountID, digest string) (Suppression, bool, error) {
	if digest == "" {
		return Suppression{}, false, nil
	}
	shared, found, err := s.SuppressionByDigest(ctx, digest)
	if err != nil {
		return Suppression{}, false, err
	}
	if found && blocksATransactionalMessage(shared.Reason) {
		return shared, true, nil
	}
	r, err := s.organizationSuppression(ctx, accountID, digest)
	if err != nil || r == nil || str(r, "liftedAt") != "" || !blocksATransactionalMessage(str(r, "reason")) {
		return Suppression{}, false, err
	}
	return Suppression{Digest: digest, Reason: str(r, "reason"), SuppressedAt: parseTime(str(r, "suppressedAt"))}, true, nil
}

// blocksATransactionalMessage: a dead address, a complaint and an operator's
// block stop every message; an unsubscribe stops only a list's.
func blocksATransactionalMessage(reason string) bool {
	switch reason {
	case "hard_bounce", "complaint", "manual":
		return true
	}
	return false
}

// RecordOrganizationSuppression records an organization's opt-out of one
// address under the id derived from the two, so a retry writes the same row.
// An unsubscribe is read against the stored row first, so it never replaces a
// reason that blocks every message.
func (s *Store) RecordOrganizationSuppression(ctx context.Context, accountID, digest, reason, domain, note string) error {
	if accountID == "" || digest == "" {
		return errors.New("organization and email digest are required for an organization suppression")
	}
	if reason == "unsubscribed" {
		stored, err := s.organizationSuppression(ctx, accountID, digest)
		if err != nil {
			return err
		}
		if stored != nil && str(stored, "liftedAt") == "" && blocksATransactionalMessage(str(stored, "reason")) {
			return nil
		}
	}
	instance, err := asInstance(ctx, "suppression")
	if err != nil {
		return err
	}
	id := organizationSuppressionID(accountID, digest)
	return s.write(instance, "recordOrganizationSuppression", id, accountID, map[string]any{
		"suppressionId": id, "accountId": accountRef(accountID), "emailDigest": digest,
		"reason": reason, "domain": domain, "note": note,
	})
}

// organizationSuppression is an organization's stored opt-out of one address,
// lifted or not, or nil when there is none.
func (s *Store) organizationSuppression(ctx context.Context, accountID, digest string) (map[string]any, error) {
	if accountID == "" || digest == "" {
		return nil, errors.New("campaigns: an organization suppression read needs the organization and the address digest")
	}
	instance, err := asInstance(ctx, "suppression")
	if err != nil {
		return nil, err
	}
	rows, err := s.serverRows(instance, "suppressionForOrganization", map[string]any{
		"suppressionId": organizationSuppressionID(accountID, digest), "accountId": bare(accountID),
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[len(rows)-1], nil
}
