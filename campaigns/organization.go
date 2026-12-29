package campaigns

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// organization.go -- the organization a change or a send is for: whether two
// rows are in the same one, whether the caller may use it at all, whether the
// caller may send in it and holds a part of the app there, and whether it is
// active, which its automations' sends wait for.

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

// errNoPart is requirePart's refusal: it names the part that is missing.
func errNoPart(part string) error {
	name := strings.TrimPrefix(part, appResource+"/")
	return named(forbidden("campaign "+name+" permission is required in this organization"), name)
}

// named is a refusal for a permission of the app, as it is ticked, where places decide, and old
// elsewhere. Without this app in the instance it says that instead. It is the same value each time.
func named(old forbidden, permission string) error {
	says := discovery.Refusal(old, "campaigns/"+permission)
	if errors.Is(says, memql.ErrNotLicensed) {
		return says
	}
	return forbidden(says.Error())
}

// alsoSends is the refusal of a change to what a running series uses, by somebody who may
// not send. Where places decide it names the permission, and refused stands elsewhere.
func alsoSends(refused forbidden) error {
	if discovery.NeedsDataRight() {
		return refused
	}
	if says, lacks := named(refused, "send").(forbidden); lacks {
		return says + ", since a series that is on uses it"
	}
	return memql.ErrNotLicensed
}

// errOrganizationClosed is requireOrganization's refusal.
var errOrganizationClosed = refusal("organization is not active or accessible")

// requireSendAuthority asks the caller's current permissions in the
// organization before anything is sent or saved in it. A send is an action
// even when it writes no row, so an organization's reader cannot mail simply
// because the inputs were readable.
//
// The app's own work is in nobody's name and holds nobody's permission. What it
// is there for was decided by whoever set it up, and what that person may do now
// changes nothing in it: it asks that its organization is active (requireActive).
//
// Where places decide, the part that is asked beside it says who may do what, and
// this asks what every part needs: the app's read. A call that asks no part of its
// own asks requireWork.
func (w *Worker) requireSendAuthority(ctx context.Context, account string) error {
	if _, own := workOf(ctx); own {
		return w.requireActive(ctx, account)
	}
	if !discovery.NeedsDataRight() {
		return w.requireRead(ctx, account)
	}
	if w.capable == nil || !w.capable(ctx, bare(account), auth.VerbUpdate, auth.ResourceData) {
		return errNoSendAuthority
	}
	return nil
}

// requireWork is requireSendAuthority for what a person does by a call that states
// no part: where places decide it asks the part here. The app's own work holds none.
func (w *Worker) requireWork(ctx context.Context, account, part string) error {
	if err := w.requireSendAuthority(ctx, account); err != nil {
		return err
	}
	if _, own := workOf(ctx); own || discovery.NeedsDataRight() {
		return nil
	}
	return w.requirePart(ctx, account, part)
}

// holdsDataRight says whether the caller may do one of these to the organization's
// data. Where places decide nobody is asked that: the part says who may.
func (w *Worker) holdsDataRight(ctx context.Context, account string, verbs ...string) bool {
	return !discovery.NeedsDataRight() || w.capable != nil && slices.ContainsFunc(verbs, func(verb string) bool {
		return w.capable(ctx, bare(account), verb, auth.ResourceData)
	})
}

// requirePart asks one part of the app of the caller in the organization:
// writePart, sendPart or setUpPart. The builtin asks it too, but the engine asks
// it of the caller's session role alone, whatever organization the call is for.
// The guard asks it again of a person's write of an owner-made row there, and of
// no write the instance makes: a change written as the instance (a retry's reset
// of a run) has this check alone.
func (w *Worker) requirePart(ctx context.Context, account, part string) error {
	if w.capable == nil || !w.capable(ctx, bare(account), auth.VerbExecute, part) {
		return errNoPart(part)
	}
	return nil
}

// seesPeople says whether whoever calls may be told whose addresses the
// organization mails. Where places decide that takes a permission of its own, and a
// call that cannot read it has no answer yet. Elsewhere the app's read tells it.
func (w *Worker) seesPeople(ctx context.Context, account string) (sees bool, err error) {
	if discovery.NeedsDataRight() {
		return true, nil
	}
	err = discovery.Reads(ctx, func(ctx context.Context) error {
		sees = discovery.Permitted(ctx, discovery.Asks(w.capable), bare(account), "campaigns/people")
		return nil
	})
	return sees, err
}

// requireRead asks the app's read of the caller in the organization.
func (w *Worker) requireRead(ctx context.Context, account string) error {
	if w.capable == nil || !w.capable(ctx, bare(account), auth.VerbRead, appResource) {
		return named(errNoRead, "see")
	}
	return nil
}

// errNoRead refuses a caller who may not read the app there.
var errNoRead = forbidden("campaign read permission is required in this organization")

// errNotNew is requireNew's refusal of an id. It says neither whose the record
// under it is nor that there is one.
var errNotNew = refusal("This cannot be saved under this id.")

// requireNew asks, before a record is made, that none is stored under its id.
// The caller must hold the app's read in the organization, and then the instance
// looks, with query by its argument key. A look that fails refuses with its
// failure. It is asked under the lock the record is then written under.
func (w *Worker) requireNew(ctx context.Context, account, query, key, id string) error {
	if err := w.requireRead(ctx, account); err != nil {
		return err
	}
	instance, err := asInstance(ctx, "records")
	if err != nil {
		return err
	}
	rows, err := w.store.rows(instance, query, map[string]any{key: bare(id)})
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return errNotNew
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

// requireJourneyOrganization asks a person's right to send in the
// organization of an automation, and then whether the organization is
// active. The app's own work is asked the second alone.
func (w *Worker) requireJourneyOrganization(ctx context.Context, account string) error {
	if _, own := workOf(ctx); !own {
		if err := w.requireSendAuthority(ctx, account); err != nil {
			return err
		}
	}
	return w.requireActive(ctx, account)
}

// requireActive asks whether the organization is active. That is the instance's to
// say, so it is read as the instance: of a person, only once their right in the
// organization was asked. A read that failed decides nothing about it (undecided).
func (w *Worker) requireActive(ctx context.Context, account string) error {
	instance, err := asInstance(ctx, "accounts")
	if err != nil {
		return err
	}
	rows, err := w.store.rows(instance, "clientAccountById", map[string]any{"accountId": accountRef(account)})
	if err != nil {
		return undecided(err)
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
