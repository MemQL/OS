package campaigns

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/reviewdue"
	"github.com/MemQL/OS/email"
)

var _ reviewdue.Mailer = (*Worker)(nil)

const buyer = "Buyer@Example.test"

func testInvitation() reviewdue.Mail {
	return reviewdue.Mail{Owner: stepOwner, Account: "v1:accounts:account:self", Template: "t1", Sender: "snd1", Request: "review-" + strings.Repeat("a", 64), Address: buyer,
		Fields: map[string]string{"productTitle": "Soap & <Co>", "productHandle": "soap", "reviewToken": "private-token", "expiresOn": "January 2, 2027"}}
}

// invitationWorld is a send's world whose template t1 invites a buyer.
func invitationWorld(t *testing.T) *sendWorld {
	sw := newSendWorld(t)
	sw.w.newsletterPace = newHourlyLimiter(3600, time.Now) // a refused key rests the newsletters
	sw.e.change("template", "t1", func(row map[string]any) {
		row["subject"] = "How is your {{fields.productTitle}}?"
		row["textBody"] = "Until {{fields.expiresOn}}: https://shop.example.test/reviews/write?product={{fields.productHandle}}&t={{fields.reviewToken}}\r\n{{unsubscribeUrl}}"
	})
	return sw
}

// An invitation is the organization's template and sender, to an address on no
// list: with its opt-out, once under its request, and with nothing kept of whom
// it went to.
func TestSendInvitation(t *testing.T) {
	sw, m := invitationWorld(t), testInvitation()
	if _, err := sw.w.InvitationReady(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != "sent" {
			t.Fatalf("send %d: %q, %v", i, state, err)
		}
	}
	calls := sw.m.callsTo("Send")
	if len(calls) != 1 {
		t.Fatalf("%d hand-overs, want one", len(calls))
	}
	msg, as := calls[0].message, calls[0].as
	if msg.To != buyer || as.Address != "news@shop.example.test" || msg.Subject != "How is your Soap & <Co>?" ||
		!strings.Contains(msg.TextBody, "product=soap&t=private-token") || !strings.Contains(msg.TextBody, "Until January 2, 2027") {
		t.Fatalf("sent %+v as %+v", msg, as)
	}
	if !strings.Contains(msg.TextBody, UnsubscribePath) || !strings.Contains(msg.Headers["List-Unsubscribe"], UnsubscribePath) {
		t.Fatalf("no opt-out in %q, %v", msg.TextBody, msg.Headers)
	}
	if state, err := sw.w.InvitationOutcome(t.Context(), m); err != nil || state != "sent" {
		t.Fatalf("outcome %q, %v", state, err)
	}
	if rows := sw.e.allRows("recipient"); len(rows) != 1 {
		t.Fatalf("the buyer was put on a list: %v", rows)
	}
	if rows := sw.e.allRows("delivery"); len(rows) != 0 || msg.DeliveryID != "" {
		t.Fatalf("the buyer's address is kept: %v, %q", rows, msg.DeliveryID)
	}
	for _, s := range sw.e.writes() {
		if strings.Contains(strings.ToLower(s.statement), strings.ToLower(buyer)) || strings.Contains(s.statement, "private-token") {
			t.Fatalf("a row holds the buyer's address or link: %s", s.name)
		}
	}
}

// A tag the invitation does not fill would reach the buyer as written, or print
// nothing where a link was meant: such a template is refused, naming the tag.
func TestInvitationRefusesTagsItDoesNotFill(t *testing.T) {
	const link = "https://shop.example.test/reviews/write?product={{fields.productHandle}}&t={{fields.reviewToken}}\r\n{{unsubscribeUrl}}"
	for _, tc := range []struct{ part, tag string }{
		{"subject", "{{fields.firstName}}"}, {"preheader", "{{fields.orderName}}"}, {"textBody", "{{fields.reviewLink}}"},
		{"textBody", "{{preferencesUrl}}"}, {"htmlBody", "{{viewUrl}}"}, {"textBody", "{{confirmUrl}}"},
	} {
		sw, m := invitationWorld(t), testInvitation()
		sw.e.change("template", "t1", func(row map[string]any) {
			row["textBody"], row["htmlBody"] = link, `<p><a href="https://shop.example.test/reviews/write?product={{fields.productHandle}}&amp;t={{fields.reviewToken}}">Write</a></p>`
			was, _ := row[tc.part].(string)
			row[tc.part] = was + " " + tc.tag
		})
		if _, err := sw.w.InvitationReady(t.Context(), m); err == nil || !strings.Contains(err.Error(), tc.tag) {
			t.Errorf("%s in %s: %v", tc.tag, tc.part, err)
		}
	}
}

// A buyer subscribed to nothing: the added footer says that they bought, and
// keeps the unsubscribe link.
func TestInvitationFooterSaysBoughtNotSubscribed(t *testing.T) {
	sw, m := invitationWorld(t), testInvitation()
	sw.e.change("template", "t1", func(row map[string]any) {
		const link = "https://shop.example.test/reviews/write?product={{fields.productHandle}}&t={{fields.reviewToken}}"
		row["textBody"], row["htmlBody"] = link, `<p><a href="`+link+`">Write</a></p>`
	})
	if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != "sent" {
		t.Fatalf("%q, %v", state, err)
	}
	msg := sw.m.callsTo("Send")[0].message
	for part, body := range map[string]string{"text": msg.TextBody, "HTML": msg.HTMLBody} {
		if strings.Contains(body, "subscribed") || !strings.Contains(body, "because you bought from ") || !strings.Contains(body, UnsubscribePath) {
			t.Errorf("%s footer: %s", part, body)
		}
	}
}

// A buyer who opted out of the organization's email is not written to, asked
// before a link is made and again as the message goes.
func TestInvitationKeepsTheOptOut(t *testing.T) {
	sw, m := invitationWorld(t), testInvitation()
	if out, err := sw.w.InvitationSuppressed(t.Context(), m); err != nil || out {
		t.Fatalf("suppressed %v, %v", out, err)
	}
	sw.e.setOrganizationOptOut("self", buyer, "unsubscribed")
	if out, err := sw.w.InvitationSuppressed(t.Context(), m); err != nil || !out {
		t.Fatalf("suppressed %v, %v", out, err)
	}
	if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != "skipped" || len(sw.m.callsTo("Send")) != 0 {
		t.Fatalf("%q, %v", state, err)
	}
	m.Address = "not an address"
	if _, err := sw.w.InvitationSuppressed(t.Context(), m); err == nil {
		t.Fatal("an unusable address reads as not suppressed")
	}
}

// Failed means that the provider took nothing, so the invitation may go again.
// Anything else is in doubt, and is only asked about.
func TestInvitationOutcomes(t *testing.T) {
	for name, tc := range map[string]struct {
		before        func(*sendWorld)
		state, after  string
		sends, finals int
	}{
		"the key is refused":  {func(sw *sendWorld) { sw.m.posts = []mailAnswer{postRefused(http.StatusUnauthorized)} }, "failed", "sent", 1, 2},
		"the answer was lost": {func(sw *sendWorld) { sw.m.posts = []mailAnswer{postLost} }, "", "", 1, 1},
		"the template is a draft": {func(sw *sendWorld) {
			sw.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
		}, "failed", "failed", 0, 0},
		"the opt-outs cannot be read": {func(sw *sendWorld) { sw.e.failOnce("query suppressionByDigest", errors.New("not ready")) }, "failed", "sent", 0, 1},
	} {
		sw, m := invitationWorld(t), testInvitation()
		tc.before(sw)
		state, err := sw.w.SendInvitation(t.Context(), m)
		if err != nil || state != tc.state || len(sw.m.callsTo("Send")) != tc.sends {
			t.Errorf("%s: %q after %d sends, %v", name, state, len(sw.m.callsTo("Send")), err)
		}
		if state, err := sw.w.InvitationOutcome(t.Context(), m); err != nil || state != tc.state || len(sw.m.callsTo("Send")) != tc.sends {
			t.Errorf("%s: asked, it is %q, %v", name, state, err)
		}
		if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != tc.after || len(sw.m.callsTo("Send")) != tc.finals {
			t.Errorf("%s: sent again, it is %q after %d sends, %v", name, state, len(sw.m.callsTo("Send")), err)
		}
	}
	// The provider's own record ends the doubt.
	sw, m := invitationWorld(t), testInvitation()
	sw.m.posts = []mailAnswer{postLost}
	if state, _ := sw.w.SendInvitation(t.Context(), m); state != "" {
		t.Fatalf("a lost answer is %q", state)
	}
	_, receipt, _, err := invitationSend(m)
	if err != nil {
		t.Fatal(err)
	}
	sw.m.holdIntent(singleSendIntent(receipt.id), "self", email.OutcomeAccepted, signupNow)
	if state, err := sw.w.InvitationOutcome(t.Context(), m); err != nil || state != "sent" || len(sw.m.callsTo("Send")) != 1 {
		t.Fatalf("settled as %q, %v", state, err)
	}
}

// "Wait" is its own answer, so that the pass stops asking; with or without how
// long, from the hand-over or before it.
func TestInvitationSaysWhenToRest(t *testing.T) {
	for name, before := range map[string]func(*sendWorld){
		"429":                  func(sw *sendWorld) { sw.m.posts = []mailAnswer{postThrottled(0)} },
		"429 with a wait":      func(sw *sendWorld) { sw.m.posts = []mailAnswer{postThrottled(time.Hour)} },
		"before the hand-over": func(sw *sendWorld) { sw.m.reserves = []error{&email.SendError{Throttled: true, NotAccepted: true}} },
	} {
		sw, m := invitationWorld(t), testInvitation()
		before(sw)
		if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != "throttled" {
			t.Errorf("%s: %q, %v", name, state, err)
		}
	}
}

// A refusal of this one message is final. A refused key or a resource that is
// not there says nothing of the buyer, whose invitation goes again.
func TestInvitationRefusedForGood(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusBadRequest: "refused", http.StatusUnauthorized: "failed", http.StatusForbidden: "failed", http.StatusNotFound: "failed",
	} {
		sw, m := invitationWorld(t), testInvitation()
		sw.m.posts = []mailAnswer{postRefused(status)}
		if state, err := sw.w.SendInvitation(t.Context(), m); err != nil || state != want {
			t.Errorf("%d: %q, %v", status, state, err)
		}
	}
}

// Turning invitations on asks what switching a series on asks. Once on, they
// are the app's own work, and nobody's right is asked again.
func TestInvitationAllowedAsksToSend(t *testing.T) {
	sw, m := invitationWorld(t), testInvitation()
	var asked []string
	sw.w.capable = func(_ context.Context, account, verb, resource string) bool {
		asked = append(asked, account+" "+verb+" "+resource)
		return false
	}
	if err := sw.w.InvitationAllowed(t.Context(), m.Account); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("without the send part: %v", err)
	}
	if want := []string{"self execute app:campaigns/send"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
	if _, err := sw.w.InvitationReady(t.Context(), m); err != nil {
		t.Errorf("the app's own work asked a right: %v", err)
	}
}

func TestInvitationReady(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(*sendWorld, *reviewdue.Mail)
		want  string
	}{
		"another organization's sender": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.setRow("senderIdentity", sendSenderRow("snd1", "client-b", "news@b.example.test", "B", "active"))
		}, "not readable"},
		"another organization's template": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.change("template", "t1", func(row map[string]any) { row["accountId"] = "v1:accounts:account:client-b" })
		}, "not readable"},
		"no such template": {func(_ *sendWorld, m *reviewdue.Mail) { m.Template = "t9" }, "not readable"},
		"a draft": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
		}, "Publish"},
		"a transactional template": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.change("template", "t1", func(row map[string]any) { row["purpose"] = purposeTransactional })
		}, "no unsubscribe"},
		"a template without the link": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.setRow("template", sendTemplateRow("t1", "self"))
		}, "review form"},
		"an HTML part without the link": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.change("template", "t1", func(row map[string]any) { row["htmlBody"] = "<p>Hello</p>" })
		}, "review form"},
		"no email connection": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.m.offline = &email.SendError{Permanent: true, NotAccepted: true, Cause: email.ErrNotConfigured}
		}, "no email connection"},
		"a connection that cannot be read": {func(sw *sendWorld, _ *reviewdue.Mail) { sw.m.offline = errors.New("not ready") }, "not ready"},
		"no host for the opt-out":          {func(sw *sendWorld, _ *reviewdue.Mail) { sw.e.removeRow("emailLinks", "self") }, "email links"},
		"an organization that is not active": {func(sw *sendWorld, _ *reviewdue.Mail) {
			sw.e.setRow("account", map[string]any{"id": "v1:accounts:account:self", "name": "Shop", "status": "archived"})
		}, "not active"},
	} {
		sw, m := invitationWorld(t), testInvitation()
		tc.spoil(sw, &m)
		if _, err := sw.w.InvitationReady(t.Context(), m); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A new revision of the template, or another mailbox, is another answer.
	sw, m := invitationWorld(t), testInvitation()
	was, err := sw.w.InvitationReady(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	sw.e.change("template", "t1", func(row map[string]any) { row["createdAt"] = "2026-12-30T10:00:00Z" })
	if now, err := sw.w.InvitationReady(t.Context(), m); err != nil || now == was {
		t.Fatalf("%q after %q, %v", now, was, err)
	}
}
