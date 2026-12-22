package wholesale

// notices.go -- the schedule's pass that tells a store's team of each new
// application, by one email. An application's notice has a row of its own,
// written after every hand-over, and the email app's receipt under the same
// application decides whether an email may go again. So a pass that stops, two
// passes at once or a lost answer never tell a team twice, and an application
// that waited while nobody could be told is told of later.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
	"github.com/MemQL/OS/wholesale/decisions"
)

const (
	noticeConcept = "v1:wholesale:applicationNotice"
	// noticesActor is the system actor of the pass. It sees and writes for
	// every store, whoever owns the store's organization by now.
	noticesActor = "system:wholesale:notices"
	// noticePassLimit is how long one pass may run. A scheduled run has no
	// deadline of its own, and while one runs the schedule starts no other on
	// the node. A pass that outruns it stops before its next email.
	noticePassLimit = 5 * time.Minute
	// noticeWriteLimit is how long the write of one notice may take. It goes on
	// when the pass has ended: an email that is out is recorded.
	noticeWriteLimit = 10 * time.Second
	// noticePage is how many rows one read by ids asks for.
	noticePage = 50
	// noticesPerPass is how many emails one store's team gets in one pass. A
	// crowd of applications does not use up what the instance may send, nor
	// flood a mailbox before somebody clears the address.
	noticesPerPass = 10

	// NoticeNotSentLine is the line for a person: a team was not told of an
	// application, and no later pass changes that by itself.
	NoticeNotSentLine = "wholesale: a store's team was not told of an application"
	// NoticesWaitLine is the line of a store whose notices could not all be read
	// or written. The next pass takes them up again.
	NoticesWaitLine = "wholesale: a store's notices wait for the next pass"
)

// What a notice is, by its row.
const (
	noticeHeld    = "held"    // no email went; tried again
	noticeUnknown = "unknown" // the email may have gone; asked about, never sent again
	noticeSent    = "sent"    // Azure took the email; its delivery report is awaited

	// Where a notice ends.
	noticeDelivered   = "delivered"
	noticeUndelivered = "undelivered" // Azure's report says it did not arrive
	noticeUnreported  = "unreported"  // no report came
	noticeUnconfirmed = "unconfirmed" // nobody can tell whether it went
	noticeNotNeeded   = "notNeeded"   // the application was decided first
)

// Why a notice is held.
const (
	heldConnection  = "connection"  // the instance has no email connection
	heldSender      = "sender"      // the sender is gone, turned off or another organization's
	heldRefused     = "refused"     // Azure refuses the email
	heldBusy        = "busy"        // Azure asked for a wait
	heldUnavailable = "unavailable" // Azure could not be reached, or did not process the email
)

const (
	// The first and the longest wait between two looks at a notice.
	noticeFirstLook   = 2 * time.Minute
	noticeLongestLook = time.Hour
	// noticeDoubtLimit is how long a notice stays unknown: an hour more than the
	// email app asks Azure about an email in doubt.
	noticeDoubtLimit = 25 * time.Hour
	// noticeReportLimit is how long a delivery report is awaited.
	noticeReportLimit = 48 * time.Hour
)

// mailer is what the pass asks of the instance's email app.
type mailer interface {
	Send(ctx context.Context, msg email.Message, as email.SendAs) error
	DeliveryOutcome(ctx context.Context, msg email.Message, as email.SendAs) (email.Outcome, error)
	AcceptedAt(ctx context.Context, msg email.Message, as email.SendAs) (time.Time, error)
	DeliveryStatus(ctx context.Context, msg email.Message, as email.SendAs) (string, time.Time, error)
}

// notice is one application's notice as its row holds it.
type notice struct {
	application, owner, account, site, store string // ids as the row holds them
	applied                                  time.Time
	status, reason                           string
	since                                    time.Time // since when it has this status
	sent                                     time.Time // when Azure last took the email
	next                                     time.Time // when a pass looks at it again
	version                                  time.Time // the row's; zero when it has none
}

func noticeOf(row map[string]any) notice {
	return notice{application: trimmed(row["applicationId"]), owner: trimmed(row["ownerUserId"]), account: trimmed(row["accountId"]),
		site: trimmed(row["siteId"]), store: trimmed(row["storeId"]), applied: rowTime(row["appliedAt"]), status: trimmed(row["status"]),
		reason: trimmed(row["reason"]), since: rowTime(row["statusAt"]), sent: rowTime(row["sentAt"]), next: rowTime(row["nextLookAt"]),
		version: rowTime(row["createdAt"])}
}

// noticeID is the id of an application's notice, bare.
func noticeID(application string) string { return application + "-received" }

// is is the notice with another status and reason. Since when it stands so
// moves with the status alone: a notice held for another reason is still held.
func (n notice) is(status, reason string, at time.Time) notice {
	if n.status != status {
		n.since = at
	}
	n.status, n.reason = status, reason
	return n
}

// message names the notice's email to the email app, whose receipt is kept
// under it: one for each application, whatever address it goes to.
func (n notice) message() (email.Message, email.SendAs) {
	return email.Message{IntentID: "wholesale-notice:received:" + n.application}, email.SendAs{AccountID: bareID(n.account)}
}

// lookAfter is how long after now a notice is looked at again, when something
// has lasted since then: as long as it has lasted, so the waits double.
func lookAfter(since, now time.Time) time.Duration {
	return min(max(now.Sub(since), noticeFirstLook), noticeLongestLook)
}

// needsAPerson reports whether what the notice is stays so until somebody
// acts, or for good, with the team not told as far as anybody knows.
func (n notice) needsAPerson() bool {
	switch n.status {
	case noticeUndelivered, noticeUnconfirmed:
		return true
	case noticeHeld:
		return n.reason == heldConnection || n.reason == heldSender || n.reason == heldRefused
	}
	return false
}

// notifyTeam runs one pass over the stores, for the schedule alone: a call that
// is not internal and synthetic is refused before anything is read. It first
// settles what became of the emails that went out, for every store, and then
// tells the teams that are told of what they have not heard. It answers how
// many emails went, and how many times a store's rows could not be read or
// written; that never stops the pass for the other stores.
func (p *Provider) notifyTeam(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || ac == nil || !ac.Synthetic {
		return nil, fmt.Errorf("%w: telling a store's team of its applications requires the schedule", memql.ErrCapabilityNotHeld)
	}
	if p.mail == nil {
		return nil, errors.New("wholesale: the node has no email app to tell a store's team with")
	}
	pass, end := context.WithTimeout(ctx, noticePassLimit)
	defer end()
	pass, err := memql.ContextAsInstance(pass, noticesActor)
	if err != nil {
		return nil, err
	}
	stores, err := p.allRows(pass, "wholesaleStores", nil)
	if err != nil {
		return nil, err
	}
	sent, failed := 0, 0
	trouble := func(store map[string]any, times int, err error) {
		failed += times
		p.log().Warn(NoticesWaitLine, "component", "wholesale", "storeId", bareID(trimmed(store["storeId"])), "error", err)
	}
	for _, store := range stores {
		times, err := p.settleNotices(pass, store)
		if pass.Err() != nil {
			return nil, pass.Err()
		}
		if err != nil {
			trouble(store, times, err)
		}
	}
	for _, store := range stores {
		if teamOf(store).address == "" || bareID(trimmed(store["accountId"])) == "" {
			continue
		}
		told, more, err := p.tellTeam(pass, store)
		sent += told
		if pass.Err() != nil {
			return nil, pass.Err()
		}
		if err != nil {
			trouble(store, 1, err)
		}
		if !more {
			break
		}
	}
	return receipt("wholesale:notices:told", map[string]any{"sent": sent, "failed": failed})
}

// settleNotices records what became of a store's notices whose email went out,
// or may have, for those whose time has come. Nothing is sent. It answers how
// many could not be settled and the first error: each is looked at again by the
// next pass, and none holds up the others.
func (p *Provider) settleNotices(ctx context.Context, store map[string]any) (failed int, first error) {
	due, err := p.noticesDue(ctx, store, noticeUnknown, noticeSent)
	if err != nil {
		return 1, err
	}
	for _, was := range due {
		if err := ctx.Err(); err != nil {
			return failed, err
		}
		now, err := p.settled(ctx, was)
		if err == nil {
			err = p.record(ctx, was, now)
		}
		if err != nil {
			failed++
			first = cmp.Or(first, err)
		}
	}
	return failed, first
}

// settled is what a notice whose email went out, or may have, is by now: by
// its delivery report first, then by the email app's receipt.
func (p *Provider) settled(ctx context.Context, n notice) (notice, error) {
	msg, as := n.message()
	report, reported, err := p.mail.DeliveryStatus(ctx, msg, as)
	if err != nil {
		return n, err
	}
	now := p.clock()
	if reported.IsZero() {
		reported = now
	}
	switch report {
	case "":
	case "delivered", "expanded": // expanded: handed on to the members of a list
		return n.is(noticeDelivered, "", reported), nil
	default:
		return n.is(noticeUndelivered, report, reported), nil
	}
	outcome, err := p.mail.DeliveryOutcome(ctx, msg, as)
	if err != nil {
		return n, err
	}
	switch {
	case outcome == email.OutcomeNotAccepted:
		// Nothing went, so it goes again: soon for a new application, and once an
		// hour in the end for one Azure never can process.
		n = n.is(noticeHeld, heldUnavailable, now)
		n.next = now.Add(lookAfter(n.applied, now))
		return n, nil
	case outcome == email.OutcomeAccepted && n.status == noticeUnknown:
		return p.taken(ctx, n), nil
	case n.status == noticeUnknown && now.Sub(n.since) >= noticeDoubtLimit:
		return n.is(noticeUnconfirmed, "", now), nil
	case n.status == noticeSent && now.Sub(n.since) >= noticeReportLimit:
		return n.is(noticeUnreported, "", now), nil
	}
	n.next = now.Add(lookAfter(n.since, now))
	return n, nil
}

// taken is a notice whose email Azure took, since when its receipt says so.
func (p *Provider) taken(ctx context.Context, n notice) notice {
	msg, as := n.message()
	now := p.clock()
	at, err := p.mail.AcceptedAt(ctx, msg, as)
	if err != nil || at.IsZero() {
		at = now
	}
	n = n.is(noticeSent, "", at)
	n.sent, n.next = at, now.Add(lookAfter(at, now))
	return n
}

// tellTeam sends a store's team the notices it has not had: those held back
// whose time has come, then those of the applications with none, the oldest
// first, noticesPerPass at most. It answers how many went, and whether the pass
// goes on to the next store: not when what stopped a notice stops every other,
// as Azure out of reach does.
//
// Every application it comes to has its row before the next is looked at, and a
// read or a write that fails ends the store's turn. So no application is ever
// without a notice while a newer one has one, which unannounced rests on.
func (p *Provider) tellTeam(ctx context.Context, store map[string]any) (sent int, more bool, err error) {
	waiting, err := p.noticesDue(ctx, store, noticeHeld)
	if err != nil {
		return 0, true, err
	}
	without, err := p.unannounced(ctx, store)
	if err != nil {
		return 0, true, err
	}
	waiting = append(waiting, without...)
	if len(waiting) == 0 {
		return 0, true, nil
	}
	team := teamOf(store)
	as, active, err := p.noticeSender(ctx, trimmed(store["accountId"]), team.senderID)
	if err != nil {
		return 0, true, err
	}
	for page := range slices.Chunk(waiting, noticePage) {
		apps, err := p.undecided(ctx, page)
		if err != nil {
			return sent, true, err
		}
		for _, was := range page {
			if err := ctx.Err(); err != nil {
				return sent, false, err
			}
			now := was
			switch app := apps[was.application]; {
			case app == nil:
				now = was.is(noticeNotNeeded, "", p.clock())
			case !active:
				now = p.heldBack(was, heldSender, 0)
			default:
				now = p.handOver(ctx, was, app, team.address, as)
			}
			if err := p.record(ctx, was, now); err != nil {
				return sent, true, err
			}
			switch {
			case now.status == noticeNotNeeded:
			case now.status == noticeSent:
				if sent++; sent == noticesPerPass {
					return sent, true, nil
				}
			default:
				// The store's own sender or address stops its other notices too, and
				// anything else stops everybody's.
				return sent, now.reason == heldSender || now.reason == heldRefused, nil
			}
		}
	}
	return sent, true, nil
}

// handOver hands an application's notice to the email app and answers what it
// is then. One that may have gone all the same is not handed over again while
// nobody knows (settled).
func (p *Provider) handOver(ctx context.Context, n notice, app map[string]any, to string, as email.SendAs) notice {
	msg, _ := n.message()
	msg.To = to
	msg.Subject, msg.TextBody = receivedNotice(app)
	// The settings may name another address by now than when it was held. And
	// however long Azure is out of reach, a held notice is tried again.
	msg.Revised, msg.RetriesUnreached = n.status == noticeHeld, true
	err := p.mail.Send(ctx, msg, as)
	if err == nil {
		return p.taken(ctx, n)
	}
	wait, busy := email.IsThrottled(err)
	switch {
	case errors.Is(err, email.ErrNotConfigured):
		return p.heldBack(n, heldConnection, 0)
	case busy:
		return p.heldBack(n, heldBusy, wait)
	case email.IsNotAccepted(err) && email.IsPermanent(err):
		return p.heldBack(n, heldRefused, 0)
	case email.IsNotAccepted(err):
		return p.heldBack(n, heldUnavailable, 0)
	}
	now := p.clock()
	n = n.is(noticeUnknown, "", now)
	n.next = now.Add(lookAfter(n.since, now))
	return n
}

// heldBack is a notice no email went for, tried again after the wait Azure
// asked for, or after a wait that doubles when it named none.
func (p *Provider) heldBack(n notice, reason string, wait time.Duration) notice {
	now := p.clock()
	n = n.is(noticeHeld, reason, now)
	if wait <= 0 {
		wait = lookAfter(n.since, now)
	}
	n.next = now.Add(wait)
	return n
}

// noticesDue are a store's notices with one of these statuses whose time to be
// looked at has come, the longest due first, one page of them.
func (p *Provider) noticesDue(ctx context.Context, store map[string]any, statuses ...string) ([]notice, error) {
	rows, _, err := p.rows(memql.ContextWithCursor(ctx, ""), "applicationNoticesDue", map[string]any{
		"storeId": bareID(trimmed(store["storeId"])), "statuses": statuses, "dueBefore": stamp(p.clock())})
	if err != nil {
		return nil, err
	}
	due := make([]notice, 0, len(rows))
	for _, row := range rows {
		due = append(due, noticeOf(row))
	}
	return due, nil
}

// unannounced are the notices to be made of a store's applications that have
// none, the oldest first. The applications are read from the newest up to the
// first page on which every one has a notice: nothing older is without
// (tellTeam).
func (p *Provider) unannounced(ctx context.Context, store map[string]any) ([]notice, error) {
	storeID := bareID(trimmed(store["storeId"]))
	var without []notice
	err := p.pages(ctx, "applicationsToAnnounce", map[string]any{"storeId": storeID}, func(apps []map[string]any) (bool, error) {
		ids := make([]string, 0, len(apps))
		for _, app := range apps {
			ids = append(ids, noticeConcept+":"+noticeID(bareID(trimmed(app["id"]))))
		}
		rows, err := p.allRows(ctx, "applicationNoticesByIds", map[string]any{"noticeIds": ids})
		if err != nil {
			return false, err
		}
		has := map[string]bool{}
		for _, row := range rows {
			has[trimmed(row["applicationId"])] = true
		}
		before := len(without)
		for _, app := range apps {
			if id := bareID(trimmed(app["id"])); !has[id] {
				without = append(without, notice{application: id, owner: trimmed(app["ownerUserId"]), account: accountRef(trimmed(store["accountId"])),
					site: bareID(trimmed(app["siteId"])), store: storeID, applied: rowTime(app["submittedAt"])})
			}
		}
		return len(without) > before, nil
	})
	slices.Reverse(without)
	return without, err
}

// undecided are the applications of a page of notices that are still there and
// that the store's people have not decided on, by bare id.
func (p *Provider) undecided(ctx context.Context, page []notice) (map[string]map[string]any, error) {
	var ids, first []string
	for _, n := range page {
		ids = append(ids, applicationConcept+":"+n.application)
		first = append(first, decisions.Concept+":"+decisions.Key(n.application, 0))
	}
	rows, err := p.allRows(ctx, "applicationsToAnnounceByIds", map[string]any{"applicationIds": ids})
	if err != nil {
		return nil, err
	}
	decided, err := p.allRows(ctx, "applicationDecisionsByIds", map[string]any{"decisionIds": first})
	if err != nil {
		return nil, err
	}
	apps := map[string]map[string]any{}
	for _, row := range rows {
		apps[bareID(trimmed(row["id"]))] = row
	}
	for _, row := range decided {
		delete(apps, trimmed(row["applicationId"]))
	}
	return apps, nil
}

// record writes what a notice is now, over the row it was read from or where
// there was none, on time of its own: a pass that has ended still records the
// email that is out. A row another pass has written since is left to it. A
// notice that comes to need a person leaves one line, which names nobody.
func (p *Provider) record(ctx context.Context, was, now notice) error {
	kept, end := context.WithTimeout(context.WithoutCancel(ctx), noticeWriteLimit)
	defer end()
	id := noticeID(now.application)
	row := map[string]any{
		"noticeId": id, "ownerUserId": now.owner, "accountId": now.account, "siteId": now.site, "storeId": now.store,
		"applicationId": now.application, "appliedAt": stamp(now.applied), "status": now.status, "reason": now.reason, "statusAt": stamp(now.since),
	}
	if !now.sent.IsZero() {
		row["sentAt"] = stamp(now.sent)
	}
	if !now.next.IsZero() {
		row["nextLookAt"] = stamp(now.next)
	}
	err := p.write(memql.ContextWithRowVersionFence(kept, noticeConcept, id, was.version), "recordApplicationNotice", noticeConcept, id, row)
	if memql.IsRowVersionChanged(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if now.needsAPerson() && (now.status != was.status || now.reason != was.reason) {
		p.log().Warn(NoticeNotSentLine, "component", "wholesale", "storeId", now.store, "applicationId", now.application,
			"status", now.status, "reason", now.reason)
	}
	return nil
}
