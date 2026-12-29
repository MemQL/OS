//go:build live

package live

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/reviewdue"
)

// Only orders, suppression and transport are stand-ins. Use the actual
// PostgreSQL gate, encrypted retry, buyer route and generated moderator.
type testInvitations struct {
	binding       reviewdue.Binding
	buyer         reviewdue.Buyer
	sends, checks int
	first         reviewdue.Message
}

func (s *testInvitations) Binding(context.Context, reviewdue.Scope) (reviewdue.Binding, error) {
	return s.binding, nil
}
func (s *testInvitations) Orders(context.Context, reviewdue.Scope, time.Time, time.Time) ([]reviewdue.Order, error) {
	return []reviewdue.Order{s.buyer.Order, s.buyer.Order}, nil
}
func (s *testInvitations) Resolve(context.Context, reviewdue.Candidate) (reviewdue.Buyer, error) {
	return s.buyer, nil
}
func (s *testInvitations) Dispatch(_ context.Context, m reviewdue.Message) (reviewdue.Receipt, error) {
	s.sends++
	if s.sends == 1 {
		s.first = m
		return reviewdue.Receipt{Key: m.Key, State: "failed"}, nil
	}
	if m != s.first {
		return reviewdue.Receipt{Key: m.Key, State: "skipped"}, nil
	}
	return reviewdue.Receipt{}, errors.New("uncertain")
}
func (s *testInvitations) Reconcile(_ context.Context, _ reviewdue.Scope, id reviewdue.Digest) (reviewdue.Receipt, error) {
	s.checks++
	return reviewdue.Receipt{Key: s.first.Key, State: "sent"}, nil
}

func checkReviewInvitationWorker(t *testing.T, ctx context.Context, db *sql.DB, product string, person func(string, map[string]any) map[string]any) string {
	t.Helper()
	t.Setenv(secret.EnvMasterKey, strings.Repeat("b5", 32))
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "on")
	scope := reviewdue.Scope{Account: "v1:accounts:account:self", Site: "wholesale-shop", Store: "wholesale-live-store"}
	owner := reviewdue.Digest{3}
	line := reviewdue.Line{Product: sha256.Sum256([]byte(product)), Amount: 25, Subscription: true}
	order := reviewdue.Order{Scope: scope, Key: reviewdue.Digest{1}, Recipient: owner, Subscriber: reviewdue.Digest{2}, Processed: time.Now().Add(-reviewdue.DefaultDelay - time.Hour), Financial: "PAID", Reachable: true, Total: 25, Lines: []reviewdue.Line{line, line}}
	svc := &testInvitations{
		binding: reviewdue.Binding{Policy: reviewdue.Policy{Scope: scope, Enabled: true, Delay: reviewdue.DefaultDelay}, Identity: reviewdue.Digest{8}, Merchant: true, Approved: true, Live: true},
		buyer:   reviewdue.Buyer{Order: order, Recipient: owner, Permission: "allowed", ProductHandle: product},
	}
	internal := auth.ContextWithInternalOrigin(ctx)
	run := func(want reviewdue.Result) {
		t.Helper()
		got, err := reviewdue.Run(internal, db, scope, svc)
		if err != nil || got != want {
			t.Fatalf("invitation counts %+v, want %+v, error %v", got, want, err)
		}
	}
	if _, err := reviewdue.Run(ctx, db, scope, svc); err == nil {
		t.Fatal("browser can start worker")
	}
	other := scope
	other.Store = "other"
	if _, err := reviewdue.Run(internal, db, other, svc); err == nil {
		t.Fatal("unbound storefront")
	}
	run(reviewdue.Result{Failed: 1})
	if svc.sends != 1 || len(svc.first.Token) != 43 {
		t.Fatal("missing buyer link")
	}
	retry := func() {
		t.Helper()
		result, err := db.ExecContext(ctx, `UPDATE deployables_review_invitations SET retry_at=clock_timestamp()-interval '1 minute'
    WHERE account_id=$1 AND site_id=$2 AND store_id=$3 AND line_digest=$4`, scope.Account, scope.Site, scope.Store, fmt.Sprintf("%x", svc.first.Key))
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := result.RowsAffected(); n != 1 {
			t.Fatal("receipt missing")
		}
	}
	verify := func(sent bool) {
		t.Helper()
		var envelope string
		var active bool
		if err := db.QueryRowContext(ctx, `SELECT envelope,verified FROM deployables_review_invitations JOIN deployables_review_requests USING(account_id,site_id,store_id,line_digest)
   WHERE account_id=$1 AND site_id=$2 AND store_id=$3 AND line_digest=$4`, scope.Account, scope.Site, scope.Store, fmt.Sprintf("%x", svc.first.Key)).Scan(&envelope, &active); err != nil || active != sent || (envelope == "") != sent || strings.Contains(envelope, svc.first.Token) {
			t.Fatal("receipt, encryption or link activation")
		}
	}
	verify(false)
	run(reviewdue.Result{Held: 1})
	retry()
	svc.buyer.Recipient, svc.buyer.Order.Recipient = reviewdue.Digest{7}, reviewdue.Digest{7}
	run(reviewdue.Result{Held: 1})
	svc.buyer.Recipient, svc.buyer.Order.Recipient = owner, owner
	run(reviewdue.Result{Pending: 1})
	verify(false)
	retry()
	run(reviewdue.Result{Sent: 1})
	verify(true)
	run(reviewdue.Result{Settled: 1})
	svc.buyer.Order.Key = reviewdue.Digest{4}
	run(reviewdue.Result{Settled: 1})
	// Who subscribed to it and buys it once is the same buyer. Another one is asked for themselves.
	svc.buyer.Order.Lines = []reviewdue.Line{{Product: line.Product, Amount: 25}}
	run(reviewdue.Result{Settled: 1})
	svc.buyer.Order.Subscriber = reviewdue.Digest{5}
	svc.buyer.Permission = "suppressed"
	run(reviewdue.Result{Suppressed: 1})
	svc.buyer.Permission = "allowed"
	run(reviewdue.Result{Settled: 1})
	if svc.sends != 2 || svc.checks != 1 {
		t.Fatal("suppression, retry or reconciliation duplicated dispatch")
	}
	status := fmt.Sprint(person("deployableSection", map[string]any{"accountId": "self", "siteId": scope.Site, "section": "reviewWork"})["facts"])
	if !strings.Contains(status, "1 sent") || !strings.Contains(status, "1 skipped") || strings.Contains(status, svc.first.Token) || strings.Contains(status, fmt.Sprintf("%x", svc.first.Key)) {
		t.Fatal("generated receipt counts or privacy")
	}
	// Neither page says that nothing is sent, as some were.
	settings := fmt.Sprint(person("deployableSection", map[string]any{"accountId": "self", "siteId": scope.Site, "section": "reviewSettings"})["facts"])
	for _, stale := range []string{"Automatic invitations", "no production order reader", "sends no invitations"} {
		if strings.Contains(strings.ToLower(status+settings), strings.ToLower(stale)) {
			t.Fatalf("a review page still says %q", stale)
		}
	}
	// Expiry cleanup is scoped, independent of enablement and inaccessible to browsers.
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "")
	if _, err := db.ExecContext(ctx, `INSERT INTO deployables_review_invitations(account_id,site_id,store_id,line_digest,state,envelope,issued_at,retry_at)
 SELECT $1,$2,store_id,repeat('e',64),'failed','expired fixture',clock_timestamp()-interval '31 days',clock_timestamp()
 FROM (VALUES ($3::text),($4::text)) stores(store_id)`, scope.Account, scope.Site, scope.Store, other.Store); err != nil {
		t.Fatal(err)
	}
	if reviewdue.Expire(ctx, db, scope) == nil || reviewdue.Expire(internal, db, scope) != nil {
		t.Fatal("internal expiry cleanup")
	}
	var cleared, retained bool
	if err := db.QueryRowContext(ctx, `SELECT bool_and(envelope='') FILTER (WHERE store_id=$3),bool_and(envelope<>'') FILTER(WHERE store_id=$4)
 FROM deployables_review_invitations WHERE account_id=$1 AND site_id=$2 AND line_digest=repeat('e',64)`, scope.Account, scope.Site, scope.Store, other.Store).Scan(&cleared, &retained); err != nil || !cleared || !retained {
		t.Fatal("expiry crossed scope")
	}
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "on")
	checkRefusedInvitations(t, internal, db, product, svc.binding, svc.buyer)
	return svc.first.Token
}

// answeringInvitations has two orders, and answers every hand-over alike.
type answeringInvitations struct {
	testInvitations
	answer string
}

func (s *answeringInvitations) Orders(context.Context, reviewdue.Scope, time.Time, time.Time) ([]reviewdue.Order, error) {
	other := s.buyer.Order
	other.Key = reviewdue.Digest{9}
	return []reviewdue.Order{s.buyer.Order, other}, nil
}
func (s *answeringInvitations) Resolve(_ context.Context, c reviewdue.Candidate) (reviewdue.Buyer, error) {
	a := s.buyer
	a.Order.Key = c.Order
	return a, nil
}
func (s *answeringInvitations) Dispatch(_ context.Context, m reviewdue.Message) (reviewdue.Receipt, error) {
	s.sends++
	return reviewdue.Receipt{Key: m.Key, State: s.answer}, nil
}

// A provider that says to wait ends the pass, and one that refuses an email for
// good is not asked for it again.
func checkRefusedInvitations(t *testing.T, ctx context.Context, db *sql.DB, product string, binding reviewdue.Binding, buyer reviewdue.Buyer) {
	t.Helper()
	for _, tc := range []struct {
		answer        string
		first, second reviewdue.Result
		sends         int
	}{
		{"throttled", reviewdue.Result{Failed: 1}, reviewdue.Result{Held: 1, Failed: 1}, 2},
		{"refused", reviewdue.Result{Failed: 2}, reviewdue.Result{Held: 2}, 2},
	} {
		scope := reviewdue.Scope{Account: "v1:accounts:account:self", Site: "wholesale-shop", Store: "answers-" + tc.answer}
		binding.Scope, buyer.Order.Scope = scope, scope
		buyer.Order.Subscriber, buyer.Permission = reviewdue.Digest{}, "allowed"
		buyer.Order.Lines = []reviewdue.Line{{Product: sha256.Sum256([]byte(product)), Amount: 25}}
		svc := &answeringInvitations{testInvitations{binding: binding, buyer: buyer}, tc.answer}
		for i, want := range []reviewdue.Result{tc.first, tc.second} {
			if got, err := reviewdue.Run(ctx, db, scope, svc); err != nil || got != want {
				t.Fatalf("%s, pass %d: %+v, %v", tc.answer, i+1, got, err)
			}
			// Past the wait between two tries.
			if _, err := db.ExecContext(ctx, "UPDATE deployables_review_invitations SET retry_at=clock_timestamp()-interval '1 minute' WHERE store_id=$1 AND envelope<>'' AND $2", scope.Store, tc.answer == "refused"); err != nil {
				t.Fatal(err)
			}
		}
		if svc.sends != tc.sends {
			t.Fatalf("%s: %d hand-overs, want %d", tc.answer, svc.sends, tc.sends)
		}
	}
}
