package campaigns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/OS/email"
)

// test_email_test.go -- campaignTestEmail over a send's world: one email of an
// organization, sent once to one address somebody typed.

// testEmailArgs sends t1 as snd1 to me@example.test; each mutate changes the
// arguments.
func testEmailArgs(mutate ...func(map[string]any)) map[string]any {
	args := map[string]any{"templateId": "t1", "senderIdentityId": "snd1", "to": "me@example.test"}
	for _, m := range mutate {
		m(args)
	}
	return args
}

// testEmail runs campaignTestEmail as the owner.
func (sw *sendWorld) testEmail(args map[string]any) (map[string]any, error) {
	sw.t.Helper()
	nodes, err := sw.w.handleTestEmail(ownerCall(), args, 0)
	if err != nil {
		return nil, err
	}
	return commandAnswer(sw.t, nodes), nil
}

// commandAnswer is what a builtin of the commands answered: its one node.
func commandAnswer(t *testing.T, nodes []memorynodes.MemoryNode) map[string]any {
	t.Helper()
	if len(nodes) != 1 {
		t.Fatalf("expected one node, got %+v", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// withoutRight is a caller's rights with one missing: the right to send, or
// the manage part.
func withoutRight(missing error) func(context.Context, string, string, string) bool {
	return func(_ context.Context, _, _, resource string) bool {
		return (resource == managePart) != errors.Is(missing, errNoManagePart)
	}
}

func TestATestEmailIsTheEmailAndNothingElse(t *testing.T) {
	sw := newSendWorld(t)
	var logged bytes.Buffer
	sw.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	// A draft can be tried before it is published, and a tag a person's own
	// data would fill is told, not guessed.
	sw.e.change("template", "t1", func(row map[string]any) {
		row["status"], row["textBody"] = "draft", sendTextBody+"\r\n{{fields.city}} {{typo}} {{fields.city}}"
	})
	got, err := sw.testEmail(testEmailArgs())
	if err != nil {
		t.Fatal(err)
	}
	if got["reason"] != "ok" || got["templateId"] != "t1" || got["templateStatus"] != "draft" || got["subject"] != "[Test] News" ||
		got["sender"] != "news@shop.example.test" || got["revision"] != templateStored.Format(time.RFC3339Nano) {
		t.Errorf("answered %v", got)
	}
	if tags, _ := got["unfilled"].([]any); len(tags) != 2 || tags[0] != "{{fields.city}}" || tags[1] != "{{typo}}" {
		t.Errorf("unfilled = %v", got["unfilled"])
	}
	sends := sw.m.callsTo("Send")
	if len(sends) != 1 || !sends[0].posted {
		t.Fatalf("sends = %+v, want one", sends)
	}
	msg := sends[0].message
	if msg.To != "me@example.test" || msg.Subject != "[Test] News" || !strings.Contains(msg.TextBody, "Hello Test Recipient.") {
		t.Errorf("sent %+v", msg)
	}
	if sends[0].as != (email.SendAs{AccountID: "self", Address: "news@shop.example.test", FromName: "Shop News"}) {
		t.Errorf("sent as %+v", sends[0].as)
	}
	// Its unsubscribe link and header are there to be looked at and open
	// nobody's subscription.
	want := "https://shop.example.test" + UnsubscribePath + "?token=" + inertToken
	if msg.Headers[headerListUnsubscribe] != "<"+want+">" || msg.Headers[headerListUnsubscribePost] != oneClickValue || !strings.Contains(msg.TextBody, want) {
		t.Errorf("headers %v, text %q", msg.Headers, msg.TextBody)
	}
	if writes := sw.e.writes(); len(writes) != 0 {
		t.Errorf("a test email wrote %v", writes)
	}
	if logged.Len() == 0 || strings.Contains(logged.String(), "me@example.test") {
		t.Errorf("logged %q, want a line without the address", logged.String())
	}
}

func TestATestEmailSaysWhyItIsNotSent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*sendWorld, map[string]any)
		want   string
	}{
		{"no address", func(_ *sendWorld, a map[string]any) { a["to"] = "" }, "Name the one address"},
		{"two addresses", func(_ *sendWorld, a map[string]any) { a["to"] = "me@example.test,you@example.test" }, "Name the one address"},
		{"an address with a name", func(_ *sendWorld, a map[string]any) { a["to"] = "Me <me@example.test>" }, "Name the one address"},
		{"no template", func(_ *sendWorld, a map[string]any) { a["templateId"] = "t9" }, "no email template"},
		{"an email about one person's request", func(sw *sendWorld, _ map[string]any) {
			sw.e.change("template", "t1", func(row map[string]any) { row["purpose"] = "transactional" })
		}, errTransactionalTemplate.Error()},
		{"an archived template", func(sw *sendWorld, _ map[string]any) {
			sw.e.change("template", "t1", func(row map[string]any) { row["status"] = "archived" })
		}, "is archived"},
		{"a sender that is turned off", func(sw *sendWorld, _ map[string]any) {
			sw.e.change("senderIdentity", "snd1", func(row map[string]any) { row["status"] = "disabled" })
		}, "is turned off"},
		{"another organization's sender", func(sw *sendWorld, a map[string]any) {
			sw.e.setRow("senderIdentity", sendSenderRow("snd9", "client-b", "news@b-shop.example.test", "B", "active"))
			a["senderIdentityId"] = "snd9"
		}, "same organization"},
		{"an organization that is filed away", func(sw *sendWorld, _ map[string]any) {
			sw.e.change("account", "self", func(row map[string]any) { row["status"] = "archived" })
		}, "not active"},
		{"no link host", func(sw *sendWorld, _ map[string]any) {
			sw.e.mu.Lock()
			defer sw.e.mu.Unlock()
			delete(sw.e.rows["emailLinks"], "self")
		}, chooseLinkHost},
		{"an address that bounced", func(sw *sendWorld, _ map[string]any) {
			sw.e.setShared(EmailDigest("me@example.test"), "hard_bounce")
		}, "may not be mailed"},
		{"no connection", func(sw *sendWorld, _ map[string]any) {
			sw.m.answer(mailAnswer{before: email.ErrNotConfigured})
		}, noConnectionReason},
		{"refused by the provider", func(sw *sendWorld, _ map[string]any) { sw.m.answer(postRefused(400)) }, "was not sent"},
		{"no answer from the provider", func(sw *sendWorld, _ map[string]any) { sw.m.answer(postLost) }, "may have gone"},
		{"more than the node's pace", func(sw *sendWorld, _ map[string]any) {
			for sw.w.limiter.Allow() {
			}
		}, "Try again in a minute"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw, args := newSendWorld(t), testEmailArgs()
			tc.mutate(sw, args)
			got, err := sw.testEmail(args)
			if err != nil || got["reason"] != "refused" || !strings.Contains(str(got, "message"), tc.want) {
				t.Fatalf("answered %v, %v; want it refused with %q", got, err, tc.want)
			}
			if strings.Contains(str(got, "message"), "me@example.test") {
				t.Errorf("the refusal repeats the address: %v", got)
			}
			if writes := sw.e.writes(); len(writes) != 0 {
				t.Errorf("wrote %v", writes)
			}
		})
	}
}

func TestATestEmailNeedsTheRightToSendAndToManage(t *testing.T) {
	for _, denied := range []error{errNoSendAuthority, errNoManagePart} {
		sw := newSendWorld(t)
		sw.w.capable = withoutRight(denied)
		if _, err := sw.testEmail(testEmailArgs()); !errors.Is(err, denied) {
			t.Errorf("error = %v, want %v", err, denied)
		}
		if n := len(sw.m.callsTo("")); n != 0 {
			t.Errorf("%d calls of the mailer", n)
		}
	}
}
