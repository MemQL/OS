package store

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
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
	mayWrite bool   // whether they may change the look that everybody has
}

// changesTheLook is Branding's permission, which the shared look of the screens goes by where
// places decide.
const changesTheLook = "branding/change"

// refusedChange refuses to change the shared look to whoever may not.
func refusedChange() error {
	if discovery.NeedsDataRight() {
		return deniedManager
	}
	return discovery.NotPermitted(changesTheLook)
}

// member checks that the call is a person's own session, that the account is
// one of theirs and that they may use the interface there. The account is
// in full form. Their role is the one the engine gives for that account; the
// role a session claims decides nothing. Where places decide, no role says who may change the
// shared look.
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
		// Instance operators retain their Interface workspace while the
		// organization is unassigned or its content belongs to someone else,
		// and a developer keeps theirs when they own the organization.
		operator := a.Primary && a.Role == "instance-owner"
		developer := a.Role == "developer" || a.ClusterRole == auth.RoleDeveloper
		if (!operator && !p.MayAccessAccountContent(ctx, account)) || !p.OrganizationCapable(ctx, account, "read", "app:interface") {
			return caller{}, deniedMember
		}
		mayWrite := discovery.ByPlace(func() bool { return operator || developer || a.Role == "owner" }, func() bool {
			return discovery.Permitted(ctx, p, account, changesTheLook)
		})
		return caller{user: fullUser(user), account: account, mayWrite: mayWrite}, nil
	}
	return caller{}, deniedMember
}

// enter is the way into every operation of a person: fresh reads, a holder
// that hears each read the engine answered only in part, and the membership
// check. A read cut short is returned as it is, never as a refusal. An
// operation that writes or lists checks the holder again before it writes and
// before it answers. The read of a view does not: it builds the view without
// the holder, and what it cannot read falls back, as a visitor's view does.
func (s *service) enter(ctx context.Context, account string) (context.Context, *auth.ReadFailures, caller, error) {
	ctx, failures := s.people.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	c, err := member(ctx, s.people, account)
	if unread := discovery.Unread(ctx, failures); unread != nil {
		return ctx, failures, caller{}, unread
	}
	return ctx, failures, c, err
}
