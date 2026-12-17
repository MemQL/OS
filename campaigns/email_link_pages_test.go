package campaigns

// email_link_pages_test.go -- the link pages on two nodes over one store and
// one gate: a confirmation POSTed on both at once grants once; subscribing
// again lifts the account's opt-out, and the next opt-out holds; a one-click
// for another membership of the same mailbox waits for a subscribe-again to
// finish; the view shows the revision that was sent; and, through the real
// step, a view of a step's message reads as the owner the step wrote as, and
// a confirmation moves on the run the step wrote.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEmailLinkPages(t *testing.T) {
	t.Run("ConfirmingTwiceGrantsOnce", func(t *testing.T) {
		w, e, g, _ := pageWorker(t)
		nodes := []*Worker{w, sendWorker(t, e, g, nil)}
		token := confirmLink(t, "p1")
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, node := range nodes {
			wg.Go(func() {
				<-start
				rr := askLink(t, node, http.MethodPost, ConfirmPath, token, "")
				if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<h1>You're subscribed.</h1>") {
					t.Errorf("confirm: %d %s", rr.Code, rr.Body)
				}
			})
		}
		close(start)
		wg.Wait()
		if p1 := e.row("recipient", "p1"); str(p1, "subscriptionStatus") != "subscribed" || str(p1, "confirmedAt") == "" {
			t.Fatalf("p1 is %v, want subscribed and confirmed", p1)
		}
		if given(e, "mutation recordConsentGrant") != 1 || given(e, "mutation confirmRecipientSubscription") != 1 {
			t.Fatalf("writes %v, want one grant and one confirmation", writeNames(e))
		}
		grant := sha256Hex("email-confirm\x00p1\x00" + strconv.FormatInt(pageJoined.Add(confirmLinkLifetime).Unix(), 10) + "\x00" + strconv.FormatInt(pageJoined.UnixNano(), 10))
		if row := e.row("consentEvent", grant); row == nil || str(row, "recipientId") != "p1" || str(row, "accountId") != "v1:accounts:account:self" {
			t.Fatalf("the grant is %v, want the membership's own, naming p1", row)
		}
	})

	t.Run("SubscribeAgainLiftsThenAnotherOptOutHolds", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		m := newFakeMailer()
		w.mail = m
		token := preferencesLink(t, "r1")
		apply := func(action string) {
			t.Helper()
			if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, action); rr.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", action, rr.Code, rr.Body)
			}
		}
		blocked := func(want bool) {
			t.Helper()
			if _, found, err := w.store.SuppressionForSend(context.Background(), "self", pageDigest("r1")); err != nil || found != want {
				t.Fatalf("blocked = %v, want %v (%v)", found, want, err)
			}
		}
		suppression := organizationSuppressionID("self", pageDigest("r1"))
		original := e.row("recipient", "r1")
		apply("unsubscribe")
		blocked(true)
		apply("subscribe")
		blocked(false)
		renewed := e.row("recipient", "r1")
		if str(renewed, "subscriptionStatus") != "subscribed" || !templateTime(renewed["joinedAt"]).After(templateTime(original["joinedAt"])) {
			t.Fatalf("subscribing again began no new membership: %v, then %v", original, renewed)
		}
		apply("subscribe")
		if replayed := e.row("recipient", "r1"); !templateTime(replayed["joinedAt"]).Equal(templateTime(renewed["joinedAt"])) {
			t.Fatalf("subscribing again twice began another membership: %v, then %v", renewed, replayed)
		}
		if row := e.row("suppression", suppression); str(row, "liftedAt") == "" {
			t.Fatalf("the account's opt-out is %v, want it lifted", row)
		}
		if _, err := journeySendStep(t, w, stepArgs("journey-e1-hello"), singleSend{}); err != nil || m.postCount() != 1 {
			t.Fatalf("a step after subscribing again posted %d messages (%v), want one", m.postCount(), err)
		}

		apply("unsubscribe")
		blocked(true)
		if row := e.row("suppression", suppression); str(row, "liftedAt") != "" {
			t.Fatalf("the new opt-out kept the old lift: %v", row)
		}
		if _, err := journeySendStep(t, w, stepArgs("journey-e2-hello"), singleSend{}); err != nil || m.postCount() != 1 {
			t.Fatalf("a step after the next opt-out posted %d messages in all (%v), want the one before it", m.postCount(), err)
		}
	})

	t.Run("OneClickSerializesWithAnotherMembershipSubscribingAgain", func(t *testing.T) {
		w, e, g, _ := pageWorker(t)
		second := pageRecipientRow("r1", "a1", "subscribed")
		second["id"] = "v1:campaigns:recipient:r2"
		e.setRow("recipient", second)
		setPersonStatus(e, "r1", "unsubscribed")
		e.setOrganizationOptOut("self", "person@example.test", "unsubscribed")

		other := sendWorker(t, e, g, nil)
		attempted := make(chan struct{})
		var once sync.Once
		other.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
			once.Do(func() { close(attempted) })
			return g.hold(ctx, keys...)
		}
		entered, release := e.block("mutation recordConsentGrant")
		defer release()

		subscribed, unsubscribed := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
		go func() {
			subscribed <- askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "subscribe")
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("subscribing again never reached its grant")
		}
		optOut := mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{OwnerUserID: stepOwner, RecipientID: "r2", AccountID: "self", EmailDigest: pageDigest("r1")})
		go func() { unsubscribed <- oneClick(t, other, optOut, selfSite) }()
		<-attempted
		keys := recipientLock("r2") + " " + mailboxDigestLock("self", pageDigest("r1"))
		for deadline := time.Now().Add(5 * time.Second); !slices.Contains(g.events(), "ask "+keys); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the one-click never asked for the mailbox's key: %v", g.events())
			}
		}
		select {
		case rr := <-unsubscribed:
			t.Fatalf("the one-click overtook the mailbox's held decision: %d", rr.Code)
		case <-time.After(75 * time.Millisecond):
		}
		if events := g.events(); slices.Contains(events, "take "+keys) {
			t.Fatalf("the one-click took the mailbox's key while it was held: %v", events)
		}
		release()
		if rr := <-subscribed; rr.Code != http.StatusOK {
			t.Fatalf("subscribe again: %d %s", rr.Code, rr.Body)
		}
		if rr := <-unsubscribed; rr.Code != http.StatusOK {
			t.Fatalf("one-click: %d %s", rr.Code, rr.Body)
		}
		if _, found, err := w.store.SuppressionForSend(context.Background(), "self", pageDigest("r1")); err != nil || !found {
			t.Fatalf("the later one-click's opt-out was lost: %v %v", found, err)
		}
		if status := str(e.row("recipient", "r2"), "subscriptionStatus"); status != "unsubscribed" {
			t.Errorf("the other membership is %s, want unsubscribed", status)
		}
	})

	t.Run("ViewReadsTheSentRevision", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		e.change("template", "t1", func(row map[string]any) { row["htmlBody"] = "<p>Welcome</p>" })
		e.editTemplate("t1", templateStored.Add(time.Minute), func(row map[string]any) {
			row["name"], row["subject"], row["textBody"], row["htmlBody"] = "Changed", "Changed", "Future content", "<p>Future content</p>"
		})
		p := pagePayload("r1")
		p.TemplateID, p.TemplateRevision, p.SenderName = "t1", templateStored.Format(time.RFC3339Nano), "Original Sender"
		rr := askLink(t, w, http.MethodGet, ViewPath, linkToken(t, LinkView, p, linkSecretA), "")
		if body := rr.Body.String(); rr.Code != http.StatusOK || strings.Contains(body, "Future content") || !strings.Contains(body, "<p>Welcome</p>") || !strings.Contains(body, "Original Sender") {
			t.Fatal(rr.Code, body)
		}
	})

	// One owner spelling, through the real step: a run's step writes its
	// receipt as the run's owner, spelled as the run stores it, and puts that
	// spelling in the view link of the message it sends; the view page reads
	// the person and the message as the owner its token carries, spelled as
	// the step wrote, in the token's account, never as the instance.
	t.Run("ViewReadsAsTheOwnerTheStepWroteAs", func(t *testing.T) {
		st := newStepWorld(t)
		st.e.change("template", "t1", func(row map[string]any) {
			row["textBody"] = "Hello {{displayName}}.\r\n\r\nRead it online: {{viewUrl}}\r\n\r\nLeave the list: {{unsubscribeUrl}}"
		})
		st.stepped()
		writer := str(st.receipt("welcome"), "ownerUserId")
		if owner := str(st.runRow(), "ownerUserId"); writer != owner {
			t.Fatalf("the step wrote its receipt as %q, want the run's owner as it stores it, %q", writer, owner)
		}
		sends := st.m.callsTo("Send")
		if len(sends) != 1 {
			t.Fatalf("the step made %d sends, want one", len(sends))
		}
		token := linkInText(t, sends[0].message.TextBody, "https://"+selfSite.Host+ViewPath)
		if p, err := ParseLinkToken([]string{linkSecretA}, LinkView, token, st.clock.read()); err != nil || p.OwnerUserID != writer {
			t.Fatalf("the view link carries %+v (%v), want the owner the receipt was written as", p, err)
		}

		before := len(st.e.statements(""))
		rr := askLink(t, st.w, http.MethodGet, ViewPath, token, "")
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Read it online: https://"+selfSite.Host+ViewPath) {
			t.Fatalf("the view of the step's message: %d %s", rr.Code, rr.Body)
		}
		read := 0
		for _, s := range st.e.statements("")[before:] {
			if s.name != "recipientById" && s.name != "templateAtRevision" {
				continue
			}
			read++
			if s.user != writer || s.account != "self" || s.synthetic {
				t.Errorf("%s ran as %q in %q (synthetic %v), want %q in self", s.name, s.user, s.account, s.synthetic, writer)
			}
		}
		if read != 2 {
			t.Errorf("the view read the person and the message %d times in all, want once each", read)
		}
	})

	// The run the real step wrote: the step mails the confirmation and waits;
	// the confirm link in that email, POSTed, confirms the person and makes
	// the run due now, reading it as the step left it and the person as the
	// run's owner, spelled as the run stores it; and the step then moves it on
	// to its next email.
	t.Run("ConfirmingMovesOnTheRunTheStepWrote", func(t *testing.T) {
		st := newStepWorld(t)
		st.confirming()
		// r1's audience, which asks people to confirm: the confirmation
		// writes r1, and the guard reads the audience a person names.
		st.e.setRow("audience", audienceRow("letters", "self", map[string]any{"confirmation": "required"}))
		st.stepped()
		if run := st.runRow(); str(run, "status") != "waiting" || str(run, "stepId") != "confirm" {
			t.Fatalf("precondition: the run is %v, want it waiting at confirm", run)
		}
		sends := st.m.callsTo("Send")
		if len(sends) != 1 {
			t.Fatalf("precondition: %d sends, want the confirmation", len(sends))
		}
		before := len(st.e.statements(""))
		rr := askLink(t, st.w, http.MethodPost, ConfirmPath, linkInText(t, sends[0].message.TextBody, "https://"+selfSite.Host+ConfirmPath), "")
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<h1>You're subscribed.</h1>") {
			t.Fatalf("the confirm link from the step's email: %d %s", rr.Code, rr.Body)
		}
		if run := st.runRow(); str(run, "status") != "waiting" || !templateTime(run["nextAt"]).Equal(st.clock.read()) {
			t.Fatalf("the run is %v, want it waiting and due now", run)
		}
		// The page reads r1 as its token's owner, and the nudge as the run's:
		// one spelling, the run's.
		owner, reads := str(st.runRow(), "ownerUserId"), 0
		for _, s := range st.e.statements("")[before:] {
			if s.name != "recipientById" {
				continue
			}
			reads++
			if s.user != owner || s.account != "self" || s.synthetic {
				t.Errorf("r1 was read as %q in %q (synthetic %v), want the run's owner as stored, %q, in self", s.user, s.account, s.synthetic, owner)
			}
		}
		if reads != 2 {
			t.Errorf("the page and its nudge read r1 %d times, want once each", reads)
		}
		st.stepped()
		if run := st.runRow(); str(run, "status") != "active" || str(run, "stepId") != "welcome" || integer(run, "stepIndex") != 1 {
			t.Fatalf("after the confirmation the step left the run %v, want it moved on to welcome", run)
		}
		st.stepped()
		if n := st.m.postCount(); n != 2 {
			t.Errorf("%d POSTs, want the confirmation and welcome", n)
		}
	})
}
