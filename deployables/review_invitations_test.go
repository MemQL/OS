package deployables

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/MemQL/OS/deployables/reviewdue"
)

type paidFixture struct {
	orders map[string]commerce.PaidOrder
	asked  []string
}

func (f *paidFixture) Window(context.Context, time.Time, time.Time) ([]commerce.PaidOrder, int, error) {
	var out []commerce.PaidOrder
	for _, o := range f.orders {
		out = append(out, o)
	}
	return out, 0, nil
}
func (f *paidFixture) One(_ context.Context, id string) (commerce.PaidOrder, error) {
	f.asked = append(f.asked, id)
	o, ok := f.orders[id]
	if !ok {
		return o, errors.New("no order")
	}
	return o, nil
}

type mailFixture struct {
	suppressed bool
	refused    error // what InvitationAllowed answers
	state      string
	sent       []reviewdue.Mail
	asked      []reviewdue.Mail
}

func (f *mailFixture) InvitationAllowed(context.Context, string) error { return f.refused }
func (f *mailFixture) InvitationReady(context.Context, reviewdue.Mail) (string, error) {
	return "r1", nil
}
func (f *mailFixture) InvitationSuppressed(_ context.Context, m reviewdue.Mail) (bool, error) {
	return f.suppressed, nil
}
func (f *mailFixture) SendInvitation(_ context.Context, m reviewdue.Mail) (string, error) {
	f.sent = append(f.sent, m)
	return f.state, nil
}
func (f *mailFixture) InvitationOutcome(_ context.Context, m reviewdue.Mail) (string, error) {
	f.asked = append(f.asked, m)
	return f.state, nil
}

// The adapter gives the worker digests alone, reads the order again before the
// hand-over, and writes to the address that order has then.
func TestReviewInvitationAdapter(t *testing.T) {
	const id = "gid://shopify/Order/7"
	scope := reviewdue.Scope{Account: "v1:accounts:account:self", Site: "web", Store: "alpha"}
	paid := commerce.PaidOrder{ID: id, Email: "Buyer@example.test ", Financial: "PAID", Processed: time.Now().Add(-21 * 24 * time.Hour), Total: 900,
		Lines: []commerce.PaidLine{{Handle: "soap", Title: "Soap", Amount: 900, Subscription: true}, {Title: "Gone", Amount: 5}}}
	orders, mail := &paidFixture{orders: map[string]commerce.PaidOrder{id: paid}}, &mailFixture{state: "sent"}
	s := &reviewInvitations{orders: orders, mail: mail, read: map[reviewdue.Digest]commerce.PaidOrder{}, buyers: map[reviewdue.Digest]commerce.PaidOrder{},
		base: reviewdue.Mail{Owner: "v1:identity:user:lead", Account: scope.Account, Template: "ask", Sender: "news"}}
	got, err := s.Orders(t.Context(), scope, time.Now(), time.Now())
	if err != nil || len(got) != 1 {
		t.Fatalf("%v, %v", got, err)
	}
	o := got[0]
	buyer := reviewdue.Digest(sha256.Sum256([]byte("buyer@example.test")))
	if o.Scope != scope || !o.Reachable || o.Total != 900 || o.Recipient != buyer || o.Subscriber != buyer || o.Financial != "PAID" || len(o.Lines) != 2 ||
		o.Lines[0].Product != sha256.Sum256([]byte("soap")) || !o.Lines[0].Subscription || o.Lines[1].Product != (reviewdue.Digest{}) {
		t.Fatalf("order %+v", o)
	}
	c := reviewdue.Candidate{Scope: scope, Order: o.Key, Product: o.Lines[0].Product}
	resolved, err := s.Resolve(t.Context(), c)
	if err != nil || resolved.Permission != "allowed" || resolved.ProductHandle != "soap" || resolved.Recipient != buyer || !reflect.DeepEqual(resolved.Order, o) {
		t.Fatalf("resolved %+v, %v", resolved, err)
	}
	// The first look costs Shopify nothing, so a pass gets past what is settled.
	// The one before the hand-over asks for the order again.
	if len(orders.asked) != 0 {
		t.Fatalf("asked for %v", orders.asked)
	}
	if _, err := s.Resolve(t.Context(), c); err != nil || !reflect.DeepEqual(orders.asked, []string{id}) {
		t.Fatalf("asked for %v, %v", orders.asked, err)
	}
	msg := reviewdue.Message{Candidate: c, Key: c.LineKey(), Recipient: buyer, ProductHandle: "soap", Token: "private", Expires: time.Date(2027, 1, 22, 15, 0, 0, 0, time.UTC)}
	if got, err := s.Dispatch(t.Context(), msg); err != nil || got != (reviewdue.Receipt{Key: msg.Key, State: "sent"}) || len(mail.sent) != 1 {
		t.Fatalf("%v, %v", got, err)
	}
	sent := mail.sent[0]
	want := s.base
	want.Request, want.Address = fmt.Sprintf("review-%x", msg.Key), paid.Email
	want.Fields = map[string]string{"productTitle": "Soap", "productHandle": "soap", "reviewToken": "private", "expiresOn": "January 22, 2027"}
	if !reflect.DeepEqual(sent, want) {
		t.Fatalf("sent %+v, want %+v", sent, want)
	}

	// Asked about, it needs the order for its address alone, and sends nothing.
	want.Fields = nil
	if got, err := s.Reconcile(t.Context(), scope, msg.Key); err != nil || got.State != "sent" || len(mail.sent) != 1 || !reflect.DeepEqual(mail.asked[0], want) {
		t.Fatalf("%v, %v, asked %+v", got, err, mail.asked)
	}

	// Another address since, or another product, gets nothing.
	paid.Email = "other@example.test"
	orders.orders[id] = paid
	if _, err := s.Resolve(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Dispatch(t.Context(), msg); err != nil || got.State != "failed" || len(mail.sent) != 1 {
		t.Fatalf("%v, %v after the address changed", got, err)
	}
	mail.suppressed = true
	if resolved, err = s.Resolve(t.Context(), c); err != nil || resolved.Permission != "suppressed" {
		t.Fatalf("%+v, %v", resolved, err)
	}
	if _, err := s.Resolve(t.Context(), reviewdue.Candidate{Scope: scope, Order: reviewdue.Digest{1}, Product: c.Product}); err == nil {
		t.Fatal("resolved an order this pass did not read")
	}
}

// What a person turns on is a delay Shopify's order history covers, a template
// and a sender, all named; anything else is refused before it is written.
func TestInvitationSettings(t *testing.T) {
	for entry, want := range map[string]inviteSettings{
		"21 ask news": {days: 21, template: "ask", sender: "news"}, "1 a b": {days: 1, template: "a", sender: "b"}, "56 a b": {days: 56, template: "a", sender: "b"},
	} {
		if got, ok := parseInvite(entry); !ok || got != want {
			t.Errorf("%q is %+v, %v", entry, got, ok)
		}
	}
	for _, entry := range []string{"", "21", "21 ask", "0 a b", "57 a b", "-1 a b", "2.5 a b", "021 a b", "21 a/b c", "21 a b c", "21  a b", "x a b"} {
		if got, ok := parseInvite(entry); ok {
			t.Errorf("%q is %+v", entry, got)
		}
	}
}

// Nobody starts a pass by hand, and one on an instance whose switch is off, or
// that reads no store's orders, asks nothing of the shop or the email app.
func TestInvitingNeedsTheSchedule(t *testing.T) {
	p := &publisher{}
	person := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "u1", Role: auth.RoleOwner})
	for name, ctx := range map[string]context.Context{
		"nobody":                        context.Background(),
		"a person":                      person,
		"a person with internal origin": auth.ContextWithInternalOrigin(person),
		"the instance from outside":     auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:x", Synthetic: true}),
	} {
		if _, err := p.sendInvitations(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: got %v, want a refusal", name, err)
		}
	}
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:automation", Synthetic: true}))
	if _, err := p.sendInvitations(schedule, nil, 0); err != nil {
		t.Fatalf("an instance without reviews: %v", err)
	}
}
