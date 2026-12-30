package wholesale

// notices.go -- the schedule's pass that tells a store's team of each new
// application, by one email. An application's notice has a row of its own,
// written after every hand-over, and the email app's receipt under the same
// application decides whether an email may go again. So a pass that stops, two
// passes at once or a lost answer never tell a team twice, and an application
// that waited while nobody could be told is told of later.
//
// What Azure lets the instance send is everybody's: the newsletters', the
// sign-in letters' and every store's. So the pass sends one email at most, the
// stores take turns, and a crowd of applications at one of them waits longer
// without anybody else going short.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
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
	// noticePace is how often the schedule runs the pass (automations.memql),
	// and so how often a notice goes out at most: thirty an hour, of the hundred
	// Azure lets an instance send unless it was asked for more.
	noticePace = 2 * time.Minute
	// noticePassLimit is how long one pass may run. A scheduled run has no
	// deadline of its own, and while one runs the schedule starts no other on
	// the node. A pass that outruns it hands no email over any more.
	noticePassLimit = 5 * time.Minute
	// noticeWriteLimit is how long the write of one notice may take. It goes on
	// when the pass has ended: an email that is out is recorded.
	noticeWriteLimit = 10 * time.Second
	// noticePage is how many notices are looked at together. A store's newest as
	// many say where the applications that have none begin (unannounced).
	noticePage = 50

	// NoticeNotSentLine is the line for a person: a team was not told of an
	// application, and no later pass changes that by itself, or none has in a day.
	NoticeNotSentLine = "wholesale: a store's team was not told of an application"
	// NoticesWaitLine is the line of notices that could not be read or written.
	// The next pass takes them up again.
	NoticesWaitLine = "wholesale: notices to a store's team wait for the next pass"
)

// What a notice is, by its row.
const (
	noticeHeld    = "held"    // no email went; tried again
	noticeUnknown = "unknown" // the email may have gone; asked about, never sent again
	noticeSent    = "sent"    // Azure took the email; its delivery report is awaited

	// Where a notice ends.
	noticeDelivered   = "delivered"
	noticeUndelivered = "undelivered" // it did not arrive, by Azure's report or because Azure could not process it
	noticeUnreported  = "unreported"  // no report came
	noticeUnconfirmed = "unconfirmed" // nobody can tell whether it went
	noticeNotNeeded   = "notNeeded"   // the application was decided first
	noticeSuppressed  = "suppressed"  // nothing goes to the address (an applicant's email alone)
)

// Why a notice is held.
const (
	heldConnection  = "connection"  // the instance has no email connection
	heldSender      = "sender"      // the sender is gone, turned off or another organization's
	heldRefused     = "refused"     // Azure refuses the email
	heldBusy        = "busy"        // Azure asked for a wait
	heldUnavailable = "unavailable" // Azure could not be reached, or did not take the email
	// heldUnprocessed: Azure took the email and could not process it. It is the
	// reason of the one sent after it too, and of that one's end.
	heldUnprocessed = "unprocessed"

	// An applicant's email alone (applicants.go).
	heldAsked    = "asked"    // somebody asked for it, and it waits for its turn
	heldTemplate = "template" // its template cannot be sent as it is
	heldSite     = "site"     // the site its link opens on is not served
)

const (
	// The first wait between two looks at a notice is short of the pace, so the
	// next pass finds it due. The longest is for one that is held, which the
	// store's others wait for, and for one whose email is out. An hour is also the
	// longest that a wait Azure asks for is kept to: it counts by the hour.
	noticeFirstLook   = time.Minute
	noticeLongestHold = 15 * time.Minute
	noticeLongestLook = time.Hour
	// noticeDoubtLimit is how long a notice stays unknown: an hour more than the
	// email app asks Azure about an email in doubt.
	noticeDoubtLimit = 25 * time.Hour
	// noticeReportLimit is how long a delivery report is awaited.
	noticeReportLimit = 48 * time.Hour
	// noticeWaitLimit is how long an application waits for a notice that is held
	// before a person hears of it, whatever holds it, and how long one that may be
	// held for a cause of its own holds back the store's others.
	noticeWaitLimit = 24 * time.Hour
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
	// intent is what the email app knows the email by; "" for the notice to the
	// team, whose name for it is message's.
	intent         string
	applied        time.Time
	status, reason string
	since          time.Time // since when it has this status
	sent           time.Time // when Azure last took the email
	next           time.Time // when a pass looks at it again
	version        time.Time // the row's; zero when it has none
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
	return email.Message{IntentID: cmp.Or(n.intent, "wholesale-notice:received:"+n.application)}, email.SendAs{AccountID: bareID(n.account)}
}

// lookAfter is how long after now a notice is looked at again, when something
// has lasted since then: as long as it has lasted, so the waits double, up to
// the longest.
func lookAfter(since, now time.Time, longest time.Duration) time.Duration {
	return min(max(now.Sub(since), noticeFirstLook), longest)
}

// trouble names what somebody has to see to about the notice, or "" for nothing:
// the team is not told as far as anybody knows, and that stays so until somebody
// acts, or for good, or its application will have waited a day by the next look.
func (n notice) trouble() string {
	switch n.status {
	case noticeUndelivered, noticeUnconfirmed, noticeSuppressed:
		return n.status
	case noticeHeld:
		if n.reason == heldConnection || n.ownFault() {
			return n.reason
		}
		if n.next.Sub(n.applied) >= noticeWaitLimit {
			return "waiting"
		}
	}
	return ""
}

// out reports whether a hand-over left the notice with an email that went, or may
// have.
func (n notice) out() bool { return n.status == noticeSent || n.status == noticeUnknown }

// ownFault reports whether the notice is held for something of its store's or of
// its own, which another's may go in spite of.
func (n notice) ownFault() bool {
	return n.reason == heldSender || n.reason == heldRefused || n.reason == heldTemplate || n.reason == heldSite
}

// endsThePass reports whether what a hand-over made of a notice leaves nothing
// for the next store: its email is out, or what held it back holds back every
// other. A store's own sender or address does not.
func (n notice) endsThePass() bool {
	return n.out() || n.status == noticeHeld && !n.ownFault()
}

// notifyTeam runs one pass, for the schedule alone: a call that is not internal
// and synthetic is refused before anything is read. It first settles what became
// of the emails that went out, and then tells one team of one application. It
// answers how many emails went, one or none, and how many notices or stores
// could not be read or written: they wait for the next pass and stop nothing
// else.
func (p *Provider) notifyTeam(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	pass, end, err := p.scheduled(ctx, noticesActor)
	if err != nil {
		return nil, err
	}
	defer end()
	unsettled := p.settleNotices(pass)
	var sent, failed int
	// Without this app in the instance no team is told of anything more.
	if auth.AppNow("wholesale") != auth.AppOff {
		if sent, failed, err = p.tellOne(pass); err != nil {
			return nil, err
		}
	}
	return receipt("wholesale:notices:told", map[string]any{"sent": sent, "failed": unsettled + failed})
}

// scheduled is the context of one pass, which acts as the instance and ends in
// time. Only the schedule gets one.
func (p *Provider) scheduled(ctx context.Context, actor string) (pass context.Context, end context.CancelFunc, err error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || ac == nil || !ac.Synthetic {
		return nil, nil, fmt.Errorf("%w: writing to a store's team or its applicants by itself requires the schedule", memql.ErrCapabilityNotHeld)
	}
	if p.mail == nil {
		return nil, nil, errors.New("wholesale: the node has no email app to write with")
	}
	pass, end = context.WithTimeout(ctx, noticePassLimit)
	if pass, err = memql.ContextAsInstance(pass, actor); err != nil {
		end()
		return nil, nil, err
	}
	return pass, end, nil
}

// settleNotices records what became of the notices whose email went out, or may
// have, for those whose time has come. Nothing is sent. It answers how many could
// not be settled, and leaves one line for them all.
func (p *Provider) settleNotices(ctx context.Context) (failed int) {
	due, _, err := p.rows(memql.ContextWithCursor(ctx, ""), "applicationNoticesDue", map[string]any{"dueBefore": stamp(p.clock())})
	if err != nil {
		failed = 1
	}
	for _, row := range due {
		if ctx.Err() != nil {
			return failed // the pass is over, and answers so
		}
		was := noticeOf(row)
		now, missed := p.settled(ctx, was)
		if missed == nil {
			missed = p.record(ctx, was, now)
		}
		if missed != nil {
			failed++
			err = cmp.Or(err, missed)
		}
	}
	if err != nil {
		p.log().Warn(NoticesWaitLine, "component", "wholesale", "notices", failed, "error", err)
	}
	return failed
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
	case outcome == email.OutcomeNotAccepted && n.status == noticeUnknown:
		return p.heldBack(n, heldUnavailable, 0), nil
	case outcome == email.OutcomeNotAccepted && n.reason == heldUnprocessed:
		// The second one too. It stays so: an address Azure never sends to would
		// cost an email for every try.
		return n.is(noticeUndelivered, heldUnprocessed, now), nil
	case outcome == email.OutcomeNotAccepted:
		return p.heldBack(n, heldUnprocessed, 0), nil
	case outcome == email.OutcomeAccepted && n.status == noticeUnknown:
		return p.taken(ctx, n), nil
	case n.status == noticeUnknown && now.Sub(n.since) >= noticeDoubtLimit:
		return n.is(noticeUnconfirmed, "", now), nil
	case n.status == noticeSent && now.Sub(n.since) >= noticeReportLimit:
		return n.is(noticeUnreported, "", now), nil
	}
	n.next = now.Add(lookAfter(n.since, now, noticeLongestLook))
	return n, nil
}

// taken is a notice whose email Azure took, since when its receipt says so. One
// that Azure had taken before goes again because that email was not processed,
// and says so for as long as nobody knows what becomes of this one.
func (p *Provider) taken(ctx context.Context, n notice) notice {
	msg, as := n.message()
	now := p.clock()
	at, err := p.mail.AcceptedAt(ctx, msg, as)
	if err != nil || at.IsZero() {
		at = now
	}
	reason := ""
	if !n.sent.IsZero() {
		reason = heldUnprocessed
	}
	n = n.is(noticeSent, reason, at)
	n.sent, n.next = at, now.Add(lookAfter(at, now, noticeLongestLook))
	return n
}

// tellOne tells one team of one application. The stores take turns, and a pass
// begins behind the one that had the last: a store that has nothing to tell of, or
// whose own sender or address is at fault, leaves its turn to the next. One that
// the pass's limit cuts off has had its turn when the pass began with it, or when
// its email is out all the same. While nobody knows whose turn it is, chance says.
func (p *Provider) tellOne(ctx context.Context) (sent, failed int, err error) {
	rows, err := p.allRows(ctx, "applicationNoticesHeld", nil)
	if err != nil {
		return 0, 0, err
	}
	held := map[string][]notice{} // by store, the oldest application first
	for _, row := range rows {
		n := noticeOf(row)
		if n.reason == heldBusy && n.next.After(p.clock()) {
			return 0, 0, nil // Azure asked for a wait, and that is every store's
		}
		held[n.store] = append(held[n.store], n)
	}
	// Read only now, so an address that was just corrected or cleared is.
	teams, err := p.allRows(ctx, "wholesaleTeams", nil)
	if err != nil {
		return 0, 0, err
	}
	teams = slices.DeleteFunc(teams, func(row map[string]any) bool {
		return teamOf(row).address == "" || bareID(trimmed(row["accountId"])) == ""
	})
	storeOf := func(team map[string]any) string { return bareID(trimmed(team["storeId"])) }
	first := 1 + slices.IndexFunc(teams, func(team map[string]any) bool { return storeOf(team) == p.lastTurn })
	if first == 0 { // the node has just started, or that store tells nobody any more
		rand.Shuffle(len(teams), func(i, j int) { teams[i], teams[j] = teams[j], teams[i] })
	}
	for i := range teams {
		team := teams[(first+i)%len(teams)]
		store := storeOf(team)
		told, err := p.tellTeam(ctx, team, held[store])
		if told.status == noticeSent {
			sent++
		}
		cut := ctx.Err()
		if i == 0 || cut == nil || told.out() {
			p.lastTurn = store
		}
		if cut != nil {
			return sent, failed, cut
		}
		if err != nil {
			failed++
			p.log().Warn(NoticesWaitLine, "component", "wholesale", "storeId", store, "error", err)
		}
		if told.endsThePass() {
			break
		}
	}
	return sent, failed, nil
}

// tellTeam tells a store's team of the next application it has not heard of, and
// answers what that notice is then, or none when there is nothing to tell now.
//
// The next is the oldest notice held back, and only then the oldest application
// with none. So a team hears of its applications in their order, and what holds
// back one of them holds back those behind it: a trouble is one notice and one
// line, not one for every application. And every application the pass comes to has
// its row before a newer one is looked at, which unannounced rests on.
//
// One that Azure has refused or failed on for a day, and that has left its line for
// a person, holds back nobody any more, as the cause may be that application's own.
// It comes when there is no other, and the one due longest comes first: however
// many they are, each is still tried.
func (p *Provider) tellTeam(ctx context.Context, team map[string]any, held []notice) (told notice, err error) {
	more := true
	next := func(page []notice) (bool, error) {
		var err error
		told, more, err = p.tellNext(ctx, team, page)
		return more, err
	}
	var ahead, last []notice
	for _, n := range held {
		if (n.reason == heldRefused || n.reason == heldUnavailable) && n.trouble() != "" && p.clock().Sub(n.since) >= noticeWaitLimit {
			last = append(last, n)
		} else {
			ahead = append(ahead, n)
		}
	}
	slices.SortStableFunc(last, func(a, b notice) int { return a.next.Compare(b.next) })
	for page := range slices.Chunk(ahead, noticePage) {
		if _, err := next(page); err != nil || !more {
			return told, err
		}
	}
	if err := p.unannounced(ctx, team, next); err != nil || !more {
		return told, err
	}
	for page := range slices.Chunk(last, noticePage) {
		if _, err := next(page); err != nil || !more {
			return told, err
		}
	}
	return told, nil
}

// tellNext comes to the first of a page of notices whose email is to go, and
// answers what it is then, and whether to look on behind the page: when each of
// them needs no email any more. One that is not due yet is waited for.
func (p *Provider) tellNext(ctx context.Context, team map[string]any, page []notice) (told notice, more bool, err error) {
	decided, err := p.decided(ctx, page)
	if err != nil {
		return told, false, err
	}
	for _, was := range page {
		var app map[string]any // nil: the application was decided on, or is gone
		if !decided[was.application] {
			if was.next.After(p.clock()) {
				return told, false, nil
			}
			if app, err = p.one(ctx, "applicationAnnouncementById", map[string]any{"applicationId": was.application}); err != nil {
				return told, false, err
			}
		}
		if app == nil {
			if err := p.record(ctx, was, was.is(noticeNotNeeded, "", p.clock())); err != nil {
				return told, false, err
			}
			continue
		}
		as, active, err := p.noticeSender(ctx, trimmed(team["accountId"]), teamOf(team).senderID)
		if err != nil {
			return told, false, err
		}
		if active {
			told, _ = p.handOver(ctx, was, app, teamOf(team).address, as)
		} else {
			told = p.heldBack(was, heldSender, 0)
		}
		return told, false, p.record(ctx, was, told)
	}
	return told, true, nil
}

// handOver hands an application's notice to the email app and answers what it
// is then, and what the email app said. One that may have gone all the same is not handed over again while
// nobody knows (settled).
func (p *Provider) handOver(ctx context.Context, n notice, app map[string]any, to string, as email.SendAs) (notice, error) {
	subject, text := receivedNotice(app)
	return p.deliver(ctx, n, email.Message{To: to, Subject: subject, TextBody: text}, as)
}

// deliver hands a notice's email to the email app under the notice's own name and
// answers what the notice is then, and what the email app said.
func (p *Provider) deliver(ctx context.Context, n notice, msg email.Message, as email.SendAs) (notice, error) {
	name, _ := n.message()
	msg.IntentID = name.IntentID
	// The team may have another address by now than when it was held. And however
	// long Azure is out of reach, a held notice is tried again.
	msg.Revised, msg.RetriesUnreached = n.status == noticeHeld, true
	err := p.mail.Send(ctx, msg, as)
	if err == nil {
		return p.taken(ctx, n), nil
	}
	wait, busy := email.IsThrottled(err)
	switch {
	case errors.Is(err, email.ErrNotConfigured):
		return p.heldBack(n, heldConnection, 0), err
	case busy:
		return p.heldBack(n, heldBusy, wait), err
	case email.IsNotAccepted(err) && email.IsPermanent(err):
		return p.heldBack(n, heldRefused, 0), err
	case email.IsNotAccepted(err):
		return p.heldBack(n, heldUnavailable, 0), err
	}
	now := p.clock()
	n = n.is(noticeUnknown, "", now)
	n.next = now.Add(lookAfter(n.since, now, noticeLongestLook))
	return n, err
}

// heldBack is a notice no email went for, tried again after the wait Azure
// asked for, or after a wait that doubles when it named none.
func (p *Provider) heldBack(n notice, reason string, wait time.Duration) notice {
	now := p.clock()
	n = n.is(noticeHeld, reason, now)
	if wait <= 0 {
		wait = lookAfter(n.since, now, noticeLongestHold)
	}
	n.next = now.Add(min(wait, noticeLongestLook))
	return n
}

// unannounced hands on, a page at a time and the oldest first, the notices to be
// made of a store's applications that have none, for as long as each answers that
// the next is wanted. The applications are read from the time of the store's
// fiftieth newest notice on: whatever came before that has its notice (tellTeam).
// One that was saved late, or by a slow clock, is among those read as long as
// fewer than fifty newer ones have theirs.
func (p *Provider) unannounced(ctx context.Context, team map[string]any, each func(page []notice) (bool, error)) error {
	storeID := bareID(trimmed(team["storeId"]))
	newest, _, err := p.rows(memql.ContextWithCursor(ctx, ""), "applicationNoticesForStore", map[string]any{"storeId": storeID})
	if err != nil {
		return err
	}
	var since time.Time
	if len(newest) >= noticePage {
		since = rowTime(newest[noticePage-1]["appliedAt"])
	}
	args := map[string]any{"storeId": storeID, "since": stamp(since)}
	return p.pages(ctx, "applicationsToAnnounce", args, func(apps []map[string]any) (bool, error) {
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
		var without []notice
		for _, app := range apps {
			if id := bareID(trimmed(app["id"])); !has[id] {
				without = append(without, notice{application: id, owner: trimmed(app["ownerUserId"]), account: accountRef(trimmed(team["accountId"])),
					site: bareID(trimmed(app["siteId"])), store: storeID, applied: rowTime(app["submittedAt"])})
			}
		}
		if len(without) == 0 {
			return true, nil
		}
		return each(without)
	})
}

// decided are the applications of a page of notices that the store's people
// have decided on, by bare id.
func (p *Provider) decided(ctx context.Context, page []notice) (map[string]bool, error) {
	first := make([]string, 0, len(page))
	for _, n := range page {
		first = append(first, decisions.Concept+":"+decisions.Key(n.application, 0))
	}
	rows, err := p.allRows(ctx, "applicationDecisionsByIds", map[string]any{"decisionIds": first})
	if err != nil {
		return nil, err
	}
	decided := map[string]bool{}
	for _, row := range rows {
		decided[trimmed(row["applicationId"])] = true
	}
	return decided, nil
}

// record writes what a notice is now, over the row it was read from or where
// there was none, on time of its own: a pass that has ended still records the
// email that is out. A row another pass has written since is left to it. A
// notice that comes to need a person leaves one line, which names nobody, and
// leaves it whatever the write answers: when only the answer was lost, no later
// pass finds the trouble new.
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
	if trouble := now.trouble(); trouble != "" && trouble != was.trouble() {
		p.log().Warn(NoticeNotSentLine, "component", "wholesale", "storeId", now.store, "applicationId", now.application,
			"status", now.status, "reason", now.reason)
	}
	return err
}
