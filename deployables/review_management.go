package deployables

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

//go:embed review_hide.sql
var reviewHide string

// approves says whether the person takes reviews down: whoever the store names for it, and
// whoever owns the instance. Where places decide it is whoever decides on reviews.
func (r inventoryReader) approves(approver string) bool {
	return r.moderator != "" && discovery.ByPlace(func() bool { return r.moderator == approver || r.ownsInstance }, func() bool { return true })
}

func (r inventoryReader) canHideReviews(approver string, display bool) bool {
	return display && r.approves(approver) && r.can != nil && r.can(partPrefix+"reviews") &&
		discovery.ByPlace(func() bool { return r.can(partPrefix + "publish") }, func() bool { return true })
}

// Side-table writes do not participate in Engine mutations. Recheck the
// actual person, membership, grants and live binding after reading the page.
// What could not be read is an error of its own, and not a refusal.
func (r inventoryReader) reviewWriteCheck(e *memql.MemQLEngine, account, user string) func(context.Context, map[string]any, string, bool) error {
	return func(ctx context.Context, site map[string]any, store string, hide bool) (err error) {
		ctx, failures := e.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
		defer func() { err = cmp.Or(discovery.Unread(ctx, failures), err) }()
		person, err := auth.RequirePersonSession(ctx)
		ac, ok := auth.AccessFromContext(ctx)
		if err := discovery.NotThere("reviews"); err != nil {
			return err
		}
		if err != nil || person != user || !ok || ac == nil || discovery.NeedsDataRight() && discovery.HelpsRunInstance(ac.Role, account) || r.moderator == "" || r.moderator != memql.BareShortId(person) ||
			os.Getenv("MEMQL_GENERATED_CHANGES") != "on" || os.Getenv("MEMQL_PRODUCT_REVIEWS") != "on" {
			return inventoryDenied
		}
		memberships, err := e.PersonAccounts(ctx, user)
		if err != nil {
			return err
		}
		member := false
		for _, m := range memberships {
			if "v1:accounts:account:"+m.AccountID == account {
				member = true
				break
			}
		}
		if !member || !e.MayAccessAccountContent(ctx, account) || !discovery.ByPlace(func() bool {
			return e.OrganizationCapable(ctx, account, "read", "app:deployables") &&
				e.OrganizationCapable(ctx, account, "read", "data") && e.OrganizationCapable(ctx, account, "update", "data") &&
				e.OrganizationCapable(ctx, account, "execute", partPrefix+"reviews") && (!hide || e.OrganizationCapable(ctx, account, "execute", partPrefix+"publish"))
		}, func() bool { return discovery.Permitted(ctx, e, account, "reviews/decide") }) {
			return inventoryDenied
		}
		fresh, err := r.pageSite(ctx, account, memql.BareShortId(siteText(site, "id")))
		if err != nil {
			return err
		}
		current, active := reviewStore(fresh)
		if !active || current != store || !rowTime(fresh, "createdAt").Equal(rowTime(site, "createdAt")) {
			return inventoryDenied
		}
		return nil
	}
}

// recheckPrivacy is recheckReview before an export or an erasure. Where places decide it asks
// again whether they are still the Owner or a Manager, too.
func (r inventoryReader) recheckPrivacy(ctx context.Context, site map[string]any, store string) error {
	if err := r.recheckReview(ctx, site, store, true); err != nil || discovery.NeedsDataRight() {
		return err
	}
	if r.stillLeads == nil {
		return inventoryDenied
	}
	return r.stillLeads(ctx)
}

func (r inventoryReader) reviewSettings(ctx context.Context, v *operationPage, site map[string]any, f reviewFilter, display bool, approver, policyVersion string) ([]string, error) {
	db := r.reviews
	var published, waiting, open int
	err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state='published'),count(*) FILTER (WHERE state='waiting'),
 count(*) FILTER (WHERE task.action IN ('escalate','askToFix')) `+followupFrom, f.account, f.site, f.store).Scan(&published, &waiting, &open)
	if err != nil {
		return nil, err
	}
	v.fact("Moderation", map[bool]string{true: "You can moderate reviews", false: "Read only"}[r.moderator != "" && os.Getenv("MEMQL_GENERATED_CHANGES") == "on"])
	v.fact("Current reviews", fmt.Sprintf("%d waiting · %d published · %d with open follow-up", waiting, published, open))
	approverStatus := "No removal approver assigned"
	switch {
	case policyVersion == "":
		approverStatus = "No display policy. Public reviews stay hidden."
	case r.approves(approver):
		approverStatus = "You approve removals"
	case approver != "":
		approverStatus = "A removal approver is named. Current moderation rights are required."
	}
	v.fact("Removal authority", approverStatus)
	visibility := "Published reviews are eligible for public reads."
	switch {
	case !display:
		visibility = "The display policy keeps published reviews private."
	case site["status"] != "live":
		visibility = "The website is offline."
	case site["shopperForms"] != true:
		visibility = "Shopper forms and reads are disabled."
	case published == 0:
		visibility = "No published reviews for this storefront."
	}
	v.fact("Public read readiness", visibility)
	v.fact("Review requests", "This screen sends no invitations, reminders or correction emails.")
	v.fact("Decision reasons", "Select a listed reason for a decline, correction or removal. A low rating alone is never a reason.")
	var hiddenAt time.Time
	err = db.QueryRowContext(ctx, "SELECT at FROM deployables_review_policy_changes WHERE "+reviewScope+" ORDER BY sequence_id DESC LIMIT 1", f.account, f.site, f.store).Scan(&hiddenAt)
	if err == nil {
		v.fact("Last display pause", hiddenAt.UTC().Format(time.RFC3339))
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if r.privacyAllowed(approver, "exportReviews") {
		v.change(site, "exportReviews", "Download review records", "Save the current store’s reviews, author names, decisions, display settings and request dates as private JSON. Keep this file secure. Large exports over 4 MiB are refused.", "", nil)
		v.download = func(ctx context.Context) (string, error) {
			if !r.privacyAllowed(approver, "exportReviews") {
				return "", inventoryDenied
			}
			if err := r.recheckPrivacy(ctx, site, f.store); err != nil {
				return "", err
			}
			return (reviewPrivacy{f, r.moderator, policyVersion}).export(ctx, db)
		}
	}
	if r.canHideReviews(approver, display) && r.recheckReview != nil {
		v.change(site, "hideReviews", "Hide published reviews", "Stop serving all published reviews on this storefront. Keep the reviews, decisions and approver. Restoring public display requires a separate policy change.", "", nil)
		v.moderate = func(ctx context.Context, action string) error {
			if action != "hideReviews" {
				return inventoryDenied
			}
			if err := r.recheckReview(ctx, site, f.store, true); err != nil {
				return err
			}
			result, err := r.reviews.ExecContext(ctx, reviewHide, f.account, f.site, f.store, approver, policyVersion, r.moderator)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return inventoryDenied
			}
			return nil
		}
	}
	return []string{strconv.Itoa(published), strconv.Itoa(waiting), strconv.Itoa(open)}, nil
}

// The latest attention decision for this text determines follow-up. A
// visibility decision does not quietly resolve a safety concern.
const followupFrom = ` FROM deployables_reviews r
 LEFT JOIN LATERAL (
  SELECT d.sequence_id,d.action,d.at FROM deployables_review_decisions d
  WHERE d.account_id=r.account_id AND d.site_id=r.site_id AND d.store_id=r.store_id AND d.review_id=r.review_id
  AND d.revision=r.revision AND d.version<=r.version AND d.action IN ('escalate','askToFix','resolveFollowup')
  ORDER BY d.version DESC LIMIT 1
 ) task ON true WHERE ` + reviewScope

func reviewFollowups(ctx context.Context, db *sql.DB, v *operationPage, f reviewFilter, after string) error {
	var cursor int64
	if after != "" {
		n, err := strconv.ParseInt(after, 10, 64)
		if err != nil || n < 1 || strconv.FormatInt(n, 10) != after {
			return inventoryDenied
		}
		cursor = n
	}
	const source = followupFrom + reviewMatch + " AND task.action IN ('escalate','askToFix') "
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*)"+source, f.account, f.site, f.store, f.term).Scan(&count); err != nil {
		return err
	}
	v.fact("Open follow-up", fmt.Sprintf("%d reviews · oldest open flags and corrections first", count))
	rows, err := db.QueryContext(ctx, `SELECT r.review_id,r.product,r.title,r.state,task.action,task.sequence_id,task.at`+source+`AND task.sequence_id>$5 ORDER BY task.sequence_id LIMIT 26`, f.account, f.site, f.store, f.term, cursor)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(v.Records) == 25 {
			v.Next = f.cursor(strconv.FormatInt(cursor, 10))
			break
		}
		var key, product, title, state, action string
		var at time.Time
		if err = rows.Scan(&key, &product, &title, &state, &action, &cursor, &at); err != nil {
			return err
		}
		label := strings.TrimSpace(title)
		if label == "" {
			label = product
		}
		note := fmt.Sprintf("%s · %s · %s · %s", product, actionLabel(action), state, at.UTC().Format(time.RFC3339))
		v.Records = append(v.Records, inventoryRecord{key, label, note})
	}
	if len(v.Records) == 0 {
		v.fact("Results", "No matching open follow-up")
	}
	return rows.Err()
}

func reviewManagementChoices(state string, approver, open bool) []reviewAction {
	choices := reviewChoices(state, approver)
	if open && len(choices) != 0 {
		choices = append(choices, reviewAction{"resolveFollowup", "", state})
	}
	return choices
}
