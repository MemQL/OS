package deployables

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

func reviewTask(action string) string {
	switch action {
	case "escalate":
		return "Investigate the flag"
	case "askToFix":
		return "Check the correction"
	}
	return "Moderate the review"
}

// A flagged review can also be waiting for moderation. Project it once,
// using the most recent unresolved task for the exact text under review.
// Neither the buyer's rating nor the author's identity affects priority.
func reviewWork(ctx context.Context, db *sql.DB, v *operationPage, f reviewFilter, after string) error {
	// Keep continuations short even at the maximum review ID length. An
	// edit or decision on the anchor requires a fresh page. A cursor never
	// bypasses the current binding, grants or search filter.
	const query = `WITH work AS (
 SELECT r.review_id,r.product,r.title,COALESCE(task.action,'') AS action,
 CASE task.action WHEN 'escalate' THEN 0 WHEN 'askToFix' THEN 1 ELSE 2 END AS priority,
 CASE WHEN task.action IN ('escalate','askToFix') THEN task.at ELSE r.submitted END AS since,
 encode(sha256(convert_to(json_build_array(r.account_id,r.site_id,r.store_id,r.review_id,r.version,r.revision)::text,'UTF8')),'hex') AS anchor,
 count(*) OVER () AS total` + followupFrom + reviewMatch + `
 AND (r.state='waiting' OR task.action IN ('escalate','askToFix')))
 SELECT review_id,product,title,action,since,total,anchor FROM work
 WHERE $5='' OR (priority,since,review_id)>(SELECT priority,since,review_id FROM work WHERE anchor=$5)
 ORDER BY priority,since,review_id LIMIT 26`
	rows, err := db.QueryContext(ctx, query, f.account, f.site, f.store, f.term, after)
	if err != nil {
		return err
	}
	defer rows.Close()
	var total int
	var anchor string
	now := time.Now()
	for rows.Next() {
		if len(v.Records) == 25 {
			v.Next = f.cursor(anchor)
			break
		}
		var id, product, title, action string
		var since time.Time
		if err := rows.Scan(&id, &product, &title, &action, &since, &total, &anchor); err != nil {
			return err
		}
		label := strings.TrimSpace(title)
		if label == "" {
			label = product
		}
		note := reviewTask(action) + " · " + product
		if !since.After(now) {
			note += " · Waiting " + waitingTime(now.Sub(since))
		}
		v.Records = append(v.Records, inventoryRecord{id, label, note})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if after != "" && len(v.Records) == 0 {
		return inventoryDenied
	}
	v.fact("Next steps", fmt.Sprintf("%d open · flags first, then corrections and waiting reviews. Oldest first within each priority.", total))
	v.fact("Automatic invitations", "Off. No production order reader or delivery worker is connected.")
	// A mixed-version installation can serve existing moderation while the
	// optional receipt table has not been installed. Never broaden the scope.
	var installed bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('deployables_review_invitations') IS NOT NULL").Scan(&installed); err != nil || !installed {
		return err
	}
	var sent, skipped, pending, failed int
	err = db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state='sent'),count(*) FILTER (WHERE state='skipped'),count(*) FILTER (WHERE state='pending'),count(*) FILTER (WHERE state='failed')
 FROM deployables_review_invitations WHERE `+reviewScope, f.account, f.site, f.store).Scan(&sent, &skipped, &pending, &failed)
	if err != nil {
		return err
	}
	v.invitationProgress(sent, skipped, pending, failed)
	return nil
}

func (v *operationPage) invitationProgress(sent, skipped, pending, failed int) {
	v.fact("Storefront invitation history", fmt.Sprintf("%d sent · %d skipped · %d awaiting confirmation · %d failed", sent, skipped, pending, failed))
}
