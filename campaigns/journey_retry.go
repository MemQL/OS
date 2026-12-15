package campaigns

import (
	"context"
	"errors"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// journey_retry.go -- a run that failed can be started again by the person who
// runs the automation. Retry only puts the enrollment back where the drain
// finds it: every exit rule still applies there, so an unsubscribed or
// suppressed person leaves instead of being mailed.

// stepPhaseCeiling bounds the work one run's locks are held for: the retry's
// reset of a run here, and a step of the drain.
const stepPhaseCeiling = 2 * time.Minute

// handleRetryEnrollments starts failed runs of one automation again: back to
// active, due now, with no attempt spent and no error. An empty enrollmentIds
// means every failed run. Anything that is not failed is left alone.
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
	// the guard asks none of the instance's resets below: the manage part in the
	// automation's own organization is asked here, before any run is looked for.
	if err = w.requireManagePart(ctx, j.AccountID); err != nil {
		return nil, err
	}
	if j.Status == "archived" {
		return nil, errJourneyArchived
	}
	// The runs are read and reset as the instance: they are the journey
	// owner's rows, not the caller's, and the caller has been judged by their
	// own read of the automation, their right to send in its organization and
	// their manage part there.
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
	retried := 0
	reasons := map[string]bool{}
	for _, scanned := range failed {
		ok, err := w.retryEnrollment(ctx, j, scanned)
		if err != nil {
			return nil, err
		}
		if ok {
			retried++
			reasons[str(scanned, "lastError")] = true
		}
	}
	if retried > 0 {
		if err = w.clearRetriedJourneyError(ctx, system, j.ID, reasons); err != nil {
			return nil, err
		}
	}
	return resultNode("campaignRetryEnrollments", map[string]any{"retried": retried})
}

// clearRetriedJourneyError clears the automation's error once a retry has
// restarted the runs it describes and none is failed any more. The drain clears
// it when an email goes out, but a restarted run can also leave without one (the
// person unsubscribed), and then nothing would. A failed run's error and the
// automation's are the same text; an error that is not a restarted run's own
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

// retryEnrollment resets one failed enrollment under the locks the drain takes
// for it, reading it again there: it may have been retried or advanced since the
// scan. The locks are the drain's: the journey's, the person's and the run's, in
// that order.
func (w *Worker) retryEnrollment(ctx context.Context, j journeyRow, scanned map[string]any) (bool, error) {
	id := bare(str(scanned, "id"))
	owner := bare(str(scanned, "ownerUserId"))
	keys := []string{journeyLock(j.ID), "campaign-journey:recipient:" + bare(str(scanned, "recipientId")), "campaign-journey:enrollment:" + id}
	hold, err := w.hold(context.WithoutCancel(ctx), keys...)
	if errors.Is(err, memql.ErrWriteGateBusy) {
		if w.logger != nil {
			w.logger.Warn("campaigns: a gate could not be taken", "gates", keys, "error", err)
		}
		return false, errJourneyLocked
	}
	if err != nil {
		return false, err
	}
	defer hold.Release()
	phase, end := context.WithTimeout(ctx, stepPhaseCeiling)
	defer end()
	system, err := asInstance(phase, "journeys")
	if err != nil {
		return false, err
	}
	rows, err := w.store.serverRows(system, "journeyEnrollmentById", map[string]any{"enrollmentId": id})
	if err != nil || len(rows) == 0 {
		return false, err
	}
	row := rows[0]
	if str(row, "status") != "failed" || bare(str(row, "journeyId")) != j.ID || !sameOrganization(str(row, "accountId"), j.AccountID) ||
		bare(str(row, "ownerUserId")) != owner || str(row, "stepId") != str(scanned, "stepId") {
		return false, nil
	}
	now := w.nowUTC()
	err = w.lockedWrite(system, hold, "advanceJourneyEnrollment", id, j.AccountID, map[string]any{
		"enrollmentId": id, "stepId": str(row, "stepId"), "stepIndex": integer(row, "stepIndex"),
		"nextAt": now.Format(time.RFC3339Nano), "status": "active", "exitReason": "", "completedAt": "", "lastError": "", "attempts": 0,
		"versionTime": memql.VersionTimeAfter(templateTime(row["createdAt"]), now).Format(time.RFC3339Nano),
	})
	if err != nil {
		return false, err
	}
	return true, nil
}
