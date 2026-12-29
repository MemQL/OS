package deployables

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	"github.com/MemQL/OS/discovery"
)

// Whoever takes reviews down, independently of ordinary moderation. Where places decide that
// is the Owner or a Manager.
// Exports and destructive actions each require a separate operator opt-in.
func (r inventoryReader) privacyAllowed(approver, action string) bool {
	if !r.canHideReviews(approver, true) || r.recheckReview == nil || !discovery.NeedsDataRight() && !r.leads {
		return false
	}
	switch action {
	case "exportReviews":
		return os.Getenv("MEMQL_REVIEW_EXPORT") == "on"
	case "eraseReviewer":
		return os.Getenv("MEMQL_REVIEW_ERASE") == "on"
	}
	return false
}

type reviewPrivacy struct {
	reviewFilter
	actor, policy string
}

// Only what the rows refuse is not theirs to do. Whatever the database ends with goes to
// them as it is: after a commit that failed nobody knows whether it was kept.
func (p reviewPrivacy) tx(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	// The version of the policy holds who is named in it.
	var policy string
	err = tx.QueryRowContext(ctx, "SELECT COALESCE((SELECT xmin::text FROM deployables_review_policy WHERE "+reviewScope+" FOR SHARE),'')", p.account, p.site, p.store).Scan(&policy)
	if err == nil && policy != p.policy {
		err = inventoryDenied
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// A point-in-time file for the currently bound site. Project every column
// explicitly. Never serialize a credential, retry payload or recipient lookup.
func (p reviewPrivacy) export(ctx context.Context, db *sql.DB) (string, error) {
	tx, err := p.tx(ctx, db)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	doc := map[string]any{"format": "memql.reviews.export/v1", "siteId": p.site, "storeId": p.store}
	limit := 4 << 20
	for _, group := range []struct{ key, query string }{
		{"settings", "SELECT display,approver FROM deployables_review_policy WHERE " + reviewScope},
		{"reviews", "SELECT review_id,product,author,title,body,rating,submitted,revision,version,state FROM deployables_reviews WHERE " + reviewScope + " ORDER BY review_id"},
		{"decisions", "SELECT review_id,revision,version,actor,action,reason,at FROM deployables_review_decisions WHERE " + reviewScope + " ORDER BY sequence_id"},
		{"requests", "SELECT product,verified,issued_at,submitted_at,review_id FROM deployables_review_requests WHERE " + reviewScope + " ORDER BY issued_at,product,review_id"},
		{"displayChanges", "SELECT actor,action,subject,at FROM deployables_review_policy_changes WHERE " + reviewScope + " ORDER BY sequence_id"},
	} {
		rows, e := tx.QueryContext(ctx, "SELECT row_to_json(projected) FROM ("+group.query+") AS projected", p.account, p.site, p.store)
		if e != nil {
			return "", e
		}
		part := []json.RawMessage{}
		for rows.Next() {
			var record []byte
			if e = rows.Scan(&record); e == nil && len(record)+1 > limit {
				e = inventoryDenied
			}
			if e != nil {
				rows.Close()
				return "", e
			}
			limit -= len(record) + 1
			part = append(part, json.RawMessage(record))
		}
		if e = cmp.Or(rows.Err(), rows.Close()); e != nil {
			return "", e
		}
		doc[group.key] = part
	}
	b, err := json.Marshal(doc)
	if err != nil || len(b) > 4<<20 {
		return "", inventoryDenied
	}
	return string(b), tx.Commit()
}

// Lock the same purchase request as the shopper editor. A concurrent change
// fails the reviewed version. All redaction, withdrawal and audit work commits
// together. The line stays reserved to prevent another invitation.
func (p reviewPrivacy) erase(ctx context.Context, db *sql.DB, id string, version, revision int) error {
	tx, err := p.tx(ctx, db)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	args := []any{p.account, p.site, p.store, id}
	var line string
	err = tx.QueryRowContext(ctx, "SELECT line_digest FROM deployables_review_requests WHERE "+reviewScope+" AND review_id=$4 FOR UPDATE", args...).Scan(&line)
	if err == nil {
		if _, err = tx.ExecContext(ctx, "UPDATE deployables_review_requests SET verified=false WHERE "+reviewScope+" AND review_id=$4", args...); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE deployables_review_invitations SET state='erased',envelope='',subscription_digest='',version=version+1 WHERE "+reviewScope+" AND line_digest=$4", p.account, p.site, p.store, line); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// The edit trigger first returns changed content to moderation. Withdraw
	// within this transaction so even an empty review never becomes actionable.
	res, err := tx.ExecContext(ctx, `UPDATE deployables_reviews SET author='',title='',body='',rating=NULL WHERE `+reviewScope+` AND review_id=$4 AND version=$5 AND revision=$6 AND NOT EXISTS (SELECT 1 FROM deployables_review_decisions WHERE `+reviewScope+` AND review_id=$4 AND action='eraseReviewer')`, append(args, version, revision)...)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return inventoryDenied
	}
	res, err = tx.ExecContext(ctx, `WITH redacted AS (UPDATE deployables_reviews SET state='removed',version=version+1 WHERE `+reviewScope+` AND review_id=$4 RETURNING account_id,site_id,store_id,review_id,revision,version)
 INSERT INTO deployables_review_decisions(account_id,site_id,store_id,review_id,revision,version,actor,action,reason)
 SELECT account_id,site_id,store_id,review_id,revision,version,$5,'eraseReviewer','reviewer_request' FROM redacted`, append(args, p.actor)...)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return inventoryDenied
	}
	return tx.Commit()
}
