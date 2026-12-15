package domains

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Call runs one named operation of the app and returns its rows. op is
// "query <name>" or "mutation <name>". The caller decides who is asking through
// ctx; the Store adds nothing to it.
type Call func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error)

// Binding is the part of one customDomain row the sweep works with. Ids are as
// the rows carry them, bare or in full.
type Binding struct {
	ID         string
	SiteID     string
	Hostname   string
	Token      string
	Status     string
	VerifiedAt string

	// What the row says a pass saw, and when a pass last recorded it: a pass
	// that sees the same again need not write it.
	FailureReason string
	FailureDetail string
	LastCheckedAt string
}

// The status vocabulary, closed by the concept's own enum.
const (
	StatusPendingDNS = "pending_dns"
	StatusVerifying  = "verifying"
	StatusIssuing    = "issuing"
	StatusLive       = "live"
	StatusRemoving   = "removing"
	StatusRemoved    = "removed"
)

// NonTerminal reports whether a status is one the sweep still has work for.
// live and removed are settled, so an instance with many bound domains and
// nothing in flight does no DNS lookups at all.
func NonTerminal(status string) bool {
	switch status {
	case StatusPendingDNS, StatusVerifying, StatusIssuing, StatusRemoving:
		return true
	default:
		return false
	}
}

// Store reads and writes custom-domain bindings through the app's named
// queries and mutations.
type Store struct{ call Call }

// NewStore wraps call.
func NewStore(call Call) *Store { return &Store{call: call} }

// ToReconcile returns every binding the sweep still has work for. It reads the
// unpaginated customDomainsToReconcile: a sweep that read one page would
// silently never reach the bindings past it.
func (s *Store) ToReconcile(ctx context.Context) ([]Binding, error) {
	rows, err := s.do(ctx, "query customDomainsToReconcile", map[string]any{})
	if err != nil {
		return nil, err
	}
	out := make([]Binding, 0, len(rows))
	for _, r := range rows {
		if b := bindingFromRow(r); NonTerminal(b.Status) {
			out = append(out, b)
		}
	}
	return out, nil
}

// Create writes a new binding, pending its DNS records. The caller mints the
// token.
func (s *Store) Create(ctx context.Context, domainID, siteID, hostname, token string) error {
	return s.write(ctx, "createCustomDomain", map[string]any{
		"domainId": domainID,
		"siteId":   siteID,
		"hostname": hostname,
		"token":    token,
	})
}

// RecordCheck records a failed verification pass: the binding is verifying.
func (s *Store) RecordCheck(ctx context.Context, domainID, reason, detail string, at time.Time) error {
	return s.write(ctx, "recordCustomDomainCheck", map[string]any{
		"domainId":      domainID,
		"failureReason": reason,
		"failureDetail": detail,
		"lastCheckedAt": stamp(at),
	})
}

// MarkVerified promotes a binding to issuing.
func (s *Store) MarkVerified(ctx context.Context, domainID string, at time.Time) error {
	return s.write(ctx, "markCustomDomainVerified", map[string]any{
		"domainId":      domainID,
		"verifiedAt":    stamp(at),
		"lastCheckedAt": stamp(at),
	})
}

// RecordIssuanceFailure keeps a binding issuing and records why.
func (s *Store) RecordIssuanceFailure(ctx context.Context, domainID, reason, detail string, at time.Time) error {
	return s.write(ctx, "recordCustomDomainIssuanceFailure", map[string]any{
		"domainId":      domainID,
		"failureReason": reason,
		"failureDetail": detail,
		"lastCheckedAt": stamp(at),
	})
}

// RecordIssuingProgress records a pass where the objects are applied and the
// certificate is not Ready yet. It writes no failure reason, and that is why it
// is not RecordIssuanceFailure: waiting for ACME is not something a person
// should go and fix.
func (s *Store) RecordIssuingProgress(ctx context.Context, domainID, note string, at time.Time) error {
	return s.write(ctx, "recordCustomDomainIssuingProgress", map[string]any{
		"domainId":      domainID,
		"note":          note,
		"lastCheckedAt": stamp(at),
	})
}

// MarkLive closes the walk at live.
func (s *Store) MarkLive(ctx context.Context, domainID string, at time.Time) error {
	return s.write(ctx, "markCustomDomainLive", map[string]any{
		"domainId":      domainID,
		"issuedAt":      stamp(at),
		"lastCheckedAt": stamp(at),
	})
}

// RecordRemovalFailure records an unbind that did not go through. The binding
// stays removing; RecordIssuanceFailure would walk it back onto the certificate
// step and have the next pass bind it.
func (s *Store) RecordRemovalFailure(ctx context.Context, domainID, reason, detail string, at time.Time) error {
	return s.write(ctx, "recordCustomDomainRemovalFailure", map[string]any{
		"domainId":      domainID,
		"failureReason": reason,
		"failureDetail": detail,
		"lastCheckedAt": stamp(at),
	})
}

// MarkRemoved closes the walk at removed. The row stays.
func (s *Store) MarkRemoved(ctx context.Context, domainID string, at time.Time) error {
	return s.write(ctx, "markCustomDomainRemoved", map[string]any{
		"domainId":      domainID,
		"removedAt":     stamp(at),
		"lastCheckedAt": stamp(at),
	})
}

func (s *Store) write(ctx context.Context, mutation string, args map[string]any) error {
	_, err := s.do(ctx, "mutation "+mutation, args)
	return err
}

func (s *Store) do(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
	if s == nil || s.call == nil {
		return nil, fmt.Errorf("domains: %s: no call wired", op)
	}
	rows, err := s.call(ctx, op, args)
	if err != nil {
		return nil, fmt.Errorf("domains: %s: %w", op, err)
	}
	return rows, nil
}

// stamp renders a time the way every datetime arg is rendered: RFC 3339 in UTC.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func bindingFromRow(r map[string]any) Binding {
	return Binding{
		ID:         rowText(r, "id"),
		SiteID:     rowText(r, "siteId"),
		Hostname:   rowText(r, "hostname"),
		Token:      rowText(r, "token"),
		Status:     rowText(r, "status"),
		VerifiedAt: rowText(r, "verifiedAt"),

		FailureReason: rowText(r, "failureReason"),
		FailureDetail: rowText(r, "failureDetail"),
		LastCheckedAt: rowText(r, "lastCheckedAt"),
	}
}

// rowText reads a field as text. A datetime may come back as a time rather
// than a string, and verifiedAt is what tells a removal whether anything was
// ever applied: reading it as empty would close a binding whose objects may
// still be in the cluster.
func rowText(r map[string]any, key string) string {
	switch v := r[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case time.Time:
		if v.IsZero() {
			return ""
		}
		return stamp(v)
	default:
		return ""
	}
}
