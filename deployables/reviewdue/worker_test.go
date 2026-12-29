package reviewdue

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/secret"
)

func dispatchFixture() (Binding, Candidate, Buyer, time.Time) {
	s := fixture()
	s.policy.Scope = Scope{"v1:accounts:account:demo", "website", "store"}
	b := Binding{Policy: s.policy, Identity: Digest{7}, Merchant: true, Live: true, Approved: true}
	c := Candidate{Scope: s.policy.Scope, Order: Digest{1}, Product: sha256.Sum256([]byte("item"))}
	o := s.orders[0]
	o.Scope = c.Scope
	o.Recipient = Digest{2}
	o.Lines[0].Product = c.Product
	return b, c, Buyer{Order: o, Recipient: Digest{2}, ProductHandle: "item", Permission: "allowed"}, s.now
}

func TestInvitationNeedsCurrentPaidLineAndSuppressionCheck(t *testing.T) {
	b, c, buyer, now := dispatchFixture()
	if !validBinding(b, c.Scope) || !validBuyer(c, b, buyer, now) {
		t.Fatal("valid paid line")
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.Enabled = false }, func(b *Binding) { b.Merchant = false }, func(b *Binding) { b.Live = false }, func(b *Binding) { b.Approved = false }, func(b *Binding) { b.Identity = Digest{} }, func(b *Binding) { b.Store = "other" }, func(b *Binding) { b.Delay = 0 },
	} {
		copy := b
		change(&copy)
		if validBinding(copy, c.Scope) {
			t.Fatal("unapproved binding")
		}
	}
	for _, change := range []func(*Buyer){
		func(a *Buyer) { a.Recipient = Digest{} }, func(a *Buyer) { a.Order.Recipient = Digest{9} }, func(a *Buyer) { a.Permission = "" }, func(a *Buyer) { a.ProductHandle = "other" }, func(a *Buyer) { a.Order.Site = "other" }, func(a *Buyer) { a.Order.Key = Digest{3} }, func(a *Buyer) { a.Order.Cancelled = true }, func(a *Buyer) { a.Order.Processed = now }, func(a *Buyer) { a.Order.Test = true }, func(a *Buyer) { a.Order.Lines[0].Amount = 0 }, func(a *Buyer) { a.Order.Lines[0].GiftCard = true }, func(a *Buyer) { a.Order.Lines[0].Subscription = true },
	} {
		_, _, bad, _ := dispatchFixture()
		change(&bad)
		if validBuyer(c, b, bad, now) {
			t.Fatal("invalid buyer or line")
		}
	}
	// A buyer is held to what they bought, once or as a subscription.
	c.Subscriber = Digest{5}
	if validBuyer(c, b, buyer, now) {
		t.Fatal("another buyer's order")
	}
	buyer.Order.Subscriber = Digest{5}
	for _, subscription := range []bool{false, true} {
		if buyer.Order.Lines[0].Subscription = subscription; !validBuyer(c, b, buyer, now) {
			t.Fatalf("their own line, subscription %v", subscription)
		}
	}
	buyer.Permission = "suppressed"
	if !validBuyer(c, b, buyer, now) {
		t.Fatal("suppression should be recorded")
	}
}

func TestRetryEnvelopeBindsRecipientRouteLineAndExpiry(t *testing.T) {
	t.Setenv(secret.EnvMasterKey, strings.Repeat("a7", 32))
	b, c, a, now := dispatchFixture()
	msg, envelope, err := issue(b, c, a, now)
	if err != nil || len(msg.Token) != 43 || msg.Expires.Sub(now) != 720*time.Hour || strings.Contains(envelope, msg.Token) {
		t.Fatal("encrypted buyer link")
	}
	if payload, err := json.Marshal(msg); err == nil && strings.Contains(string(payload), msg.Token) {
		t.Fatal("serialized bearer outside the protected envelope")
	}
	if m, ok := restore(envelope, b, c, a, now, msg.Expires); !ok || m != msg {
		t.Fatal("retry must recover the original request")
	}
	for _, change := range []func(*Binding, *Candidate, *Buyer){
		func(b *Binding, _ *Candidate, _ *Buyer) { b.Identity = Digest{8} }, func(_ *Binding, c *Candidate, _ *Buyer) { c.Order = Digest{9} }, func(_ *Binding, c *Candidate, _ *Buyer) { c.Site = "other" }, func(_ *Binding, _ *Candidate, a *Buyer) { a.Recipient = Digest{3} }, func(_ *Binding, _ *Candidate, a *Buyer) { a.ProductHandle = "other" },
	} {
		other, wrong, buyer := b, c, a
		change(&other, &wrong, &buyer)
		if _, ok := restore(envelope, other, wrong, buyer, now, msg.Expires); ok {
			t.Fatal("binding change restored bearer")
		}
	}
	if _, ok := restore(envelope, b, c, a, msg.Expires, msg.Expires); ok {
		t.Fatal("expired link")
	}
	if _, ok := restore(envelope, b, c, a, now, msg.Expires.Add(time.Second)); ok {
		t.Fatal("extended expiry")
	}
	if _, ok := restore(envelope+"!", b, c, a, now, msg.Expires); ok {
		t.Fatal("damaged envelope")
	}
	t.Setenv(secret.EnvMasterKey, "")
	if _, _, err := issue(b, c, a, now); err == nil {
		t.Fatal("issued without installation key")
	}
}

func TestInvitationWorkerHasNoBrowserEntryPoint(t *testing.T) {
	b, _, _, _ := dispatchFixture()
	t.Setenv("MEMQL_REVIEW_INVITATIONS", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_LINKS", "on")
	if enabled(context.Background()) {
		t.Fatal("external caller")
	}
	ctx := auth.ContextWithInternalOrigin(context.Background())
	if !enabled(ctx) {
		t.Fatal("internal worker missing")
	}
	for _, key := range []string{"MEMQL_REVIEW_INVITATIONS", "MEMQL_PRODUCT_REVIEWS", "MEMQL_REVIEW_LINKS"} {
		t.Setenv(key, "")
		if enabled(ctx) {
			t.Fatal("disabled switch", key)
		}
		t.Setenv(key, "on")
	}
	if _, err := Run(ctx, nil, b.Scope, nil); err == nil {
		t.Fatal("missing providers")
	}
}
