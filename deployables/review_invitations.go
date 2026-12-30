package deployables

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/deployables/sites"
)

// review_invitations.go -- asking buyers for a review: the store's setting, and
// what the reviewdue worker needs to act on it. Orders come from the reader
// that holds the shop's credential (commerceapp/paid_orders.go), the email goes
// out through the email app (campaigns/invitation.go), and this file joins them
// on the authority of the person who turned the invitations on.

const personPrefix = "v1:identity:user:"

// Each change is one statement with its line in the policy's log, as in
// review_policy.go.
const (
	reviewInvite = `WITH started AS (
 UPDATE deployables_review_policy SET invite=true,invite_by=$4,invite_delay=$6,invite_template=$7,invite_sender=$8 WHERE ` + reviewScope + ` AND approver=$4 AND xmin::text=$5
 RETURNING account_id,site_id,store_id)
INSERT INTO deployables_review_policy_changes(account_id,site_id,store_id,actor,action,subject)
SELECT account_id,site_id,store_id,$4,'startInvitations',$9 FROM started`
	reviewStopInvites = `WITH stopped AS (
 UPDATE deployables_review_policy SET invite=false WHERE ` + reviewScope + ` AND invite AND approver=$4 AND xmin::text=$5
 RETURNING account_id,site_id,store_id)
INSERT INTO deployables_review_policy_changes(account_id,site_id,store_id,actor,action)
SELECT account_id,site_id,store_id,$4,'stopInvitations' FROM stopped`
)

type inviteSettings struct {
	days             int
	template, sender string
}

func (in inviteSettings) String() string {
	return strconv.Itoa(in.days) + " " + in.template + " " + in.sender
}

// parseInvite reads the days after the order, the template and the sender. With
// the three days a pass looks back, 56 days stay within the 60 that Shopify's
// read_orders reaches.
func parseInvite(entry string) (inviteSettings, bool) {
	parts := strings.Split(entry, " ")
	if len(parts) != 3 {
		return inviteSettings{}, false
	}
	days, err := strconv.Atoi(parts[0])
	in := inviteSettings{days, parts[1], parts[2]}
	return in, err == nil && days >= 1 && days <= 56 && inventoryID.MatchString(in.template) && inventoryID.MatchString(in.sender) && in.String() == entry
}

// invitationPolicy adds the store's invitations to its policy page, and offers
// them to the approver, who answers for what the reviews of the store do.
func (r inventoryReader) invitationPolicy(ctx context.Context, v *operationPage, site map[string]any, f reviewFilter, approver, version string) error {
	var on, elsewhere bool
	var by string
	var in inviteSettings
	var sent, skipped, failed, givenUp, pending int
	err := r.reviews.QueryRowContext(ctx, `SELECT COALESCE(p.invite,false),COALESCE(p.invite_by,''),COALESCE(p.invite_delay,0),COALESCE(p.invite_template,''),COALESCE(p.invite_sender,''),
 EXISTS(SELECT 1 FROM deployables_review_policy WHERE account_id=$1 AND store_id=$3 AND site_id<>$2 AND invite),
 i.sent,i.skipped,i.failed,i.given_up,i.pending
 FROM (SELECT count(*) FILTER (WHERE state='sent') AS sent,count(*) FILTER (WHERE state='skipped') AS skipped,
  count(*) FILTER (WHERE state='failed' AND envelope<>'') AS failed,
  count(*) FILTER (WHERE state='failed' AND envelope='') AS given_up,count(*) FILTER (WHERE state='pending') AS pending
  FROM deployables_review_invitations WHERE `+reviewScope+`) i
 LEFT JOIN (SELECT * FROM deployables_review_policy WHERE `+reviewScope+`) p ON true`, f.account, f.site, f.store).
		Scan(&on, &by, &in.days, &in.template, &in.sender, &elsewhere, &sent, &skipped, &failed, &givenUp, &pending)
	if err != nil {
		return err
	}
	state := "Off"
	switch {
	case on:
		state = fmt.Sprintf("On, %d days after the order, with template %s and sender %s, on the authority of %s", in.days, in.template, in.sender, by)
	case elsewhere:
		state = "Off. Another website already invites this store's buyers."
	}
	v.fact("Review invitations", state)
	v.fact("Invitations", fmt.Sprintf("%d sent · %d opted out · %d to try again · %d given up · %d unconfirmed", sent, skipped, failed, givenUp, pending))
	if r.recheckReview == nil || r.invites == nil || r.moderator != approver || !r.canHideReviews(approver, true) {
		return nil
	}
	fields, others := map[string]any{}, v.moderate
	if !elsewhere {
		v.change(site, "startInvitations", "Invite buyers to review", "Email each buyer of a paid order a private link, once for each product, on your authority. It takes the days after the order, a published template and a sender.", "", fields)
	}
	if on {
		v.change(site, "stopInvitations", "Stop inviting buyers", "Send no more invitations. Links that were sent keep working until they expire.", "", nil)
	}
	v.moderate = func(ctx context.Context, action string) error {
		statement, args := reviewStopInvites, []any{f.account, f.site, f.store, r.moderator, version}
		switch action {
		case "startInvitations":
			if err := r.invites.InvitationAllowed(ctx, f.account); err != nil {
				return err
			}
			in, _ := fields["invite"].(inviteSettings)
			if _, err := r.invites.InvitationReady(ctx, reviewdue.Mail{Owner: personPrefix + r.moderator, Account: f.account, Template: in.template, Sender: in.sender}); err != nil {
				return err
			}
			statement, args = reviewInvite, append(args, in.days, in.template, in.sender, in.String())
		case "stopInvitations":
		default:
			return others(ctx, action)
		}
		if err := r.recheckReview(ctx, site, f.store, true); err != nil {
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
	return nil
}

// InvitationsSend says whether review invitations of the organization that are
// on send the template. With the reviews off, or no database, none does.
func InvitationsSend(ctx context.Context, db *sql.DB, account, templateID string) (bool, error) {
	if os.Getenv("MEMQL_PRODUCT_REVIEWS") != "on" || db == nil {
		return false, nil
	}
	var on bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM deployables_review_policy WHERE account_id=$1 AND invite_template=$2 AND invite)", account, templateID).Scan(&on)
	return on, err
}

// paidOrders is what an invitation needs of commerce.PaidOrders.
type paidOrders interface {
	Window(ctx context.Context, from, to time.Time) ([]commerce.PaidOrder, int, error)
	One(ctx context.Context, id string) (commerce.PaidOrder, error)
}

// reviewInvitations is the worker's Service for one pass over one store. The
// orders it read stay in memory for that pass: the worker sees digests of them,
// and the buyer's address goes to the email app alone.
type reviewInvitations struct {
	p      *publisher
	orders paidOrders
	mail   reviewdue.Mailer
	domain string // of the shop whose orders are read
	base   reviewdue.Mail
	read   map[reviewdue.Digest]commerce.PaidOrder // by order, as the pass began
	buyers map[reviewdue.Digest]commerce.PaidOrder // by line, as last resolved
	why    error                                   // what stopped the pass, for the node's log
	left   int                                     // orders the reader could not use, for the same
}

func (s *reviewInvitations) Binding(ctx context.Context, scope reviewdue.Scope) (reviewdue.Binding, error) {
	b, err := s.binding(ctx, scope)
	if err != nil {
		s.why = err
	}
	return b, err
}

// binding reads the store's setting and judges, as they are now, the person
// who made it, the website, its store, and the template and sender.
func (s *reviewInvitations) binding(ctx context.Context, scope reviewdue.Scope) (reviewdue.Binding, error) {
	var none reviewdue.Binding
	e, ok := s.p.engine.(*memql.MemQLEngine)
	if !ok {
		return none, inventoryDenied
	}
	var by string
	var in inviteSettings
	err := s.p.reviewDB().QueryRowContext(ctx, "SELECT invite_by,invite_delay,invite_template,invite_sender FROM deployables_review_policy WHERE "+reviewScope+" AND invite", scope.Account, scope.Site, scope.Store).
		Scan(&by, &in.days, &in.template, &in.sender)
	if err != nil {
		return none, err
	}
	rows, err := s.p.rows(ctx, "siteById", map[string]any{"siteId": sites.SiteConcept + ":" + scope.Site})
	if err != nil {
		return none, err
	}
	if len(rows) != 1 || siteText(rows[0], "accountId") != scope.Account || rows[0]["status"] != "live" || rows[0]["shopperForms"] != true {
		return none, errors.New("the website is not live with its forms on")
	}
	site := rows[0]
	if store, ok := reviewStore(site); !ok || store != scope.Store {
		return none, errors.New("the website is bound to another store")
	}
	if rows, err = s.p.rows(ctx, "storeById", map[string]any{"storeId": "v1:deployables:store:" + scope.Store}); err != nil {
		return none, err
	}
	if len(rows) != 1 || !strings.EqualFold(siteText(rows[0], "domain"), s.domain) {
		return none, errors.New("the orders reader reads another shop than the website's store")
	}
	if err := s.p.approvesReviews(ctx, e, scope.Account, by); err != nil {
		return none, fmt.Errorf("the person who turned the invitations on: %w", err)
	}
	s.base = reviewdue.Mail{Owner: personPrefix + by, Account: scope.Account, Template: in.template, Sender: in.sender}
	ready, err := s.mail.InvitationReady(ctx, s.base)
	if err != nil {
		return none, err
	}
	raw, _ := json.Marshal([]string{by, siteText(site, "hostname"), in.template, in.sender, ready})
	return reviewdue.Binding{Policy: reviewdue.Policy{Scope: scope, Enabled: true, Delay: time.Duration(in.days) * 24 * time.Hour},
		Identity: sha256.Sum256(raw), Merchant: true, Live: true, Approved: true}, nil
}

func (s *reviewInvitations) Orders(ctx context.Context, scope reviewdue.Scope, from, to time.Time) ([]reviewdue.Order, error) {
	paid, left, err := s.orders.Window(ctx, from, to)
	s.left = left
	if err != nil {
		s.why = err
		return nil, err
	}
	out := make([]reviewdue.Order, 0, len(paid))
	for _, o := range paid {
		order := reviewOrder(scope, o)
		s.read[order.Key] = o
		out = append(out, order)
	}
	return out, nil
}

// reviewOrder is an order without its buyer: digests of the order, the address
// and the products. The address stands for a subscription's customer too, whose
// ID Shopify would only give for one more permission.
func reviewOrder(scope reviewdue.Scope, o commerce.PaidOrder) reviewdue.Order {
	out := reviewdue.Order{Scope: scope, Key: sha256.Sum256([]byte(o.ID)), Processed: o.Processed, Financial: o.Financial, Total: o.Total, Test: o.Test, Cancelled: o.Cancelled}
	if address := strings.ToLower(strings.TrimSpace(o.Email)); address != "" {
		out.Reachable, out.Recipient = true, sha256.Sum256([]byte(address))
		out.Subscriber = out.Recipient
	}
	for _, l := range o.Lines {
		line := reviewdue.Line{Amount: l.Amount, GiftCard: l.GiftCard, Subscription: l.Subscription}
		if l.Handle != "" {
			line.Product = sha256.Sum256([]byte(l.Handle))
		}
		out.Lines = append(out.Lines, line)
	}
	return out
}

// Resolve answers a line's first look from the orders the pass began with, so
// that the settled ones cost Shopify nothing. The next look comes right before
// a hand-over, and reads the order again.
func (s *reviewInvitations) Resolve(ctx context.Context, c reviewdue.Candidate) (reviewdue.Buyer, error) {
	o, ok := s.read[c.Order]
	if !ok {
		return reviewdue.Buyer{}, inventoryDenied
	}
	if _, seen := s.buyers[c.LineKey()]; seen {
		var err error
		if o, err = s.orders.One(ctx, o.ID); err != nil {
			return reviewdue.Buyer{}, err
		}
	}
	s.buyers[c.LineKey()] = o
	order := reviewOrder(c.Scope, o)
	out := reviewdue.Buyer{Order: order, Recipient: order.Recipient, Permission: "allowed"}
	for _, l := range o.Lines {
		if l.Handle != "" && sha256.Sum256([]byte(l.Handle)) == c.Product {
			out.ProductHandle = l.Handle
			break
		}
	}
	m := s.base
	m.Address = o.Email
	suppressed, err := s.mail.InvitationSuppressed(ctx, m)
	if suppressed {
		out.Permission = "suppressed"
	}
	return out, err
}

// letter is the invitation of a line to the buyer it was last resolved to.
func (s *reviewInvitations) letter(key reviewdue.Digest) (reviewdue.Mail, commerce.PaidOrder, bool) {
	o, ok := s.buyers[key]
	m := s.base
	m.Request, m.Address = fmt.Sprintf("review-%x", key), o.Email
	return m, o, ok
}

func (s *reviewInvitations) Dispatch(ctx context.Context, msg reviewdue.Message) (reviewdue.Receipt, error) {
	m, o, ok := s.letter(msg.Key)
	if !ok || reviewOrder(msg.Scope, o).Recipient != msg.Recipient {
		return reviewdue.Receipt{Key: msg.Key, State: "failed"}, nil // nothing was handed over
	}
	m.Fields = map[string]string{"productHandle": msg.ProductHandle, "reviewToken": msg.Token, "expiresOn": msg.Expires.UTC().Format("January 2, 2006")}
	for _, l := range o.Lines {
		if l.Handle == msg.ProductHandle {
			m.Fields["productTitle"] = l.Title
			break
		}
	}
	state, err := s.mail.SendInvitation(ctx, m)
	return reviewdue.Receipt{Key: msg.Key, State: state}, err
}

func (s *reviewInvitations) Reconcile(ctx context.Context, _ reviewdue.Scope, key reviewdue.Digest) (reviewdue.Receipt, error) {
	m, _, ok := s.letter(key)
	if !ok {
		return reviewdue.Receipt{}, inventoryDenied
	}
	state, err := s.mail.InvitationOutcome(ctx, m)
	return reviewdue.Receipt{Key: key, State: state}, err
}

// sendInvitations runs one pass, for the schedule alone. Without the switches or the app,
// or with no website of the store inviting, it sends and reads nothing. A link
// that expired is forgotten either way.
func (p *publisher) sendInvitations(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || ac == nil || !ac.Synthetic {
		return nil, fmt.Errorf("%w: inviting buyers to review requires the schedule", memql.ErrCapabilityNotHeld)
	}
	if os.Getenv("MEMQL_PRODUCT_REVIEWS") != "on" || p.reviewDB == nil || p.reviewDB() == nil {
		return packageResult(reviewdue.Result{})
	}
	db := p.reviewDB()
	if _, err := db.ExecContext(ctx, `UPDATE deployables_review_invitations SET envelope='',version=version+1 WHERE envelope<>'' AND issued_at + interval '720 hours' <= clock_timestamp()`); err != nil {
		return nil, err
	}
	store, pinned := commerce.PaidStore(os.Getenv(commerce.PaidOrdersPin))
	// Without this app in the instance no buyer is invited any more, nor without Campaigns, which
	// whoever turns the invitations on needs too.
	if os.Getenv("MEMQL_REVIEW_INVITATIONS") != "on" || !pinned || p.invites == nil || auth.AppNow("reviews") == auth.AppOff || auth.AppNow("campaigns") == auth.AppOff {
		return packageResult(reviewdue.Result{})
	}
	scope := reviewdue.Scope{Account: "v1:accounts:account:" + store.Account, Store: store.ID}
	err := db.QueryRowContext(ctx, "SELECT site_id FROM deployables_review_policy WHERE account_id=$1 AND store_id=$2 AND invite", scope.Account, scope.Store).Scan(&scope.Site)
	if errors.Is(err, sql.ErrNoRows) {
		return packageResult(reviewdue.Result{})
	}
	if err != nil {
		return nil, err
	}
	instance, err := memql.ContextAsInstance(ctx, "system:deployables:reviews")
	if err != nil {
		return nil, err
	}
	svc := &reviewInvitations{p: p, mail: p.invites, domain: store.Domain,
		orders: commerce.PaidSource(filepath.Join(os.Getenv("MEMQL_REVIEW_ORDERS_DIR"), commerce.PaidOrdersSocket)),
		read:   map[reviewdue.Digest]commerce.PaidOrder{}, buyers: map[reviewdue.Digest]commerce.PaidOrder{}}
	out, err := reviewdue.Run(auth.ContextWithInternalOrigin(instance), db, scope, svc)
	if svc.left > 0 {
		p.logger.Warn("review invitations: orders left out, as they could not be read", "site", scope.Site, "orders", svc.left)
	}
	if err != nil {
		p.logger.Warn("review invitations stopped", "site", scope.Site, "error", cmp.Or(svc.why, err), "sent", out.Sent)
		return nil, err
	}
	return packageResult(out)
}
