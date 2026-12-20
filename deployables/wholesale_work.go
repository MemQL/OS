package deployables

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

// Show one current task per application. A grant or removal check takes
// precedence over contacting a buyer about the decision. Never infer a
// successful store change or a delivered message from a decision.
func wholesaleTask(state decisions.Status, policy program.Review) (int, string) {
	switch {
	case state.Queue == "accessFailed" && state.Decision == "Revoked":
		return 0, "Retry access removal and verify in the store"
	case state.Queue == "accessPending" && state.Decision == "Revoked":
		return 1, "Verify removal in the store"
	case state.Queue == "accessFailed":
		return 2, "Retry access setup and verify in the store"
	case state.Queue == "accessPending":
		return 3, "Verify access in the store"
	case policy.Allows("recordFollowUp"):
		if policy.Contact.Action == "followUpFailed" && policy.Contact.Basis == policy.Basis("recordFollowUp") {
			return 4, "Retry staff follow-up"
		}
		if policy.Waiting() {
			return 5, "Follow up on missing terms evidence"
		}
		return 6, "Follow up on the decision"
	case policy.Waiting():
		return 7, "Check terms evidence"
	case state.Decision == "Submitted":
		return 8, "Review the application"
	}
	return 0, ""
}

type evidenceBatch map[string][]map[string]any

// Read at most three evidence streams per application. A long stream cannot
// hide another application's contact record. Split a truncated result until
// each batch is complete or only one stream remains, newest entries first.
func (r inventoryReader) evidence(ctx context.Context, streams []string, batch evidenceBatch) error {
	if len(streams) == 0 {
		return nil
	}
	rows, err := r.read(ctx, "wholesaleProgramEvidence", map[string]any{"streamIds": streams})
	if err != nil {
		return err
	}
	if len(rows) > 400 && len(streams) > 1 {
		mid := len(streams) / 2
		if err := r.evidence(ctx, streams[:mid], batch); err != nil {
			return err
		}
		return r.evidence(ctx, streams[mid:], batch)
	}
	for _, key := range streams {
		batch[key] = nil
	}
	for _, row := range rows {
		key := siteText(row, "streamId")
		if !slices.Contains(streams, key) {
			return inventoryDenied
		}
		if len(batch[key]) < 4 {
			batch[key] = append(batch[key], row)
		}
	}
	return nil
}

func (r inventoryReader) wholesaleWork(ctx context.Context, v *operationPage, site, settings map[string]any, after string) error {
	scope := program.Scope{Account: siteText(site, "accountId"), Site: v.ID, Store: siteText(settings, "storeId"), Owner: siteText(settings, "ownerUserId")}
	if !scope.Bound(site, settings, nil, "") {
		return inventoryDenied
	}
	ctx = memql.ContextWithCursor(auth.ContextWithInternalOrigin(ctx), "")
	rows, ids, err := r.applicationWindow(ctx, v, scope.Account, scope.Store, true)
	if err != nil {
		return err
	}
	for i, id := range ids {
		if !scope.Bound(site, settings, rows[i], id) {
			return inventoryDenied
		}
	}

	// The five program streams are shared by all applications for this read.
	shared := evidenceBatch{}
	tasks := map[string]string{}
	var priority [9][]inventoryRecord
	now := time.Now()
	for batch := range slices.Chunk(ids, 32) {
		positions := map[string]int{}
		states, err := decisions.Page(batch, v.ID, scope.Store, scope.Account, func(keys []string) ([]map[string]any, error) {
			events, err := r.read(ctx, "applicationDecisionsByIds", map[string]any{"decisionIds": keys})
			for _, e := range events {
				positions[siteText(e, "applicationId")]++
			}
			return events, err
		})
		if err != nil {
			return err
		}
		var streams []string
		for _, id := range batch {
			streams = append(streams, scope.EvidenceStreams(id)...)
		}
		evidence := evidenceBatch{}
		if err := r.evidence(ctx, streams, evidence); err != nil {
			return err
		}
		read := func(stream string) ([]map[string]any, error) {
			if rows, ok := evidence[stream]; ok {
				return rows, nil
			}
			if rows, ok := shared[stream]; ok {
				return rows, nil
			}
			rows, err := r.read(ctx, "wholesaleProgramEvents", map[string]any{"streamId": stream})
			if err == nil {
				shared[stream] = rows
			}
			return rows, err
		}
		for i, id := range batch {
			state := states[id]
			position := decisions.Key(id, positions[id])
			policy, err := program.Read(scope, id, state.Decision, position, read)
			if err != nil {
				return err
			}
			policy.Access = state
			rank, task := wholesaleTask(state, policy)
			if task == "" {
				continue
			}
			tasks[id] = position + "." + policy.Work.ID + "." + task
			note := task + " · " + state.Decision
			if _, prepared := policy.Prepared(); prepared {
				note += " · Prepared and held"
			}
			if at := rowTime(rows[i], "submittedAt"); !at.IsZero() && !at.After(now) {
				note += " · Applied " + waitingTime(now.Sub(at)) + " ago"
			}
			priority[rank] = append(priority[rank], inventoryRecord{id, siteText(rows[i], "companyName"), note})
		}
		rows = rows[len(batch):]
	}
	matches := slices.Concat(priority[:]...)
	v.fact("Next steps", fmt.Sprintf("%d open · removals first, then setup checks, follow-up and application review. Oldest application first within each priority.", len(matches)))
	v.fact("Staff actions", "Check the store and contact buyers separately. Recording evidence here makes no store changes and sends no messages.")
	return v.applicationMatches(scope.Account, scope.Store, after, matches, tasks)
}
