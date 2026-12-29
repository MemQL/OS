// Package reviewdue evaluates paid review requests. Preview returns only
// counts. The separate internal worker needs an authorized order source and
// delivery adapter, which the deployables app's schedule gives it.
package reviewdue

import (
	"context"
	"errors"
	"slices"
	"time"
)

const DefaultDelay = 14 * 24 * time.Hour

type Scope struct{ Account, Site, Store string }

// Enabled means the calling application has checked the merchant grant,
// active binding, settings, sender and reviewed template. It defaults off.
type Policy struct {
	Scope
	Enabled bool
	Delay   time.Duration
}

// Digest is an opaque source identifier. No email, order number, customer
// ID, link or credential is part of this contract.
type Digest [32]byte

// Subscriber stands for the buyer in all their orders, whether they subscribed
// or bought once.
type Order struct {
	Scope
	Key, Subscriber, Recipient          Digest
	Processed                           time.Time
	Financial                           string
	Total                               int64 // minor units
	Test, Deleted, Cancelled, Reachable bool
	Lines                               []Line
}

type Line struct {
	Product                         Digest // resolved product handle
	Amount                          int64  // minor units after all discounts
	Deleted, GiftCard, Subscription bool
}

type Candidate struct {
	Scope
	Order, Subscriber, Product Digest
}

// Check describes one current, scoped receipt. Recoverable requires the
// original unexpired envelope with an unchanged recipient and serving
// identity. PriorDelivery refers only to an earlier order of the same buyer.
type Check struct {
	Candidate
	Permission, State          string
	Recoverable, PriorDelivery bool
	RetryAt, Expires           time.Time
}

// Reader offers no mutation. Check revalidates the binding, buyer and
// suppression policy on every pass, including a prospective retry.
type Reader interface {
	Orders(context.Context, Scope, time.Time, time.Time) ([]Order, error)
	Check(context.Context, Candidate) (Check, error)
}

type Summary struct{ Ready, Retry, Reconcile, Held, Suppressed, Settled int }

func (s *Summary) count(c Check, now time.Time) {
	switch c.Permission {
	case "suppressed":
		s.Suppressed++
		return
	case "allowed":
	default:
		s.Held++
		return
	}
	switch {
	case c.State == "sent" || c.State == "skipped" || c.State == "erased" || c.State == "reviewed":
		s.Settled++
	case c.PriorDelivery:
		// A new attempt requires a later paid order and a confirmed failed,
		// lapsed request. Unknown handovers stay on hold.
		if c.Subscriber != (Digest{}) && c.State == "failed" && !c.Expires.IsZero() && !now.Before(c.Expires) {
			s.Ready++
		} else {
			s.Held++
		}
	case c.State == "new":
		s.Ready++
	case !c.Recoverable || !now.Before(c.Expires):
		s.Held++
	case c.State == "pending":
		s.Reconcile++
	case c.State == "failed" && !c.RetryAt.IsZero() && !now.Before(c.RetryAt):
		s.Retry++
	default:
		s.Held++
	}
}

func (o Order) eligible(from, to time.Time) bool {
	switch o.Financial {
	case "PAID", "PARTIALLY_PAID", "PARTIALLY_REFUNDED", "REFUNDED":
	default:
		return false
	}
	return o.Key != (Digest{}) && o.Reachable && o.Total > 0 && !o.Test && !o.Deleted && !o.Cancelled &&
		!o.Processed.IsZero() && !o.Processed.Before(from) && !o.Processed.After(to)
}

// Preview includes a three-day catch-up window. It discards all counts if a
// scope or policy read fails. Preview counts are never authority to deliver.
func Preview(ctx context.Context, p Policy, now time.Time, r Reader) (Summary, error) {
	invalid := errors.New("review request preview unavailable")
	if !p.Enabled || p.Account == "" || p.Site == "" || p.Store == "" || p.Delay <= 0 || r == nil || now.IsZero() {
		return Summary{}, invalid
	}
	to := now.Add(-p.Delay)
	from := to.Add(-72 * time.Hour)
	orders, err := r.Orders(ctx, p.Scope, from, to)
	if err != nil {
		return Summary{}, invalid
	}
	candidates, held, err := eligibleCandidates(ctx, p.Scope, from, to, orders)
	if err != nil {
		if ctx.Err() != nil {
			return Summary{}, ctx.Err()
		}
		return Summary{}, invalid
	}
	s := Summary{Held: held}
	for _, target := range candidates {
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		check, err := r.Check(ctx, target.Candidate)
		if err != nil || check.Candidate != target.Candidate {
			return Summary{}, invalid
		}
		s.count(check, now)
	}
	return s, nil
}

type targetLine struct {
	Candidate
	recipient Digest
}

func eligibleCandidates(ctx context.Context, scope Scope, from, to time.Time, orders []Order) ([]targetLine, int, error) {
	orders = slices.Clone(orders)
	for _, o := range orders {
		if o.Scope != scope {
			return nil, 0, errors.New("invalid review order scope")
		}
	}
	slices.SortStableFunc(orders, func(a, b Order) int { return a.Processed.Compare(b.Processed) })
	var candidates []targetLine
	held := 0
	type pair struct{ key, product Digest }
	seen, asked := map[pair]bool{}, map[pair]bool{}
	for _, o := range orders {
		if !o.eligible(from, to) {
			continue
		}
		for _, l := range o.Lines {
			key := pair{o.Key, l.Product}
			if l.Amount <= 0 || l.Deleted || l.GiftCard || l.Product == (Digest{}) || seen[key] {
				continue
			}
			seen[key] = true
			if o.Subscriber != (Digest{}) {
				buyer := pair{o.Subscriber, l.Product}
				if asked[buyer] {
					continue
				}
				asked[buyer] = true
			} else if l.Subscription {
				held++
				continue
			}
			target := Candidate{Scope: scope, Order: o.Key, Subscriber: o.Subscriber, Product: l.Product}
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
			candidates = append(candidates, targetLine{target, o.Recipient})
		}
	}
	return candidates, held, nil
}
