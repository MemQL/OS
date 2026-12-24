package deployables

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/OS/discovery"
)

// Every queue and related review uses the same account, website and store.
// Do not project the review body, writer or moderator into list rows.
func reviewQueue(ctx context.Context, db *sql.DB, v *operationPage, filter reviewFilter, after string) error {
	var total, waiting, published, declined, removed int
	err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE state='waiting'),
 count(*) FILTER (WHERE state='published'), count(*) FILTER (WHERE state='declined'),
 count(*) FILTER (WHERE state='removed') FROM deployables_reviews WHERE `+reviewScope+reviewMatch, filter.account, v.ID, filter.store, filter.term).Scan(&total, &waiting, &published, &declined, &removed)
	if err != nil {
		return err
	}
	v.fact("Reviews", fmt.Sprintf("%d total · %d waiting · %d published · %d declined · %d removed", total, waiting, published, declined, removed))
	state, comparison, order := "", "<", "DESC"
	switch v.Section {
	case "waitingReviews":
		state, comparison, order = "waiting", ">", "ASC"
	case "publishedReviews":
		state = "published"
	case "declinedReviews":
		state = "declined"
	case "removedReviews":
		state = "removed"
	}
	// The only SQL fragments interpolated here are the two order constants.
	query := "SELECT review_id,product,title,state,rating,submitted FROM deployables_reviews WHERE " + reviewScope + reviewMatch +
		` AND ($5='' OR state=$5) AND ($6='' OR (submitted,review_id)` + comparison +
		`(SELECT submitted,review_id FROM deployables_reviews WHERE ` + reviewScope + ` AND review_id=$6)) ORDER BY submitted ` + order + ",review_id " + order + " LIMIT 26"
	rows, err := db.QueryContext(ctx, query, filter.account, v.ID, filter.store, filter.term, state, after)
	if err != nil {
		return err
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		if len(v.Records) == 25 {
			v.Next = filter.cursor(v.Records[24].ID)
			break
		}
		var key, product, title, state string
		var rating sql.NullInt64
		var at time.Time
		if err := rows.Scan(&key, &product, &title, &state, &rating, &at); err != nil {
			return err
		}
		v.Records = append(v.Records, reviewListRow(key, product, title, state, rating, at, now))
	}
	if len(v.Records) == 0 {
		v.fact("Results", "No matching reviews")
	}
	return rows.Err()
}

func reviewListRow(id, product, title, state string, rating sql.NullInt64, submitted, now time.Time) inventoryRecord {
	label := product
	var details []string
	if strings.TrimSpace(title) != "" {
		label = title
		details = append(details, product)
	}
	if rating.Valid {
		details = append(details, fmt.Sprintf("%d of 5", rating.Int64))
	}
	if state == "waiting" {
		details = append(details, "Waiting "+waitingTime(now.Sub(submitted)))
	} else {
		details = append(details, state)
	}
	details = append(details, submitted.UTC().Format(time.RFC3339))
	return inventoryRecord{id, label, strings.Join(details, " · ")}
}

func waitingTime(age time.Duration) string {
	elapsed := "under a minute"
	for _, unit := range []struct {
		span  time.Duration
		label string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if n := age / unit.span; n >= 1 {
			elapsed = fmt.Sprintf("%d %s", n, unit.label)
			if n != 1 {
				elapsed += "s"
			}
			break
		}
	}
	return elapsed
}

// A log entry records a decision on a particular revision. Its linked
// record always describes the current revision and requires a new read.
const decisionScope = ` FROM deployables_review_decisions d
 JOIN deployables_reviews r USING (account_id,site_id,store_id,review_id) WHERE ` + reviewScope

func reviewDecisions(ctx context.Context, db *sql.DB, v *operationPage, filter reviewFilter, id, after string) error {
	if id != "" {
		seq, err := strconv.ParseInt(id, 10, 64)
		if err != nil || seq < 1 {
			return inventoryDenied
		}
		var action, reason, actor, key, product, state string
		var edition, current int
		var at time.Time
		err = db.QueryRowContext(ctx, `SELECT review_id,d.action,d.reason,d.actor,d.revision,d.at,r.product,r.state,r.revision`+decisionScope+` AND sequence_id=$4`, filter.account, v.ID, filter.store, seq).Scan(&key, &action, &reason, &actor, &edition, &at, &product, &state, &current)
		discovery.NoteReadFailure(ctx, err)
		if err != nil || !inventoryID.MatchString(key) {
			return inventoryDenied
		}
		v.fact("Review", key)
		v.fact("Decision", actionLabel(action))
		v.fact("Reason", strings.ReplaceAll(reason, "_", " "))
		v.fact("Moderator", actor)
		v.fact("Recorded", at.UTC().Format(time.RFC3339))
		v.fact("Decided on", fmt.Sprintf("revision %d", edition))
		if edition != current {
			v.fact("Edited", "The current review differs from the revision in this decision.")
		}
		v.Related = &inventoryRecord{"decision." + id, "Current review", fmt.Sprintf("%s · revision %d · %s", product, current, state)}
		return nil
	}
	if after != "" {
		if n, err := strconv.ParseInt(after, 10, 64); err != nil || n < 1 {
			return inventoryDenied
		}
	}
	var total int
	actions := filter.actions()
	if err := db.QueryRowContext(ctx, "SELECT count(*)"+decisionScope+decisionMatch, filter.account, v.ID, filter.store, filter.term, actions).Scan(&total); err != nil {
		return err
	}
	count := fmt.Sprintf("%d decisions", total)
	if total == 1 {
		count = "1 decision"
	}
	v.fact("Decision log", count)
	rows, err := db.QueryContext(ctx, `SELECT d.sequence_id::text,d.action,d.reason,d.at,d.revision,r.product`+decisionScope+decisionMatch+
		` AND ($6='' OR d.sequence_id<NULLIF($6,'')::bigint) ORDER BY d.sequence_id DESC LIMIT 26`, filter.account, v.ID, filter.store, filter.term, actions, after)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(v.Records) == 25 {
			v.Next = filter.cursor(v.Records[24].ID)
			break
		}
		var key, action, reason, product string
		var at time.Time
		var edition int
		if err := rows.Scan(&key, &action, &reason, &at, &edition, &product); err != nil {
			return err
		}
		label := actionLabel(action)
		if reason != "" {
			label += " · " + strings.ReplaceAll(reason, "_", " ")
		}
		v.Records = append(v.Records, inventoryRecord{key, label, fmt.Sprintf("Current product · %s · decision on revision %d · %s", product, edition, at.UTC().Format(time.RFC3339))})
	}
	return rows.Err()
}
