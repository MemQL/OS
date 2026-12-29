package campaigns

// unattended.go -- the app's own work for an organization, when nobody is signed
// in for it: a visitor signs up, an automation or a newsletter sends, somebody
// opens a link of an email. It runs as the app itself and in nobody's name, so
// it goes on whatever becomes of whoever set it up. As the app sees every row and
// may write each, the work is held here to the rows of the one organization it
// is for and to the writes its part is there for.

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/MemQL/Engine/component/auth"
)

// work is one piece of the app's own work: its part, the organization it is for,
// bare, and the owner on whose record the rows it makes stay.
type work struct{ part, account, owner string }

type workKey struct{}

// partWrites is what each part writes, and whether the write makes a row, which
// then stays on the record of the work's owner. The instance's own lists and
// states -- the opt-outs, an automation's progress, a delivery's outcome -- are
// written as the instance (asInstance) and are no part's.
var partWrites = map[string]map[string]bool{
	// A visitor's sign-up on a website.
	"signups": {
		"recordConsentGrant": true, "addRecipient": true, "recordNewsletterSignup": true, "restartRecipientMembership": false,
	},
	// What automations and newsletters send, and to whom.
	"journeys": {
		"enrollJourneyRecipient": true, "recordCampaignSingleSend": true, "recordCampaignDelivery": true,
	},
	// What a person decides on a page behind a link of an email.
	"links": {
		"recordConsentGrant": true, "recordConsentWithdraw": true,
		"setRecipientSubscription": false, "confirmRecipientSubscription": false, "restartRecipientMembership": false,
	},
	// An invitation to review an order: its receipt. The buyer is on no list, so
	// no delivery row is written (invitation.go).
	"invitations": {
		"recordCampaignSingleSend": true,
	},
	// A person who comes from another instance.
	"moves": {
		"moveRecipient": true, "recordNewsletterSignup": true, "recordConsentGrant": true, "recordConsentWithdraw": true,
		"enrollJourneyRecipient": true, "moveJourneyEnrollment": true,
		"confirmRecipientSubscription": false, "setRecipientSubscription": false,
	},
}

// forOrganization is ctx as the app's own work of part, for the organization
// account, under the actor system:campaigns:<part>. What it reads is that
// organization's alone (shown), it writes what its part writes and nothing else
// (ofWork), and a row it makes stays on the record of owner. Work that names no
// organization is shown nothing and writes nothing.
//
// owner is on the record and has no part in what the work may do: they may have
// left. They are named exactly as the row or the token that names them does, never
// re-spelled, so that every row of one piece of work spells them alike.
//
// It takes its caller's word for the organization, so each caller has judged
// first that the work is that organization's. The callers, and where each reads
// the owner and the organization:
//
//   - a visitor's sign-up (handleSubscribe): the site the post came through, as
//     the sites node found it. The binding, the site's row and the organization
//     are held to it (subscribeBinding);
//   - a pass of the drain that enrolls an automation's new people (enrollJourney)
//     and the start of a newsletter (enrollNewsletter): the automation's row, read
//     again under its key. Whoever starts a newsletter was judged as one who may
//     send and manage email there;
//   - a step of a run (advanceEnrollment): the run and its automation, read again
//     under the run's keys, whose owner and organization are the same;
//   - the retry of a failed run (retryReceipt): the run, read again under its
//     keys, and its automation. Whoever asked was judged by their own read of the
//     automation;
//   - the pages behind an email's links (unsubscribeMailbox, serveLink): the
//     link's token, which was opened first and names the site's organization; and
//     the nudge of a run that waits for a confirmation (nudgeEnrollment): the run
//     and its automation, read again under the run's keys;
//   - the move of a person from another instance (personMove.write): the
//     newsletter's binding, each automation and each row that it changes, read
//     again under the move's keys. The caller was judged as one who may move
//     people (mayMovePeople) and set email up there;
//   - an invitation to review an order (invitation.go): the store's review
//     policy, which names the organization, and as owner whoever turned the
//     invitations on. deployables reads it again, and judges that person's
//     membership and rights over reviews, before each pass and each email.
//
// A new caller is named here.
func forOrganization(ctx context.Context, part, owner, account string) context.Context {
	ctx = auth.ContextWithSystemActor(ctx, "campaigns:"+part)
	ctx = auth.ContextWithCallAccount(ctx, bare(account))
	return context.WithValue(ctx, workKey{}, work{part: part, account: bare(account), owner: owner})
}

// workOf is the app's own work that ctx is for, if it is for one.
func workOf(ctx context.Context) (work, bool) {
	w, own := ctx.Value(workKey{}).(work)
	return w, own
}

// recordedOwner is on whose record the rows of the call stay: the owner that the
// app's own work names, and else whoever calls.
func recordedOwner(ctx context.Context) string {
	if w, own := workOf(ctx); own {
		return w.owner
	}
	return callerUserID(ctx)
}

// shown is what the app's own work is shown of the rows it read: those of the
// organization it is for. Any other call is shown them all: the engine judged
// each for whoever calls.
func shown(ctx context.Context, rows []map[string]any) []map[string]any {
	w, own := workOf(ctx)
	if !own {
		return rows
	}
	return slices.DeleteFunc(rows, func(row map[string]any) bool {
		return w.account == "" || bare(str(row, "accountId")) != w.account
	})
}

// ofWork holds a write of the app's own work to its organization and its part,
// and puts a row that it makes on the record of the work's owner. The write of any
// other call passes as it is: the guard judges it for whoever calls.
func ofWork(ctx context.Context, mutation, account string, args map[string]any) (map[string]any, error) {
	w, own := workOf(ctx)
	if !own {
		return args, nil
	}
	makes, listed := partWrites[w.part][mutation]
	if !listed || w.account == "" || !sameOrganization(w.account, account) {
		return nil, fmt.Errorf("campaigns: %s is not for the app's own %s to write there", mutation, w.part)
	}
	if makes && w.owner != "" {
		args = maps.Clone(args)
		args["ownerUserId"] = w.owner
	}
	return args, nil
}
