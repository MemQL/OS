package campaigns

// journey.go -- the runs of an organization's email automations: how far one
// scan of them reads, the id of a person's run of one automation for one
// membership, and the request each step of a run sends its email under; and
// one step of one run, taken under its keys (advanceEnrollment).

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/automations/workflowhost"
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
// refused. The person and the send are read and made as the run's owner,
// borrowed exactly as the run stores it, after the owner's right to send in
// the automation's organization and the organization's state are asked again
// (an organization that is not active leaves the step where it is).
//
// The automation's template campaignJourneyStepWorkflow then chooses what the
// step does, from the run's facts, through six operations bound for this run
// alone: the person leaves (Exit), the run ends (Complete), it moves on
// (Advance, Wait), it waits for a confirmation (AwaitConfirmation), or the
// step's email is sent under its receipt (Send). Every write about the run is
// made while the hold says its keys are held.
//
// A run that names no owner is left as it is, and the node says so: its step's
// receipt is the owner's, and borrowing nobody would read and write it as
// whoever runs the step.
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
	// The owner is borrowed exactly as the run stores it: a receipt is read by
	// its writer's exact id, and the owner's retry borrows the same spelling
	// (retryReceipt). The bare form serves the comparisons and the receipt's id
	// alone.
	actor := memql.ContextWithFreshRead(ownerActorContext(phase, strings.TrimSpace(str(row, "ownerUserId")), j.AccountID))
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
	// fail settles a send that did not go. A held send is asked for before
	// anything else that would read it as an invalid argument.
	fail := func(sendErr error) error {
		if errors.Is(sendErr, errJourneyNotActive) {
			return nil // Turned off since the step began: it waits, untouched, for the automation.
		}
		if errors.Is(sendErr, errCampaignRateLimited) || memql.IsWriteGateBusy(sendErr) || phase.Err() != nil {
			return sendErr
		}
		if isUndecided(sendErr) {
			// Nothing was attempted. When the provider asked this delivery to
			// wait, the step waits as asked and spends nothing; anything else is
			// tried again on the next pass.
			if wait, throttled := email.IsThrottled(sendErr); throttled {
				return holdStep(max(wait, time.Second), throttledSendReason)
			}
			return sendErr
		}
		// Configuration an owner can fix holds the step without spending an
		// attempt, however long the fix takes.
		var held sendHeld
		if errors.As(sendErr, &held) {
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
		if attempts >= w.maxAttempts {
			status = "failed"
		}
		// A throttle is an attempt, retried no sooner than the provider asked.
		delay := backoffFor(attempts)
		if wait, throttled := email.IsThrottled(sendErr); throttled && wait > delay {
			delay = wait
		}
		if err := write(map[string]any{"status": status, "attempts": attempts, "lastError": sendErr.Error(), "nextAt": w.nowUTC().Add(delay).Format(time.RFC3339Nano)}); err != nil {
			return err
		}
		if status == "failed" {
			return noteJourney(sendErr.Error())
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
				w.logger.Warn("campaigns: an automation's last error could not be cleared after a send", "journey", j.ID, "error", err)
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
	return err
}
