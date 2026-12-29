package deployables

import (
	"context"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// review_policy.go -- whether a store's published reviews show, and who of its
// organization may remove one. Commands reach this section; no screen lists it.

// Each change is one statement: the policy at the version that was read, and
// the line of its log. A first approver creates the policy, with the reviews
// still hidden.
const (
	reviewShow = `WITH shown AS (
 UPDATE deployables_review_policy SET display=true WHERE ` + reviewScope + ` AND NOT display AND approver=$4 AND xmin::text=$5
 RETURNING account_id,site_id,store_id)
INSERT INTO deployables_review_policy_changes(account_id,site_id,store_id,actor,action)
SELECT account_id,site_id,store_id,$4,'showReviews' FROM shown`
	reviewApprover = `WITH named AS (
 INSERT INTO deployables_review_policy AS policy(account_id,site_id,store_id,approver) VALUES($1,$2,$3,$6)
 ON CONFLICT (account_id,site_id,store_id) DO UPDATE SET approver=EXCLUDED.approver WHERE policy.xmin::text=$5
 RETURNING account_id,site_id,store_id)
INSERT INTO deployables_review_policy_changes(account_id,site_id,store_id,actor,action,subject)
SELECT account_id,site_id,store_id,$4,'setApprover',$6 FROM named`
)

// reviewPolicy shows a store's policy and offers what this person may change.
// The owner of the organization names the approver, as does the approver named
// before: a moderator who could name themselves would remove reviews on
// nobody's authority. Only the approver shows the reviews, as only they hide
// them. Where places decide whoever decides on reviews hides them too, and the
// Owner or a Manager stands where the organization's owner does here.
func (r inventoryReader) reviewPolicy(v *operationPage, site map[string]any, f reviewFilter, display bool, approver, version string) {
	v.fact("Removal approver", map[bool]string{true: approver, false: "Nobody. No review can be removed."}[approver != ""])
	named := r.named(approver) && r.canHideReviews(approver, true)
	leads := discovery.ByPlace(func() bool { return r.owner }, func() bool { return r.leads })
	if r.recheckReview == nil || !named && !(leads && r.canHideReviews(r.moderator, true)) {
		return
	}
	if named && r.moderator == approver && !display {
		v.change(site, "showReviews", "Show published reviews", "Serve the published reviews of this store on its website, now and from here on.", "", nil)
	}
	fields := map[string]any{}
	v.change(site, "setApprover", "Name the removal approver", "The one person who may remove a review, show or hide the reviews, and export or erase the records.", "", fields)
	v.moderate = func(ctx context.Context, action string) error {
		statement, args := reviewShow, []any{f.account, f.site, f.store, r.moderator, version}
		if action == "setApprover" {
			person := siteText(fields, "person")
			if err := r.judgesApprover(ctx, person); err != nil {
				return err
			}
			statement, args = reviewApprover, append(args, person)
		}
		if named {
			if err := r.recheckReview(ctx, site, f.store, true); err != nil {
				return err
			}
		} else if err := r.recheckPrivacy(ctx, site, f.store); err != nil { // the Owner or a Manager still
			return err
		}
		result, err := r.reviews.ExecContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return inventoryDenied
		}
		return nil
	}
}

// approvesReviews judges the person named as a store's approver, not the
// caller, by what deciding asks of anybody: a member of the organization with
// its rights to moderate and publish, who does not only help run the instance.
func (p *publisher) approvesReviews(ctx context.Context, e *memql.MemQLEngine, account, person string) error {
	instance, err := memql.ContextAsInstance(memql.ContextWithFreshRead(ctx), "system:deployables:reviews")
	if err != nil {
		return err
	}
	q, err := parser.RenderCall("query userByIdSystem", map[string]any{"userId": person})
	if err != nil {
		return err
	}
	result, err := p.engine.Execute(auth.ContextWithInternalOrigin(instance), q)
	if err != nil || result == nil {
		return inventoryDenied
	}
	rows := memql.MaterializeRows(result.OutputPayload())
	if len(rows) != 1 || rows[0]["active"] == false || memql.BareShortId(siteText(rows[0], "id")) != person || siteText(rows[0], "role") == "" {
		return inventoryDenied
	}
	user := siteText(rows[0], "id")
	ctx = auth.ContextWithUserActor(auth.ContextWithClientOrigin(memql.ContextWithFreshRead(ctx)), user)
	ctx, failures := e.OrganizationReadContext(e.ContextForPerson(ctx, user, auth.Role(siteText(rows[0], "role"))))
	if err := reviewStanding(ctx, e, account, user, true); err != nil {
		return err
	}
	return failures.Err()
}

// reviewStanding is what the reviews of an organization ask of the person ctx
// carries: a member, not somebody who only helps run the instance, with its rights to
// moderate and, for the store's policy and records, to publish. Where places decide it is a
// member who may decide on reviews.
func reviewStanding(ctx context.Context, e *memql.MemQLEngine, account, user string, publish bool) error {
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || discovery.NeedsDataRight() && discovery.HelpsRunInstance(ac.Role, account) {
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
			e.OrganizationCapable(ctx, account, "execute", partPrefix+"reviews") && (!publish || e.OrganizationCapable(ctx, account, "execute", partPrefix+"publish"))
	}, func() bool { return discovery.Permitted(ctx, e, account, "reviews/decide") }) {
		return inventoryDenied
	}
	return nil
}
