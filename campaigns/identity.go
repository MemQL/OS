package campaigns

import (
	"context"
	"fmt"
	"strings"

	"github.com/MemQL/OS/email"
)

// identity.go -- which mailbox an organization's email leaves from.
//
// # The sender is named, never inferred, and that is the whole rule
//
// A send names its sending identity, and that identity is the mailbox it
// leaves from. Nothing is ever used in its place: in particular there is no
// "the send has an organization, so use one of its identities". An inferred
// identity is one nobody chose, and the consequence of getting it wrong is one
// organization's list mailed from another's mailbox, which is not a bug
// anybody can find by looking at the send, because the send says nothing about
// it.
//
// # A missing or disabled identity is refused
//
// The tempting failure is to send from some other mailbox when the named
// identity does not resolve. It is the wrong answer for the same reason
// inference is: the owner asked for a specific mailbox, and mailing from a
// different one is worse than not mailing at all. A send naming a disabled
// identity is an authoring mistake somebody has to fix; the send stops and
// says so.
//
// # Who can fix it
//
// The two failures have different fixes and therefore different outcomes:
//
//	AUTHORING   no identity is named, the identity is missing, it is another
//	            organization's, or its status is disabled. Nothing about the
//	            instance changes that: the refusal is Terminal, and somebody
//	            names or turns on a sender.
//	ENVIRONMENT the read itself failed, an engine still coming up. The send is
//	            fine; it waits and retries with the reason where the owner sees
//	            it.
//
// Getting this backwards in either direction is expensive. Treating a missing
// row as environmental is a send that retries for ever and never says why in
// terms anybody can act on; treating a read error as authoring means one slow
// query ends a send.

// resolvedIdentity is the outcome of resolving one send's mailbox.
type resolvedIdentity struct {
	// SendAs is what the transport is handed: the organization, the mailbox
	// and the name shown.
	SendAs email.SendAs

	// ReplyTo is the identity's Reply-To, empty for none: replies then go to
	// the sending mailbox.
	ReplyTo string
}

// identityRefusal is a resolution failure classified by who can fix it.
type identityRefusal struct {
	Reason string
	// Terminal marks an authoring problem: retrying changes nothing, so the
	// send fails rather than waiting. See the file doc.
	Terminal bool
	// Held, set for an identity that is turned off or no longer exists, is the
	// sentence an automation shows while it holds its sends for an owner to fix
	// the sender.
	Held string
}

func (r identityRefusal) refused() bool { return r.Reason != "" }

// resolveSendIdentityFor resolves the mailbox one organization's email is sent
// as. ctx must carry the authority the send runs with: the identity is read as
// that caller, and one they cannot read is one that does not exist.
func (w *Worker) resolveSendIdentityFor(ctx context.Context, accountID, senderIdentityID string) (resolvedIdentity, identityRefusal) {
	if strings.TrimSpace(senderIdentityID) == "" {
		return resolvedIdentity{}, identityRefusal{Reason: "choose a sending identity belonging to this organization", Terminal: true}
	}
	identity, found, err := w.store.SenderIdentityByID(ctx, senderIdentityID)
	if err != nil {
		return resolvedIdentity{}, identityRefusal{
			Reason: fmt.Sprintf("could not read sending identity %q: %v; the campaign is fine and the send will retry", senderIdentityID, err),
		}
	}
	if !found {
		return resolvedIdentity{}, identityRefusal{
			Reason: fmt.Sprintf(
				"sending identity %q is not readable, so there is no mailbox to send as. "+
					"The send is refused rather than sent from another mailbox: it names a specific mailbox, "+
					"and mailing a list from a different one is worse than not mailing it. "+
					"Point the campaign at an identity that exists",
				senderIdentityID),
			Terminal: true,
			Held:     "The sender of this email no longer exists. Choose another sender to send it.",
		}
	}
	if !sameOrganization(accountID, identity.AccountID) {
		return resolvedIdentity{}, identityRefusal{Reason: "campaign and sending identity must belong to the same organization", Terminal: true}
	}
	if identity.Disabled() {
		return resolvedIdentity{}, identityRefusal{
			Reason: fmt.Sprintf(
				"sending identity %q (%s) is disabled. A disabled identity is a mailbox an owner retired, "+
					"so the send is refused rather than sent from another mailbox, which would mail an "+
					"organization's list from the wrong mailbox with nothing to say so. Re-enable it, or "+
					"point the campaign at another identity",
				identity.ID, redactAddress(identity.Address)),
			Terminal: true,
			Held:     fmt.Sprintf("The sender %s is turned off. Turn it on to send this email.", strings.TrimSpace(identity.Address)),
		}
	}
	return resolvedIdentity{
		SendAs: email.SendAs{
			AccountID: bare(accountID),
			Address:   strings.TrimSpace(identity.Address),
			FromName:  strings.TrimSpace(identity.FromName),
		},
		ReplyTo: strings.TrimSpace(identity.ReplyTo),
	}, identityRefusal{}
}

// redactAddress keeps a mailbox's domain and hides the rest, for a reason
// that is stored and logged.
func redactAddress(addr string) string {
	if at := strings.LastIndex(addr, "@"); at > 0 && at < len(addr)-1 {
		return "***@" + addr[at+1:]
	}
	return "***"
}
