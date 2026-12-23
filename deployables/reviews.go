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
	"github.com/MemQL/OS/discovery"
)

func init() {
	shopper.RegisterRead(shopper.Read{App: "reviews", Name: "published", Construct: "publishedProductReviews", Kind: shopper.KindBuiltin, Private: true, Description: "Published product reviews for this storefront.", Fields: []shopper.Field{{Name: "productHandle", Required: true, MaxLength: 160}, {Name: "limit", MaxLength: 3}}})
}

func reviewStore(s map[string]any) (string, bool) {
	binding, _ := s["binding"].(map[string]any)
	store := memql.BareShortId(siteText(binding, "storeId"))
	return store, s["kind"] == "shopify_storefront" && s["status"] != "archived" && inventoryID.MatchString(store)
}

// Apply the same criteria to all ratings, including critical reviews.
var reviewReason = map[string]string{
	"spam_or_advertising":    "Promotes a different business, repeats advertising or posts promotional links.",
	"profanity":              "Uses offensive language in context. A word fragment or mild frustration alone does not qualify.",
	"harassing_or_obscene":   "Targets a person with threats or abuse, or contains obscene material.",
	"discriminatory":         "Attacks a person or group on the basis of identity.",
	"personal_information":   "Exposes personal information such as a private address or phone number.",
	"defamatory":             "Makes an unsupported factual accusation that harms a reputation. Distinguish opinion from fact.",
	"false_or_dangerous":     "Contains a demonstrably false claim or dangerous instructions.",
	"believed_fake":          "Specific evidence suggests the writer did not have the experience described.",
	"unrelated":              "Does not concern the product, purchase or service. Criticism and low ratings alone do not qualify.",
	"confidential":           "Discloses restricted information that should remain private.",
	"undisclosed_connection": "There is evidence of a material relationship that the writer did not disclose.",
	"reviewer_request":       "The writer has asked to withdraw this review. Verify the request first.",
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

func (r inventoryReader) productReviews(ctx context.Context, v *operationPage, account string, site map[string]any, id, after, search string) ([]string, error) {
	store, ok := reviewStore(site)
	if !ok || r.reviews == nil || r.can == nil || !r.can(partPrefix+"reviews") {
		return nil, inventoryDenied
	}
	if v.Section == "reviewWork" && (r.moderator == "" || r.recheckReview == nil) {
		return nil, inventoryDenied
	}
	filter := reviewFilter{account, v.ID, store, v.Section, search}
	after, err := filter.resume(after)
	if err != nil {
		return nil, err
	}
	db := r.reviews
	// A store can change after the log opens. Resolve the decision again
	// within the current binding rather than following a bare review ID.
	if source, linked := strings.CutPrefix(id, "decision."); linked {
		n, err := strconv.ParseInt(source, 10, 64)
		if v.Section != "reviews" || err != nil || n < 1 || strconv.FormatInt(n, 10) != source {
			return nil, inventoryDenied
		}
		if err := db.QueryRowContext(ctx, "SELECT review_id FROM deployables_review_decisions WHERE "+reviewScope+" AND sequence_id=$4", account, v.ID, store, n).Scan(&id); err != nil {
			discovery.NoteReadFailure(ctx, err)
			return nil, inventoryDenied
		}
	}
	if id != "" && !inventoryID.MatchString(id) {
		return nil, inventoryDenied
	}
	var approver, policyVersion string
	var display bool
	err = db.QueryRowContext(ctx, "SELECT display,approver,xmin::text FROM deployables_review_policy WHERE "+reviewScope, account, v.ID, store).Scan(&display, &approver, &policyVersion)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v.fact("Public display", map[bool]string{true: "Enabled for published reviews", false: "Off"}[display])
	rev := []string{store, approver, strconv.FormatBool(display), policyVersion}
	if v.Section == "reviewSettings" {
		if id != "" || after != "" || search != "" {
			return nil, inventoryDenied
		}
		current, err := r.reviewSettings(ctx, v, site, filter, display, approver, policyVersion)
		return append(rev, current...), err
	}
	if v.Section == "reviewPolicy" {
		if id != "" || after != "" || search != "" {
			return nil, inventoryDenied
		}
		r.reviewPolicy(v, site, filter, display, approver, policyVersion)
		return rev, r.invitationPolicy(ctx, v, site, filter, approver, policyVersion)
	}
	if v.Section == "reviewWork" && id == "" {
		return rev, reviewWork(ctx, db, v, filter, after)
	}
	if v.Section == "reviewFollowup" && id == "" {
		return rev, reviewFollowups(ctx, db, v, filter, after)
	}
	if v.Section == "reviewLog" {
		return append(rev, id), reviewDecisions(ctx, db, v, filter, id, after)
	}
	if id == "" {
		return rev, reviewQueue(ctx, db, v, filter, after)
	}
	var product, title, body, author, state, task string
	var rating sql.NullInt64
	var version, revision int
	var posted time.Time
	var verified, erased bool
	err = db.QueryRowContext(ctx, "SELECT r.product,r.title,r.body,r.author,r.state,r.rating,r.revision,r.version,r.submitted,COALESCE(task.action,''),EXISTS(SELECT 1 FROM deployables_review_decisions d WHERE (d.account_id,d.site_id,d.store_id,d.review_id)=(r.account_id,r.site_id,r.store_id,r.review_id) AND d.action='eraseReviewer'),EXISTS(SELECT 1 FROM deployables_review_requests q WHERE (q.account_id,q.site_id,q.store_id,q.review_id,q.product)=(r.account_id,r.site_id,r.store_id,r.review_id,r.product) AND q.verified AND q.submitted_at IS NOT NULL)"+followupFrom+"AND r.review_id=$4", account, v.ID, store, id).Scan(&product, &title, &body, &author, &state, &rating, &revision, &version, &posted, &task, &erased, &verified)
	if err != nil {
		discovery.NoteReadFailure(ctx, err)
		return nil, inventoryDenied
	}
	open := task == "escalate" || task == "askToFix"
	if v.Section == "reviewWork" {
		if !open && state != "waiting" {
			return nil, inventoryDenied
		}
		v.fact("Next step", reviewTask(task))
	}
	if v.Section == "reviewFollowup" && !open {
		return nil, inventoryDenied
	}
	rev = append(rev, id, strconv.Itoa(version), strconv.Itoa(revision), state, task, strconv.FormatBool(verified))
	v.fact("Verified buyer", map[bool]string{true: "Verified purchase request submitted", false: "No verified purchase evidence for this review"}[verified])
	if open {
		v.fact("Open follow-up", actionLabel(task)+". Review the decision history before resolving.")
	}
	v.fact("Status", state)
	v.fact("Revision", strconv.Itoa(revision))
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
	if erased {
		v.fact("Writer data", "Erased. The review is permanently withdrawn.")
		return rev, nil
	}
	if r.moderator == "" || r.recheckReview == nil {
		return rev, nil
	}
	choices := map[string]reviewAction{}
	for _, c := range reviewManagementChoices(state, approver == r.moderator, open) {
		if v.Section == "reviewWork" && open && c.action == task {
			continue
		}
		key, label := c.action, actionLabel(c.action)
		if c.reason != "" {
			key += "." + c.reason
			label += " · " + strings.ReplaceAll(c.reason, "_", " ")
		}
		note := "Record this decision. No email will be sent."
		if c.action == "publishReview" {
			note = "Record approval. Public display is off for this storefront. No email will be sent."
			if display {
				note = "Approve this review for public display when the website and shopper reads are enabled."
			}
		}
		if c.action == "resolveFollowup" {
			note = "Resolve the open flags and correction requests for this revision. Visibility stays unchanged. No email will be sent."
		}
		if c.action == "removeReview" {
			note = "Withdraw the published review and keep its decision history."
		}
		if c.action == "askToFix" {
			note = "Record the requested correction. The review stays waiting and no email is sent."
		}
		if c.action == "escalate" {
			note = "Flag for follow-up. This does not change visibility or send email."
		}
		if meaning := reviewReason[c.reason]; meaning != "" {
			note = meaning + " " + note
		}
		v.change(site, key, label, note, "", nil)
		choices[key] = c
	}
	if v.Section == "reviews" && r.privacyAllowed(approver, "eraseReviewer") {
		v.change(site, "eraseReviewer", "Permanently erase writer data", "Only after verifying the writer’s request. This permanently withdraws the review, closes its link and removes the name, title, text and rating. The decision log remains. This cannot be undone.", "", nil)
	}
	if len(v.Records) != 0 {
		v.Subject = fmt.Sprintf("%s · revision %d\n%s\n%s", product, revision, title, body)
	}
	v.moderate = func(ctx context.Context, key string) error {
		if key == "eraseReviewer" && v.Section == "reviews" && r.privacyAllowed(approver, key) {
			if err := r.recheckReview(ctx, site, store, true); err != nil {
				return err
			}
			return (reviewPrivacy{filter, r.moderator, policyVersion}).erase(ctx, db, id, version, revision)
		}
		c, ok := choices[key]
		if !ok {
			return inventoryDenied
		}
		if err := r.recheckReview(ctx, site, store, false); err != nil {
			return err
		}
		// Commit a single version and the decision that explains it together.
		// Recheck the named approver and display policy in the same statement.
		result, err := db.ExecContext(ctx, `WITH changed AS (
 UPDATE deployables_reviews SET state=$7,version=version+1 WHERE `+reviewScope+` AND review_id=$4 AND version=$5 AND revision=$6
 AND COALESCE((SELECT display FROM deployables_review_policy WHERE `+reviewScope+`),false)=$11
 AND COALESCE((SELECT xmin::text FROM deployables_review_policy WHERE `+reviewScope+`),'')=$12
 AND ($9<>'removeReview' OR EXISTS(SELECT 1 FROM deployables_review_policy WHERE `+reviewScope+` AND approver=$8))
 RETURNING account_id,site_id,store_id,review_id,version,revision)
 INSERT INTO deployables_review_decisions(account_id,site_id,store_id,review_id,version,revision,actor,action,reason)
 SELECT account_id,site_id,store_id,review_id,version,revision,$8,$9,$10 FROM changed`, account, v.ID, store, id, version, revision, c.next, r.moderator, c.action, c.reason, display, policyVersion)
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

var reviewActionLabels = map[string]string{"eraseReviewer": "Writer data erased", "publishReview": "Publish review", "declineReview": "Decline", "askToFix": "Record requested correction", "escalate": "Flag for attention", "removeReview": "Remove review", "resolveFollowup": "Resolve follow-up"}

func actionLabel(a string) string { return reviewActionLabels[a] }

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
	rows, err := p.reviewDB().QueryContext(ctx, `SELECT author,title,body,rating,submitted,
 EXISTS(SELECT 1 FROM deployables_review_requests q WHERE q.account_id=deployables_reviews.account_id AND q.site_id=deployables_reviews.site_id AND q.store_id=deployables_reviews.store_id AND q.product=deployables_reviews.product AND q.review_id=deployables_reviews.review_id AND q.verified AND q.submitted_at IS NOT NULL),
 count(*) OVER(),count(rating) OVER(),round(avg(rating) OVER(),2),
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
		var verified bool
		var n, rated int
		var avg sql.NullFloat64
		var rating sql.NullInt64
		var stars [5]int
		if err := rows.Scan(&author, &title, &body, &rating, &at, &verified, &n, &rated, &avg, &stars[0], &stars[1], &stars[2], &stars[3], &stars[4]); err != nil {
			return nil, err
		}
		entry := map[string]any{"authorName": author, "title": title, "body": body, "createdAt": at.UTC().Format(time.RFC3339)}
		if rating.Valid {
			entry["rating"] = rating.Int64
		}
		if verified {
			entry["verifiedBuyer"] = true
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
