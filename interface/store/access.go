package store

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// people is what the store asks the engine about a caller.
type people interface {
	OrganizationReadContext(ctx context.Context) (context.Context, *auth.ReadFailures)
	PersonAccounts(ctx context.Context, user string) ([]memql.PersonAccount, error)
	MayAccessAccountContent(ctx context.Context, account string) bool
	OrganizationCapable(ctx context.Context, account, verb, resource string) bool
}

var (
	deniedMember  = fmt.Errorf("%w: no access to this account's screens", memql.ErrCapabilityNotHeld)
	deniedManager = fmt.Errorf("%w: only an owner or a developer of the account may change its screens", memql.ErrCapabilityNotHeld)
)

func invalid(expected string) error { return fmt.Errorf("%w: %s", memql.ErrInvalidArgument, expected) }

// caller is a member of an account, as the engine knows them now.
type caller struct {
	user     string // full id
	account  string // full id
	mayWrite bool   // an owner or a developer of the account
}

// member checks that the call is a person's own session, that the account is
// one of theirs and that they may use the interface there. The account is
// in full form. Their role is the one the engine gives for that account; the
// role a session claims decides nothing.
func member(ctx context.Context, p people, account string) (caller, error) {
	user, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return caller{}, deniedMember
	}
	accounts, err := p.PersonAccounts(ctx, user)
	if err != nil {
		return caller{}, err
	}
	bare, err := memql.BareAccountID(account)
	if err != nil {
		return caller{}, deniedMember
	}
	for _, a := range accounts {
		if a.AccountID != bare {
			continue
		}
		if !p.MayAccessAccountContent(ctx, account) || !p.OrganizationCapable(ctx, account, "read", "app:interface") {
			return caller{}, deniedMember
		}
		return caller{user: fullUser(user), account: account, mayWrite: a.Role == "owner" || a.Role == "developer"}, nil
	}
	return caller{}, deniedMember
}
