package campaigns

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// organization.go -- the organization a change or a send is for: whether two
// rows are in the same one, whether the caller may use it at all, whether the
// caller may send in it and manage its email, and whether its automations'
// sends are held there.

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

// errNoManagePart is requireManagePart's refusal.
var errNoManagePart = forbidden("campaign manage permission is required in this organization")

// errOrganizationClosed is requireOrganization's refusal.
var errOrganizationClosed = refusal("organization is not active or accessible")

// requireSendAuthority asks the caller's current permissions in the
// organization before anything is sent or saved in it. A send is an action
// even when it writes no row, so an organization's reader cannot mail simply
// because the inputs were readable.
//
// While what somebody may do cannot be read, they hold no permission, and a call of their
// own is told so by the engine. A step that sends in their name decides nothing then: it
// spends no attempt, and is made again (Store.query).
func (w *Worker) requireSendAuthority(ctx context.Context, account string) error {
	asked, unread := discovery.Borrowed(ctx)
	held := w.capable != nil && w.capable(asked, bare(account), auth.VerbUpdate, auth.ResourceData)
	switch missing := unread(); {
	case held:
		return nil
	case missing != nil:
		return undecided(fmt.Errorf("campaigns: the right to send could not be read: %w", missing))
	}
	return errNoSendAuthority
}

// requireManagePart asks the caller's manage part in the organization. Every
// builtin of the app asks it too, but the engine asks it of the caller's
// session role alone, whatever organization the call is for. The guard asks it
// again of a person's write of an owner-made row there, and of no write the
// instance makes: a change written as the instance (a retry's reset of a run)
// has this check alone.
func (w *Worker) requireManagePart(ctx context.Context, account string) error {
	if w.capable == nil || !w.capable(ctx, bare(account), auth.VerbExecute, managePart) {
		return errNoManagePart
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

// sendHeld is a send refused because of configuration an operator can fix
// where it stands: the template is not published (a draft, or archived), the
// sender is turned off or no longer exists, or the organization is not
// active. Nothing about the person or the message is wrong, and nothing was
// attempted. An automation holds the step until the configuration is fixed,
// spending no attempt on it, and says why with reason: a sentence for the
// operator that names what to fix. Every other refusal is not held.
//
// To an owner's own call it is a refusal like any other: errors.Is matches it
// to memql.ErrInvalidArgument, so the caller is told InvalidArgument and the
// node logs a refusal. Code that holds a step asks errors.As first.
type sendHeld struct{ reason string }

func (h sendHeld) Error() string { return h.reason }

// Is makes a held send memql.ErrInvalidArgument to errors.Is.
func (sendHeld) Is(target error) bool { return target == memql.ErrInvalidArgument }

// requireJourneyOrganization asks the caller's right to send in the
// organization of an automation, and then whether the organization is
// active.
func (w *Worker) requireJourneyOrganization(ctx context.Context, account string) error {
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return err
	}
	// Organization status is operational state. Read it as the instance only
	// AFTER resolving the real owner's current scoped write authority.
	instance, err := asInstance(ctx, "accounts")
	if err != nil {
		return err
	}
	rows, err := w.store.rows(instance, "clientAccountById", map[string]any{"accountId": accountRef(account)})
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return errOrganizationClosed
	}
	// An organization that is filed away comes back by an operator's decision; its
	// automations hold their sends until then (sendHeld).
	if str(rows[0], "status") != "active" {
		return sendHeld{reason: "The organization is not active. Make it active again to send this email."}
	}
	return nil
}
