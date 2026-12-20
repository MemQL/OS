package deployables

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/wholesale/decisions"
)

var decisionStages = map[string]string{"ready": "Submitted", "approved": "Approved", "rejected": "Rejected", "revoked": "Revoked"}

// The full list retains its original paging. For a stage, read a bounded
// contact-free window and derive each current decision from the same log
// used for detail and fulfillment. A decision never proves store access.
func (r inventoryReader) applicationStage(ctx context.Context, v *operationPage, account, store, after string) error {
	ctx = auth.ContextWithInternalOrigin(ctx)
	scope := map[string]any{"accountId": account, "siteId": v.ID, "storeId": store}
	rows, err := r.read(ctx, "applicationsForStages", scope)
	if err != nil {
		return err
	}
	if len(rows) > 1000 {
		v.fact("Coverage", "Latest 1,000 only. Check All applications for older submissions.")
		rows = rows[:1000]
	}
	if v.Stage == "ready" {
		// The query returns newest first. Do not reorder the reader's slice.
		rows = slices.Clone(rows)
		slices.Reverse(rows)
	}
	ids := make([]string, len(rows))
	seen := map[string]bool{}
	for i, row := range rows {
		id, ok := strings.CutPrefix(siteText(row, "id"), "v1:wholesale:application:")
		if !ok || !inventoryID.MatchString(id) || seen[id] || row["siteId"] != v.ID || row["accountId"] != account || row["storeId"] != store {
			return inventoryDenied
		}
		ids[i], seen[id] = id, true
	}
	counts := map[string]int{}
	matches := []inventoryRecord{}
	now := time.Now()
	for batch := range slices.Chunk(ids, 50) {
		statuses, err := decisions.Page(batch, v.ID, store, account, func(keys []string) ([]map[string]any, error) {
			return r.read(ctx, "applicationDecisionsByIds", map[string]any{"decisionIds": keys})
		})
		if err != nil {
			return err
		}
		for i, id := range batch {
			status := statuses[id]
			counts[status.Decision]++
			if status.Decision != decisionStages[v.Stage] {
				continue
			}
			row := rows[i]
			note := status.Decision
			if status.Access != "" {
				note += " · " + status.Access
			}
			if at := rowTime(row, "submittedAt"); !at.IsZero() {
				note += " · " + at.UTC().Format(time.RFC3339)
				if v.Stage == "ready" && !at.After(now) {
					note += " · Waiting " + waitingTime(now.Sub(at))
				}
			}
			matches = append(matches, inventoryRecord{id, siteText(row, "companyName"), note})
		}
		rows = rows[len(batch):]
	}
	v.fact("Applications", fmt.Sprintf("%d ready · %d approved · %d rejected · %d revoked", counts["Submitted"], counts["Approved"], counts["Rejected"], counts["Revoked"]))
	if len(matches) == 0 {
		v.fact("Results", "No matching applications")
	}
	// Bind the cursor to a currently matching row and its authorized scope.
	// A changed decision on the anchor requires the merchant to start again.
	cursor := func(id string) string {
		sum := sha256.Sum256([]byte(strings.Join([]string{account, v.ID, store, v.Stage, id}, "\x00")))
		return fmt.Sprintf("w.%x", sum)
	}
	if after != "" {
		i := slices.IndexFunc(matches, func(item inventoryRecord) bool { return cursor(item.ID) == after })
		if i < 0 {
			return inventoryDenied
		}
		matches = matches[i+1:]
	}
	if len(matches) > 25 {
		matches = matches[:25]
		v.Next = cursor(matches[24].ID)
	}
	v.Records = append(v.Records, matches...)
	return nil
}
