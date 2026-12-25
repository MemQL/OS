package deployables

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

func reviewLinksEnabled() bool {
	return os.Getenv("MEMQL_PRODUCT_REVIEWS") == "on" && os.Getenv("MEMQL_REVIEW_LINKS") == "on"
}

func init() {
	link := []shopper.Field{{Name: "requestToken", Required: true, MaxLength: 64}, {Name: "productHandle", Required: true, MaxLength: 160}}
	refusals := []string{"link_invalid", "link_used", "link_expired"}
	shopper.RegisterRead(shopper.Read{App: "reviews", Name: "draft", Construct: "reviewsDraftFromLink", Kind: shopper.KindBuiltin, Private: true, ContextOnly: true, Enabled: reviewLinksEnabled, Fields: link, Refusals: refusals, Description: "Read the draft for an active purchase link."})
	fields := append(link, shopper.Field{Name: "body", Required: true, MaxLength: 4000}, shopper.Field{Name: "title", MaxLength: 200}, shopper.Field{Name: "rating", Numeric: true, Bounded: true, Minimum: 1, Maximum: 5}, shopper.Field{Name: "authorName", MaxLength: 120})
	// An optional contact address on an existing form is intentionally discarded.
	shopper.RegisterForm(shopper.Form{App: "reviews", Name: "review", Construct: "reviewsSubmitFromLink", Kind: shopper.KindBuiltin, ContextOnly: true, Enabled: reviewLinksEnabled, Fields: fields, Refusals: refusals, RedirectOK: "/reviews/thank-you", RedirectError: "/reviews/problem", Description: "Submit through an active purchase link for human moderation."})
}

func (p *publisher) reviewLink(write bool) func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error) {
	name := "reviewsDraftFromLink"
	if write {
		name = "reviewsSubmitFromLink"
	}
	return func(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
		site, v, ok := shopper.PrivateInput(ctx, name)
		if !ok || !reviewLinksEnabled() || !site.Enabled || site.Sandbox || site.ID != args["siteId"] || site.StoreID != args["storeId"] || p.reviewDB == nil {
			return nil, inventoryDenied
		}
		acct, e := memql.BareAccountID(site.AccountID)
		db := p.reviewDB()
		if e != nil || db == nil {
			return nil, inventoryDenied
		}
		token := siteText(v, "requestToken")
		raw, e := base64.RawURLEncoding.Strict().DecodeString(token)
		invalid := shopper.NewRefusal("link_invalid", "Invalid review link")
		if e != nil || len(raw) != 32 || len(token) != 43 {
			return nil, invalid
		}
		product := siteText(v, "productHandle")
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
		scope := []any{"v1:accounts:account:" + acct, memql.BareShortId(site.ID), memql.BareShortId(site.StoreID)}
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return nil, inventoryDenied
		}
		defer tx.Rollback()
		// An email nobody could confirm may have arrived, and the code can be read
		// nowhere else: a link whose invitation is still pending works too. The
		// invitation is locked first, as the pass that settles it locks them.
		var pending bool
		e = tx.QueryRowContext(ctx, `SELECT i.state='pending' FROM deployables_review_invitations i JOIN deployables_review_requests r USING(account_id,site_id,store_id,line_digest)
 WHERE `+reviewScope+` AND r.product=$4 AND r.token_digest=$5 FOR UPDATE OF i`, append(scope, product, digest)...).Scan(&pending)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, inventoryDenied
		}
		var id string
		var verified, expired bool
		e = tx.QueryRowContext(ctx, `SELECT coalesce(review_id,''), verified, issued_at + interval '720 hours' <= clock_timestamp() FROM deployables_review_requests WHERE `+reviewScope+` AND product=$4 AND token_digest=$5 AND issued_at<=clock_timestamp() FOR UPDATE`, append(scope, product, digest)...).Scan(&id, &verified, &expired)
		if errors.Is(e, sql.ErrNoRows) || e == nil && !verified && id == "" && !pending {
			return nil, invalid
		}
		if e != nil {
			return nil, inventoryDenied
		}
		// A request that lost its verification after a review came through it had
		// its writer's data erased.
		used := shopper.NewRefusal("link_used", "Review link closed")
		unconfirmed := !verified && id == "" // and so pending
		if !verified && !unconfirmed {
			return nil, used
		}
		out := map[string]any{"state": "new", "productHandle": product}
		if id != "" {
			var state, title, body, author string
			var rev int
			var stars sql.NullInt64
			e = tx.QueryRowContext(ctx, `SELECT state,title,body,author,revision,rating FROM deployables_reviews WHERE `+reviewScope+` AND review_id=$4 AND product=$5 FOR UPDATE`, append(scope, id, product)...).Scan(&state, &title, &body, &author, &rev, &stars)
			if e != nil {
				return nil, invalid
			}
			// Read again after locking the review. A concurrent decision might have
			// committed while this transaction waited, even on an older revision.
			var closed bool
			e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deployables_review_decisions WHERE `+reviewScope+` AND review_id=$4 AND action IN ('publishReview','removeReview'))`, append(scope, id)...).Scan(&closed)
			if e != nil {
				return nil, inventoryDenied
			}
			if closed || state != "waiting" && state != "declined" {
				return nil, used
			}
			out["state"], out["title"], out["body"], out["authorName"], out["revision"] = state, title, body, author, rev
			if stars.Valid {
				out["rating"] = stars.Int64
			}
		}
		// Last, so the link of a published review says that, however old it is.
		if expired {
			return nil, shopper.NewRefusal("link_expired", "Review link expired")
		}
		if !write {
			return packageResult(out)
		}
		values := []any{siteText(v, "title"), siteText(v, "body"), siteText(v, "authorName"), v["rating"]}
		if id == "" {
			id = siteText(args, "submissionId")
			_, e = tx.ExecContext(ctx, `INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,body,author,rating) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, append(append(scope, id, product), values...)...)
			if e == nil {
				_, e = tx.ExecContext(ctx, `UPDATE deployables_review_requests SET submitted_at=clock_timestamp(),review_id=$2 WHERE token_digest=$1`, digest, id)
			}
		} else {
			_, e = tx.ExecContext(ctx, `UPDATE deployables_reviews SET title=$5,body=$6,author=$7,rating=$8 WHERE `+reviewScope+` AND review_id=$4`, append(append(scope, id), values...)...)
		}
		if e == nil && unconfirmed {
			// The review proves that the email arrived.
			_, e = tx.ExecContext(ctx, `UPDATE deployables_review_requests SET verified=true WHERE token_digest=$1`, digest)
			if e == nil {
				_, e = tx.ExecContext(ctx, `UPDATE deployables_review_invitations SET state='sent',envelope='',version=version+1
 WHERE state='pending' AND (account_id,site_id,store_id,line_digest)=(SELECT account_id,site_id,store_id,line_digest FROM deployables_review_requests WHERE token_digest=$1)`, digest)
			}
		}
		if e != nil || tx.Commit() != nil {
			return nil, inventoryDenied
		}
		return packageResult(map[string]any{"ok": true})
	}
}
