package campaigns

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/email"
)

// send_to_recipient_test.go -- one step's email to one person, checked,
// linked, rendered and handed to the sender under its receipt, and ledgered.
//
// Every assertion here is about a property that makes list mail lawful, and
// each one is silent if it regresses: a suppressed address mailed anyway, a
// message with no unsubscribe pair, an outcome that never reached the ledger.
// None of them shows up anywhere afterwards.

const shopOrigin = "https://shop.example.test"

func TestSendToRecipientMailsAndLedgersTheOutcome(t *testing.T) {
	sw := newSendWorld(t)

	got, err := sw.step(stepRequest, singleSend{})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if got["sent"] != true || got["recipientId"] != "r1" || got["sentAs"] != "news@shop.example.test" {
		t.Fatalf("result = %+v, want sent to r1 as news@shop.example.test", got)
	}
	if sw.m.postCount() != 1 {
		t.Fatalf("expected one message, got %d", sw.m.postCount())
	}
	msg := sw.m.callsTo("Send")[0].message
	if msg.To != "person@example.test" {
		t.Errorf("To = %q", msg.To)
	}
	// The unsubscribe pair: a message without it is the one thing this lane
	// must never send.
	if msg.Headers[headerListUnsubscribe] == "" || msg.Headers[headerListUnsubscribePost] != oneClickValue {
		t.Errorf("the RFC 8058 header pair is missing: %+v", msg.Headers)
	}
	if !strings.Contains(msg.TextBody, shopOrigin+UnsubscribePath+"?token=") {
		t.Errorf("the visible unsubscribe link is missing: %q", msg.TextBody)
	}
	// The outcome is ledgered, on the row the request and the person name.
	row := sw.stepDelivery(stepRequest)
	if row == nil {
		t.Fatalf("no delivery row was written.\nwrites: %v", sw.e.writes())
	}
	for field, want := range map[string]any{
		"status": "sent", "email": "person@example.test", "requestId": stepRequest, "recipientId": "r1",
		"templateId": "t1", "senderIdentityId": "snd1", "accountId": "v1:accounts:account:self",
		"templateRevision": templateStored.Format(time.RFC3339Nano), "ownerUserId": stepOwner,
	} {
		if row[field] != want {
			t.Errorf("the delivery's %s is %v, want %v", field, row[field], want)
		}
	}
	if integer(row, "attempts") != 1 || templateTime(row["sentAt"]).IsZero() {
		t.Errorf("the delivery is %v, want one attempt and a sent time", row)
	}
	if _, has := row["operationId"]; has {
		t.Errorf("the delivery names an operation: %v", row)
	}
	if receipt := sw.stepReceipt(stepRequest); receipt == nil || receipt["status"] != receiptComplete {
		t.Errorf("the receipt is %v, want complete", receipt)
	}
}

// TestASingleSendFooterNeverNamesTheSubject: a step's footer names who the
// person subscribed to, the sender's display name, and failing that the
// organization, never the template's subject.
func TestASingleSendFooterNeverNamesTheSubject(t *testing.T) {
	for _, tc := range []struct {
		name, fromName, want string
	}{
		{"with the sender's name", "Shop News", "you subscribed to Shop News."},
		{"with a sender that has no name", "", "you subscribed to Shop."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSendWorld(t)
			sw.e.change("template", "t1", func(row map[string]any) {
				row["subject"], row["textBody"], row["htmlBody"] = "Welcome to Shop!", "Hello {{displayName}}.", "<p>Hello {{displayName}}.</p>"
			})
			sw.e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = tc.fromName })

			if _, err := sw.step(stepRequest, singleSend{}); err != nil {
				t.Fatalf("send: %v", err)
			}
			msg := sw.m.callsTo("Send")[0].message
			if msg.Subject != "Welcome to Shop!" {
				t.Fatalf("the subject = %q; the test is not checking what it thinks it is", msg.Subject)
			}
			for part, body := range map[string]string{"text": msg.TextBody, "html": msg.HTMLBody} {
				if !strings.Contains(body, tc.want) {
					t.Errorf("%s footer: want %q in %q", part, tc.want, body)
				}
				if strings.Contains(body, "Welcome to Shop!") {
					t.Errorf("%s part names the subject: %q", part, body)
				}
			}
		})
	}
}

// TestASingleSendCarriesTheLinksButNoCampaign: a step's opt-out, preferences
// and view links name the owner, the person and the organization, and no
// campaign, because a journey's step is not a campaign.
func TestASingleSendCarriesTheLinksButNoCampaign(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.change("template", "t1", func(row map[string]any) {
		row["textBody"] = "Manage {{preferencesUrl}} View {{viewUrl}} Leave {{unsubscribeUrl}}"
	})

	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	body := sw.m.callsTo("Send")[0].message.TextBody
	keys := linkKeys{Current: linkSecretA}.ring()
	digest := EmailDigest("person@example.test")

	preferences, err := ParseLinkToken(keys, LinkPreferences, linkInText(t, body, shopOrigin+PreferencesPath), signupNow)
	if err != nil {
		t.Fatalf("the preferences link does not verify: %v", err)
	}
	if preferences.RecipientID != "r1" || preferences.EmailDigest != digest || preferences.CampaignID != "" ||
		preferences.OwnerUserID != stepOwner || preferences.AccountID != "self" {
		t.Errorf("preferences payload = %+v", preferences)
	}
	view, err := ParseLinkToken(keys, LinkView, linkInText(t, body, shopOrigin+ViewPath), signupNow)
	if err != nil {
		t.Fatalf("the view link does not verify: %v", err)
	}
	if view.TemplateID != "t1" || view.TemplateRevision != templateStored.Format(time.RFC3339Nano) || view.CampaignID != "" {
		t.Errorf("view payload = %+v", view)
	}
	unsubscribe, err := ParseUnsubscribeToken(keys, linkInText(t, body, shopOrigin+UnsubscribePath))
	if err != nil {
		t.Fatalf("the unsubscribe link does not verify: %v", err)
	}
	if unsubscribe.CampaignID != "" || unsubscribe.RecipientID != "r1" || unsubscribe.EmailDigest != digest || unsubscribe.OwnerUserID != stepOwner {
		t.Errorf("a step's opt-out is %+v", unsubscribe)
	}
}

// TestASingleSendsViewLinkCarriesTheSenderTheFooterNamed: a sender with no
// display name leaves the footer naming the organization, and the view page
// has to be given those words.
func TestASingleSendsViewLinkCarriesTheSenderTheFooterNamed(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.change("template", "t1", func(row map[string]any) { row["textBody"] = "View {{viewUrl}}" })
	sw.e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = "" })

	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	body := sw.m.callsTo("Send")[0].message.TextBody
	view, err := ParseLinkToken(linkKeys{Current: linkSecretA}.ring(), LinkView, linkInText(t, body, shopOrigin+ViewPath), signupNow)
	if err != nil {
		t.Fatalf("the view link does not verify: %v", err)
	}
	const named = "Shop"
	if view.SenderName != named {
		t.Errorf("the view link carries the sender %q, want %q", view.SenderName, named)
	}
	if !strings.Contains(body, "you subscribed to "+named+".") {
		t.Errorf("the footer does not say %q.\n%s", named, body)
	}
}

// TestSendToRecipientRefusesATemplateWhoseFooterCannotBePlaced: a message
// whose unsubscribe link cannot be placed, or would not be shown, is not sent,
// and nothing is ledgered or reserved: the refusal comes before the sender is
// contacted.
func TestSendToRecipientRefusesATemplateWhoseFooterCannotBePlaced(t *testing.T) {
	for name, tc := range map[string]struct{ html, want string }{
		"a comment that never ends":          {"<p>Hi</p><!--", wantEndsOpen},
		"a conditional section left open":    {"<html><body><p>Hi</p><![if !mso]><p>x</p></body></html>", wantOutlookOpen},
		"a comment only a tree builder sees": {"<html><body><p>Hi</p><noscript><!--</noscript></body></html>", wantEndsOpen},
	} {
		sw := newSendWorld(t)
		sw.e.change("template", "t1", func(row map[string]any) { row["htmlBody"] = tc.html })

		_, err := sw.step(stepRequest, singleSend{})
		if err == nil || err.Error() != "campaigns.sendToRecipient: "+tc.want {
			t.Errorf("%s: err = %v, want the sentence %q", name, err, tc.want)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("%s: the sender was called: %v", name, calls)
		}
		if writes := sw.e.writes(); len(writes) != 0 {
			t.Errorf("%s: a refused message was written down: %v", name, writes)
		}
	}
}

// TestSendToRecipientHonoursTheClusterSuppressionList is the point-of-send
// check. An address added again after a bounce has a recipient row saying
// subscribed, and the shared list is what still refuses it.
func TestSendToRecipientHonoursTheClusterSuppressionList(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.setShared(EmailDigest("person@example.test"), "hard_bounce")

	got, err := sw.step(stepRequest, singleSend{})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if got["skipped"] != true || got["sent"] != false || got["reason"] != "hard_bounce" {
		t.Errorf("result = %+v, want skipped for hard_bounce", got)
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Fatal("a suppressed address was mailed. The list is read at the point of send precisely " +
			"because an audience gathered last month cannot know about last week's bounce")
	}
	if row := sw.stepDelivery(stepRequest); row == nil || row["status"] != "skipped" || row["skipReason"] != "hard_bounce" {
		t.Errorf("the skip was not ledgered (%v); a skip is an outcome the owner is owed rather than a silence", row)
	}
	if receipt := sw.stepReceipt(stepRequest); receipt != nil {
		t.Errorf("a skip wrote a receipt: %v", receipt)
	}
}

// TestSendToRecipientRefusesWhenTheSuppressionListCannotBeRead: a failed
// lookup must not read as "not suppressed". A delayed message is recoverable;
// one sent to somebody who opted out is not.
func TestSendToRecipientRefusesWhenTheSuppressionListCannotBeRead(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.failOnce("query suppressionByDigest", errors.New("engine not ready"))

	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("the send went ahead with the suppression list unread")
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Error("a message went out while the do-not-mail list was unreadable")
	}
}

func TestSendToRecipientSkipsAnUnsubscribedRecipient(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })

	got, err := sw.step(stepRequest, singleSend{})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if got["skipped"] != true || got["reason"] != "unsubscribed" {
		t.Errorf("result = %+v, want skipped", got)
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Error("an unsubscribed recipient was mailed")
	}
}

func TestSendToRecipientAppliesTheResolvedIdentity(t *testing.T) {
	sw := newSendWorld(t)

	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if as := sw.m.callsTo("Send")[0].as; as != (email.SendAs{AccountID: "self", Address: "news@shop.example.test", FromName: "Shop News"}) {
		t.Errorf("the message went out as %+v, want the named identity", as)
	}
}

func TestSendToRecipientRefusesADisabledIdentity(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.change("senderIdentity", "snd1", func(row map[string]any) { row["status"] = "disabled" })

	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a send from a disabled identity was accepted")
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Error("a message went out anyway")
	}
}

// TestSendToRecipientReadsTheRecipientByIdAndNeverScans: the person is read by
// id, once, and nothing on the path reads an audience.
func TestSendToRecipientReadsTheRecipientByIdAndNeverScans(t *testing.T) {
	sw := newSendWorld(t)

	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if reads := sw.e.statements("query recipientById"); len(reads) != 1 {
		t.Errorf("the recipient was read by id %d times, want once", len(reads))
	}
	for _, s := range sw.e.statements("query ") {
		if strings.HasPrefix(s.name, "audience") || strings.HasPrefix(s.name, "recipientsIn") {
			t.Errorf("%s was read: nothing on this path needs the audience", s.name)
		}
	}
}

// TestARecipientTheCallerDoesNotOwnIsNotFound: a person the sending owner
// cannot read is refused in the same words as one that does not exist, or the
// send would say which people exist.
func TestARecipientTheCallerDoesNotOwnIsNotFound(t *testing.T) {
	sw := newSendWorld(t)
	sw.e.change("recipient", "r1", func(row map[string]any) { row["ownerUserId"] = "v1:identity:user:owner-2" })

	_, err := sw.step(stepRequest, singleSend{})
	if err == nil {
		t.Fatal("a recipient the owner cannot read was mailed")
	}
	if !strings.Contains(err.Error(), "not readable") {
		t.Errorf("the refusal reads %v; it must be the sentence a recipient that does not exist gets", err)
	}
	gone := newSendWorld(t)
	gone.e.mu.Lock()
	delete(gone.e.rows["recipient"], "r1")
	gone.e.mu.Unlock()
	if _, notThere := gone.step(stepRequest, singleSend{}); notThere == nil || notThere.Error() != err.Error() {
		t.Errorf("a recipient that does not exist is refused with %v, one the owner cannot read with %v", notThere, err)
	}
	if calls := sw.m.callsTo(""); len(calls) != 0 {
		t.Error("a message went out")
	}
}

func TestSendToRecipientRefusesAnUnresolvableRecipient(t *testing.T) {
	sw := newSendWorld(t)
	args := stepArgs(stepRequest)
	args["recipientId"] = "r-missing"

	if _, err := sw.stepWith(args, singleSend{}); err == nil {
		t.Fatal("a recipient that does not exist was accepted")
	}
}

// TestARefusalNamesNoPerson: a send refused for its person says so without the
// person's id. The step's caller logs what a send answers, and a person's id
// may be a hash of their address.
func TestARefusalNamesNoPerson(t *testing.T) {
	const person = "person-7f3a9c"
	for name, arrange := range map[string]func(*sendWorld){
		"a person who cannot be read": func(*sendWorld) {},
		"a person with no usable address": func(sw *sendWorld) {
			sw.e.setRow("recipient", sendRecipientRow(person, "self", "not-an-address", "subscribed"))
		},
	} {
		sw := newSendWorld(t)
		arrange(sw)
		args := stepArgs(stepRequest)
		args["recipientId"] = person

		_, err := sw.stepWith(args, singleSend{})
		if err == nil || !errors.Is(err, memql.ErrInvalidArgument) {
			t.Fatalf("%s: err = %v, want a refusal", name, err)
		}
		if strings.Contains(err.Error(), person) {
			t.Errorf("%s: the refusal %q names the person", name, err)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("%s: the sender was called: %v", name, calls)
		}
	}
}

func TestSendToRecipientRequiresBothIds(t *testing.T) {
	for _, missing := range []string{"templateId", "recipientId"} {
		sw := newSendWorld(t)
		args := stepArgs(stepRequest)
		delete(args, missing)
		if _, err := sw.stepWith(args, singleSend{}); err == nil {
			t.Errorf("a send with no %s was accepted", missing)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("a send with no %s reached the sender", missing)
		}
	}
}

// TestSendToRecipientLedgersAFailure: a refused send is an outcome the ledger
// has to carry, or "which of these people did we reach" has no answer.
func TestSendToRecipientLedgersAFailure(t *testing.T) {
	sw := newSendWorld(t)
	sw.m.answer(postRefused(400))

	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a refused send reported success")
	}
	row := sw.stepDelivery(stepRequest)
	if row == nil || row["status"] != "failed" || str(row, "lastError") == "" || integer(row, "attempts") != 1 {
		t.Errorf("the failure was not ledgered: %v", row)
	}
	if receipt := sw.stepReceipt(stepRequest); receipt == nil || receipt["status"] != receiptFailed {
		t.Errorf("the receipt of a refused send is %v, want failed", receipt)
	}
}

// TestASendThatCouldNotReadIsUndecided: a read the send needs fails. That says
// nothing about the message (nothing was attempted, and the same send, made
// again, may go out), and the error is marked so for the step, which turns an
// error into a verdict. Its text is unchanged.
func TestASendThatCouldNotReadIsUndecided(t *testing.T) {
	for _, read := range []string{
		"query campaignSingleSendById",
		"query templateById",
		"query recipientById",
		"query senderIdentityById",
		"query suppressionByDigest",
	} {
		t.Run(strings.TrimPrefix(read, "query "), func(t *testing.T) {
			sw := newSendWorld(t)
			sw.e.failOnce(read, errors.New("canceling statement due to statement timeout"))

			_, err := sw.step(stepRequest, singleSend{})

			if err == nil {
				t.Fatalf("a send whose %s failed went out", read)
			}
			if !isUndecided(err) {
				t.Errorf("a send whose %s failed is a verdict on the message: %v", read, err)
			}
			if !strings.HasPrefix(err.Error(), "campaigns.sendToRecipient:") {
				t.Errorf("marking the failure changed its text: %q", err)
			}
			if calls := sw.m.callsTo(""); len(calls) != 0 {
				t.Error("a message went out")
			}
		})
	}
}

// TestASendRefusedOnItsMeritsIsNotUndecided: the other half. A send refused
// for a reason of its own (the template is not readable or not published, the
// recipient is not readable, the sender is gone or disabled) is a verdict,
// and is never marked.
func TestASendRefusedOnItsMeritsIsNotUndecided(t *testing.T) {
	cases := map[string]func(*sendWorld, map[string]any){
		"the template is not readable": func(_ *sendWorld, args map[string]any) { args["templateId"] = "t-missing" },
		"the template is not published": func(sw *sendWorld, _ map[string]any) {
			sw.e.change("template", "t1", func(r map[string]any) { r["status"] = "draft" })
		},
		"the recipient is not readable": func(_ *sendWorld, args map[string]any) { args["recipientId"] = "r-missing" },
		"the sender is not readable":    func(_ *sendWorld, args map[string]any) { args["senderIdentityId"] = "snd-missing" },
		"the sender is disabled": func(sw *sendWorld, _ map[string]any) {
			sw.e.change("senderIdentity", "snd1", func(r map[string]any) { r["status"] = "disabled" })
		},
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			sw := newSendWorld(t)
			args := stepArgs(stepRequest)
			arrange(sw, args)

			_, err := sw.stepWith(args, singleSend{})

			if err == nil {
				t.Fatal("a send that should be refused went out")
			}
			if isUndecided(err) {
				t.Errorf("a send refused on its merits is marked undecided: %v", err)
			}
			if calls := sw.m.callsTo(""); len(calls) != 0 {
				t.Error("a message went out")
			}
		})
	}
}

// TestEachSingleSendRequestHasItsOwnLedgerRow: the ledger row of a step's
// send is keyed by the request that made it, so two steps to one person are
// two rows, and "which message did this person get" has an answer. The ids the
// engine derives from the writes (the DSL's own expression, evaluated) differ,
// and are the ones the Go names.
func TestEachSingleSendRequestHasItsOwnLedgerRow(t *testing.T) {
	sw := newSendWorld(t)
	requests := []string{"journey-e1-hello", "journey-e1-later"}

	for _, request := range requests {
		got, err := sw.step(request, singleSend{})
		if err != nil {
			t.Fatalf("send %s: %v", request, err)
		}
		if got["sent"] != true {
			t.Fatalf("%s: result = %+v, want sent", request, got)
		}
	}

	written := sw.e.statements("mutation recordCampaignDelivery")
	if len(written) != len(requests) {
		t.Fatalf("%d delivery rows were written for %d sends: %v", len(written), len(requests), written)
	}
	derive := deliveryIDFromTheMutation(t)
	wroteIDs := map[string]string{}
	for i, s := range written {
		if s.args["requestId"] != requests[i] {
			t.Errorf("delivery %d names request %v, want %q", i, s.args["requestId"], requests[i])
		}
		id := derive(s.args)
		if want := singleDeliveryRowID(requests[i], "r1"); id != want {
			t.Errorf("request %q is on ledger row %s, want %s", requests[i], id, want)
		}
		if other, dup := wroteIDs[id]; dup {
			t.Errorf("requests %q and %q are on one ledger row %s", other, requests[i], id)
		}
		wroteIDs[id] = requests[i]
		if s.args["templateId"] != "t1" || s.args["senderIdentityId"] != "snd1" {
			t.Errorf("delivery %d names template %v and sender %v, want t1 and snd1", i, s.args["templateId"], s.args["senderIdentityId"])
		}
	}
}

// TestASingleSendRefusesATransactionalTemplate: a template about one person's
// own request is held here, with nothing mailed and nothing ledgered. It is a
// hold, not a failure: the automation keeps the step until the template is
// changed.
func TestASingleSendRefusesATransactionalTemplate(t *testing.T) {
	for _, status := range []string{"ready", "draft"} {
		sw := newSendWorld(t)
		sw.e.change("template", "t1", func(row map[string]any) { row["purpose"], row["status"] = "transactional", status })

		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != errTransactionalTemplate.Error() {
			t.Fatalf("%s template: err = %v, want the transactional refusal as a hold", status, err)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("%s template: the sender was called: %v", status, calls)
		}
		if writes := sw.e.writes(); len(writes) != 0 {
			t.Errorf("%s template: something was written: %v", status, writes)
		}
	}
}

// TestASendOverTheRateIsRefusedBeforeAnything: this node's bucket is asked
// before anything is reserved or written, so a send over the rate leaves no
// trace and is made again later.
func TestASendOverTheRateIsRefusedBeforeAnything(t *testing.T) {
	sw := newSendWorld(t)
	sw.w.limiter = newRateLimiter(1, func() time.Time { return signupNow })

	if _, err := sw.step("journey-e1-hello", singleSend{}); err != nil {
		t.Fatalf("the first send: %v", err)
	}
	_, err := sw.step("journey-e2-hello", singleSend{})
	if !errors.Is(err, errCampaignRateLimited) {
		t.Fatalf("the second send at 1 a minute: %v, want %v", err, errCampaignRateLimited)
	}
	if reserves := sw.m.callsTo("Reserve"); len(reserves) != 1 {
		t.Errorf("%d reservations, want the first send's alone", len(reserves))
	}
	if receipt := sw.stepReceipt("journey-e2-hello"); receipt != nil {
		t.Errorf("the limited send wrote a receipt: %v", receipt)
	}
	if row := sw.stepDelivery("journey-e2-hello"); row != nil {
		t.Errorf("the limited send wrote a delivery: %v", row)
	}
}

// TestAnInstanceWithNoConnectionHoldsTheSend: an instance with no email
// connection holds the step with a sentence that says what to do. Refused at
// the reservation, nothing was attempted and nothing is written; refused by
// the send itself, after the attempt was recorded, the receipt says the
// attempt failed and the ledger says so.
func TestAnInstanceWithNoConnectionHoldsTheSend(t *testing.T) {
	t.Run("at the reservation", func(t *testing.T) {
		sw := newSendWorld(t)
		sw.m.refuseReserve(noConnection())

		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != noConnectionReason {
			t.Fatalf("err = %v, want the hold %q", err, noConnectionReason)
		}
		if receipt := sw.stepReceipt(stepRequest); receipt != nil {
			t.Errorf("a receipt was written: %v", receipt)
		}
		if row := sw.stepDelivery(stepRequest); row != nil {
			t.Errorf("a delivery was written: %v", row)
		}
		if sends := sw.m.callsTo("Send"); len(sends) != 0 {
			t.Errorf("the message was handed over: %v", sends)
		}
	})
	t.Run("at the send", func(t *testing.T) {
		sw := newSendWorld(t)
		sw.m.answer(mailAnswer{before: noConnection()})

		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != noConnectionReason {
			t.Fatalf("err = %v, want the hold %q", err, noConnectionReason)
		}
		if receipt := sw.stepReceipt(stepRequest); receipt == nil || receipt["status"] != receiptFailed {
			t.Errorf("the receipt is %v, want failed", receipt)
		}
		if row := sw.stepDelivery(stepRequest); row == nil || row["status"] != "failed" {
			t.Errorf("the delivery is %v, want failed", row)
		}
		if sw.m.postCount() != 0 {
			t.Errorf("%d POSTs", sw.m.postCount())
		}
	})
}

// TestALinkRefusalHoldsTheSend: an instance with no link key holds the step
// with C3's sentence; a link host that could not be read decides nothing.
// Neither reaches the reservation.
func TestALinkRefusalHoldsTheSend(t *testing.T) {
	t.Run("no link key", func(t *testing.T) {
		sw := newSendWorld(t)
		sw.w.secret = func(context.Context, string) (string, error) { return "", memql.ErrVariableNotFound }

		_, err := sw.step(stepRequest, singleSend{})
		var held sendHeld
		if !errors.As(err, &held) || err.Error() != errNoLinkKey.Error() {
			t.Fatalf("err = %v, want the hold %q", err, errNoLinkKey)
		}
		if isUndecided(err) {
			t.Error("a missing link key is marked undecided")
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("the sender was called: %v", calls)
		}
	})
	t.Run("a link that cannot be minted", func(t *testing.T) {
		// A person whose id is longer than an unsubscribe link may carry: the
		// links refuse it themselves, which neither holds the step nor
		// leaves it undecided. It is the run's own error.
		sw := newSendWorld(t)
		long := strings.Repeat("r", maxUnsubscribeTokenBytes)
		sw.e.setRow("recipient", sendRecipientRow(long, "self", "long@example.test", "subscribed"))
		args := stepArgs(stepRequest)
		args["recipientId"] = long

		_, err := sw.stepWith(args, singleSend{})
		if err == nil || !strings.HasPrefix(err.Error(), "campaigns.sendToRecipient: cannot mint the links for the message: ") {
			t.Fatalf("err = %v, want the links' own error", err)
		}
		var held sendHeld
		var doubt uncertainSend
		if errors.As(err, &held) || isUndecided(err) || errors.As(err, &doubt) {
			t.Errorf("a link that cannot be minted is held, undecided or in doubt: %v", err)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("the sender was called: %v", calls)
		}
		if writes := sw.e.writes(); len(writes) != 0 {
			t.Errorf("writes = %v, want none", writes)
		}
	})
	t.Run("the link host unread", func(t *testing.T) {
		sw := newSendWorld(t)
		sw.e.failOnce("query emailLinksForAccount", errors.New("canceling statement due to statement timeout"))

		_, err := sw.step(stepRequest, singleSend{})
		if err == nil || !isUndecided(err) {
			t.Fatalf("err = %v, want it undecided", err)
		}
		var held sendHeld
		if errors.As(err, &held) {
			t.Errorf("an unread link host holds the step: %v", err)
		}
		if calls := sw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("the sender was called: %v", calls)
		}
	})
}

// TestTheCampaignNameIsTheSubjectCut: a step's {{campaignName}} is the
// template's subject, cut to the length the view link carries, and the view
// link carries the same words.
func TestTheCampaignNameIsTheSubjectCut(t *testing.T) {
	sw := newSendWorld(t)
	kept, cut := strings.Repeat("é", maxCampaignNameRunes), strings.Repeat("ü", 50)
	sw.e.change("template", "t1", func(row map[string]any) {
		row["subject"], row["textBody"] = kept+cut, "{{campaignName}} {{viewUrl}} {{unsubscribeUrl}}"
	})

	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	body := sw.m.callsTo("Send")[0].message.TextBody
	if !strings.HasPrefix(body, kept+" ") || strings.Contains(body, "ü") {
		t.Errorf("{{campaignName}} rendered %q, want the first %d runes of the subject", strings.SplitN(body, " ", 2)[0], maxCampaignNameRunes)
	}
	view, err := ParseLinkToken(linkKeys{Current: linkSecretA}.ring(), LinkView, linkInText(t, body, shopOrigin+ViewPath), signupNow)
	if err != nil {
		t.Fatalf("the view link does not verify: %v", err)
	}
	if view.CampaignName != kept || utf8.RuneCountInString(view.CampaignName) != maxCampaignNameRunes {
		t.Errorf("the view link carries the name %q, want the subject's first %d runes", view.CampaignName, maxCampaignNameRunes)
	}
}

// TestAMessageTheSenderWouldRefuseIsNeverReserved: the sender's own checks
// run before anything is reserved (a subject a person's name put a line break
// in), and so does the size the provider takes. Each is a verdict on the
// message, with nothing reserved or written.
func TestAMessageTheSenderWouldRefuseIsNeverReserved(t *testing.T) {
	for name, arrange := range map[string]func(*sendWorld){
		"a line break in the subject": func(sw *sendWorld) {
			sw.e.change("template", "t1", func(r map[string]any) { r["subject"] = "News for {{displayName}}" })
			sw.e.change("recipient", "r1", func(r map[string]any) { r["displayName"] = "Pat\r\nBcc: other@example.test" })
		},
		"a message larger than the provider takes": func(sw *sendWorld) {
			sw.e.change("template", "t1", func(r map[string]any) { r["textBody"] = strings.Repeat("a", maxSendRequest) + " {{unsubscribeUrl}}" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			sw := newSendWorld(t)
			arrange(sw)

			_, err := sw.step(stepRequest, singleSend{})
			if err == nil || isUndecided(err) {
				t.Fatalf("err = %v, want a verdict on the message", err)
			}
			var held sendHeld
			if errors.As(err, &held) {
				t.Errorf("the refusal holds the step: %v", err)
			}
			if calls := sw.m.callsTo(""); len(calls) != 0 {
				t.Errorf("the sender was called: %v", calls)
			}
			if writes := sw.e.writes(); len(writes) != 0 {
				t.Errorf("something was written: %v", writes)
			}
		})
	}
}

// TestASendWithNoMailerIsRefused: a node whose worker was given no mailer
// says so, and sends nothing.
func TestASendWithNoMailerIsRefused(t *testing.T) {
	sw := newSendWorld(t)
	sw.w = sendWorker(t, sw.e, sw.g, nil)

	if _, err := sw.step(stepRequest, singleSend{}); !errors.Is(err, errNoEmailSender) {
		t.Fatalf("err = %v, want %v", err, errNoEmailSender)
	}
	if writes := sw.e.writes(); len(writes) != 0 {
		t.Errorf("something was written: %v", writes)
	}
}
