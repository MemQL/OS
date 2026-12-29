package campaigns

// newsletter_send.go -- campaignSendNewsletter: one email, once, to the people
// of an audience who confirmed. From the source's campaigns, without their
// tables: a newsletter is an automation with one step, whose people are all
// enrolled when it starts and nobody after, so everything an automation's send
// keeps is kept here by the same code: the receipt that hands a message over
// once, the opt-outs read at the point of send, the unsubscribe link and
// header, the pause, the retry.
//
// What only a newsletter has: it starts from an exact list, email and sender
// that a person saw and confirmed; its step keeps the email's revision and the
// sender as they were confirmed; it goes out at a pace of its own, after the
// automations; and it ends.

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// newsletterKind is the trigger of a newsletter, and the id of its one step.
const newsletterKind = "newsletter"

// newsletterMost is the most people one newsletter goes to.
// ponytail: every id is hashed and enrolled in one call, and the counts stop
// being exact at the engine's window of 5000; page the list to go past it.
const newsletterMost = 5000

// newsletterEnrollFor is how long one call enrolls people before it answers
// "preparing". The same call again goes on from there.
const newsletterEnrollFor = 20 * time.Second

// newsletterRest is how long newsletters, and the email that was refused, wait
// when the provider has enough mail and does not say until when.
const newsletterRest = time.Minute

const (
	newsletterLeftOut  = "left out"
	newsletterNobody   = "Nobody on this list has confirmed, so there is nobody to send to."
	newsletterBlanks   = "%s would show as it is written: %d of the %d people have nothing to put there. Take it out of the email, or fill it in for everybody."
	newsletterConfirms = "This email has a confirmation link, and a newsletter goes only to people who confirmed already. Take {{confirmUrl}} out of the email."
	newsletterVoid     = "This is no longer what you confirmed: the list, the email or the sender changed. Nothing was sent. Look at it again without --confirm."
	newsletterTaken    = "This email already went out, or was set up to, as a newsletter to another list or from another sender. An email is a newsletter once: save it as a new template to send it again."
	newsletterNotSaved = "A newsletter is not edited or started like an automation. newsletter-send shows what goes out and asks you to confirm it."
	newsletterSender   = "The sender changed after this newsletter was confirmed. It goes on when the sender is as it was: "
	newsletterArchived = "The audience “%s” is archived."

	// newsletterEmailGone holds a send whose confirmed revision cannot be read:
	// nothing else is sent in its place.
	newsletterEmailGone = "The email as it was confirmed can no longer be read, so it is not sent."
)

// newsletterJourneyID is a newsletter's id, derived from the organization and the
// template: one email is a newsletter once, so the command run again finds the
// one it started, whoever runs it.
func newsletterJourneyID(account, template string) string {
	return sha256Hex("campaign-newsletter\x00" + bare(account) + "\x00" + bare(template))
}

// newsletter reports whether the journey is one.
func (j journeyRow) newsletter() bool { return j.Trigger.Kind == newsletterKind }

// isNewsletter reports whether a journeyFull row is a newsletter's.
func isNewsletter(row map[string]any) bool {
	trigger, _ := row["trigger"].(map[string]any)
	return str(trigger, "kind") == newsletterKind
}

// sentAs is the sender as a person reads and confirms it.
func (r resolvedIdentity) sentAs() string {
	as := strings.TrimSpace(r.SendAs.FromName + " <" + r.SendAs.Address + ">")
	if r.ReplyTo != "" {
		as += ", replies to " + r.ReplyTo
	}
	return as
}

// newsletterPlan is what a newsletter would be if it started now.
type newsletterPlan struct {
	audience Audience
	template Template
	senderID string
	sentAs   string
	tracked  bool           // the provider records opens and followed links
	people   []Recipient    // one per mailbox, in the order of their ids
	leftOut  map[string]int // the others of the list, by where they stand
	seal     string         // the instance's link key where places decide, else ""
}

// confirm is the value a person hands back to say "exactly this": a digest of
// the email's revision, the sender, whether it is tracked, and every person of
// the list with the address and the membership they confirmed. Where places decide
// it is sealed with a key of the instance's, so that nobody checks a guess at the
// list against it.
func (p newsletterPlan) confirm() string {
	parts := []string{p.audience.ID, p.template.ID, p.template.Revision, p.senderID, p.sentAs, strconv.FormatBool(p.tracked)}
	for _, person := range p.people {
		parts = append(parts, person.ID, EmailDigest(person.Email), timeText(person.JoinedAt))
	}
	said := "campaign-newsletter-confirm\x00" + strings.Join(parts, "\x00")
	if p.seal != "" {
		mac := hmac.New(sha256.New, []byte(p.seal))
		mac.Write([]byte(said))
		return hex.EncodeToString(mac.Sum(nil))[:16]
	}
	return sha256Hex(said)[:16]
}

// steps is the plan as the newsletter's one step keeps it.
func (p newsletterPlan) steps() []journeyStep {
	return []journeyStep{{
		ID: newsletterKind, Kind: "send", TemplateID: p.template.ID, SenderIdentityID: p.senderID,
		TemplateRevision: p.template.Revision, SentAs: p.sentAs, Tracked: p.tracked,
	}}
}

// planNewsletter reads what a newsletter would be, or says why there is none:
// the instance cannot send, the email or the sender cannot be used, or nobody
// confirmed. It reads the list as the caller, or where places decide as the
// instance: whoever sends has the permission for that, and is told numbers.
func (w *Worker) planNewsletter(ctx context.Context, tmpl Template, audienceID, senderID string, tracked bool) (newsletterPlan, error) {
	plan := newsletterPlan{template: tmpl, senderID: bare(senderID), tracked: tracked, leftOut: map[string]int{}}
	account := tmpl.AccountID
	if tmpl.Transactional() {
		return plan, errTransactionalTemplate
	}
	if tmpl.Status != "ready" {
		return plan, templateHeld(tmpl)
	}
	if confirmTag.MatchString(strings.Join([]string{tmpl.Subject, tmpl.Preheader, tmpl.TextBody, tmpl.HTMLBody}, "\n")) {
		return plan, refusal(newsletterConfirms)
	}
	audience, err := w.newsletterAudience(ctx, account, audienceID)
	if err != nil {
		return plan, err
	}
	plan.audience = audience
	identity, err := w.commandSender(ctx, account, senderID)
	if err != nil {
		return plan, err
	}
	plan.sentAs = identity.sentAs()
	_, _, connection, err := w.connection(ctx)
	if err != nil {
		return plan, err
	}
	_, linkKey, err := w.linkKeyState(ctx)
	if err != nil {
		return plan, err
	}
	host, linkHost, err := w.linkHost(ctx, account)
	if err != nil {
		return plan, err
	}
	if reason := cmp.Or(connection, linkKey, linkHost); reason != "" {
		return plan, refusal(reason)
	}
	// An email that could be sent to nobody is told while somebody is looking,
	// not by each person's send.
	accountName, err := w.store.AccountName(ctx, account)
	if err != nil {
		return plan, err
	}
	if _, err := trialMessage(tmpl, identity, accountName, host.Hostname, identity.SendAs.Address); err != nil {
		return plan, refusal(err.Error())
	}

	if !discovery.NeedsDataRight() {
		keys, err := w.linkKeys(ctx)
		if err != nil {
			return plan, err
		}
		if plan.seal = keys.Current; plan.seal == "" {
			return plan, refusal(linkKeyNotMade)
		}
	}
	reading, err := asInstanceByPlace(ctx, "newsletters")
	if err != nil {
		return plan, err
	}
	if err := w.chooseNewsletterPeople(reading, &plan); err != nil {
		return plan, err
	}
	return plan, plan.blanks()
}

// blanks refuses an email with a tag somebody of the list has no value for: it
// would reach them as it is written. Publishing cannot tell, as it knows nobody.
func (p newsletterPlan) blanks() error {
	for _, tag := range tagsIn(p.template.Subject, p.template.Preheader, p.template.TextBody, p.template.HTMLBody) {
		without := 0
		for _, person := range p.people {
			if text, _ := mergeReplacers(person, "", "", MessageLinks{}); text.Replace(tag) == tag {
				without++
			}
		}
		if without > 0 {
			return refusal(fmt.Sprintf(newsletterBlanks, tag, without, len(p.people)))
		}
	}
	return nil
}

// chooseNewsletterPeople fills the plan's people: who confirmed, is still
// subscribed and may be mailed. The list is read whole before anybody is
// chosen: a mailbox on it twice gets one email, and none when either of its
// rows opted out.
func (w *Worker) chooseNewsletterPeople(ctx context.Context, plan *newsletterPlan) error {
	var list []Recipient
	listed, pages := map[string]bool{}, map[string]bool{}
	for cursor := ""; ; {
		page, next, err := w.store.RosterPage(ctx, plan.audience.ID, cursor)
		if err != nil {
			return err
		}
		for _, person := range page {
			// A row written while the list is read comes back at its end.
			if !listed[person.ID] {
				listed[person.ID], list = true, append(list, person)
			}
		}
		if next == "" {
			break
		}
		if pages[next] {
			return errScanRepeated
		}
		pages[next], cursor = true, next
	}
	blocked, err := w.suppressedAmong(ctx, plan.audience.AccountID, list)
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b Recipient) int { return cmp.Or(a.JoinedAt.Compare(b.JoinedAt), cmp.Compare(a.ID, b.ID)) })
	optedOut, chosen := map[string]string{}, map[string]bool{}
	for _, person := range list {
		if state, _ := person.stands(blocked); !slices.Contains([]string{standsConfirmed, standsUnconfirmed, standsPending}, state) {
			optedOut[EmailDigest(person.Email)] = state
		}
	}
	for _, person := range list {
		digest := EmailDigest(person.Email)
		state, _ := person.stands(blocked)
		switch {
		case optedOut[digest] != "":
			plan.leftOut[optedOut[digest]]++
		case state != standsConfirmed:
			plan.leftOut[state]++
		case chosen[digest]:
			plan.leftOut["same mailbox"]++
		default:
			chosen[digest], plan.people = true, append(plan.people, person)
		}
	}
	slices.SortFunc(plan.people, func(a, b Recipient) int { return cmp.Compare(a.ID, b.ID) })
	switch {
	case len(plan.people) == 0:
		return refusal(newsletterNobody)
	case len(plan.people) > newsletterMost:
		return refusal(fmt.Sprintf("%d people confirmed, and one newsletter goes to %d at most.", len(plan.people), newsletterMost))
	}
	return nil
}

// handleSendNewsletter is campaignSendNewsletter.
func (w *Worker) handleSendNewsletter(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	reply, err := w.sendNewsletter(memql.ContextWithFreshRead(ctx), argString(args, "audienceId"), argString(args, "templateId"), argString(args, "senderIdentityId"), argString(args, "confirm"), args["track"] == true)
	return commandReply("campaignNewsletter", reply, err)
}

// sendNewsletter answers what a newsletter would be and the value that
// confirms it, and writes nothing; given that value, it starts it. One that
// started is answered as it is, and nothing is sent by asking again.
//
// Starting is a draft, then a run for every person, then the draft turned on:
// the drain steps no run of a draft, so a node that stops in between has sent
// nothing, and the same call goes on from there. All of it is made under the
// newsletter's lock, on the list, the email and the sender as they are read
// there.
func (w *Worker) sendNewsletter(ctx context.Context, audienceID, templateID, senderID, confirm string, tracked bool) (map[string]any, error) {
	tmpl, found, err := w.store.TemplateByID(ctx, templateID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, refusal("There is no email template " + bare(templateID) + ".")
	}
	if err := w.requireEmailPart(ctx, tmpl.AccountID, sendPart); err != nil {
		return nil, err
	}
	id := newsletterJourneyID(tmpl.AccountID, tmpl.ID)
	if confirm != "" {
		hold, err := w.takeGate(context.WithoutCancel(ctx), journeyLock(id), errJourneyLocked)
		if err != nil {
			return nil, err
		}
		defer hold.Release()
		return w.startNewsletter(ctx, hold, id, tmpl.ID, audienceID, senderID, confirm, tracked)
	}
	if started, err := w.startedNewsletter(ctx, id, audienceID, senderID); err != nil || started != nil {
		return started, err
	}
	plan, err := w.planNewsletter(ctx, tmpl, audienceID, senderID, tracked)
	if err != nil {
		return nil, err
	}
	perHour := w.newsletterPace.inPasses(journeySweepEvery)
	return map[string]any{
		"journeyId": id, "status": "not started", "people": len(plan.people), "leftOut": plan.leftOut,
		"audienceId": plan.audience.ID, "audience": plan.audience.Name,
		"templateId": tmpl.ID, "revision": tmpl.Revision, "name": tmpl.Name, "subject": tmpl.Subject,
		"sender": plan.sentAs, "tracked": tracked, "perHour": perHour, "hours": (len(plan.people) + perHour - 1) / perHour,
		"confirm": plan.confirm(),
	}, nil
}

// startedNewsletter is the answer about a newsletter that started, nil for one
// that did not.
func (w *Worker) startedNewsletter(ctx context.Context, id, audienceID, senderID string) (map[string]any, error) {
	row, err := w.journeyByID(ctx, id)
	if err != nil || row == nil || str(row, "status") == "draft" {
		return nil, err
	}
	j, err := journeyFromRow(row)
	if err != nil {
		return nil, err
	}
	if j.Trigger.AudienceID != bare(audienceID) || len(j.Steps) != 1 || j.Steps[0].SenderIdentityID != bare(senderID) {
		return nil, refusal(newsletterTaken)
	}
	return map[string]any{"journeyId": id, "status": j.Status, "started": timeText(j.ActivatedAt), "again": true}, nil
}

// startNewsletter starts the newsletter id under its lock, which hold holds,
// when what it would be is what confirm names.
func (w *Worker) startNewsletter(ctx context.Context, hold gateHold, id, templateID, audienceID, senderID, confirm string, tracked bool) (map[string]any, error) {
	if started, err := w.startedNewsletter(ctx, id, audienceID, senderID); err != nil || started != nil {
		return started, err
	}
	tmpl, found, err := w.store.TemplateByID(ctx, templateID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, refusal(newsletterVoid)
	}
	account := tmpl.AccountID
	if err := w.requireEmailPart(ctx, account, sendPart); err != nil {
		return nil, err
	}
	plan, err := w.planNewsletter(ctx, tmpl, audienceID, senderID, tracked)
	if err != nil {
		return nil, err
	}
	if plan.confirm() != strings.TrimSpace(confirm) {
		return nil, refusal(newsletterVoid)
	}

	// The draft, as confirmed now: one left by a call that stopped may say
	// what somebody confirmed before.
	row, err := w.journeyByID(ctx, id)
	if err != nil {
		return nil, err
	}
	mutation, revision := "createJourney", w.revisionAfter(templateTime(row["createdAt"]))
	values := journeyDraftValues(journeyDraft{Name: cmp.Or(tmpl.Name, tmpl.Subject), Trigger: journeyTrigger{Kind: newsletterKind, AudienceID: plan.audience.ID}, Steps: plan.steps()})
	values["journeyId"], values["versionTime"] = id, revision.Format(time.RFC3339Nano)
	if row != nil {
		mutation = "updateJourney"
	} else {
		if err := w.requireNew(ctx, account, "journeyById", "journeyId", id); err != nil {
			return nil, err
		}
		values["accountId"] = accountRef(account)
	}
	if err := w.journeyWrite(ctx, hold, mutation, account, values); err != nil {
		return nil, err
	}
	if row, err = w.journeyByID(ctx, id); err != nil || row == nil {
		return nil, errors.Join(err, errors.New("campaigns: a newsletter could not be read after it was written"))
	}
	done, err := w.enrollNewsletter(ctx, hold, row, plan.people)
	if err != nil {
		return nil, err
	}
	reply := map[string]any{"journeyId": id, "status": "preparing", "people": len(plan.people), "enrolled": done}
	if done < len(plan.people) {
		return reply, nil
	}
	// Preparing the people takes a while, and nobody who saves the email, the list
	// or the sender waits for it. So they are looked at again, held until it is on.
	held, err := w.holdConfirmed(ctx, hold, plan, senderID)
	if err != nil {
		return nil, err
	}
	defer held.Release()
	if err := hold.Verify(ctx); err != nil {
		return nil, err
	}
	now := w.nowUTC().Format(time.RFC3339Nano)
	if err := w.journeyWrite(ctx, held, "setJourneyStatus", account, map[string]any{
		"journeyId": id, "status": "active", "activatedAt": now, "lastError": "", "versionTime": w.revisionAfter(revision).Format(time.RFC3339Nano),
	}); err != nil {
		return nil, err
	}
	reply["status"], reply["started"] = "active", now
	return reply, nil
}

// holdConfirmed takes the locks of the plan's email, list and sender, beside the
// newsletter's own, which outer holds, and refuses when one of them is no longer
// what the plan says. Its people are not chosen again: each is judged when their
// email goes out.
func (w *Worker) holdConfirmed(ctx context.Context, outer gateHold, plan newsletterPlan, senderID string) (gateHold, error) {
	// The locks go into the transaction that holds the newsletter's, where the
	// gate lends it: a second one could wait for a connection that nobody frees.
	taking := context.WithoutCancel(ctx)
	if lender, ok := outer.(interface {
		Context(context.Context) context.Context
	}); ok {
		taking = lender.Context(taking)
	}
	series := journeyRow{Trigger: journeyTrigger{AudienceID: plan.audience.ID}, Steps: plan.steps()}
	held, err := w.takeGates(taking, errJourneyLocked, series.switchLocks()...)
	if err != nil {
		return nil, err
	}
	if err := w.stillConfirmed(ctx, plan, senderID); err != nil {
		held.Release()
		return nil, err
	}
	return held, nil
}

// stillConfirmed refuses when the plan's email, list or sender changed since it
// was read.
func (w *Worker) stillConfirmed(ctx context.Context, plan newsletterPlan, senderID string) error {
	account := plan.template.AccountID
	tmpl, found, err := w.store.TemplateByID(ctx, plan.template.ID)
	if err != nil {
		return err
	}
	if !found || !sameOrganization(account, tmpl.AccountID) || tmpl.Status != plan.template.Status || tmpl.Revision != plan.template.Revision {
		return refusal(newsletterVoid)
	}
	if _, err := w.newsletterAudience(ctx, account, plan.audience.ID); err != nil {
		return err
	}
	identity, err := w.commandSender(ctx, account, senderID)
	if err != nil {
		return err
	}
	if identity.sentAs() != plan.sentAs {
		return refusal(newsletterVoid)
	}
	return nil
}

// newsletterAudience is a list of the organization that a newsletter can go to.
func (w *Worker) newsletterAudience(ctx context.Context, account, audienceID string) (Audience, error) {
	audience, found, err := w.store.AudienceByID(ctx, audienceID)
	switch {
	case err != nil:
		return Audience{}, err
	case !found || !sameOrganization(account, audience.AccountID):
		return Audience{}, refusal("Choose an audience in this organization.")
	case audience.Status == "archived":
		return Audience{}, refusal(fmt.Sprintf(newsletterArchived, audience.Name))
	}
	return audience, nil
}

// enrollNewsletter gives each of people a run of the newsletter row, a draft,
// due when it starts, and answers how many of them have one: fewer than all
// when its time is up (newsletterEnrollFor). A run left by an earlier call for
// somebody who is no longer among them ends here. The runs stay on the record of
// the newsletter's owner, whoever finishes the start.
func (w *Worker) enrollNewsletter(ctx context.Context, hold gateHold, row map[string]any, people []Recipient) (int, error) {
	id, account, began := bare(str(row, "id")), bare(str(row, "accountId")), w.nowUTC()
	instance, err := asInstance(ctx, "journeys")
	if err != nil {
		return 0, err
	}
	wanted, has := map[string]bool{}, map[string]bool{}
	for _, person := range people {
		wanted[journeyEnrollmentID(id, person.ID, person.JoinedAt)] = true
	}
	var stale []map[string]any
	if err := w.scanPages(instance, "openEnrollmentsForJourney", map[string]any{"journeyId": id}, 0, func(run map[string]any) error {
		if enrollment := bare(str(run, "id")); wanted[enrollment] {
			has[enrollment] = true
		} else {
			stale = append(stale, run)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for _, run := range stale {
		if err := w.lockedWrite(instance, hold, "advanceJourneyEnrollment", bare(str(run, "id")), account, map[string]any{
			"enrollmentId": bare(str(run, "id")), "stepIndex": 0, "status": "exited", "exitReason": newsletterLeftOut,
			"completedAt": w.nowUTC().Format(time.RFC3339Nano),
			"versionTime": memql.VersionTimeAfter(templateTime(run["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
		}); err != nil {
			return 0, err
		}
	}
	owner := forOrganization(ctx, "journeys", str(row, "ownerUserId"), account)
	done := 0
	for _, person := range people {
		enrollment := journeyEnrollmentID(id, person.ID, person.JoinedAt)
		if has[enrollment] {
			done++
			continue
		}
		if w.nowUTC().Sub(began) > newsletterEnrollFor {
			return done, nil
		}
		left, err := w.store.serverRows(instance, "journeyEnrollmentById", map[string]any{"enrollmentId": enrollment})
		if err != nil {
			return done, err
		}
		now := w.nowUTC().Format(time.RFC3339Nano)
		if len(left) > 0 { // left out by an earlier call, and among them again
			err = w.lockedWrite(instance, hold, "advanceJourneyEnrollment", enrollment, account, map[string]any{
				"enrollmentId": enrollment, "stepIndex": 0, "status": "active", "exitReason": "", "nextAt": now,
				"versionTime": memql.VersionTimeAfter(templateTime(left[0]["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
			})
		} else {
			err = w.lockedWrite(owner, hold, "enrollJourneyRecipient", enrollment, account, map[string]any{
				"enrollmentId": enrollment, "accountId": accountRef(account), "journeyId": id, "recipientId": person.ID,
				"emailDigest": EmailDigest(person.Email), "stepId": newsletterKind, "enrolledAt": now,
				"triggeredAt": person.ConfirmedAt.UTC().Format(time.RFC3339Nano),
			})
		}
		if err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

// restNewsletters keeps every newsletter from sending for as long as the
// provider asked, and answers how long that is.
func (w *Worker) restNewsletters(asked time.Duration) time.Duration {
	wait := cmp.Or(max(asked, 0), newsletterRest)
	w.newsletterPace.rest(wait)
	return max(wait, time.Second)
}

// finishNewsletter archives a newsletter whose every run ended, so the drain
// is done with it, and says whether it did. One with a run that failed stays
// on, for email-retry.
func (w *Worker) finishNewsletter(ctx context.Context, id string) (bool, error) {
	waits := func() (bool, error) {
		for _, op := range []string{"openEnrollmentsForJourney", "failedEnrollmentsForJourney"} {
			if rows, _, err := w.store.serverPage(ctx, op, map[string]any{"journeyId": id}, ""); err != nil || len(rows) > 0 {
				return true, err
			}
		}
		return false, nil
	}
	if waiting, err := waits(); err != nil || waiting {
		return false, err
	}
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(id))
	if err != nil {
		return false, err
	}
	defer hold.Release()
	row, err := w.journeyByID(ctx, id)
	if err != nil || row == nil || str(row, "status") != "active" {
		return false, err
	}
	// A retry may have started a run again since the first look.
	if waiting, err := waits(); err != nil || waiting {
		return false, err
	}
	return true, w.journeyWrite(ctx, hold, "setJourneyStatus", bare(str(row, "accountId")), map[string]any{
		"journeyId": id, "status": "archived", "versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
	})
}
