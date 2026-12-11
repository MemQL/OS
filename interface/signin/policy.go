// Package signin applies an application's concurrent sign-in policy at the
// trusted issuer. The issuer authenticates the caller before using this package.
package signin

import (
	"context"
	"errors"
)

// Policy is shared server configuration for one application in one instance.
// MaxSessions limits active sign-ins per account. Zero means unlimited.
type Policy struct {
	Application string
	MaxSessions int
}

// Subject identifies the application and the signed-in user's account within
// this instance. Use a tenant-qualified user ID when IDs are tenant-local.
type Subject struct {
	Application string
	Account     string
}

// ErrLimitReached declines a new sign-in. Existing sessions keep their slots.
var ErrLimitReached = errors.New("sign-in limit reached")

// ErrInactive means the verified session has no current standing for the subject.
var ErrInactive = errors.New("session is inactive")

// Authority accesses one instance's authoritative session records.
type Authority interface {
	// WithIssuance serializes new sign-ins for the subject across issuers,
	// including when the account has no previous rows. It runs issue within
	// that transaction, rolls back if issue fails and returns the ID only
	// after commit. On a repeated authentication exchange the issuer may
	// reject replay or recover its own previously committed, still-active ID.
	WithIssuance(ctx context.Context, subject Subject, issue func(Transaction) (string, error)) (string, error)

	// IsActive checks the exact session for the subject, including expiry
	// and revocation, using the same standing rules as CountActive.
	IsActive(ctx context.Context, subject Subject, sessionID string) (bool, error)
}

// Transaction is scoped to a single authenticated sign-in attempt and subject.
type Transaction interface {
	CountActive() (int, error)
	// Create stages a fresh session and returns its stable issuer-assigned ID.
	// The issuer releases credentials only after Issue returns successfully.
	Create() (string, error)
}

func (p Policy) validate(authority Authority, account string) error {
	if p.Application == "" || p.MaxSessions < 0 {
		return errors.New("invalid sign-in policy")
	}
	if authority == nil || account == "" {
		return errors.New("missing sign-in authority or account")
	}
	return nil
}

// Issue admits a new sign-in after authentication. The limit check and row
// creation share one transaction. At capacity it declines only the new attempt.
func (p Policy) Issue(ctx context.Context, authority Authority, account string) (string, error) {
	if err := p.validate(authority, account); err != nil {
		return "", err
	}
	subject := Subject{Application: p.Application, Account: account}
	id, err := authority.WithIssuance(ctx, subject, p.create)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("issuer returned no committed session ID")
	}
	return id, nil
}

func (p Policy) create(tx Transaction) (string, error) {
	if p.MaxSessions > 0 {
		active, err := tx.CountActive()
		if err != nil {
			return "", err
		}
		if active < 0 {
			return "", errors.New("invalid active session count")
		}
		if active >= p.MaxSessions {
			return "", ErrLimitReached
		}
	}
	id, err := tx.Create()
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("issuer created an empty session ID")
	}
	return id, nil
}

// Resume checks a session ID obtained from verified credentials. Opening a
// tab, reconnecting or refreshing credentials reuses that same sign-in.
// A refresh that extends expiry must recheck standing as part of that update.
func (p Policy) Resume(ctx context.Context, authority Authority, account, sessionID string) error {
	if err := p.validate(authority, account); err != nil {
		return err
	}
	if sessionID == "" {
		return ErrInactive
	}
	subject := Subject{Application: p.Application, Account: account}
	active, err := authority.IsActive(ctx, subject, sessionID)
	if err != nil {
		return err
	}
	if !active {
		return ErrInactive
	}
	return nil
}
