package campaigns

import (
	"context"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// organization.go -- the organization a change or a send is for: whether two
// rows are in the same one, whether the caller may use it at all, and whether
// the caller may send in it.

// sameOrganization reports whether two account ids name one organization.
// Authorization to read two organizations never authorizes mailing one with
// the other's resources.
func sameOrganization(accountID, resourceAccountID string) bool {
	return bare(accountID) == bare(resourceAccountID)
}

// refusal is a sentence that turns a call down on purpose, for what the call
// sent or for what it found, and never for a failure of the node. Its text is
// the sentence alone. The engine answers a builtin's error by its kind, never
// by its words: errors.Is matches a refusal to memql.ErrInvalidArgument, so the
// caller is told InvalidArgument and the node logs a refusal, not an error.
type refusal string

func (r refusal) Error() string { return string(r) }

// Is makes a refusal memql.ErrInvalidArgument to errors.Is.
func (refusal) Is(target error) bool { return target == memql.ErrInvalidArgument }

// forbidden is a refusal for a permission the caller does not hold: errors.Is
// matches it to memql.ErrCapabilityNotHeld, so the caller is told
// PermissionDenied.
type forbidden string

func (f forbidden) Error() string { return string(f) }

// Is makes a forbidden memql.ErrCapabilityNotHeld to errors.Is.
func (forbidden) Is(target error) bool { return target == memql.ErrCapabilityNotHeld }

// errNoSendAuthority is requireSendAuthority's refusal. One value, so a caller
// that answers a refusal by what it is reads it without reading its text.
var errNoSendAuthority = forbidden("campaign send requires write permission in this organization")

// errOrganizationClosed is requireOrganization's refusal.
var errOrganizationClosed = refusal("organization is not active or accessible")

// requireSendAuthority asks the caller's current permissions in the
// organization before anything is sent or saved in it. A send is an action
// even when it writes no row, so an organization's reader cannot mail simply
// because the inputs were readable.
func (w *Worker) requireSendAuthority(ctx context.Context, account string) error {
	if w.capable == nil || !w.capable(ctx, bare(account), auth.VerbUpdate, auth.ResourceData) {
		return errNoSendAuthority
	}
	return nil
}

// requireOrganization says whether the organization is one the caller may use
// at all: it is active, and the engine shows it to them (it answers nothing
// about one they are not in). It reads as the caller.
func (w *Worker) requireOrganization(ctx context.Context, accountID string) error {
	account := accountRef(accountID)
	if account == "" {
		return errOrganizationClosed
	}
	accounts, err := w.store.rows(ctx, "clientAccountById", map[string]any{"accountId": account})
	if err != nil {
		return err
	}
	if len(accounts) != 1 || str(accounts[0], "status") != "active" {
		return errOrganizationClosed
	}
	return nil
}
