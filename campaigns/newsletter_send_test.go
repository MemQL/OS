package campaigns

// newsletter_send_test.go -- campaignSendNewsletter and the passes of the
// drain that send what it started, over the people of peopleWorld: of nine,
// ada (r1) and ivy (r9) confirmed and may be mailed.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

type sendingWorld struct{ *stepWorld }

func newSendingWorld(t *testing.T) *sendingWorld {
	t.Helper()
	sg := &sendingWorld{&stepWorld{sendWorld: peopleWorld(t), clock: &stepClock{now: stepStart}}}
	sg.timed(sg.w)
	sg.m.now = sg.clock.read
	sg.w.newsletterPace = newHourlyLimiter(3600, sg.clock.read)
	sg.e.setRow("globalSecret", secretRowOf("endpoint", email.EndpointSecret, "...test"))
	sg.e.setRow("globalSecret", secretRowOf("key", email.AccessKeySecret, "...k3y9"))
	sg.e.setRow("globalSecret", secretRowOf("links", linkKeySecret, "...a1b2"))
	return sg
}

// ask runs campaignSendNewsletter for t1 to letters from snd1, with confirm
// when it is given.
func (sg *sendingWorld) ask(confirm string) map[string]any {
	sg.t.Helper()
	got, err := sg.asked(map[string]any{"confirm": confirm})
	if err != nil {
		sg.t.Fatalf("the newsletter: %v", err)
	}
	return got
}

func (sg *sendingWorld) asked(more map[string]any) (map[string]any, error) {
	sg.t.Helper()
	args := map[string]any{"templateId": "t1", "audienceId": "letters", "senderIdentityId": "snd1"}
	maps.Copy(args, more)
	nodes, err := sg.w.handleSendNewsletter(ownerCall(), args, 0)
	if err != nil {
		return nil, err
	}
	return commandAnswer(sg.t, nodes), nil
}

// started previews and confirms the newsletter, and answers its id.
func (sg *sendingWorld) started() string {
	sg.t.Helper()
	got := sg.ask(str(sg.ask(""), "confirm"))
	if got["status"] != "active" {
		sg.t.Fatalf("confirmed, the newsletter answered %v", got)
	}
	return str(got, "journeyId")
}

// mailed are the addresses the provider was handed a message for, in order.
func (sg *sendingWorld) mailed() []string {
	to := []string{}
	for _, c := range sg.m.callsTo("Send") {
		if c.posted {
			to = append(to, c.message.To)
		}
	}
	return to
}

// ended is how each run of the newsletter stands, by its person.
func (sg *sendingWorld) ended(id string) map[string]string {
	sg.e.mu.Lock()
	defer sg.e.mu.Unlock()
	out := map[string]string{}
	for _, run := range sg.e.rows["journeyEnrollment"] {
		if bare(str(run, "journeyId")) == id {
			out[bare(str(run, "recipientId"))] = strings.TrimSpace(str(run, "status") + " " + str(run, "exitReason"))
		}
	}
	return out
}

func TestANewsletterIsShownBeforeAnythingIsWritten(t *testing.T) {
	sg := newSendingWorld(t)
	got := sg.ask("")
	if len(str(got, "confirm")) != 16 {
		t.Errorf("confirm is %q", got["confirm"])
	}
	want := map[string]any{
		"reason": "ok", "journeyId": newsletterJourneyID("self", "t1"), "status": "not started", "people": 2.0,
		"leftOut":    map[string]any{"unconfirmed": 1.0, "pending": 1.0, "unsubscribed": 1.0, "bounced": 1.0, "complained": 1.0, "blocked": 2.0},
		"audienceId": "letters", "audience": "Letters", "templateId": "t1", "revision": templateStored.Format(time.RFC3339Nano),
		"name": "News", "subject": "News", "sender": "Shop News <news@shop.example.test>", "tracked": false, "perHour": 3600.0, "hours": 1.0,
		"confirm": got["confirm"],
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answered %v\nwant     %v", got, want)
	}
	if again := sg.ask(""); again["confirm"] != got["confirm"] {
		t.Errorf("asked twice, confirm is %v and %v", got["confirm"], again["confirm"])
	}
	sg.passed()
	if writes := sg.e.writes(); len(writes) != 0 || sg.m.postCount() != 0 {
		t.Errorf("a look wrote %v and sent %d", writes, sg.m.postCount())
	}
}

func TestANewsletterGoesOnceToThoseWhoConfirmed(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	sg.passed()
	if got := sg.mailed(); !slices.Equal(slices.Sorted(slices.Values(got)), []string{"ada@example.test", "ivy@example.test"}) {
		t.Fatalf("it went to %v, want ada and ivy, once each", got)
	}
	for _, c := range sg.m.callsTo("Send") {
		if !strings.Contains(c.message.TextBody, "https://shop.example.test"+UnsubscribePath) ||
			!strings.Contains(c.message.Headers["List-Unsubscribe"], "https://shop.example.test"+UnsubscribePath) ||
			c.message.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
			t.Errorf("an email went without its unsubscribe: %v %q", c.message.Headers, c.message.TextBody)
		}
	}
	row := sg.e.row("delivery", singleDeliveryRowID(journeyRequestID(journeyEnrollmentID(id, "r1", stepJoined), newsletterKind), "r1"))
	if row["journeyId"] != id || row["status"] != "sent" || row["templateId"] != "t1" || bare(str(row, "ownerUserId")) != "owner-1" {
		t.Errorf("the ledger says %v", row)
	}

	// It ended: the next pass archives it, and neither more passes nor the
	// command run again, with its value or without, sends anything.
	sg.passed()
	if j := sg.e.row("journey", id); str(j, "status") != "archived" {
		t.Errorf("ended, the newsletter is %v", j["status"])
	}
	for _, confirm := range []string{"", "0123456789abcdef"} {
		if got := sg.ask(confirm); got["again"] != true || got["status"] != "archived" || got["journeyId"] != id {
			t.Errorf("run again with %q, it answered %v", confirm, got)
		}
	}
	sg.clock.later(48 * time.Hour)
	sg.passed()
	if n := sg.m.postCount(); n != 2 {
		t.Errorf("%d emails went, want 2", n)
	}
	// An email that went is still tried on oneself, and that is no part of
	// the newsletter.
	deliveries := len(sg.e.rows["delivery"])
	if got, err := sg.testEmail(testEmailArgs()); err != nil || got["reason"] != "ok" || len(sg.e.rows["delivery"]) != deliveries {
		t.Errorf("tested after it went: %v, %v", got, err)
	}
	// The same email to another list, or from another sender, is not another
	// newsletter.
	sg.e.setRow("audience", audienceRow("others", "self", nil))
	if got, _ := sg.asked(map[string]any{"audienceId": "others"}); got["message"] != newsletterTaken {
		t.Errorf("to another list it answered %v", got)
	}
}

func TestAMailboxOnTheListTwice(t *testing.T) {
	sg := newSendingWorld(t)
	second := sendRecipientRow("r0", "self", "ADA@example.test", "subscribed")
	second["joinedAt"], second["confirmedAt"] = stepJoined.Add(time.Hour).Format(time.RFC3339Nano), stepJoined.Add(time.Hour).Format(time.RFC3339Nano)
	sg.e.setRow("recipient", second)
	if got := sg.ask(""); got["people"] != 2.0 || got["leftOut"].(map[string]any)["same mailbox"] != 1.0 {
		t.Errorf("twice on the list: %v", got)
	}
	// One of its rows left: the mailbox gets nothing.
	sg.e.change("recipient", "r0", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
	if got := sg.ask(""); got["people"] != 1.0 || got["leftOut"].(map[string]any)["unsubscribed"] != 3.0 {
		t.Errorf("one of its rows left: %v", got)
	}
}

func TestAConfirmationIsForExactlyWhatWasShown(t *testing.T) {
	for name, change := range map[string]func(*sendingWorld){
		"somebody confirmed since": func(sg *sendingWorld) {
			sg.e.change("recipient", "r2", func(row map[string]any) { row["confirmedAt"] = stepStart.Format(time.RFC3339Nano) })
		},
		"somebody left since": func(sg *sendingWorld) {
			sg.e.change("recipient", "r9", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
		},
		"one left and one came": func(sg *sendingWorld) {
			sg.e.change("recipient", "r2", func(row map[string]any) { row["confirmedAt"] = stepStart.Format(time.RFC3339Nano) })
			sg.e.change("recipient", "r9", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
		},
		"the email was saved again": func(sg *sendingWorld) {
			sg.e.editTemplate("t1", stepStart, func(row map[string]any) { row["subject"] = "Other news" })
		},
		"the sender's name changed": func(sg *sendingWorld) {
			sg.e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = "Somebody Else" })
		},
		"the replies go elsewhere": func(sg *sendingWorld) {
			sg.e.change("senderIdentity", "snd1", func(row map[string]any) { row["replyTo"] = "other@shop.example.test" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			sg := newSendingWorld(t)
			confirm := str(sg.ask(""), "confirm")
			change(sg)
			if got := sg.ask(confirm); got["reason"] != "refused" || got["message"] != newsletterVoid {
				t.Errorf("answered %v", got)
			}
			sg.passed()
			if writes := sg.e.writes(); len(writes) != 0 || sg.m.postCount() != 0 {
				t.Errorf("wrote %v and sent %d", writes, sg.m.postCount())
			}
		})
	}
	t.Run("a value from nowhere", func(t *testing.T) {
		sg := newSendingWorld(t)
		if got := sg.ask("0123456789abcdef"); got["message"] != newsletterVoid {
			t.Errorf("answered %v", got)
		}
	})
}

// A node that stops while it enrolls the people has sent nothing, and the
// same command goes on; one whose send was never answered does not send again.
func TestANewsletterIsSentOnceAcrossACrash(t *testing.T) {
	sg := newSendingWorld(t)
	confirm := str(sg.ask(""), "confirm")
	enrolled := 0
	sg.e.failWhen(func(s sendStatement) bool {
		if s.name == "enrollJourneyRecipient" {
			enrolled++
		}
		return enrolled == 2
	}, errors.New("the node stopped"))
	if _, err := sg.asked(map[string]any{"confirm": confirm}); err == nil {
		t.Fatal("the start answered, want its failure")
	}
	sg.passed()
	if n := sg.m.postCount(); n != 0 {
		t.Fatalf("%d emails went from a newsletter that never started", n)
	}
	// Turned on as an automation it would skip the confirmation.
	id := newsletterJourneyID("self", "t1")
	if _, err := sg.w.handleSetJourneyState(ownerCall(), map[string]any{"journeyId": id, "action": "activate", "expectedRevision": str(sg.e.row("journey", id), "createdAt")}, 0); err == nil || err.Error() != newsletterNotSaved {
		t.Errorf("a draft was turned on: %v", err)
	}
	if got := sg.ask(confirm); got["status"] != "active" || got["enrolled"] != 2.0 {
		t.Fatalf("run again, it answered %v", got)
	}
	sg.m.answer(postLost)
	sg.passed()
	if n := sg.m.postCount(); n != 2 {
		t.Fatalf("%d emails went, want 2", n)
	}
	other := &sendingWorld{&stepWorld{sendWorld: sg.sendWorld, clock: sg.clock}}
	other.w = sg.second()
	other.w.newsletterPace = newHourlyLimiter(3600, sg.clock.read)
	for range 5 {
		sg.clock.later(time.Hour)
		if _, err := sg.pass(other.w); err != nil {
			t.Fatal(err)
		}
	}
	if n := sg.m.postCount(); n != 2 {
		t.Errorf("after a restart %d emails went, want still 2", n)
	}
}

// The list changed between a start that stopped and the next one: who is no
// longer on it is not mailed, and who is again on it is.
func TestAStartGoesOnWithTheListAsConfirmedLast(t *testing.T) {
	sg := newSendingWorld(t)
	stop := func(confirm string) {
		t.Helper()
		sg.e.failOnce("mutation setJourneyStatus", errors.New("the node stopped"))
		if _, err := sg.asked(map[string]any{"confirm": confirm}); err == nil {
			t.Fatal("the start answered, want its failure")
		}
	}
	stop(str(sg.ask(""), "confirm"))
	sg.e.change("recipient", "r9", func(row map[string]any) { delete(row, "confirmedAt") })
	stop(str(sg.ask(""), "confirm"))
	id := newsletterJourneyID("self", "t1")
	if got := sg.ended(id); got["r9"] != "exited "+newsletterLeftOut || got["r1"] != "active" {
		t.Errorf("with ivy off the list the runs are %v", got)
	}
	sg.e.change("recipient", "r9", func(row map[string]any) { row["confirmedAt"] = stepStart.Format(time.RFC3339Nano) })
	sg.started()
	sg.passed()
	if got := sg.mailed(); len(got) != 2 {
		t.Errorf("it went to %v, want ada and ivy", got)
	}
}

func TestEachPersonIsJudgedAgainWhenTheirEmailGoes(t *testing.T) {
	for reason, change := range map[string]func(*sendingWorld){
		"unsubscribed": func(sg *sendingWorld) {
			sg.e.change("recipient", "r9", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
		},
		"suppressed": func(sg *sendingWorld) { sg.optOut("ivy@example.test", "complaint", "") },
		"not confirmed": func(sg *sendingWorld) {
			sg.e.change("recipient", "r9", func(row map[string]any) { row["confirmedAt"] = "" })
		},
		"membership renewed": func(sg *sendingWorld) {
			sg.e.change("recipient", "r9", func(row map[string]any) { row["joinedAt"] = stepStart.Format(time.RFC3339Nano) })
		},
	} {
		t.Run(reason, func(t *testing.T) {
			sg := newSendingWorld(t)
			id := sg.started()
			change(sg)
			sg.passed()
			if got := sg.mailed(); !slices.Equal(got, []string{"ada@example.test"}) {
				t.Errorf("it went to %v, want ada alone", got)
			}
			if got := sg.ended(id); got["r9"] != "exited "+reason || got["r1"] != "completed" {
				t.Errorf("the runs ended %v", got)
			}
		})
	}
}

func TestANewsletterSendsWhatWasConfirmed(t *testing.T) {
	sg := newSendingWorld(t)
	sg.e.change("template", "t1", func(row map[string]any) { row["textBody"] = sendTextBody + "\r\nView: {{viewUrl}}" })
	id := sg.started()
	sg.e.editTemplate("t1", stepStart.Add(time.Second), func(row map[string]any) {
		row["subject"], row["textBody"], row["status"] = "A draft", "Unfinished {{unsubscribeUrl}}", "draft"
	})
	sg.e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = "Somebody Else" })
	sg.passed()
	if n, j := sg.m.postCount(), sg.e.row("journey", id); n != 0 || !strings.HasPrefix(str(j, "lastError"), newsletterSender) {
		t.Fatalf("from another sender %d went, and the newsletter says %q", n, j["lastError"])
	}
	sg.e.change("senderIdentity", "snd1", func(row map[string]any) { row["fromName"] = "Shop News" })
	sg.clock.later(journeyHeldRetry)
	sg.passed()
	if n := sg.m.postCount(); n != 2 {
		t.Fatalf("%d emails went, want 2", n)
	}
	for _, c := range sg.m.callsTo("Send") {
		if c.message.Subject != "News" || !strings.HasPrefix(c.message.TextBody, "Hello") {
			t.Errorf("it sent %q %q, want what was confirmed", c.message.Subject, c.message.TextBody)
		}
		// Its web copy is the revision that went, not the one saved since.
		view, err := ParseLinkToken([]string{linkSecretA}, LinkView, linkInText(t, c.message.TextBody, "https://shop.example.test"+ViewPath), sg.clock.read())
		if err != nil || !templateTime(view.TemplateRevision).Equal(templateStored) {
			t.Errorf("the view link is of %+v, %v, want the revision confirmed", view, err)
		}
	}
	if j := sg.e.row("journey", id); str(j, "lastError") != "" {
		t.Errorf("going again, the newsletter still says %q", j["lastError"])
	}
}

func TestANewsletterGoesAtItsOwnPaceAfterTheAutomations(t *testing.T) {
	sg := newSendingWorld(t)
	sg.w.newsletterPace = newHourlyLimiter(60, sg.clock.read)
	sg.started()
	// zoe's welcome is due too, from an automation whose id sorts after the
	// newsletter's.
	automation := storedJourneyRow("z1", "self", "active", map[string]any{
		"trigger": map[string]any{"kind": "joined", "audienceId": "a1"}, "activatedAt": stepStart.Format(time.RFC3339Nano), "steps": []any{sendStep("welcome", "t1", "snd1")},
	})
	sg.e.setRow("journey", automation)
	for _, name := range []string{"zoe", "zak"} {
		sg.clock.later(time.Second)
		sg.joined(name, name+"@example.test", "subscribed", sg.clock.read())
	}
	sg.passed()
	if got := sg.mailed(); len(got) != 3 || !strings.HasPrefix(got[0], "z") || !strings.HasPrefix(got[1], "z") {
		t.Fatalf("the first pass mailed %v, want both welcomes and then one of the newsletter", got)
	}
	sg.passed()
	if n := sg.m.postCount(); n != 3 {
		t.Errorf("%d went before a minute passed, want 3", n)
	}
	sg.clock.later(time.Minute)
	sg.passed()
	if n := sg.m.postCount(); n != 4 {
		t.Errorf("%d went after a minute, want 4", n)
	}
}

func TestANewsletterWaitsWhenTheProviderHasEnough(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	sg.m.answer(postThrottled(10 * time.Minute))
	sg.passed()
	if n := sg.m.postCount(); n != 1 {
		t.Fatalf("%d posts, want the whole newsletter to wait after the first", n)
	}
	sg.clock.later(9 * time.Minute)
	sg.passed()
	if n := sg.m.postCount(); n != 1 {
		t.Errorf("%d posts before the provider's wait passed, want 1", n)
	}
	sg.clock.later(time.Minute)
	sg.passed()
	sg.clock.later(time.Minute)
	sg.passed()
	if got := sg.ended(id); got["r1"] != "completed" || got["r9"] != "completed" {
		t.Errorf("after the wait the runs are %v", got)
	}
	if n := sg.m.postCount(); n != 3 {
		t.Errorf("%d posts, want the refused one and one each", n)
	}
}

func TestANewsletterIsStoppedAndGoesOn(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	set := func(action string) {
		t.Helper()
		if _, err := sg.w.handleSetJourneyState(ownerCall(), map[string]any{"journeyId": id, "action": action, "expectedRevision": str(sg.e.row("journey", id), "createdAt")}, 0); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	sg.w.newsletterPace = newHourlyLimiter(60, sg.clock.read)
	sg.passed()
	set("pause")
	sg.clock.later(time.Hour)
	sg.passed()
	if n := sg.m.postCount(); n != 1 {
		t.Fatalf("stopped after 1, %d went", n)
	}
	// It goes on although its email is no longer published: it sends what was
	// confirmed.
	sg.e.editTemplate("t1", sg.clock.read(), func(row map[string]any) { row["status"] = "draft" })
	set("activate")
	sg.passed()
	if n := sg.m.postCount(); n != 2 {
		t.Errorf("going on, %d went in all, want 2", n)
	}

	cancelled := newSendingWorld(t)
	id = cancelled.started()
	sg = cancelled
	set("archive")
	cancelled.passed()
	if got := cancelled.ended(id); cancelled.m.postCount() != 0 || got["r1"] != "exited automation retired" {
		t.Errorf("cancelled, %d went and the runs are %v", cancelled.m.postCount(), got)
	}
}

// What an automation's own calls may do to a newsletter: read it, and nothing
// that would send something nobody confirmed.
func TestANewsletterIsNotSavedAsAnAutomation(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	sg.e.change("journey", id, func(row map[string]any) { row["status"] = "paused" })
	steps := []any{map[string]any{"id": "x", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1"}}
	for name, args := range map[string]map[string]any{
		"over the newsletter: " + newsletterNotSaved: {"journeyId": id, "trigger": map[string]any{"kind": "joined", "audienceId": "letters"}, "steps": steps},
		"a new one": {"journeyId": "j9", "trigger": map[string]any{"kind": newsletterKind, "audienceId": "letters"}, "steps": steps},
		"a step's revision": {"journeyId": "j9", "trigger": map[string]any{"kind": "joined", "audienceId": "letters"},
			"steps": []any{map[string]any{"id": "x", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1", "templateRevision": templateStored.Format(time.RFC3339Nano)}}},
	} {
		args["accountId"], args["name"] = "self", "Mine"
		args["expectedRevision"] = str(sg.e.row("journey", id), "createdAt")
		_, sentence, _ := strings.Cut(name, ": ")
		if _, err := sg.w.handleSaveJourney(ownerCall(), args, 0); !errors.Is(err, memql.ErrInvalidArgument) || !strings.Contains(err.Error(), sentence) {
			t.Errorf("%s: saved with %v", name, err)
		}
	}
}

func TestANewsletterThatCannotGoSaysWhy(t *testing.T) {
	archived := func(kind, id string) func(*sendingWorld) {
		return func(sg *sendingWorld) {
			sg.e.change(kind, id, func(row map[string]any) { row["status"] = "archived" })
		}
	}
	for want, change := range map[string]func(*sendingWorld){
		"Publish “News” to send this email.": func(sg *sendingWorld) {
			sg.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
		},
		errTransactionalTemplate.Error(): func(sg *sendingWorld) {
			sg.e.change("template", "t1", func(row map[string]any) { row["purpose"] = purposeTransactional })
		},
		"The audience “Letters” is archived.": archived("audience", "letters"),
		newsletterNobody: func(sg *sendingWorld) {
			for _, id := range []string{"r1", "r9"} {
				sg.e.change("recipient", id, func(row map[string]any) { row["confirmedAt"] = "" })
			}
		},
		notConnected: func(sg *sendingWorld) { delete(sg.e.rows["globalSecret"], "key") },
		linkKeyNotMade: func(sg *sendingWorld) {
			delete(sg.e.rows["globalSecret"], "links")
		},
		chooseLinkHost: func(sg *sendingWorld) { delete(sg.e.rows["emailLinks"], "self") },
	} {
		sg := newSendingWorld(t)
		change(sg)
		if got := sg.ask(""); got["reason"] != "refused" || got["message"] != want {
			t.Errorf("answered %v, want refused as %q", got, want)
		}
	}
}

func TestANewsletterNeedsTheRightsToSend(t *testing.T) {
	discoverytest.BothWays(t, testANewsletterNeedsTheRightsToSend)
}

func testANewsletterNeedsTheRightsToSend(t *testing.T) {
	for _, missing := range toSend(sendPart) {
		sg := newSendingWorld(t)
		confirm := str(sg.ask(""), "confirm")
		sg.w.capable = withoutRight(missing)
		for _, value := range []string{"", confirm} {
			if _, err := sg.asked(map[string]any{"confirm": value}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("without %v, confirm %q answered %v", missing, value, err)
			}
		}
		if writes := sg.e.writes(); len(writes) != 0 {
			t.Errorf("wrote %v", writes)
		}
	}
}

// A long list is enrolled over several calls: each answers preparing until
// everybody is, and nothing goes before.
func TestALongListIsEnrolledOverSeveralCalls(t *testing.T) {
	sg := newSendingWorld(t)
	confirm := str(sg.ask(""), "confirm")
	sg.e.after("mutation enrollJourneyRecipient", func(context.Context, string) { sg.clock.later(newsletterEnrollFor + time.Second) })
	if got := sg.ask(confirm); got["status"] != "preparing" || got["enrolled"] != 1.0 || got["people"] != 2.0 {
		t.Fatalf("the first call answered %v", got)
	}
	sg.passed()
	if n := sg.m.postCount(); n != 0 {
		t.Errorf("%d went before the start", n)
	}
	if got := sg.ask(confirm); got["status"] != "active" || got["enrolled"] != 2.0 {
		t.Errorf("the second call answered %v", got)
	}
}

func TestTheHourlyPace(t *testing.T) {
	clock := &stepClock{now: stepStart}
	l := newHourlyLimiter(60, clock.read)
	if l.perHour() != 60 || !l.Allow() || l.Allow() {
		t.Error("60 an hour lets one go at once, and one only")
	}
	clock.later(time.Minute)
	if !l.Allow() {
		t.Error("a minute later the next goes")
	}
	clock.later(time.Hour)
	if !l.Allow() || l.Allow() {
		t.Error("an hour's quiet saves up no more than a minute's share")
	}
	l.rest(5 * time.Minute)
	clock.later(4 * time.Minute)
	if l.Allow() {
		t.Error("it went inside the provider's wait")
	}
	clock.later(time.Minute + time.Second)
	if !l.Allow() {
		t.Error("it did not go after the provider's wait")
	}
}

// TestTheRateOfASendingInPasses: what is shown is within a twentieth of what
// the bucket lets go when a pass comes to it some moment after each half minute.
func TestTheRateOfASendingInPasses(t *testing.T) {
	for limit, want := range map[int]int{10: 10, 30: 27, 50: 40, 60: 48, 72: 60, 100: 98, 120: 120, 600: 600, 3600: 3600} {
		clock := &stepClock{now: stepStart}
		l, moment := newHourlyLimiter(limit, clock.read), rand.New(rand.NewPCG(1, 2))
		if got := l.inPasses(journeySweepEvery); got != want {
			t.Errorf("at %d an hour %d are shown, want %d", limit, got, want)
		}
		const hours = 200
		gone := 0
		for pass := range hours * int(time.Hour/journeySweepEvery) {
			clock.to(stepStart.Add(time.Duration(pass)*journeySweepEvery + time.Duration(moment.Int64N(int64(time.Second)))))
			for l.Allow() {
				gone++
			}
		}
		if went := float64(gone) / hours; went < 0.95*float64(want) || went > 1.05*float64(want) {
			t.Errorf("at %d an hour %.1f go, and %d are shown", limit, went, want)
		}
	}
}

// TestTheTimeShownIsWhatTheSendingTakes: an email goes only in a pass of the
// drain, so what goes is below the limit, and the hours shown before anybody
// confirms are of what goes: enough for everybody, and no hour too many.
func TestTheTimeShownIsWhatTheSendingTakes(t *testing.T) {
	const total = 100
	sg := newSendingWorld(t)
	delete(sg.e.rows, "recipient")
	for i := range total {
		row := sendRecipientRow(fmt.Sprintf("p%03d", i), "self", fmt.Sprintf("p%03d@example.test", i), "subscribed")
		row["joinedAt"], row["confirmedAt"] = stepJoined.Format(time.RFC3339Nano), stepJoined.Format(time.RFC3339Nano)
		sg.e.setRow("recipient", row)
	}
	sg.w.newsletterPace = newHourlyLimiter(defaultNewsletterRate, sg.clock.read)
	hours := sg.ask("")["hours"].(float64)
	sg.started()
	// Each pass comes to its email some moment after it starts.
	began, moment := sg.clock.read(), rand.New(rand.NewPCG(1, 2))
	for pass := 0; sg.m.postCount() < total; pass++ {
		if pass > 100*total {
			t.Fatalf("%d of %d went", sg.m.postCount(), total)
		}
		sg.clock.to(began.Add(time.Duration(pass)*journeySweepEvery + time.Duration(moment.Int64N(int64(time.Second)))))
		sg.passed()
	}
	if took := sg.clock.read().Sub(began).Hours(); took > hours || took < hours-1 {
		t.Errorf("%d emails took %.2f hours, and %v were shown", total, took, hours)
	}
}

// TestANewsletterWhoseFooterCannotBePlacedIsNotConfirmed: every email of it
// would be refused, so it is refused while somebody is looking.
func TestANewsletterWhoseFooterCannotBePlacedIsNotConfirmed(t *testing.T) {
	for name, tc := range badFooters {
		sg := newSendingWorld(t)
		sg.e.change("template", "t1", func(row map[string]any) { row["htmlBody"] = tc.html })
		if got := sg.ask(""); got["reason"] != "refused" || got["message"] != tc.want {
			t.Errorf("%s: answered %v, want the sentence %q", name, got, tc.want)
		}
	}
}

// TestANewsletterThatWouldShowATagToSomebodyIsNotConfirmed: a tag filled from a
// person's own data goes out as it is written to whoever has none.
func TestANewsletterThatWouldShowATagToSomebodyIsNotConfirmed(t *testing.T) {
	sg := newSendingWorld(t)
	sg.e.change("template", "t1", func(row map[string]any) { row["textBody"] = "Hello {{fields.city}}\r\n{{unsubscribeUrl}}" })
	sg.e.change("recipient", "r1", func(row map[string]any) { row["fields"] = map[string]any{"city": "Hermosillo"} })
	if got := sg.ask(""); got["reason"] != "refused" || got["message"] != fmt.Sprintf(newsletterBlanks, "{{fields.city}}", 1, 2) {
		t.Fatalf("answered %v, want the tag and how many people would see it", got)
	}
	sg.e.change("recipient", "r9", func(row map[string]any) { row["fields"] = map[string]any{"city": "Tempe"} })
	if got := sg.ask(""); got["reason"] != "ok" || got["confirm"] == "" {
		t.Errorf("with the tag filled for everybody, answered %v", got)
	}
}

// TestAThrottleThatNamesNoWaitStillRestsTheNewsletter: the provider said
// enough and not until when, which is still enough.
func TestAThrottleThatNamesNoWaitStillRestsTheNewsletter(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	sg.m.answer(postThrottled(0))
	sg.passed()
	sg.clock.later(newsletterRest - time.Second)
	sg.passed()
	if n := sg.m.postCount(); n != 1 {
		t.Fatalf("%d posts inside the rest, want the one refused", n)
	}
	for range 2 {
		sg.clock.later(newsletterRest)
		sg.passed()
	}
	if got := sg.ended(id); sg.m.postCount() != 3 || got["r1"] != "completed" || got["r9"] != "completed" {
		t.Errorf("after the rest %d posts and the runs are %v", sg.m.postCount(), got)
	}
}

// TestAPersonSavedWhileTheListIsReadIsOnePerson: a row written again comes
// back at the end of the list, so a read of it in pages meets it twice.
func TestAPersonSavedWhileTheListIsReadIsOnePerson(t *testing.T) {
	sg := newSendingWorld(t)
	ada, ivy := sg.e.row("recipient", "r1"), sg.e.row("recipient", "r9")
	sg.e.answerPages(func(s sendStatement) bool { return s.name == "audienceRosterForSend" },
		fakeAnswer{rows: []map[string]any{ada, ivy}, hasMore: true, cursor: "next"}, fakeAnswer{rows: []map[string]any{ada}})
	if got := sg.ask(""); got["people"] != 2.0 || len(got["leftOut"].(map[string]any)) != 0 {
		t.Errorf("answered %v, want two people and nobody left out", got)
	}
}

// TestALongListIsMailedOnceEach: 1200 people, read a page at a time, over two
// nodes one after the other, the second knowing nothing of the first.
func TestALongListIsMailedOnceEach(t *testing.T) {
	const total = 1200
	sg := newSendingWorld(t)
	delete(sg.e.rows, "recipient")
	var pages []fakeAnswer
	for i := range total {
		row := sendRecipientRow(fmt.Sprintf("p%04d", i), "self", fmt.Sprintf("p%04d@example.test", i), "subscribed")
		row["joinedAt"], row["confirmedAt"] = stepJoined.Format(time.RFC3339Nano), stepJoined.Format(time.RFC3339Nano)
		sg.e.setRow("recipient", row)
		if i%100 == 0 {
			pages = append(pages, fakeAnswer{hasMore: true, cursor: fmt.Sprintf("after-%d", i)})
		}
		last := &pages[len(pages)-1]
		last.rows = append(last.rows, row)
	}
	pages[len(pages)-1].hasMore, pages[len(pages)-1].cursor = false, ""
	sg.e.answerPages(func(s sendStatement) bool { return s.name == "audienceRosterForSend" }, append(slices.Clone(pages), pages...)...)
	first, second := sg.w, sg.second()
	for _, w := range []*Worker{first, second} {
		w.limiter, w.newsletterPace = newRateLimiter(500, sg.clock.read), newHourlyLimiter(1_000_000, sg.clock.read)
	}
	id := sg.started()
	sg.passed()
	if n := sg.m.postCount(); n != 500 {
		t.Fatalf("the first node sent %d in a pass, want its pace of 500", n)
	}
	if j := sg.e.row("journey", id); str(j, "status") != "active" {
		t.Fatalf("with people still to mail the newsletter is %v", j["status"])
	}
	for range 3 {
		if _, err := sg.pass(second); err != nil {
			t.Fatal(err)
		}
		sg.clock.later(time.Minute)
	}
	mailed := sg.mailed()
	slices.Sort(mailed)
	if n := len(slices.Compact(slices.Clone(mailed))); len(mailed) != total || n != total {
		t.Errorf("%d emails to %d people, want one to each of %d", len(mailed), n, total)
	}
}

// TestAPersonTheProviderWillNotTakeIsTriedOnce: a refusal that trying again
// cannot change spends no more of the pace, and the others still go.
func TestAPersonTheProviderWillNotTakeIsTriedOnce(t *testing.T) {
	sg := newSendingWorld(t)
	id := sg.started()
	sg.m.answer(postRefused(400))
	for range 5 {
		sg.passed()
		sg.clock.later(time.Hour)
	}
	got := slices.Sorted(maps.Values(sg.ended(id)))
	if n := sg.m.postCount(); n != 2 || !slices.Equal(got, []string{"completed", "failed"}) {
		t.Errorf("%d posts, want one each, and the runs are %v", n, got)
	}
}

// TestARefusedKeyHoldsTheNewsletter: a key Azure does not take says nothing of
// the person whose email it was, and the next person's gets the same answer.
func TestARefusedKeyHoldsTheNewsletter(t *testing.T) {
	for _, status := range []int{401, 403} {
		sg := newSendingWorld(t)
		id := sg.started()
		for range 3 {
			posts := sg.m.postCount()
			sg.m.answer(postRefused(status))
			sg.passed()
			sg.clock.later(journeyHeldRetry - time.Second)
			sg.passed()
			if n := sg.m.postCount() - posts; n != 1 {
				t.Fatalf("%d: %d posts within %s, want one", status, n, journeyHeldRetry)
			}
			sg.clock.later(time.Minute)
		}
		if got := sg.ended(id); got["r1"] != "active" || got["r9"] != "active" {
			t.Errorf("%d: the runs are %v, want everybody to wait", status, got)
		}
		if got := str(sg.e.row("journey", id), "lastError"); got != keyRefusedReason {
			t.Errorf("%d: the newsletter says %q", status, got)
		}
		if rows := sg.e.rows["delivery"]; len(rows) != 0 {
			t.Errorf("%d: the report has %v, want no email in it", status, rows)
		}
		for range 3 {
			sg.passed()
			sg.clock.later(journeyHeldRetry)
		}
		if got := sg.ended(id); got["r1"] != "completed" || got["r9"] != "completed" {
			t.Errorf("%d: with a key Azure takes the runs are %v", status, got)
		}
	}
}

// TestAHeldNewsletterIsAskedOnceAPass: what holds one email of a newsletter
// holds all of them, so a pass asks about one person, and leaves the others as
// they are. Whoever unsubscribed meanwhile gets none, and once nothing holds it
// everybody else gets one.
func TestAHeldNewsletterIsAskedOnceAPass(t *testing.T) {
	const total = 6 // p0 to p5, of whom p3 unsubscribes while it waits
	set := func(kind, id, field, value string) func(*sendingWorld) {
		return func(sg *sendingWorld) { sg.e.change(kind, id, func(row map[string]any) { row[field] = value }) }
	}
	var links map[string]any
	itself := func(*sendingWorld) {} // what held it is over by then
	for name, tc := range map[string]struct {
		breaks, mends func(*sendingWorld)
		posts         int // the hand-overs that found out
	}{
		"its email is archived":    {breaks: set("template", "t1", "status", "archived"), mends: set("template", "t1", "status", "ready")},
		"its sender is turned off": {breaks: set("senderIdentity", "snd1", "status", "disabled"), mends: set("senderIdentity", "snd1", "status", "active")},
		"its sender is another":    {breaks: set("senderIdentity", "snd1", "fromName", "Somebody Else"), mends: set("senderIdentity", "snd1", "fromName", "Shop News")},
		"there is no connection":   {breaks: func(sg *sendingWorld) { sg.m.refuseReserve(noConnection(), noConnection(), noConnection()) }, mends: itself},
		"its links open on no host": {breaks: func(sg *sendingWorld) {
			links = sg.e.row("emailLinks", "self")
			delete(sg.e.rows["emailLinks"], "self")
		}, mends: func(sg *sendingWorld) { sg.e.setRow("emailLinks", links) }},
		"the provider wants a wait": {breaks: func(sg *sendingWorld) { sg.m.answer(postThrottled(2 * time.Minute)) }, mends: itself, posts: 1},
		"the key is refused":        {breaks: func(sg *sendingWorld) { sg.m.answer(postRefused(401)) }, mends: itself, posts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			sg := newSendingWorld(t)
			delete(sg.e.rows, "recipient")
			for i := range total {
				row := sendRecipientRow(fmt.Sprintf("p%d", i), "self", fmt.Sprintf("p%d@example.test", i), "subscribed")
				row["joinedAt"], row["confirmedAt"] = stepJoined.Format(time.RFC3339Nano), stepJoined.Format(time.RFC3339Nano)
				sg.e.setRow("recipient", row)
			}
			id := sg.started()
			tc.breaks(sg)
			// touched are the people a pass reads, and those whose run it writes.
			touched := func() (asked, written []string) {
				sg.t.Helper()
				reads, writes := len(sg.e.statements("query recipientById")), len(sg.e.statements("mutation advanceJourneyEnrollment"))
				sg.passed()
				for _, s := range sg.e.statements("query recipientById")[reads:] {
					asked = append(asked, bare(str(s.args, "recipientId")))
				}
				for _, s := range sg.e.statements("mutation advanceJourneyEnrollment")[writes:] {
					written = append(written, str(s.args, "enrollmentId"))
				}
				slices.Sort(asked)
				return slices.Compact(asked), written
			}
			for pass := range 3 {
				if asked, written := touched(); len(asked) != 1 || len(written) > 1 {
					t.Errorf("held, pass %d asked about %v and wrote %d runs, want one person", pass+1, asked, len(written))
				}
				sg.clock.later(journeySweepEvery)
			}
			sg.e.change("recipient", "p3", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
			if n := sg.m.postCount(); n != tc.posts {
				t.Errorf("held, %d emails were handed over, want %d", n, tc.posts)
			}
			tc.mends(sg)
			for range 3 {
				sg.clock.later(journeyHeldRetry)
				sg.passed()
			}
			got := sg.ended(id)
			for i := range total {
				want := "completed"
				if i == 3 {
					want = "exited unsubscribed"
				}
				if person := fmt.Sprintf("p%d", i); got[person] != want {
					t.Errorf("%s ended %q, want %q", person, got[person], want)
				}
			}
			if n := sg.m.postCount(); n != tc.posts+total-1 {
				t.Errorf("%d emails were handed over, want %d", n, tc.posts+total-1)
			}
			if said := str(sg.e.row("journey", id), "lastError"); said != "" {
				t.Errorf("going again, the newsletter still says %q", said)
			}
		})
	}
}

// TestANewsletterAsksNobodyToConfirm: the people it goes to confirmed already,
// so its confirmation link would lead nowhere.
func TestANewsletterAsksNobodyToConfirm(t *testing.T) {
	for _, part := range []string{"subject", "preheader", "textBody", "htmlBody"} {
		for _, tag := range []string{"{{confirmUrl}}", "{{ confirmUrl }}"} {
			sg := newSendingWorld(t)
			sg.e.change("template", "t1", func(row map[string]any) { row[part] = "<p>" + tag + "</p>" + str(row, part) })
			if got := sg.ask(""); got["reason"] != "refused" || got["message"] != newsletterConfirms {
				t.Errorf("%s in the %s: answered %v", tag, part, got)
			}
		}
	}
}
