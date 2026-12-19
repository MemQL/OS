package deployables

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

func init() {
	shopper.RegisterRead(shopper.Read{App: "reviews", Name: "published", Construct: "publishedProductReviews", Kind: shopper.KindBuiltin, Private: true, Description: "Published product reviews for this storefront.", Fields: []shopper.Field{{Name: "productHandle", Required: true, MaxLength: 160}, {Name: "limit", MaxLength: 3}}})
}

func reviewStore(s map[string]any) (string, bool) {
	binding, _ := s["binding"].(map[string]any)
	store := memql.BareShortId(siteText(binding, "storeId"))
	return store, s["kind"] == "shopify_storefront" && s["status"] != "archived" && inventoryID.MatchString(store)
}

type reviewAction struct{ action, reason, next string }

func reviewChoices(state string, approver bool) []reviewAction {
	if state != "waiting" && state != "published" && state != "declined" && state != "removed" {
		return nil
	}
	out := []reviewAction{{"escalate", "", state}}
	if state != "published" {
		out = append(out, reviewAction{"publishReview", "", "published"})
	}
	reasons := []string{"spam_or_advertising", "profanity", "harassing_or_obscene", "discriminatory", "personal_information", "defamatory", "false_or_dangerous", "believed_fake", "unrelated", "confidential", "undisclosed_connection"}
	if state == "waiting" {
		for _, reason := range reasons {
			out = append(out, reviewAction{"declineReview", reason, "declined"}, reviewAction{"askToFix", reason, state})
		}
	}
	if state == "published" && approver {
		for _, reason := range append(reasons, "reviewer_request") {
			out = append(out, reviewAction{"removeReview", reason, "removed"})
		}
	}
	return out
}

const reviewScope = " account_id=$1 AND site_id=$2 AND store_id=$3 "

func (r inventoryReader) productReviews(ctx context.Context, v *operationPage, account string, site map[string]any, id, after string) ([]string, error) {
	store, ok := reviewStore(site)
	if !ok || r.reviews == nil || r.can == nil || !r.can(partPrefix+"reviews") || id != "" && !inventoryID.MatchString(id) || after != "" && !inventoryID.MatchString(after) {
		return nil, inventoryDenied
	}
	db := r.reviews
	var approver string
	var display bool
	err := db.QueryRowContext(ctx, "SELECT display,approver FROM deployables_review_policy WHERE "+reviewScope, account, v.ID, store).Scan(&display, &approver)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v.fact("Public display", map[bool]string{true: "Enabled for published reviews", false: "Off"}[display])
	rev := []string{store, approver, strconv.FormatBool(display)}
	log := v.Section == "reviewLog"
	if id == "" {
		query := "SELECT review_id,product,state,submitted FROM deployables_reviews WHERE " + reviewScope +
			` AND ($4='' OR (submitted,review_id)<(SELECT submitted,review_id FROM deployables_reviews WHERE ` + reviewScope + ` AND review_id=$4)) ORDER BY submitted DESC,review_id DESC LIMIT 26`
		switch v.Section {
		case "waitingReviews":
			query = "SELECT review_id,product,state,submitted FROM deployables_reviews WHERE " + reviewScope +
				` AND state='waiting' AND ($4='' OR (submitted,review_id)>(SELECT submitted,review_id FROM deployables_reviews WHERE ` + reviewScope + ` AND review_id=$4)) ORDER BY submitted,review_id LIMIT 26`
		case "publishedReviews":
			query = "SELECT review_id,product,state,submitted FROM deployables_reviews WHERE " + reviewScope +
				` AND state='published' AND ($4='' OR (submitted,review_id)<(SELECT submitted,review_id FROM deployables_reviews WHERE ` + reviewScope + ` AND review_id=$4)) ORDER BY submitted DESC,review_id DESC LIMIT 26`
		case "reviewLog":
			if after != "" {
				if _, err := strconv.ParseInt(after, 10, 64); err != nil {
					return nil, inventoryDenied
				}
			}
			query = `SELECT sequence_id::text,action,reason,at FROM deployables_review_decisions WHERE ` + reviewScope + `
   AND ($4='' OR sequence_id<NULLIF($4,'')::bigint) ORDER BY sequence_id DESC LIMIT 26`
		}
		rows, err := db.QueryContext(ctx, query, account, v.ID, store, after)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var key, label, detail string
			var at time.Time
			if err := rows.Scan(&key, &label, &detail, &at); err != nil {
				return nil, err
			}
			if len(v.Records) == 25 {
				v.Next = v.Records[24].ID
				break
			}
			if log {
				label = actionLabel(label)
				detail = strings.ReplaceAll(detail, "_", " ")
			}
			v.Records = append(v.Records, inventoryRecord{key, label, at.UTC().Format(time.RFC3339) + " · " + detail})
		}
		if len(v.Records) == 0 {
			v.fact("Results", "No matching reviews")
		}
		return rev, rows.Err()
	}
	if log {
		seq, err := strconv.ParseInt(id, 10, 64)
		if err != nil || seq < 1 {
			return nil, inventoryDenied
		}
		var action, reason, actor, key string
		var edition int
		var at time.Time
		err = db.QueryRowContext(ctx, "SELECT review_id,action,reason,actor,revision,at FROM deployables_review_decisions WHERE "+reviewScope+" AND sequence_id=$4", account, v.ID, store, seq).Scan(&key, &action, &reason, &actor, &edition, &at)
		if err != nil {
			return nil, inventoryDenied
		}
		v.fact("Review", key)
		v.fact("Revision", strconv.Itoa(edition))
		v.fact("Decision", actionLabel(action))
		v.fact("Reason", strings.ReplaceAll(reason, "_", " "))
		v.fact("Moderator", actor)
		v.fact("Recorded", at.UTC().Format(time.RFC3339))
		return append(rev, id), nil
	}
	var product, title, body, author, state string
	var rating sql.NullInt64
	var version, revision int
	var posted time.Time
	err = db.QueryRowContext(ctx, "SELECT product,title,body,author,state,rating,revision,version,submitted FROM deployables_reviews WHERE "+reviewScope+"AND review_id=$4", account, v.ID, store, id).Scan(&product, &title, &body, &author, &state, &rating, &revision, &version, &posted)
	if err != nil {
		return nil, inventoryDenied
	}
	rev = append(rev, strconv.Itoa(version), strconv.Itoa(revision), state)
	v.fact("Status", state)
	v.fact("Product", product)
	v.fact("Submitted", posted.UTC().Format(time.RFC3339))
	v.fact("Display name", author)
	if rating.Valid {
		v.fact("Rating", fmt.Sprintf("%d of 5", rating.Int64))
	}
	v.fact("Title", title)
	v.fact("Review", body)
	rows, err := db.QueryContext(ctx, "SELECT action,reason,revision,actor,at FROM deployables_review_decisions WHERE "+reviewScope+" AND review_id=$4 AND version<=$5 ORDER BY version DESC LIMIT 51", account, v.ID, store, id, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var action, reason, actor string
		var edition int
		var at time.Time
		if err := rows.Scan(&action, &reason, &edition, &actor, &at); err != nil {
			return nil, err
		}
		count++
		if count > 50 {
			v.fact("Earlier decisions", "Showing the latest 50")
			break
		}
		v.fact(actionLabel(action), fmt.Sprintf("%s · revision %d · %s %s", at.UTC().Format(time.RFC3339), edition, actor, strings.ReplaceAll(reason, "_", " ")))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if r.moderator == "" {
		return rev, nil
	}
	choices := map[string]reviewAction{}
	for _, c := range reviewChoices(state, approver == r.moderator) {
		key, label := c.action, actionLabel(c.action)
		if c.reason != "" {
			key += "." + c.reason
			label += " · " + strings.ReplaceAll(c.reason, "_", " ")
		}
		note := "Record this decision. No email will be sent."
		if c.action == "publishReview" && display {
			note = "This review will be visible on the public product page."
		}
		if c.action == "removeReview" {
			note = "Withdraw the published review and keep its decision history."
		}
		v.change(site, key, label, note, "", nil)
		choices[key] = c
	}
	v.moderate = func(ctx context.Context, key string) error {
		c, ok := choices[key]
		if !ok {
			return inventoryDenied
		}
		// Commit a single version and the decision that explains it together.
		// Recheck the named approver and display policy in the same statement.
		result, err := db.ExecContext(ctx, `WITH changed AS (
 UPDATE deployables_reviews SET state=$7,version=version+1 WHERE `+reviewScope+` AND review_id=$4 AND version=$5 AND revision=$6
 AND COALESCE((SELECT display FROM deployables_review_policy WHERE `+reviewScope+`),false)=$11
 AND ($9<>'removeReview' OR EXISTS(SELECT 1 FROM deployables_review_policy WHERE `+reviewScope+` AND approver=$8))
 RETURNING account_id,site_id,store_id,review_id,version,revision)
 INSERT INTO deployables_review_decisions(account_id,site_id,store_id,review_id,version,revision,actor,action,reason)
 SELECT account_id,site_id,store_id,review_id,version,revision,$8,$9,$10 FROM changed`, account, v.ID, store, id, version, revision, c.next, r.moderator, c.action, c.reason, display)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return inventoryDenied
		}
		return nil
	}
	return rev, nil
}

func actionLabel(a string) string {
	return map[string]string{"publishReview": "Publish review", "declineReview": "Decline", "askToFix": "Record requested correction", "escalate": "Flag for attention", "removeReview": "Remove review"}[a]
}

func (p *publisher) publishedReviews(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	site, ok := shopper.ReadSite(ctx)
	if !ok || !site.Enabled || site.Sandbox || args["siteId"] != site.ID || args["storeId"] != site.StoreID {
		return nil, inventoryDenied
	}
	reviews := []map[string]any{}
	out := map[string]any{"reviews": reviews}
	if os.Getenv("MEMQL_PRODUCT_REVIEWS") != "on" {
		return packageResult(out)
	}
	if p.reviewDB == nil || p.reviewDB() == nil {
		return nil, inventoryDenied
	}
	limit := 200
	if n := siteText(args, "limit"); n != "" {
		v, err := strconv.Atoi(n)
		if err != nil || v < 1 || v > 200 {
			return nil, memql.ErrInvalidArgument
		}
		limit = v
	}
	acct, err := memql.BareAccountID(site.AccountID)
	if err != nil {
		return nil, inventoryDenied
	}
	rows, err := p.reviewDB().QueryContext(ctx, `SELECT author,title,body,rating,submitted,count(*) OVER(),count(rating) OVER(),avg(rating) OVER(),
 count(*) FILTER(WHERE rating=1) OVER(),count(*) FILTER(WHERE rating=2) OVER(),count(*) FILTER(WHERE rating=3) OVER(),count(*) FILTER(WHERE rating=4) OVER(),count(*) FILTER(WHERE rating=5) OVER()
 FROM deployables_reviews JOIN deployables_review_policy USING(account_id,site_id,store_id)
 WHERE `+reviewScope+` AND display AND state='published' AND product=$4 ORDER BY submitted DESC,review_id DESC LIMIT $5`, "v1:accounts:account:"+acct, memql.BareShortId(site.ID), memql.BareShortId(site.StoreID), siteText(args, "productHandle"), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var author, title, body string
		var at time.Time
		var n, rated int
		var avg sql.NullFloat64
		var rating sql.NullInt64
		var stars [5]int
		if err := rows.Scan(&author, &title, &body, &rating, &at, &n, &rated, &avg, &stars[0], &stars[1], &stars[2], &stars[3], &stars[4]); err != nil {
			return nil, err
		}
		entry := map[string]any{"authorName": author, "title": title, "body": body, "createdAt": at.UTC().Format(time.RFC3339)}
		if rating.Valid {
			entry["rating"] = rating.Int64
		}
		reviews = append(reviews, entry)
		if avg.Valid && len(reviews) == 1 {
			out["summary"] = map[string]any{"ratingCount": rated, "reviewCount": n, "average": avg.Float64, "stars": map[int]int{1: stars[0], 2: stars[1], 3: stars[2], 4: stars[3], 5: stars[4]}}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out["reviews"] = reviews
	return packageResult(out)
}
