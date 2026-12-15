package email

// sweep.go -- the schedule's pass over the send receipts. Each receipt whose
// outcome is in doubt is asked about at the resource its POST went to, under
// its lock, until Azure's record settles it or the window for asking closes.
// Every receipt is locked and read again, so two nodes, a lost answer or a
// restart all settle on the same operation without another POST.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/core/id"
)

// sweepPassLimit is how long one pass of the sweep may run. A scheduled run has
// no deadline of its own (the scheduler starts it on context.Background()), and
// while a pass runs @mode(single) refuses the schedule's next firings on this
// node, so a pass stuck on a read would stop all settling here. A healthy pass
// asks about each receipt of its page of 50 once, and ends in seconds. Besides
// its reads, which this deadline bounds, one receipt takes at most about 40 s:
// up to 7 s waiting for its lock, 20 s for the GET and 10 s for the write. Five
// minutes, five of the schedule's periods, still lets a pass whose every receipt
// runs to those bounds settle at least seven, and holds back at most five
// firings. A pass that stops leaves its other receipts due, for the next.
const sweepPassLimit = 5 * time.Minute

// operationPending says whether a receipt with this status is still to be
// settled from Azure's record: its POST's answer is in doubt, or Azure took
// the message and has not finished processing it.
func operationPending(status string) bool {
	return status == "submitting" || status == "unknown" || status == "accepted" || status == "running"
}

// operationSweep runs one pass over the receipts that are due, for the
// schedule alone: a call that is not internal and synthetic is refused before
// anything is read. It answers how many receipts the pass checked and how many
// of those it could not settle. The pass runs for sweepPassLimit at most: one
// that outruns it stops before its next receipt and answers the deadline's
// error.
func (s *Service) operationSweep(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || !ac.Synthetic {
		return nil, fmt.Errorf("%w: settling email send receipts requires the schedule", memql.ErrCapabilityNotHeld)
	}
	pass, cancel := context.WithTimeout(ctx, cmp.Or(s.passLimit, sweepPassLimit))
	defer cancel()
	checked, failed, err := s.pollOperations(pass)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]int{"checked": checked, "failed": failed})
	if err != nil {
		return nil, err
	}
	return []memorynodes.MemoryNode{{ID: "email:" + id.NewShortId(), Concept: "integration:email:result", Type: memorynodes.NodeTypeObject, CreatedAt: time.Now().UTC(), Payload: payload}}, nil
}

// pollOperations is one pass over the receipts due now, the oldest first, each
// settled under its own lock (pollOperation). A receipt that cannot be settled
// is logged under its key and counted, and never stops the others: the next
// pass takes it up again. The pass's own context ending does stop it, before
// its next receipt, with the counts so far: each receipt left would still take
// its lock, and then fail on the ended context as if it could not be read. err
// is a listing that failed or the pass's context ending.
func (s *Service) pollOperations(ctx context.Context) (checked, failed int, err error) {
	keys, err := s.receipts.pending(ctx, s.clock())
	if err != nil {
		return 0, 0, err
	}
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return checked, failed, err
		}
		checked++
		if settleErr := s.pollOperation(ctx, s.receipts, key); settleErr != nil {
			failed++
			if s.logger != nil {
				s.logger.Warn("an email send receipt was not settled; the next pass takes it up again", "component", "email", "receipt", key, "error", settleErr)
			}
		}
	}
	return checked, failed, nil
}

// pollOperation settles one receipt from Azure's record of its operation. A
// receipt that is not pending, or not due yet, is left as it is.
//
// Azure is asked only at the resource the receipt's POST went to: an
// Operation-Id names an operation there and nowhere else. With no connection,
// or one to another resource, nothing is asked; the receipt says what would let
// it be asked, and is due again in five minutes. Twenty-four hours after its
// POST, a receipt still pending is unconfirmed: it is never asked about or
// sent again.
func (s *Service) pollOperation(ctx context.Context, store acsOperationStore, key string) error {
	// The lock is held on a context the pass's cancellation does not end, so
	// what the pass learned is written under the lock or not at all. It is
	// bounded as a delivery's is, and given up once this receipt is done.
	held, release := context.WithTimeout(context.WithoutCancel(ctx), acsHoldLimit)
	defer release()
	hold, err := store.lock(held, key)
	if memql.IsWriteGateBusy(err) {
		// A delivery holds its receipt's lock from before its first receipt to
		// after its outcome (submitOnce), so a busy lock is a send in flight right
		// now. It is not this pass's to settle, and it is not an error: the
		// receipt's next poll time has not moved, and a later pass takes it.
		return nil
	}
	if err != nil {
		return err
	}
	defer hold.Release()
	op, prior, found, err := store.read(ctx, key)
	if err != nil || !found {
		return err
	}
	now := s.clock()
	if !operationPending(op.Status) || now.Before(op.NextPollAt) {
		return nil
	}
	// The receipt is kept for good, but Azure is asked about it for a bounded
	// time. Past 24 hours nothing is concluded.
	if !now.Before(op.SubmittedAt.Add(24 * time.Hour)) {
		op.Status, op.Detail = "unconfirmed", "Azure processing could not be confirmed within 24 hours. This message will not be submitted again."
	} else {
		op.NextPollAt = now.Add(5 * time.Minute)
		sender, connectErr := s.sender(ctx)
		if connectErr != nil || !sameACSResource(sender.cfg.Endpoint, op.Endpoint) {
			op.Detail = "Connect the resource this send went to, to check it"
		} else {
			request, cancel := context.WithTimeout(ctx, 20*time.Second)
			status, wait, pollErr := sender.getOperation(request, op.ID)
			cancel()
			// No operation under the id proves Azure never took the request only while
			// nothing has confirmed that it did: the delivery may then be submitted
			// again, under the same Operation-Id, so a request Azure was still taking in
			// is not taken twice. An operation Azure accepted that it no longer reports
			// (its record expired) is no proof the message was not sent, and stays
			// accepted: it is never submitted again.
			if pollErr == nil && status == "notfound" && op.Status != "submitting" && op.Status != "unknown" {
				status, wait, pollErr = "", 5*time.Minute, errOperationUnconfirmed
			}
			op.NextPollAt = now.Add(wait)
			if pollErr != nil {
				op.Detail = pollErr.Error()
			} else {
				op.Status, op.Detail, op.CheckedAt = status, "", now
				switch status {
				case "failed", "canceled":
					op.Detail = "Azure did not complete processing. This is not a recipient bounce."
				case "notfound":
					op.Detail = "Azure has no record of this send. It may be submitted again."
				}
			}
		}
	}
	// Whatever the pass learns or concludes about a receipt it takes up -- one
	// whose outcome was in doubt -- is no proof that every POST under the id took
	// nothing.
	op.Untaken = false
	if err = hold.Verify(ctx); err != nil {
		return err
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err = store.write(write, key, op, prior)
	return err
}

// clock is the Service's time, in UTC.
func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}
