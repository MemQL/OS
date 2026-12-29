package campaigns

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/email"
)

// journey_retry.go -- a run that failed can be started again by the person who
// runs the automation. Retry only puts the enrollment back where the drain
// finds it: every exit rule still applies there, so an unsubscribed or
// suppressed person leaves instead of being mailed. A run whose email may have
// gone is not started again: nothing may send it twice.

// stepPhaseCeiling bounds the work one run's locks are held for: the retry's
// reset of a run here, and a step of the drain.
const stepPhaseCeiling = 2 * time.Minute

// handleRetryEnrollments starts failed runs of one automation again: back to
// active, due now, with no attempt spent and no error. An empty enrollmentIds
// means every failed run. Anything that is not failed is left alone, and so is
// a failed run whose email may have gone, which the answer counts as
// unconfirmed beside the runs it retried.
func (w *Worker) handleRetryEnrollments(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ctx = memql.ContextWithFreshRead(ctx)
	id := bare(argString(args, "journeyId"))
	if !templateIDPattern.MatchString(id) {
		return nil, refusal(selectAutomation)
	}
	if w.hold == nil {
		return nil, errors.New(selectAutomation)
	}
	chosen, err := retryEnrollmentIDs(args["enrollmentIds"])
	if err != nil {
		return nil, err
	}
	row, err := w.journeyByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errNoJourney
	}
	j, err := journeyFromRow(row)
	if err != nil {
		return nil, err
	}
	if err = w.requireJourneyOrganization(ctx, j.AccountID); err != nil {
		return nil, err
	}
	// The engine asks the builtin's part of the caller's session role only, and
	// the guard asks none of the instance's resets below: the send part in the
	// automation's own organization is asked here, before any run is looked for.
	if err = w.requirePart(ctx, j.AccountID, sendPart); err != nil {
		return nil, err
	}
	if j.Status == "archived" {
		return nil, errJourneyArchived
	}
	// The runs are read and reset as the instance: they are the journey
	// owner's rows, not the caller's, and the caller has been judged by their
	// own read of the automation, their right to send in its organization and
	// their send part there.
	system, err := asInstance(ctx, "journeys")
	if err != nil {
		return nil, err
	}
	failed := []map[string]any{}
	cursor := ""
	for {
		rows, next, err := w.store.serverPage(system, "failedEnrollmentsForJourney", map[string]any{"journeyId": id}, cursor)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if len(chosen) == 0 || chosen[bare(str(r, "id"))] {
				failed = append(failed, r)
			}
		}
		if next == "" {
			break
		}
		if next == cursor {
			return nil, errors.New("failed enrollment scan repeated a cursor")
		}
		cursor = next
	}
	retried, unconfirmed := 0, 0
	reasons := map[string]bool{}
	for _, scanned := range failed {
		reset, mayHaveGone, err := w.retryEnrollment(ctx, j, scanned)
		if err != nil {
			return nil, err
		}
		switch {
		case reset:
			retried++
			reasons[str(scanned, "lastError")], reasons[saidOfSeries(str(scanned, "lastError"))] = true, true
		case mayHaveGone:
			unconfirmed++
		}
	}
	if retried > 0 {
		if err = w.clearRetriedJourneyError(ctx, system, j.ID, reasons); err != nil {
			return nil, err
		}
	}
	return resultNode("campaignRetryEnrollments", map[string]any{"retried": retried, "unconfirmed": unconfirmed})
}

// addressPattern finds an address in what a provider says.
var addressPattern = regexp.MustCompile(`[^\s<>"'` + "`" + `,;:()]+@[^\s<>"'` + "`" + `,;:()]+`)

// saidOfSeries is why a run failed as the automation says it. Whoever sees the
// automation reads that, so where places decide it names no address.
func saidOfSeries(why string) string {
	if discovery.NeedsDataRight() {
		return why
	}
	return addressPattern.ReplaceAllString(why, "[address]")
}

// sendFailed begins what a run says of an email that the provider refused. An automation that
// waits says why in the app's own words, which name nobody the email is for, and may name the
// sender.
const sendFailed = "campaigns.sendToRecipient: "

// forgetAddresses takes the addresses out of what automations have said of failed emails
// (saidOfSeries), where places decide: one that failed before that said it whole. ctx is the
// instance's. Each is written under its key, and one whose key is busy is left for the next
// pass.
func (w *Worker) forgetAddresses(ctx context.Context) error {
	if discovery.NeedsDataRight() {
		return nil
	}
	says := func(row map[string]any) (string, bool) {
		was := str(row, "lastError")
		is := saidOfSeries(was)
		return is, is != was && strings.HasPrefix(was, sendFailed)
	}
	var ids []string
	if err := w.scanPages(ctx, "journeysSayingAnAddress", nil, 0, func(row map[string]any) error {
		if _, changes := says(row); changes {
			ids = append(ids, bare(str(row, "id")))
		}
		return nil
	}); err != nil {
		return err
	}
	forget := func(id string) error {
		hold, err := w.takeGate(ctx, journeyLock(id), errJourneyLocked)
		if errors.Is(err, errJourneyLocked) {
			return nil
		}
		if err != nil {
			return err
		}
		defer hold.Release()
		row, err := w.journeyByID(memql.ContextWithFreshRead(ctx), id)
		if err != nil || row == nil {
			return err
		}
		is, changes := says(row)
		if !changes {
			return nil
		}
		return w.journeyWrite(ctx, hold, "recordJourneyDrain", str(row, "accountId"), map[string]any{"journeyId": id, "lastError": is,
			"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano)})
	}
	var failed error
	for _, id := range ids {
		failed = errors.Join(failed, forget(id))
	}
	return failed
}

// clearRetriedJourneyError clears the automation's error once a retry has
// restarted the runs it describes and none is failed any more. The drain clears
// it when an email goes out, but a restarted run can also leave without one (the
// person unsubscribed), and then nothing would. A failed run's error and the
// automation's are the same text, but for an address (saidOfSeries); an error that is not a restarted run's own
// (why sends wait, say) is the drain's to keep, and a run that fails again notes
// its reason again. It reads the automation and its failed runs under the
// journey gate the drain notes the error under.
//
// A gate that is busy (a drain step holds it) leaves the error, which the drain
// clears when it next sends, and the node logs that it was left. The runs are
// started again, which is what the caller asked, so the call answers that:
// told to try again, the caller would find nothing failed, and the error would
// stay.
func (w *Worker) clearRetriedJourneyError(ctx, system context.Context, id string, reasons map[string]bool) error {
	hold, err := w.takeGate(context.WithoutCancel(ctx), journeyLock(id), errJourneyLocked)
	if errors.Is(err, errJourneyLocked) {
		if w.logger != nil {
			w.logger.Warn("campaigns: a retry could not clear the automation error; its lock was busy", "journey", id)
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer hold.Release()
	row, err := w.journeyByID(system, id)
	if err != nil || row == nil {
		return err
	}
	if said := str(row, "lastError"); said == "" || !reasons[said] {
		return nil
	}
	left, _, err := w.store.serverPage(system, "failedEnrollmentsForJourney", map[string]any{"journeyId": id}, "")
	if err != nil || len(left) > 0 {
		return err
	}
	return w.journeyWrite(system, hold, "recordJourneyDrain", str(row, "accountId"), map[string]any{"journeyId": id, "lastError": "", "versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), w.nowUTC()).Format(time.RFC3339Nano)})
}

// retryEnrollmentIDs is the enrollments an operator named, bare. Nothing named
// means all of them.
func retryEnrollmentIDs(raw any) (map[string]bool, error) {
	ids := map[string]bool{}
	switch list := raw.(type) {
	case nil:
	case []string:
		for _, v := range list {
			ids[bare(v)] = true
		}
	case []any:
		for _, v := range list {
			s, ok := v.(string)
			if !ok {
				return nil, refusal("enrollmentIds must be a list of text")
			}
			ids[bare(s)] = true
		}
	default:
		return nil, refusal("enrollmentIds must be a list of text")
	}
	delete(ids, "")
	return ids, nil
}

// retryEnrollment resets one failed enrollment under the locks a step of the
// drain takes for it, in one hold and in the step's order: the journey's, the
// person's, the run's and the receipt's of its step. It reads the run again
// there, since it may have been retried or advanced since the scan, and asks
// the step's receipt whether its email may have gone (retryReceipt). reset
// says the run was started again; mayHaveGone that it was left failed because
// its email may have gone.
//
// A run that names no owner is left as it is: its step's receipt is kept under a
// key that the owner is part of.
func (w *Worker) retryEnrollment(ctx context.Context, j journeyRow, scanned map[string]any) (reset, mayHaveGone bool, err error) {
	id := bare(str(scanned, "id"))
	owner := bare(str(scanned, "ownerUserId"))
	if owner == "" {
		if w.logger != nil {
			w.logger.Warn("campaigns: a failed run names no owner; it is left failed", "journey", j.ID, "enrollment", id)
		}
		return false, false, nil
	}
	receiptID := singleSendReceiptID(owner, journeyRequestID(id, str(scanned, "stepId")))
	keys := []string{journeyLock(j.ID), recipientLock(bare(str(scanned, "recipientId"))), "campaign-journey:enrollment:" + id, singleSendLock(receiptID)}
	hold, err := w.hold(context.WithoutCancel(ctx), keys...)
	if errors.Is(err, memql.ErrWriteGateBusy) {
		if w.logger != nil {
			w.logger.Warn("campaigns: a run's locks are busy; it is left failed", "journey", j.ID, "enrollment", id)
		}
		return false, false, errJourneyLocked
	}
	if err != nil {
		return false, false, err
	}
	defer hold.Release()
	phase, end := context.WithTimeout(ctx, stepPhaseCeiling)
	defer end()
	system, err := asInstance(phase, "journeys")
	if err != nil {
		return false, false, err
	}
	rows, err := w.store.serverRows(system, "journeyEnrollmentById", map[string]any{"enrollmentId": id})
	if err != nil || len(rows) == 0 {
		return false, false, err
	}
	row := rows[0]
	if str(row, "status") != "failed" || bare(str(row, "journeyId")) != j.ID || !sameOrganization(str(row, "accountId"), j.AccountID) ||
		bare(str(row, "ownerUserId")) != owner || str(row, "stepId") != str(scanned, "stepId") {
		return false, false, nil
	}
	allowed, err := w.retryReceipt(phase, j, row, receiptID, hold)
	if err != nil || !allowed {
		return false, err == nil, err
	}
	now := w.nowUTC()
	err = w.lockedWrite(system, hold, "advanceJourneyEnrollment", id, j.AccountID, map[string]any{
		"enrollmentId": id, "stepId": str(row, "stepId"), "stepIndex": integer(row, "stepIndex"),
		"nextAt": now.Format(time.RFC3339Nano), "status": "active", "exitReason": "", "completedAt": "", "lastError": "", "attempts": 0,
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), now).Format(time.RFC3339Nano),
	})
	if err != nil {
		return false, false, err
	}
	return true, false, nil
}

// retryReceipt asks the receipt of a failed run's step what became of its
// email, as the step's own work for the automation's organization, on the record
// of the owner the step sent it for, and says whether the run may start again. It
// is read fresh, under the step's locks, which hold.
//
//   - No receipt: the step sent nothing. A complete one: its email went, and
//     the step replays it as sent; it is never touched. The run starts again.
//   - Otherwise the provider's record decides. Accepted: an attempting
//     receipt is completed and its delivery row settled as sent, and the run
//     starts again, to replay it. Not accepted: an attempting receipt is
//     marked failed, and the run starts again, to send it under the same
//     intent. Neither changes the intent.
//   - Unknown, or no record to ask: the email may have gone, and nothing may
//     send it again. The run is left failed, and the receipt as it is.
func (w *Worker) retryReceipt(phase context.Context, j journeyRow, run map[string]any, receiptID string, hold gateHold) (bool, error) {
	ctx := memql.ContextWithFreshRead(forOrganization(phase, "journeys", str(run, "ownerUserId"), j.AccountID))
	stored, err := w.store.sendReceipt(ctx, receiptID)
	if err != nil {
		return false, err
	}
	if stored == nil || str(stored, "status") == receiptComplete {
		return true, nil
	}
	receipt := &singleSendReceipt{
		id: receiptID, fingerprint: str(stored, "fingerprint"), accountID: str(stored, "accountId"),
		prior: templateTime(stored["createdAt"]), hold: hold,
	}
	outcome := w.priorOutcome(ctx, receipt)
	if outcome != email.OutcomeAccepted && outcome != email.OutcomeNotAccepted {
		return false, nil
	}
	if str(stored, "status") != receiptAttempting {
		return true, nil
	}
	recipientID := bare(str(run, "recipientId"))
	if outcome == email.OutcomeNotAccepted {
		return true, w.saveReceiptHeld(ctx, receipt, receiptFailed, nil)
	}
	if err := w.saveReceiptHeld(ctx, receipt, receiptComplete, map[string]any{"sent": true, "skipped": false, "recipientId": recipientID}); err != nil {
		return false, err
	}
	// The ledger says what the provider says, as a reconciled send's does.
	w.settleAcceptedDelivery(ctx, receipt, journeyRequestID(bare(str(run, "id")), str(run, "stepId")), recipientID)
	return true, nil
}
