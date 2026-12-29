package reviewdue

import (
	"context"
	"errors"
	"testing"
	"time"
)

type source struct {
	policy  Policy
	now     time.Time
	orders  []Order
	checks  []Candidate
	receipt func(Candidate) (Check, error)
}

func (s *source) Orders(_ context.Context, scope Scope, from, to time.Time) ([]Order, error) {
	end := s.now.Add(-s.policy.Delay)
	if scope != s.policy.Scope || !to.Equal(end) || !from.Equal(end.Add(-72*time.Hour)) {
		return nil, errors.New("scope or due window")
	}
	return s.orders, nil
}
func (s *source) Check(_ context.Context, c Candidate) (Check, error) {
	s.checks = append(s.checks, c)
	if s.receipt != nil {
		return s.receipt(c)
	}
	return Check{Candidate: c, Permission: "allowed", State: "new"}, nil
}
func fixture() *source {
	p := Policy{Scope: Scope{"account", "site", "store"}, Enabled: true, Delay: DefaultDelay}
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	return &source{policy: p, now: now, orders: []Order{{
		Scope: p.Scope, Key: Digest{1}, Processed: now.Add(-DefaultDelay), Financial: "PAID", Total: 10, Reachable: true,
		Lines: []Line{{Product: Digest{1}, Amount: 10}},
	}}}
}
func (s *source) preview(t *testing.T, want Summary) {
	t.Helper()
	got, err := Preview(context.Background(), s.policy, s.now, s)
	if err != nil || got != want {
		t.Fatalf("got %+v %v, expected %+v", got, err, want)
	}
}

func TestDueWindowAndEligibility(t *testing.T) {
	s := fixture()
	order := s.orders[0]
	for _, edit := range []func(*Order){
		func(o *Order) { o.Processed = o.Processed.Add(time.Second) },
		func(o *Order) { o.Processed = o.Processed.Add(-72*time.Hour - time.Second) },
		func(o *Order) { o.Total = 0 }, func(o *Order) { o.Reachable = false }, func(o *Order) { o.Test = true },
		func(o *Order) { o.Deleted = true }, func(o *Order) { o.Cancelled = true }, func(o *Order) { o.Key = Digest{} },
		func(o *Order) { o.Financial = "PENDING" },
	} {
		s.orders[0] = order
		edit(&s.orders[0])
		s.preview(t, Summary{})
	}
	if len(s.checks) != 0 {
		t.Fatal("ineligible order reached provider")
	}
	for _, state := range []string{"PAID", "PARTIALLY_PAID", "PARTIALLY_REFUNDED", "REFUNDED"} {
		s.orders[0] = order
		s.orders[0].Financial = state
		s.orders[0].Processed = order.Processed.Add(-72 * time.Hour)
		s.preview(t, Summary{Ready: 1})
	}
	order.Lines = append(order.Lines, order.Lines[0], Line{Product: Digest{2}}, Line{Amount: 1}, Line{Product: Digest{3}, Amount: 1, Deleted: true}, Line{Product: Digest{4}, Amount: 1, GiftCard: true}, Line{Product: Digest{5}, Amount: 1})
	s.orders = []Order{order, order}
	s.checks = nil
	s.preview(t, Summary{Ready: 2})
	if len(s.checks) != 2 {
		t.Fatal("deduplicate before the provider read")
	}
}

func TestReplaySuppressionAndRetry(t *testing.T) {
	s := fixture()
	var c Check
	s.receipt = func(target Candidate) (Check, error) { c.Candidate = target; return c, nil }
	c = Check{Permission: "allowed", State: "failed", Recoverable: true, RetryAt: s.now, Expires: s.now.Add(time.Hour)}
	s.preview(t, Summary{Retry: 1})
	c.Permission = "suppressed"
	s.preview(t, Summary{Suppressed: 1})
	c.Permission = "allowed"
	c.State = "pending"
	s.preview(t, Summary{Reconcile: 1})
	c.State = "failed"
	for _, edit := range []func(*Check){
		func(c *Check) { c.Recoverable = false }, func(c *Check) { c.RetryAt = s.now.Add(time.Second) },
		func(c *Check) { c.Expires = s.now }, func(c *Check) { c.Permission = "" }, func(c *Check) { c.State = "unknown" },
		func(c *Check) { c.RetryAt = time.Time{} },
	} {
		before := c
		edit(&c)
		s.preview(t, Summary{Held: 1})
		c = before
	}
	for _, state := range []string{"sent", "skipped", "erased", "reviewed"} {
		c.State = state
		s.preview(t, Summary{Settled: 1})
	}
	s.receipt = func(target Candidate) (Check, error) {
		target.Order = Digest{9}
		return Check{Candidate: target, Permission: "allowed", State: "new"}, nil
	}
	if _, err := Preview(context.Background(), s.policy, s.now, s); err == nil {
		t.Fatal("recipient or order changed")
	}
}

// A buyer is asked once about a product, for the first order that has it, also when they bought it
// once and subscribed to it. What names no buyer is asked about by its order.
func TestABuyerIsAskedOnceAboutAProduct(t *testing.T) {
	s := fixture()
	first := s.orders[0]
	first.Subscriber, first.Processed = Digest{7}, first.Processed.Add(-time.Hour)
	again := first
	again.Key, again.Processed = Digest{2}, first.Processed.Add(time.Minute)
	subscribed := again
	subscribed.Key, subscribed.Lines = Digest{3}, []Line{{Product: Digest{1}, Amount: 10, Subscription: true}, {Product: Digest{2}, Amount: 10}}
	other := again
	other.Key, other.Subscriber = Digest{4}, Digest{8}
	s.orders = []Order{subscribed, other, again, first}
	s.preview(t, Summary{Ready: 3}) // the product, what else they bought, and the other buyer's
	if s.checks[0].Order != first.Key || s.checks[0].Subscriber != first.Subscriber {
		t.Fatalf("asked about %+v first", s.checks[0])
	}
	first.Subscriber, again.Subscriber = Digest{}, Digest{}
	s.orders = []Order{first, again}
	s.preview(t, Summary{Ready: 2})
}

func TestSubscriptionAndFailClosed(t *testing.T) {
	s := fixture()
	first := s.orders[0]
	first.Lines[0].Subscription = true
	s.preview(t, Summary{Held: 1})
	first.Subscriber = Digest{7}
	second := first
	second.Key = Digest{2}
	first.Processed = second.Processed.Add(-time.Hour)
	s.orders = []Order{second, first}
	s.preview(t, Summary{Ready: 1})
	if s.checks[0].Order != first.Key {
		t.Fatal("wrong delivery")
	}
	s.receipt = func(c Candidate) (Check, error) {
		return Check{Candidate: c, Permission: "allowed", State: "failed", PriorDelivery: true, Expires: s.now.Add(-time.Second)}, nil
	}
	s.preview(t, Summary{Ready: 1})
	s.receipt = func(c Candidate) (Check, error) {
		return Check{Candidate: c, Permission: "allowed", State: "sent", PriorDelivery: true, Expires: s.now.Add(-time.Second)}, nil
	}
	s.preview(t, Summary{Settled: 1})
	s.receipt = func(c Candidate) (Check, error) { return Check{}, errors.New("policy unavailable") }
	if _, err := Preview(context.Background(), s.policy, s.now, s); err == nil {
		t.Fatal("suppression read failed open")
	}
	s.orders[0].Scope.Site = "other"
	s.receipt = nil
	if _, err := Preview(context.Background(), s.policy, s.now, s); err == nil {
		t.Fatal("mixed scope")
	}
	s.policy.Enabled = false
	if _, err := Preview(context.Background(), s.policy, s.now, s); err == nil {
		t.Fatal("disabled provider")
	}
}
