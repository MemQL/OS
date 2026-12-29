package reviewdue

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const bound = "account_id=$1 AND site_id=$2 AND store_id=$3"
const line = bound + " AND line_digest=$4"

type claim struct {
	message   Message
	version   int64
	reconcile bool
}

func (c claim) scope() []any {
	m := c.message
	return []any{m.Account, m.Site, m.Store, fmt.Sprintf("%x", m.Key)}
}
func tokenHash(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }

func deliver(ctx context.Context, db *sql.DB, svc Service, b Binding, target targetLine, now time.Time) (string, error) {
	candidate := target.Candidate
	refresh := func() (Buyer, bool) {
		fresh, err := svc.Binding(ctx, b.Scope)
		if !enabled(ctx) || err != nil || fresh != b {
			return Buyer{}, false
		}
		a, err := svc.Resolve(ctx, candidate)
		return a, err == nil && target.recipient == a.Recipient && validBuyer(candidate, b, a, now)
	}
	buyer, ok := refresh()
	if !ok {
		return "held", nil
	}
	work, status, err := prepare(ctx, db, b, candidate, buyer, now)
	if err != nil || status != "" {
		return status, err
	}
	// A competing scan can wait for the line gate. Recheck the authority,
	// paid line and suppression before handing anything to the provider.
	fresh, ok := refresh()
	if !ok {
		if work.reconcile {
			return "pending", nil
		}
		return work.finish(ctx, db, "failed")
	}
	if fresh.Permission == "suppressed" {
		return work.finish(ctx, db, "skipped")
	}
	// Do not hand a bearer to the adapter after expiry, erasure or a
	// concurrent suppression has invalidated the pending intent.
	var current bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deployables_review_invitations i
 JOIN deployables_review_requests r USING(account_id,site_id,store_id,line_digest)
 WHERE `+line+` AND i.version=$5 AND i.state='pending' AND i.envelope<>'' AND r.token_digest=$6
 AND r.product=$7 AND NOT r.verified AND r.submitted_at IS NULL AND r.issued_at=i.issued_at
 AND i.issued_at+interval '720 hours'>clock_timestamp())`, append(work.scope(), work.version, tokenHash(work.message.Token), work.message.ProductHandle)...).Scan(&current)
	if err != nil || !current || !enabled(ctx) {
		return "held", err
	}
	var reply Receipt
	if work.reconcile {
		reply, err = svc.Reconcile(ctx, b.Scope, work.message.Key)
	} else {
		reply, err = svc.Dispatch(ctx, work.message)
	}
	if err != nil || reply.Key != work.message.Key {
		return "pending", nil
	}
	switch reply.State {
	case "sent", "skipped", "failed":
		return work.finish(ctx, db, reply.State)
	case "refused": // for good: failed, with nothing left to send again
		return work.finish(ctx, db, "refused")
	case "throttled": // not taken, so it goes again as a failed one does
		if _, err := work.finish(ctx, db, "failed"); err != nil {
			return "", err
		}
		return "throttled", nil
	}
	return "pending", nil
}

// Commit the intent before delivery. An in-flight or uncertain request
// permits only a receipt lookup, never another send. The product lock also
// serializes two deliveries for the same subscription on different orders.
func prepare(ctx context.Context, db *sql.DB, b Binding, c Candidate, a Buyer, now time.Time) (claim, string, error) {
	var empty claim
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return empty, "", err
	}
	defer tx.Rollback()
	lock := digest(c.Scope, Digest{}, c.Product)
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", lock); err != nil {
		return empty, "", err
	}
	sub := ""
	if c.Subscriber != (Digest{}) {
		sub = digest(c.Scope, c.Subscriber, c.Product)
	}
	key := c.LineKey()
	args := []any{c.Account, c.Site, c.Store, fmt.Sprintf("%x", key)}
	var state, envelope, priorSub string
	var version int64
	var retry, expires time.Time
	err = tx.QueryRowContext(ctx, `SELECT state,envelope,subscription_digest,version,retry_at,issued_at+interval '720 hours'
 FROM deployables_review_invitations WHERE `+line+` FOR UPDATE`, args...).Scan(&state, &envelope, &priorSub, &version, &retry, &expires)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, "", err
	}
	if state != "" && state != "failed" && state != "pending" {
		return empty, "settled", nil
	}
	if state != "" && priorSub != sub {
		return empty, "held", nil
	}
	if state == "" && sub != "" {
		var rearm bool
		err = tx.QueryRowContext(ctx, `SELECT state='failed' AND issued_at + interval '720 hours' <= $5
    FROM deployables_review_invitations WHERE `+bound+` AND subscription_digest=$4 ORDER BY issued_at DESC LIMIT 1 FOR UPDATE`, c.Account, c.Site, c.Store, sub, a.Order.Processed).Scan(&rearm)
		if err == nil && !rearm {
			return empty, "settled", nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return empty, "", err
		}
	}
	var token, handle string
	var used bool
	err = tx.QueryRowContext(ctx, `SELECT token_digest,product,verified OR submitted_at IS NOT NULL FROM deployables_review_requests WHERE `+line+` FOR UPDATE`, args...).Scan(&token, &handle, &used)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, "", err
	}
	if used || state == "" && token != "" {
		return empty, "settled", nil
	}
	if a.Permission == "suppressed" {
		_, err = tx.ExecContext(ctx, `INSERT INTO deployables_review_invitations(account_id,site_id,store_id,line_digest,subscription_digest,state,issued_at,retry_at)
 VALUES($1,$2,$3,$4,$5,'skipped',$6,$6)
 ON CONFLICT(account_id,site_id,store_id,line_digest) DO UPDATE SET state='skipped',envelope='',version=deployables_review_invitations.version+1`, append(args, sub, now)...)
		if err != nil {
			return empty, "", err
		}
		return empty, "skipped", tx.Commit()
	}
	var msg Message
	if state == "" {
		msg, envelope, err = issue(b, c, a, now)
		if err != nil {
			return empty, "", err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO deployables_review_requests(account_id,site_id,store_id,line_digest,product,token_digest,issued_at,verified)
    VALUES($1,$2,$3,$4,$5,$6,$7,false)`, append(args, msg.ProductHandle, tokenHash(msg.Token), now)...)
		if err != nil {
			return empty, "", err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO deployables_review_invitations(account_id,site_id,store_id,line_digest,subscription_digest,state,envelope,issued_at,retry_at)
    VALUES($1,$2,$3,$4,$5,'pending',$6,$7,clock_timestamp()+interval '15 minutes') RETURNING version`, append(args, sub, envelope, now)...).Scan(&version)
	} else {
		if now.Before(retry) {
			return empty, "held", nil
		}
		var ok bool
		msg, ok = restore(envelope, b, c, a, now, expires)
		if !ok || handle != a.ProductHandle || token != tokenHash(msg.Token) {
			return empty, "held", nil
		}
		err = tx.QueryRowContext(ctx, `UPDATE deployables_review_invitations SET state='pending',version=version+1,retry_at=clock_timestamp()+interval '15 minutes' WHERE `+line+` RETURNING version`, args...).Scan(&version)
	}
	if err != nil {
		return empty, "", err
	}
	return claim{msg, version, state == "pending"}, "", tx.Commit()
}

// One version can settle once. Erasure, expiry and a later claim all
// invalidate the witness. The verified request and receipt commit together.
func (c claim) finish(ctx context.Context, db *sql.DB, state string) (string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	args := c.scope()
	stored := state
	if state == "refused" {
		stored = "failed"
	}
	// Only a failed one that may go again keeps its envelope.
	result, err := tx.ExecContext(ctx, `UPDATE deployables_review_invitations SET state=$5,envelope=CASE WHEN $7::boolean THEN envelope ELSE '' END,version=version+1
  WHERE `+line+` AND version=$6 AND state='pending' AND issued_at+interval '720 hours'>clock_timestamp()`, append(args, stored, c.version, state == "failed")...)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return "", unavailable
	}
	if state == "sent" {
		result, err = tx.ExecContext(ctx, `UPDATE deployables_review_requests SET verified=true WHERE `+line+` AND token_digest=$5 AND product=$6 AND NOT verified AND submitted_at IS NULL AND issued_at+interval '720 hours'>clock_timestamp()`, append(args, tokenHash(c.message.Token), c.message.ProductHandle)...)
		if err != nil {
			return "", err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return "", unavailable
		}
	}
	return state, tx.Commit()
}
