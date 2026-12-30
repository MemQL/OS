package campaigns

// journey.go -- the runs of an organization's email automations: how far one
// scan of them reads, the id of a person's run of one automation for one
// membership, and the request each step of a run sends its email under; one
// step of one run, taken under its keys (advanceEnrollment); and the drain,
// a pass over every automation that retires the archived ones, enrolls the
// people who joined the others and takes each due run one step
// (drainJourneys), which the schedule runs (handleJourneySweep).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/automations/workflowhost"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// journeyDuePages is how many pages, of 100 runs each, one scan of runs reads.
// A scan with pages left after them has not finished, and decides nothing.
const journeyDuePages = 5

// journeyEnrollmentID is the id of a person's run of an automation, derived
// from the automation, the person and when their membership began: every
// replica derives the same one, and a membership started again is a new run.
// The ids are taken bare and the time in UTC, so any spelling of the same
// three gives the same id.
func journeyEnrollmentID(journeyID, recipientID string, joinedAt time.Time) string {
	return sha256Hex("campaign-journey-enrollment\x00" + bare(journeyID) + "\x00" + bare(recipientID) + "\x00" + joinedAt.UTC().Format(time.RFC3339Nano))
}

// journeyRequestPrefix opens every request id a journey's step sends under.
const journeyRequestPrefix = "journey-"

// journeyRequestID is the request a run's step sends its email under: the run
// and the step, so each step of each run is one message, whatever becomes of
// its attempts. The run's id is taken bare.
func journeyRequestID(enrollmentID, stepID string) string {
	return journeyRequestPrefix + bare(enrollmentID) + "-" + stepID
}

// JourneyEnrollmentOfRequest reads journeyRequestID backwards: the run a
// journey step's send was made for, and false for any request id no journey
// step wrote. It lives beside the writer, so the form has one home, and
// TestJourneyRequestIDReadsBackToItsEnrollment holds the two directions
// together.
//
// The form is exact rather than split on dashes, because a step id may hold
// one: "journey-", the run's id -- a SHA-256 in lowercase hex
// (journeyEnrollmentID), so exactly 64 characters of 0-9a-f -- then "-" and a
// step id journeyStepIDPattern admits.
func JourneyEnrollmentOfRequest(requestID string) (string, bool) {
	const enrollmentLen = sha256.Size * 2
	rest, ok := strings.CutPrefix(requestID, journeyRequestPrefix)
	if !ok || len(rest) < enrollmentLen+2 || rest[enrollmentLen] != '-' {
		return "", false
	}
	enrollment, step := rest[:enrollmentLen], rest[enrollmentLen+1:]
	for _, c := range enrollment {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	if !journeyStepIDPattern.MatchString(step) {
		return "", false
	}
	return enrollment, true
}

// How long a step waits before it is looked at again when its send cannot be
// decided yet. A held step (sendHeld) waits for an owner to fix its template,
// sender or organization. An uncertain one waits for the provider's record of
// its submission; journeyConfirmLimit after the attempt its receipt recorded,
// still without one, it fails.
const (
	journeyHeldRetry      = 15 * time.Minute
	journeyUncertainRetry = 5 * time.Minute
	journeyConfirmLimit   = 24 * time.Hour
)

// Why a step whose send may have been accepted failed: the provider did not
// say within a day, or keeps no record that could ever say. Either way it is
// not sent again on its own: it is for a person to check before they retry it.
//
// A node that stops after a step recorded its attempt (recordAttempt) and
// before the email app wrote its own receipt of the submission leaves the
// campaigns receipt attempting with nothing at the email app to ask: its record
// reads unknown, so the step is held, and fails with unconfirmedSendReason 24
// hours after that attempt. It is never handed over a second time.
const (
	unconfirmedSendReason = "The send could not be confirmed: the provider did not say within 24 hours whether it accepted this email, so it is not sent again."
	unrecordedSendReason  = "The send could not be confirmed: the provider gave no answer that says whether it accepted this email, and keeps no record to ask. Check whether it arrived before retrying."
)

// throttledSendReason is what a step says while it waits out the time the
// provider asked for.
const throttledSendReason = "The provider asked to wait before this email is sent; it is sent after the wait."

// errJourneyNotActive stops a step's send whose automation was turned off
// after the step began: nothing is attempted, and the step waits where it is.
var errJourneyNotActive = errors.New("campaigns: the automation is no longer on")

// errNewsletterHeld ends a newsletter's pass at the first person whose email is
// held: by its email, its sender, the connection, the links' host, a refused key
// or a wait the provider asked for, and each of them holds everybody's.
var errNewsletterHeld = errors.New("campaigns: the newsletter waits")

// Backoff for a step's retryable failure: base 60 s, times 4 per attempt, at
// most 1 hour, +-20% jitter. A marketing message has no latency requirement,
// and a tight retry against a struggling provider is what turns a soft failure
// into a throttle.
const (
	backoffBase   = 60 * time.Second
	backoffFactor = 4
	backoffCap    = time.Hour
)

// backoffFor returns the delay before the given (1-based) attempt's retry:
// bounded exponential with +-20% jitter.
func backoffFor(attempt int) time.Duration {
	d := backoffBase
	for i := 1; i < attempt; i++ {
		d *= backoffFactor
		if d >= backoffCap {
			d = backoffCap
			break
		}
	}
	jitter := 1 + (rand.Float64()*0.4 - 0.2)
	return min(time.Duration(float64(d)*jitter), backoffCap)
}

// advanceEnrollment takes one run of the automation journeyID one step, as a
// pass of the drain found it due. scanned is the row the pass's scan read: it
// names the run, its owner, its person and its step, and decides nothing else.
//
// The step takes, in one hold and in this order, the automation's key, the
// person's, the run's and the receipt key of the step the scan found
// (retryEnrollment takes the same). A busy key leaves the run as it is for the
// next pass, and comes back as memql.ErrWriteGateBusy. Under them it reads the
// run and the automation again, fresh, as the instance: a run that is not
// active or waiting, or not due, and an automation that is not on, are left
// alone; a run that another automation, owner or organization holds is
// refused. The person is read and the send made as the app's own work for the
// automation's organization (forOrganization), whatever the owner may do now,
// after the organization's state is asked again (one that is not active leaves
// the step where it is).
//
// The automation's template campaignJourneyStepWorkflow then chooses what the
// step does, from the run's facts, through six operations bound for this run
// alone: the person leaves (Exit), the run ends (Complete), it moves on
// (Advance, Wait), it waits for a confirmation (AwaitConfirmation), or the
// step's email is sent under its receipt (Send). Every write about the run is
// made while the hold says its keys are held.
//
// A run that names no owner is left as it is, and the node says so: its step's
// receipt is kept under a key that the owner is part of.
//
// A newsletter's run whose send is held waits as any other's, and comes back as
// errNewsletterHeld.
func (w *Worker) advanceEnrollment(ctx context.Context, journeyID string, scanned map[string]any) error {
	id, journeyID := bare(str(scanned, "id")), bare(journeyID)
	owner := bare(strings.TrimSpace(str(scanned, "ownerUserId")))
	if owner == "" {
		if w.logger != nil {
			w.logger.Warn("campaigns: a run names no owner; it is left as it is", "journey", journeyID, "enrollment", id)
		}
		return nil
	}
	if w.hold == nil {
		return errors.New("campaigns: write coordination is unavailable, so no run is stepped")
	}
	stepID := str(scanned, "stepId")
	receiptID := singleSendReceiptID(owner, journeyRequestID(id, stepID))
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(journeyID), recipientLock(bare(str(scanned, "recipientId"))),
		"campaign-journey:enrollment:"+id, singleSendLock(receiptID))
	if err != nil {
		return err
	}
	defer hold.Release()
	phase, end := context.WithTimeout(ctx, stepPhaseCeiling)
	defer end()
	system, err := asInstance(phase, "journeys")
	if err != nil {
		return err
	}
	rows, err := w.store.serverRows(system, "journeyEnrollmentById", map[string]any{"enrollmentId": id})
	if err != nil || len(rows) == 0 {
		return err
	}
	row := rows[0]
	if status := str(row, "status"); status != "active" && status != "waiting" || templateTime(row["nextAt"]).After(w.nowUTC()) {
		return nil
	}
	stored, err := w.journeyByID(system, journeyID)
	if err != nil || stored == nil {
		return err
	}
	j, err := journeyFromRow(stored)
	if err != nil {
		return err
	}
	if j.Status != "active" {
		return nil
	}
	// The run's owner is the automation's and the scan's: the receipt key the
	// step holds was derived from the scan's.
	if bare(str(row, "journeyId")) != j.ID || bare(str(row, "ownerUserId")) != j.OwnerUserID || owner != j.OwnerUserID ||
		!sameOrganization(str(row, "accountId"), j.AccountID) {
		return errors.New("campaigns: automation enrollment scope changed")
	}
	actor := memql.ContextWithFreshRead(forOrganization(phase, "journeys", str(row, "ownerUserId"), j.AccountID))
	if err = w.requireJourneyOrganization(actor, j.AccountID); err != nil {
		var held sendHeld
		if errors.As(err, &held) {
			// Made inactive since the scan: the step waits, and the drain says
			// why on the automation.
			return nil
		}
		return err
	}

	index := min(max(integer(row, "stepIndex"), 0), len(j.Steps))
	for i, step := range j.Steps {
		if step.ID == str(row, "stepId") {
			index = i
			break
		}
	}
	recipient, found, err := w.store.RecipientByID(actor, bare(str(row, "recipientId")))
	if err != nil {
		return err
	}
	exitReason := ""
	switch {
	case !found:
		exitReason = "removed"
	case id != journeyEnrollmentID(j.ID, recipient.ID, recipient.JoinedAt):
		exitReason = "membership renewed"
	case !sameOrganization(j.AccountID, recipient.AccountID) || EmailDigest(recipient.Email) != str(row, "emailDigest"):
		exitReason = "address changed"
	case recipient.SubscriptionStatus == "unsubscribed" || recipient.SubscriptionStatus == "bounced" || recipient.SubscriptionStatus == "complained":
		exitReason = recipient.SubscriptionStatus
	case j.newsletter() && recipient.ConfirmedAt.IsZero():
		exitReason = "not confirmed"
	}
	if exitReason == "" {
		_, suppressed, err := w.store.SuppressionForSend(system, j.AccountID, str(row, "emailDigest"))
		if err != nil {
			return err
		}
		if suppressed {
			exitReason = "suppressed"
		}
	}
	var step journeyStep
	if index < len(j.Steps) {
		step = j.Steps[index]
	}

	// write changes the run, at its step unless the patch names another, as a
	// version after the one read.
	write := func(patch map[string]any) error {
		patch["enrollmentId"] = id
		patch["versionTime"] = memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano)
		if _, ok := patch["stepIndex"]; !ok {
			patch["stepIndex"] = index
		}
		return w.lockedWrite(system, hold, "advanceJourneyEnrollment", id, j.AccountID, patch)
	}
	// A due run whose step is not the one its scan found -- another pass moved
	// it on, or an edit removed its step -- is not stepped under these keys,
	// whose receipt key is the scanned step's: nothing is ever sent under a
	// receipt key the step did not take. It is written back due now, at its own
	// step as it was, or, its step gone, at the step now at its index with no
	// attempt spent, and the next pass takes that step's keys.
	if step.ID != "" && step.ID != stepID {
		patch := map[string]any{"stepId": step.ID, "nextAt": w.nowUTC().Format(time.RFC3339Nano), "status": "active", "attempts": 0}
		if step.ID == str(row, "stepId") {
			patch["status"], patch["attempts"] = str(row, "status"), integer(row, "attempts")
		}
		return write(patch)
	}
	// advance moves the run to its next step, due after delay; past its last
	// step with nothing to wait for, the run is completed.
	advance := func(delay time.Duration) error {
		next, nextID, status := index+1, "", "active"
		if next < len(j.Steps) {
			nextID = j.Steps[next].ID
		} else if delay == 0 {
			status = "completed"
		}
		patch := map[string]any{"stepIndex": next, "stepId": nextID, "status": status, "nextAt": w.nowUTC().Add(delay).Format(time.RFC3339Nano), "attempts": 0, "lastError": ""}
		if status == "completed" {
			patch["completedAt"] = w.nowUTC().Format(time.RFC3339Nano)
		}
		return write(patch)
	}
	// noteJourney says on the automation, where its owner reads it, why its
	// sends wait or failed -- or clears that once one goes out. It writes only
	// a change: the automation's revision is what a person's next edit is
	// checked against.
	noteJourney := func(lastError string) error {
		if j.LastError == lastError {
			return nil
		}
		return w.journeyWrite(system, hold, "recordJourneyDrain", j.AccountID, map[string]any{
			"journeyId": j.ID, "lastError": lastError, "versionTime": memql.VersionTimeAfter(j.Revision, w.nowUTC()).Format(time.RFC3339Nano),
		})
	}
	// holdStep leaves the step where it is, due again after delay, spending no
	// attempt.
	holdStep := func(delay time.Duration, reason string) error {
		return write(map[string]any{"status": "active", "attempts": integer(row, "attempts"), "lastError": reason, "nextAt": w.nowUTC().Add(delay).Format(time.RFC3339Nano)})
	}
	// unconfirmed handles a send that may have been accepted: it is never
	// handed over again while nothing says it was not. It waits for the
	// provider's record of the submission, and gives the step up once a day has
	// passed since its attempt without an answer -- at once when there is no
	// record to wait for.
	unconfirmed := func(attemptedAt time.Time, recorded bool) error {
		reason := unconfirmedSendReason
		switch {
		case !recorded:
			reason = unrecordedSendReason
		case attemptedAt.IsZero() || w.nowUTC().Before(attemptedAt.Add(journeyConfirmLimit)):
			return holdStep(journeyUncertainRetry, uncertainSendReason)
		}
		if err := write(map[string]any{"status": "failed", "attempts": integer(row, "attempts"), "lastError": reason}); err != nil {
			return err
		}
		return noteJourney(reason)
	}
	// allWait says that what the send waits for is no matter of this person's.
	allWait := false
	// fail settles a send that did not go. A held send is asked for before
	// anything else that would read it as an invalid argument.
	fail := func(sendErr error) error {
		if errors.Is(sendErr, errJourneyNotActive) {
			return nil // Turned off since the step began: it waits, untouched, for the automation.
		}
		if errors.Is(sendErr, errCampaignRateLimited) || memql.IsWriteGateBusy(sendErr) || phase.Err() != nil {
			return sendErr
		}
		// A provider that has enough mail says nothing about this person: the
		// step waits as asked and spends no attempt, and so do all newsletters,
		// whichever email it was.
		if wait, throttled := email.IsThrottled(sendErr); throttled {
			allWait = true
			return holdStep(w.restNewsletters(wait), throttledSendReason)
		}
		if isUndecided(sendErr) {
			// Nothing was attempted, so it is tried again on the next pass.
			return sendErr
		}
		// Configuration an owner can fix holds the step without spending an
		// attempt, however long the fix takes.
		var held sendHeld
		if errors.As(sendErr, &held) {
			allWait = true
			if err := holdStep(journeyHeldRetry, held.reason); err != nil {
				return err
			}
			return noteJourney(held.reason)
		}
		var uncertain uncertainSend
		if errors.As(sendErr, &uncertain) {
			return unconfirmed(w.nowUTC(), uncertain.recorded)
		}
		attempts := integer(row, "attempts") + 1
		status := "active"
		// The same message again gets the same refusal: a newsletter does not
		// spend its pace on it.
		if attempts >= w.maxAttempts || j.newsletter() && email.IsPermanent(sendErr) {
			status = "failed"
		}
		if err := write(map[string]any{"status": status, "attempts": attempts, "lastError": sendErr.Error(), "nextAt": w.nowUTC().Add(backoffFor(attempts)).Format(time.RFC3339Nano)}); err != nil {
			return err
		}
		if status == "failed" {
			return noteJourney(saidOfSeries(sendErr.Error()))
		}
		return nil
	}
	send := func() (map[string]any, error) {
		notSent := map[string]any{"advance": false, "skipped": false}
		args := map[string]any{"requestId": journeyRequestID(id, step.ID), "templateId": step.TemplateID, "recipientId": recipient.ID, "senderIdentityId": step.SenderIdentityID}
		opts := singleSend{emailDigest: str(row, "emailDigest"), confirm: step.Kind == "confirm", beforeAttempt: func(context.Context) error {
			// Read again inside this step's hold, right before the email is
			// handed over: an automation that is no longer on sends nothing.
			current, err := w.journeyByID(system, j.ID)
			if err != nil {
				return undecided(err)
			}
			if current == nil || str(current, "status") != "active" {
				return errJourneyNotActive
			}
			return nil
		}}
		if j.newsletter() {
			opts.newsletter, opts.revision, opts.sentAs, opts.tracked, opts.pace = j.ID, step.TemplateRevision, step.SentAs, step.Tracked, w.newsletterPace
		}
		// The receipt is the one whose key the step holds: the same bare owner
		// and, the run being at the scanned step, the same request.
		receipt, err := singleSendReceiptFor(owner, args, opts)
		if err != nil {
			return nil, err
		}
		receipt.hold = hold
		nodes, err := w.sendToRecipientHeld(actor, args, receipt, opts)
		if err != nil {
			return notSent, fail(err)
		}
		var result map[string]any
		if len(nodes) != 1 {
			return nil, errors.New("campaigns: a step's send answered nothing")
		}
		if err := json.Unmarshal(nodes[0].Payload, &result); err != nil {
			return nil, err
		}
		if result["uncertain"] == true {
			return notSent, unconfirmed(templateTime(result["attemptedAt"]), result["recorded"] != false)
		}
		if result["sent"] == true {
			// The automation's email goes out: whatever it said was wrong is
			// not.
			if err := noteJourney(""); err != nil && w.logger != nil {
				w.logger.Warn("campaigns: an automation's last error could not be cleared after a send", "journey", j.ID, "error", errorClass(err))
			}
		}
		return map[string]any{"advance": result["sent"] == true, "skipped": result["skipped"] == true}, nil
	}

	_, err = workflowhost.Run(phase, "campaignJourneyStepWorkflow", map[string]any{
		"kind": step.Kind, "finished": index >= len(j.Steps), "exitReason": exitReason,
		"subscription": recipient.SubscriptionStatus, "waiting": str(row, "status") == "waiting",
	}, workflowhost.Options{Logger: w.logger, Operations: map[string]workflowhost.Operation{
		"campaignJourneyExit": func(_ context.Context, a map[string]any) (any, error) {
			return nil, write(map[string]any{"status": "exited", "exitReason": str(a, "reason"), "completedAt": w.nowUTC().Format(time.RFC3339Nano)})
		},
		"campaignJourneyComplete": func(context.Context, map[string]any) (any, error) {
			return nil, write(map[string]any{"status": "completed", "completedAt": w.nowUTC().Format(time.RFC3339Nano)})
		},
		"campaignJourneyAdvance": func(context.Context, map[string]any) (any, error) { return nil, advance(0) },
		"campaignJourneyWait":    func(context.Context, map[string]any) (any, error) { return nil, advance(step.wait()) },
		"campaignJourneyAwaitConfirmation": func(context.Context, map[string]any) (any, error) {
			return nil, write(map[string]any{"status": "waiting", "nextAt": w.nowUTC().Add(time.Duration(step.TimeoutDays) * 24 * time.Hour).Format(time.RFC3339Nano), "lastError": "", "attempts": 0})
		},
		"campaignJourneySend": func(context.Context, map[string]any) (any, error) { return send() },
	}})
	if err == nil && allWait && j.newsletter() {
		return errNewsletterHeld
	}
	return err
}

// journeyEnrollLag is how far before the newest enrollment's trigger a scan of
// the people who joined, or confirmed, looks back: a membership written a
// little out of order is still read, and one read twice is enrolled once,
// under its run's id.
const journeyEnrollLag = 2 * time.Minute

// errScanRepeated stops a scan whose engine named a cursor it had named
// before: following it would read the same pages again and again.
var errScanRepeated = errors.New("automation scan repeated a cursor")

// sweepCounts is what one pass of the drain did: the archived automations it
// read to retire, the automations that are on it took, and how many of those
// failed.
type sweepCounts struct{ Retiring, Active, Failed int }

// journeySweepEvery is how often the schedule starts a pass of the drain
// (sweepEmailJourneys in automations.memql).
const journeySweepEvery = 30 * time.Second

// journeyPassLimit is how long one pass of the drain may run. A scheduled run
// has no deadline of its own, and while a pass runs, @mode(single) skips the
// schedule's next firings on its node, which keeps the lease while it lives: a
// pass stuck on a read would stop every automation's sending until that node
// restarted. Five minutes is C1's sweepPassLimit, and ten of the schedule's
// periods. The pass's scans, retirements and enrollments end with it; after it
// no step starts, and a step started before it runs on to its own
// stepPhaseCeiling (runJourney). What a pass leaves waits for the next.
const journeyPassLimit = 5 * time.Minute

// handleJourneySweep is campaignJourneySweep: one pass of the drain, for the
// schedule alone. A caller that is not the instance's own work with internal
// origin is refused before anything is read: every organization's automations
// are the pass's to step. The pass runs as the instance.
func (w *Worker) handleJourneySweep(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || !ac.Synthetic {
		return nil, fmt.Errorf("%w: running email journeys requires the schedule", memql.ErrCapabilityNotHeld)
	}
	instance, err := asInstance(ctx, "journeys")
	if err != nil {
		return nil, err
	}
	if err := w.forgetAddresses(instance); err != nil && w.logger != nil {
		w.logger.Warn("campaigns: what automations said before could not be looked through; the next pass does", "error", errorClass(err))
	}
	counts, err := w.drainJourneys(instance)
	if err != nil {
		return nil, err
	}
	return resultNode("campaignJourneySweep", map[string]any{"retiring": counts.Retiring, "active": counts.Active, "failed": counts.Failed})
}

// drainJourneys is one pass of the drain, on ctx, the instance's: through the
// template campaignJourneyDrainWorkflow it retires each archived automation
// its scan reads (retireJourney), then runs each automation that is on
// (runJourney). The template chooses the order and goes on past an automation
// that fails; the four operations it calls are bound for this pass alone, and
// each names an automation by an id its own scan read. Each scan of
// automations reads at most journeyDuePages pages. An automation that fails is
// logged and counted; only a scan's own failure stops the pass, and is
// answered.
//
// The pass runs on a context that ends after journeyPassLimit (w.passLimit,
// when set). Its scans, retirements and enrollments stop with it, the template
// starts no operation after it, and a pass whose time has run out answers that
// error.
func (w *Worker) drainJourneys(ctx context.Context) (sweepCounts, error) {
	pass, cancel := context.WithTimeout(ctx, cmp.Or(w.passLimit, journeyPassLimit))
	defer cancel()
	var counts sweepCounts
	scanned := map[string]map[string]any{}
	read := func(op string, count *int) workflowhost.Operation {
		return func(ctx context.Context, _ map[string]any) (any, error) {
			// Newsletters last: an automation's email never waits behind one.
			ids, newsletters := []string{}, []string{}
			note := func(row map[string]any) error {
				key := op + ":" + bare(str(row, "id"))
				scanned[key] = row
				if isNewsletter(row) {
					newsletters = append(newsletters, key)
				} else {
					ids = append(ids, key)
				}
				return nil
			}
			err := w.scanPages(ctx, op, nil, journeyDuePages, note)
			if err == nil && op == "activeJourneys" && auth.AppNow(appName) == auth.AppOff {
				err = w.scanPages(ctx, "journeysToClose", nil, journeyDuePages, note)
			}
			if err != nil {
				return nil, err
			}
			ids = append(ids, newsletters...)
			*count = len(ids)
			return ids, nil
		}
	}
	operate := func(op string, take func(context.Context, map[string]any) error) workflowhost.Operation {
		return func(ctx context.Context, args map[string]any) (any, error) {
			key := str(args, "id")
			row, ok := scanned[key]
			if !ok || !strings.HasPrefix(key, op+":") {
				return nil, errors.New("automation outside this scan")
			}
			if err := take(ctx, row); err != nil {
				counts.Failed++
				if w.logger != nil {
					w.logger.Warn("campaigns: an automation's pass failed", "journey", bare(str(row, "id")), "error", errorClass(err))
				}
				// The template goes on past it (on error continue), and the
				// Engine logs what it is handed through w.logger: the class
				// alone, as the line above.
				return nil, errors.New(errorClass(err))
			}
			return nil, nil
		}
	}
	_, err := workflowhost.Run(pass, "campaignJourneyDrainWorkflow", nil, workflowhost.Options{Logger: w.logger, Operations: map[string]workflowhost.Operation{
		"campaignJourneysToRetire": read("journeysToRetire", &counts.Retiring),
		"campaignActiveJourneys":   read("activeJourneys", &counts.Active),
		"campaignRetireJourney":    operate("journeysToRetire", w.retireJourney),
		"campaignRunJourney":       operate("activeJourneys", w.runJourney),
	}})
	if err == nil {
		err = pass.Err()
	}
	return counts, err
}

// runJourney takes one pass of an automation that is on, as its scan found it:
// it enrolls the people who joined its audience, or confirmed, since its
// newest enrollment (enrollJourney), under the automation's key, and releases
// the key; then it takes each due run one step (advanceEnrollment), which
// takes its own keys and reads the run again. A run's failure is logged, and
// the next run is taken. At the first run the node's send rate refuses, the
// pass leaves the automation's other due runs for the next pass, and says so
// once: the rate is the node's, so every later step would be refused too. It
// leaves a newsletter's others at the first that is held, too: they would be
// held alike, and the next pass asks about one of them. A pass reads at most
// journeyDuePages pages of due runs. runJourney answers an error for its own
// reads and writes alone.
//
// Once the pass's time is up (journeyPassLimit), it is as at the send rate: no
// step starts, the automation's other due runs wait for the next pass, and the
// node says so once. A step that started is handed a context the pass's end
// does not cancel, and runs on to its own stepPhaseCeiling: cut mid-send, its
// email would be left in doubt.
//
// When the instance no longer has this app the automation is paused instead
// (closeJourney), and a pass that is under way starts no further step.
func (w *Worker) runJourney(ctx context.Context, scanned map[string]any) error {
	id := bare(str(scanned, "id"))
	if auth.AppNow(appName) == auth.AppOff {
		return w.closeJourney(ctx, id)
	}
	if w.hold == nil {
		return errors.New("campaigns: write coordination is unavailable, so no automation is run")
	}
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(id))
	if err != nil {
		return err
	}
	on, err := w.enrollJourney(ctx, hold, id)
	hold.Release()
	if err != nil || !on {
		return err
	}
	if isNewsletter(scanned) {
		if ended, err := w.finishNewsletter(ctx, id); err != nil || ended {
			return err
		}
	}
	err = w.scanPages(ctx, "dueEnrollmentsForJourney", map[string]any{"journeyId": id, "dueAt": w.nowUTC().Format(time.RFC3339Nano)}, journeyDuePages, func(row map[string]any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if auth.AppNow(appName) == auth.AppOff {
			return errAppEnded
		}
		err := w.advanceEnrollment(context.WithoutCancel(ctx), id, row)
		if errors.Is(err, errCampaignRateLimited) || errors.Is(err, errNewsletterHeld) {
			return err
		}
		if err != nil && w.logger != nil {
			w.logger.Warn("campaigns: a run's step failed; it waits for the next pass", "journey", id, "enrollment", bare(str(row, "id")), "error", errorClass(err))
		}
		return nil
	})
	if errors.Is(err, errNewsletterHeld) {
		return nil // It says why itself, where its owner reads it.
	}
	if errors.Is(err, errCampaignRateLimited) {
		if w.logger != nil {
			w.logger.Info("campaigns: this node's send rate is spent; the automation's other due runs wait for the next pass", "journey", id)
		}
		return nil
	}
	if errors.Is(err, errAppEnded) {
		return nil
	}
	if err != nil && ctx.Err() != nil {
		if w.logger != nil {
			w.logger.Warn("campaigns: this pass's time is up; the automation's other due runs wait for the next pass", "journey", id)
		}
		return nil
	}
	return err
}

// errAppEnded ends the due runs of a pass during which the instance lost this app.
var errAppEnded = errors.New("campaigns: the instance no longer has this app")

// journeyClosed is why such an automation is paused, for whoever looks at it.
const journeyClosed = "This was paused because the instance no longer had Campaigns. Turn it on again to go on from then."

// closeJourney pauses an automation that is on, under its key, when the
// instance no longer has this app, and notes when. On one that a person had
// paused it notes that alone. Its people stay where they are in it, and whoever
// joined since the last pass is enrolled first: later only those who join from
// then on are. Only somebody who may send turns it on again (setJourneyState).
func (w *Worker) closeJourney(ctx context.Context, id string) error {
	if w.hold == nil {
		return errors.New("campaigns: write coordination is unavailable, so no automation is paused")
	}
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(id))
	if err != nil {
		return err
	}
	defer hold.Release()
	if _, err := w.enrollJourney(ctx, hold, id); err != nil {
		return err
	}
	row, err := w.journeyByID(ctx, id)
	if err != nil || row == nil {
		return err
	}
	now := w.nowUTC()
	values := map[string]any{
		"journeyId": id, "status": "paused", "closedAt": now.Format(time.RFC3339Nano),
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), now).Format(time.RFC3339Nano),
	}
	switch status := str(row, "status"); {
	case status == "active":
		values["lastError"] = journeyClosed
	case status != "paused" || !templateTime(row["closedAt"]).IsZero():
		return nil
	}
	return w.journeyWrite(ctx, hold, "setJourneyStatus", bare(str(row, "accountId")), values)
}

// moveWaits moves the waits of the automation j, under its key, which hold
// holds, once it is on again after the instance had not this app: by the time
// from j.ClosedAt until then, so that each goes on where it was and nobody is
// sent at once what became due meanwhile. A run that was written since it
// closed is moved already, or is due when somebody said so. The first page is
// read again and again, since a run that is moved is the newest. Then nothing
// is left to move, and j no longer says when it closed.
func (w *Worker) moveWaits(ctx context.Context, hold gateHold, j journeyRow) error {
	pause := j.ActivatedAt.Sub(j.ClosedAt)
	for moved := true; moved; {
		if err := ctx.Err(); err != nil {
			return err
		}
		open, _, err := w.store.serverPage(ctx, "openEnrollmentsForJourney", map[string]any{"journeyId": j.ID}, "")
		if err != nil {
			return err
		}
		moved = false
		for _, scanned := range open {
			enrollment := bare(str(scanned, "id"))
			runs, err := w.store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": enrollment})
			if err != nil {
				return err
			}
			if len(runs) == 0 || str(runs[0], "status") != "active" && str(runs[0], "status") != "waiting" {
				continue
			}
			version, due := templateTime(runs[0]["createdAt"]), templateTime(runs[0]["nextAt"])
			if !version.Before(j.ClosedAt) || due.IsZero() {
				continue
			}
			if err := w.lockedWrite(ctx, hold, "nudgeJourneyEnrollment", enrollment, j.AccountID, map[string]any{
				"enrollmentId": enrollment, "nextAt": due.Add(pause).UTC().Format(time.RFC3339Nano),
				"versionTime": memql.VersionTimeAfter(version, w.nowUTC()).Format(time.RFC3339Nano),
			}); err != nil {
				return err
			}
			moved = true
		}
	}
	return w.journeyWrite(ctx, hold, "setJourneyStatus", j.AccountID, map[string]any{
		"journeyId": j.ID, "status": "active", "closedAt": nil,
		"versionTime": memql.VersionTimeAfter(j.Revision, w.nowUTC()).Format(time.RFC3339Nano),
	})
}

// enrollJourney enrolls the new people of the automation id, under its key,
// which hold holds, and reports whether the automation is on, so its due runs
// are to be stepped. It reads the automation again under the key, fresh: one
// no longer on, or with no steps, no owner or no time it was turned on, is
// left alone. The organization's state is asked; while it is not active nobody
// is enrolled or mailed, and the automation says why, once. The people are
// scanned to the end, from the newest enrollment's trigger less
// journeyEnrollLag and never before the automation was turned on, and each one
// not enrolled yet is enrolled at the first step, due now, on the owner's
// record: a run's id comes from the automation, the person and when their
// membership began, so a person read twice, or by two nodes, is enrolled once.
// The scan stops at its first failed write, and the next pass looks back only
// as far as the newest enrollment's trigger less journeyEnrollLag. The scan
// reads the people in the order their rows were last written (row.createdAt),
// not by trigger: after a backlog, a resumed automation for example, a pass can
// enroll a person who joined later and then fail on one who joined earlier and
// whose row was written since, and the next look-back can start after that
// person, who is then never enrolled. The gap is known: it is the source's
// behaviour, carried to the owner.
func (w *Worker) enrollJourney(ctx context.Context, hold gateHold, id string) (bool, error) {
	row, err := w.journeyByID(ctx, id)
	if err != nil || row == nil {
		return false, err
	}
	j, err := journeyFromRow(row)
	if err != nil {
		return false, err
	}
	// An automation with no owner is never run: its runs, and the receipts of
	// their sends, name the owner.
	if j.Status != "active" || len(j.Steps) == 0 || j.OwnerUserID == "" || j.ActivatedAt.IsZero() {
		return false, nil
	}
	if !j.ClosedAt.IsZero() {
		if err := w.moveWaits(ctx, hold, j); err != nil {
			return false, err
		}
		if row, err = w.journeyByID(ctx, id); err != nil || row == nil {
			return false, err
		}
		if j, err = journeyFromRow(row); err != nil {
			return false, err
		}
	}
	actor := memql.ContextWithFreshRead(forOrganization(ctx, "journeys", str(row, "ownerUserId"), j.AccountID))
	if err := w.requireJourneyOrganization(actor, j.AccountID); err != nil {
		var held sendHeld
		if !errors.As(err, &held) {
			return false, err
		}
		// The people already in the automation wait where they are, spending
		// nothing.
		if j.LastError == held.reason {
			return false, nil
		}
		return false, w.journeyWrite(ctx, hold, "recordJourneyDrain", j.AccountID, map[string]any{
			"journeyId": id, "lastError": held.reason, "versionTime": memql.VersionTimeAfter(j.Revision, w.nowUTC()).Format(time.RFC3339Nano),
		})
	}
	// A newsletter's people were enrolled when it was confirmed.
	if j.newsletter() {
		return true, nil
	}
	since, err := w.enrollSince(ctx, j)
	if err != nil {
		return false, err
	}
	query, field := "audienceJoinersSince", "joinedAt"
	if j.Trigger.Kind == "confirmed" {
		query, field = "audienceConfirmationsSince", "confirmedAt"
	}
	err = w.scanPages(ctx, query, map[string]any{"audienceId": j.Trigger.AudienceID, "since": since.UTC().Format(time.RFC3339Nano)}, 0, func(person map[string]any) error {
		triggered := templateTime(person[field])
		if !sameOrganization(j.AccountID, str(person, "accountId")) || triggered.IsZero() || triggered.Before(j.ActivatedAt) {
			return nil
		}
		// Whose consent a run mails is never guessed: a person with no
		// address digest is not enrolled.
		digest := str(person, "emailDigest")
		if digest == "" {
			return nil
		}
		recipient := bare(str(person, "id"))
		enrollment := journeyEnrollmentID(id, recipient, templateTime(person["joinedAt"]))
		existing, err := w.store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": enrollment})
		if err != nil || len(existing) > 0 {
			return err
		}
		return w.lockedWrite(actor, hold, "enrollJourneyRecipient", enrollment, j.AccountID, map[string]any{
			"enrollmentId": enrollment, "accountId": accountRef(j.AccountID), "journeyId": id, "recipientId": recipient,
			"emailDigest": digest, "stepId": j.Steps[0].ID, "enrolledAt": w.nowUTC().Format(time.RFC3339Nano),
			"triggeredAt": triggered.UTC().Format(time.RFC3339Nano),
		})
	})
	return err == nil, err
}

// enrollSince is where the scan of the people who joined the automation j, or
// confirmed, starts: its newest run's trigger less journeyEnrollLag, and never
// before j was turned on. A person who joined, or confirmed, before it is no
// longer read; a move enrolls that person itself (move.go).
func (w *Worker) enrollSince(ctx context.Context, j journeyRow) (time.Time, error) {
	newest, err := w.store.serverRows(ctx, "newestJourneyEnrollment", map[string]any{"journeyId": j.ID})
	if err != nil {
		return time.Time{}, err
	}
	since := j.ActivatedAt
	if len(newest) > 0 {
		if at := templateTime(newest[0]["triggeredAt"]).Add(-journeyEnrollLag); at.After(since) {
			since = at
		}
	}
	return since, nil
}

// retireJourney ends the runs of an archived automation, as its scan found it.
// Under the automation's key, the one every step takes, so no step sends while
// its runs are ended, it reads the automation again, fresh, and leaves it
// alone unless it is archived and not retired yet. Each open run (active or
// waiting) is read again, fresh, and exits automation retired; once a read
// finds none open, the automation is marked retired. A pass ends the runs of
// at most journeyDuePages pages; the others wait for the next pass.
func (w *Worker) retireJourney(ctx context.Context, scanned map[string]any) error {
	id := bare(str(scanned, "id"))
	if w.hold == nil {
		return errors.New("campaigns: write coordination is unavailable, so no automation is retired")
	}
	hold, err := w.hold(context.WithoutCancel(ctx), journeyLock(id))
	if err != nil {
		return err
	}
	defer hold.Release()
	row, err := w.journeyByID(ctx, id)
	if err != nil || row == nil {
		return err
	}
	if str(row, "status") != "archived" || !templateTime(row["retiredAt"]).IsZero() {
		return nil
	}
	account := bare(str(row, "accountId"))
	for range journeyDuePages {
		open, _, err := w.store.serverPage(ctx, "openEnrollmentsForJourney", map[string]any{"journeyId": id}, "")
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return w.journeyWrite(ctx, hold, "recordJourneyDrain", account, map[string]any{
				"journeyId": id, "retiredAt": w.nowUTC().Format(time.RFC3339Nano),
				"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
			})
		}
		for _, scannedRun := range open {
			enrollment := bare(str(scannedRun, "id"))
			runs, err := w.store.serverRows(ctx, "journeyEnrollmentById", map[string]any{"enrollmentId": enrollment})
			if err != nil {
				return err
			}
			if len(runs) == 0 || str(runs[0], "status") != "active" && str(runs[0], "status") != "waiting" {
				continue
			}
			if err := w.lockedWrite(ctx, hold, "advanceJourneyEnrollment", enrollment, account, map[string]any{
				"enrollmentId": enrollment, "stepIndex": integer(runs[0], "stepIndex"), "status": "exited", "exitReason": "automation retired",
				"completedAt": w.nowUTC().Format(time.RFC3339Nano),
				"versionTime": memql.VersionTimeAfter(templateTime(runs[0]["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// scanPages reads the pages of the server-only query op, fresh and from the
// first, as ctx's actor, and hands each row to each, for at most pages pages,
// or to the end when pages is 0. It stops at the first error each answers. A
// cursor the engine named before in the scan is errScanRepeated.
func (w *Worker) scanPages(ctx context.Context, op string, args map[string]any, pages int, each func(map[string]any) error) error {
	cursor, seen := "", map[string]bool{}
	for page := 0; pages == 0 || page < pages; page++ {
		rows, next, err := w.store.serverPage(ctx, op, args, cursor)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := each(row); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		if seen[next] {
			return errScanRepeated
		}
		seen[next], cursor = true, next
	}
	return nil
}
