package campaigns

// email_links_test.go -- the confirm, preferences and view pages: a GET never
// writes; a POST confirms once and nudges the person's waiting runs after it
// gives its keys back; a retry finishes what a failure left; a bounce is not
// undone from a page; a link whose person has changed mailbox or account is
// not valid; and the view shows the message as it was sent, and takes no
// POST.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The link pages' copy, the source's, byte for byte.
const (
	linkInvalidCopy     = `<h1>This link isn't valid.</h1><p>It may have been changed in transit.</p><p>You can reply to the email this link came from.</p>`
	linkUnavailableCopy = `<h1>This email isn't available.</h1><p>You can reply to the email this link came from.</p>`
	linkRetryCopy       = `<h1>Please try again.</h1><p>We couldn't save your choice. Try this link again in a moment.</p>`
	linkSubscribedCopy  = `<h1>You're subscribed.</h1><p>You'll get emails from Shop.</p>`
)

// pagePayload is the payload of a link a step sends one of the page world's
// people, in self: owner-1 as the rows spell the owner, and the person's
// digest.
func pagePayload(recipientID string) LinkPayload {
	return LinkPayload{OwnerUserID: stepOwner, RecipientID: recipientID, AccountID: "self", EmailDigest: pageDigest(recipientID)}
}

// confirmLink is the person's confirm link, as a confirmation email carries
// it: it expires when a window to confirm that opened at pageJoined closes.
func confirmLink(t *testing.T, recipientID string) string {
	t.Helper()
	p := pagePayload(recipientID)
	p.ExpiresAt = pageJoined.Add(confirmLinkLifetime).Unix()
	return linkToken(t, LinkConfirm, p, linkSecretA)
}

// preferencesLink is the person's preferences link.
func preferencesLink(t *testing.T, recipientID string) string {
	t.Helper()
	return linkToken(t, LinkPreferences, pagePayload(recipientID), linkSecretA)
}

// viewLink is the person's view link of t1 as it stood at templateStored,
// sent as Original sender in Original campaign.
func viewLink(t *testing.T, recipientID string) string {
	t.Helper()
	p := pagePayload(recipientID)
	p.TemplateID, p.TemplateRevision = "t1", templateStored.Format(time.RFC3339Nano)
	p.SenderName, p.CampaignName = "Original sender", "Original campaign"
	return linkToken(t, LinkView, p, linkSecretA)
}

// askLink sends one request to the link page at path on self's site; a
// request carries action in its form when there is one.
func askLink(t *testing.T, w *Worker, method, path, token, action string) *httptest.ResponseRecorder {
	t.Helper()
	var form url.Values
	if action != "" {
		form = url.Values{"action": {action}}
	}
	return askPage(t, w, method, path, token, form, selfSite, nil)
}

// setPersonStatus sets the person's subscription state.
func setPersonStatus(e *sendEngine, recipientID, status string) {
	e.change("recipient", recipientID, func(row map[string]any) { row["subscriptionStatus"] = status })
}

// setPersonJoined sets when the person's membership began; the zero time
// leaves it unrecorded.
func setPersonJoined(e *sendEngine, recipientID string, joined time.Time) {
	e.change("recipient", recipientID, func(row map[string]any) {
		if joined.IsZero() {
			delete(row, "joinedAt")
			return
		}
		row["joinedAt"] = joined.UTC().Format(time.RFC3339Nano)
	})
}

// given is how many statements starting with prefix were given, kept or
// refused: "mutation recordConsentGrant", say.
func given(e *sendEngine, prefix string) int { return len(e.statements(prefix)) }

// writeNames is the name of each mutation given, in order.
func writeNames(e *sendEngine) []string {
	var names []string
	for _, s := range e.writes() {
		names = append(names, s.name)
	}
	return names
}

// wroteNothing fails the test when any mutation was given.
func wroteNothing(t *testing.T, e *sendEngine, what string) {
	t.Helper()
	if names := writeNames(e); len(names) != 0 {
		t.Errorf("%s: wrote %v, want nothing", what, names)
	}
}

// ranNothing fails the test when any statement was given or any key asked.
func ranNothing(t *testing.T, e *sendEngine, g *fakeGate, what string) {
	t.Helper()
	if len(e.statements("")) != 0 || len(g.events()) != 0 {
		t.Errorf("%s: ran %d statements and took keys %v, want neither", what, len(e.statements("")), g.events())
	}
}

func TestAForgedConfirmLinkChangesNothing(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	rr := askLink(t, w, http.MethodPost, ConfirmPath, "forged", "")
	if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
		t.Fatalf("status = %d\n%s\nwant 400 and the invalid page", rr.Code, rr.Body)
	}
	ranNothing(t, e, g, "a forged confirm link")
}

func TestConfirmGetNeverWrites(t *testing.T) {
	for _, status := range []string{"pending", "subscribed", "unsubscribed", "bounced", "complained"} {
		t.Run(status, func(t *testing.T) {
			w, e, g, _ := pageWorker(t)
			setPersonStatus(e, "p1", status)
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rr := askLink(t, w, method, ConfirmPath, confirmLink(t, "p1"), "")
				if rr.Code != http.StatusOK {
					t.Fatalf("%s: status = %d %s", method, rr.Code, rr.Body)
				}
				if method == http.MethodGet && strings.Contains(rr.Body.String(), "<form") != (status == "pending") {
					t.Errorf("%s offers the wrong action: %s", status, rr.Body)
				}
			}
			wroteNothing(t, e, status)
			if held := g.events(); len(held) != 0 {
				t.Errorf("%s: took keys %v", status, held)
			}
		})
	}
}

func TestAnExpiredConfirmLinkChangesNothing(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	p := pagePayload("p1")
	p.ExpiresAt = signupNow.Add(-time.Hour).Unix()
	rr := askLink(t, w, http.MethodPost, ConfirmPath, linkToken(t, LinkConfirm, p, linkSecretA), "")
	want := pageDocument("Link expired", `<h1>This link has expired.</h1><p>Your subscription wasn't confirmed, so you won't get emails from Shop.</p>`+
		`<p>You can reply to the email this link came from.</p>`)
	if rr.Code != http.StatusGone || rr.Body.String() != want {
		t.Fatalf("status = %d\n%s\nwant 410 and the expired page", rr.Code, rr.Body)
	}
	wroteNothing(t, e, "an expired confirm link")
	if held := g.events(); len(held) != 0 {
		t.Errorf("an expired confirm link took keys %v", held)
	}
}

// TestAConfirmLinkCheckedWithoutAClockIsNotValid -- a confirm link is checked
// against the clock, and a node whose clock answers nothing cannot tell an
// expired link from a live one: the page calls the link not valid, as the
// source did, runs nothing, and says why at error, naming the page alone.
func TestAConfirmLinkCheckedWithoutAClockIsNotValid(t *testing.T) {
	w, e, g, logs := pageWorker(t)
	w.now = func() time.Time { return time.Time{} }
	rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), "")
	if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
		t.Fatalf("status = %d\n%s\nwant 400 and the invalid page", rr.Code, rr.Body)
	}
	ranNothing(t, e, g, "a confirm link checked without a clock")
	records := recordsAt(t, logs, "ERROR")
	if len(records) != 1 || records[0]["msg"] != "campaigns: the email confirmation verifier has no clock" || records[0]["page"] != "confirm" || len(records[0]) != 4 {
		t.Errorf("ERROR records %v, want one naming the confirm page alone", records)
	}
}

func TestAViewTokenCannotConfirm(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	rr := askLink(t, w, http.MethodPost, ConfirmPath, viewLink(t, "p1"), "")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	ranNothing(t, e, g, "a view token on the confirm page")
}

func TestConfirmPagesCarryNoScript(t *testing.T) {
	w, _, _, _ := pageWorker(t)
	rr := askLink(t, w, http.MethodGet, ConfirmPath, confirmLink(t, "p1"), "")
	if strings.Contains(strings.ToLower(rr.Body.String()), "<script") || rr.Header().Get("Content-Security-Policy") != pageCSP ||
		rr.Header().Get("Referrer-Policy") != "no-referrer" || rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(rr.Header(), rr.Body.String())
	}
}

// TestConfirmPostConfirmsAndNudges -- the first POST records the consent,
// then confirms; the second finds both done. Each nudges p1's waiting run, and
// takes its keys, the automation's, the person's and the run's, only once the
// choice's two keys are given back.
func TestConfirmPostConfirmsAndNudges(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	token := confirmLink(t, "p1")
	for range 2 {
		if rr := askLink(t, w, http.MethodPost, ConfirmPath, token, ""); rr.Code != http.StatusOK || rr.Body.String() != pageDocument("Confirm your subscription to Shop", linkSubscribedCopy) {
			t.Fatalf("status = %d\n%s\nwant 200 and the subscribed page", rr.Code, rr.Body)
		}
	}
	want := []string{"recordConsentGrant", "confirmRecipientSubscription", "nudgeJourneyEnrollment", "nudgeJourneyEnrollment"}
	if got := writeNames(e); !slices.Equal(got, want) {
		t.Fatalf("writes %v, want %v", got, want)
	}
	if grant := e.statements("mutation recordConsentGrant")[0]; str(grant.args, "source") != ConsentSourceDoubleOptIn {
		t.Errorf("the grant's source is %q, want %q", str(grant.args, "source"), ConsentSourceDoubleOptIn)
	}
	choice := recipientLock("p1") + " " + mailboxDigestLock("self", pageDigest("p1"))
	nudge := journeyLock("j1") + " " + recipientLock("p1") + " campaign-journey:enrollment:" + pageRunID
	first := []string{"ask " + choice, "take " + choice, "release " + choice, "ask " + nudge, "take " + nudge, "release " + nudge}
	if events := g.events(); len(events) != 12 || !slices.Equal(events[:6], first) || !slices.Equal(events[6:], first) {
		t.Errorf("keys %v, want each POST's to be %v", events, first)
	}
	if run := e.row("journeyEnrollment", pageRunID); !templateTime(run["nextAt"]).Equal(signupNow) || str(run, "status") != "waiting" {
		t.Errorf("p1's run is %v, want waiting and due now", run)
	}
	// The page and the nudge read p1 as the app's own work for the token's
	// organization, whatever its owner may still do.
	reads := e.statements("query recipientById")
	if len(reads) != 4 {
		t.Errorf("p1 was read %d times, want by the page and by the nudge on each POST", len(reads))
	}
	for _, read := range reads {
		asTheAppsOwn(t, read, "links")
	}
}

func TestConfirmRetryAfterTheGrantDoesNotGrantTwice(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	e.failOnce("mutation confirmRecipientSubscription", errors.New("storage unavailable"))
	token := confirmLink(t, "p1")
	rr := askLink(t, w, http.MethodPost, ConfirmPath, token, "")
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
		rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
		t.Fatalf("status = %d, Retry-After %q\n%s\nwant 503, 30 and the retry page", rr.Code, rr.Header().Get("Retry-After"), rr.Body)
	}
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, token, ""); rr.Code != http.StatusOK || given(e, "mutation recordConsentGrant") != 1 {
		t.Fatalf("the retry: %d with writes %v, want 200 and one grant", rr.Code, writeNames(e))
	}
	if status := str(e.row("recipient", "p1"), "subscriptionStatus"); status != "subscribed" {
		t.Errorf("p1 is %s, want subscribed", status)
	}
}

func TestConfirmRetryAfterNudgeFailureDoesNotConfirmTwice(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	e.failOnce("query waitingEnrollmentsForRecipient", errors.New("storage unavailable"))
	token := confirmLink(t, "p1")
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, token, ""); rr.Code != http.StatusServiceUnavailable ||
		str(e.row("recipient", "p1"), "subscriptionStatus") != "subscribed" {
		t.Fatalf("status = %d, p1 %v; want 503 with p1 confirmed", rr.Code, e.row("recipient", "p1"))
	}
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, token, ""); rr.Code != http.StatusOK ||
		given(e, "mutation recordConsentGrant") != 1 || given(e, "mutation confirmRecipientSubscription") != 1 || given(e, "mutation nudgeJourneyEnrollment") != 1 {
		t.Fatalf("the retry: %d with writes %v, want 200, one grant, one confirmation and the nudge", rr.Code, writeNames(e))
	}
}

func TestPreferencesGetShowsTheStateWithoutWriting(t *testing.T) {
	for _, status := range []string{"pending", "subscribed", "unsubscribed", "bounced", "complained"} {
		t.Run(status, func(t *testing.T) {
			w, e, g, _ := pageWorker(t)
			setPersonStatus(e, "p1", status)
			if status == "unsubscribed" {
				e.setOrganizationOptOut("self", "joiner@example.test", "unsubscribed")
			}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				rr := askLink(t, w, method, PreferencesPath, preferencesLink(t, "p1"), "")
				if rr.Code != http.StatusOK {
					t.Fatalf("%s: status = %d %s", method, rr.Code, rr.Body)
				}
				if method == http.MethodGet && strings.Contains(rr.Body.String(), "<form") != (status == "subscribed" || status == "pending" || status == "unsubscribed") {
					t.Errorf("%s offers the wrong action: %s", status, rr.Body)
				}
			}
			wroteNothing(t, e, status)
			if held := g.events(); len(held) != 0 {
				t.Errorf("%s: took keys %v", status, held)
			}
		})
	}
}

func TestPreferencesUnsubscribe(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	rr := askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "unsubscribe")
	if rr.Code != http.StatusOK || given(e, "mutation recordOrganizationSuppression") != 1 || given(e, "mutation recordConsentWithdraw") != 1 {
		t.Fatalf("status = %d with writes %v, want 200, the opt-out and the withdraw", rr.Code, writeNames(e))
	}
	if source := str(e.statements("mutation recordConsentWithdraw")[0].args, "source"); source != ConsentSourcePreferences {
		t.Errorf("the withdraw's source is %q, want %q", source, ConsentSourcePreferences)
	}
	if status := str(e.row("recipient", "r1"), "subscriptionStatus"); status != "unsubscribed" {
		t.Errorf("r1 is %s, want unsubscribed", status)
	}
}

func TestABounceCannotBeUndoneFromThePage(t *testing.T) {
	for _, status := range []string{"pending", "unsubscribed", "bounced", "complained"} {
		w, e, _, _ := pageWorker(t)
		setPersonStatus(e, "p1", status)
		e.setShared(pageDigest("p1"), "hard_bounce")
		e.setOrganizationOptOut("self", "joiner@example.test", "unsubscribed")
		rr := askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "p1"), "subscribe")
		if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "<form") {
			t.Fatalf("%s: status = %d %s", status, rr.Code, rr.Body)
		}
		wroteNothing(t, e, status)
	}
}

func TestAForgedPreferencesLinkChangesNothing(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	setPersonStatus(e, "r1", "unsubscribed")
	rr := askLink(t, w, http.MethodPost, PreferencesPath, "forged", "subscribe")
	if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
		t.Fatalf("status = %d\n%s\nwant 400 and the invalid page", rr.Code, rr.Body)
	}
	ranNothing(t, e, g, "a forged preferences link")
}

// TestEmailPagesRefuseAChangedMailboxOrOrganization -- a person who has moved
// to another mailbox or another account since the link was sent is not who
// it was sent to: each page says the link is not valid, or the email not
// available, and writes nothing, a POST that would confirm the person or bring
// them back included. A person
// moved to another account while a POST decides is refused by the write that
// states the token's account: the page asks to be tried again, and the person
// is left as they are in their new account.
func TestEmailPagesRefuseAChangedMailboxOrOrganization(t *testing.T) {
	changes := map[string]string{"email": "replacement@example.test", "accountId": "v1:accounts:account:client-b"}
	for _, path := range []string{ConfirmPath, PreferencesPath, ViewPath} {
		for field, value := range changes {
			w, e, _, _ := pageWorker(t)
			e.change("recipient", "p1", func(row map[string]any) { row[field] = value })
			token := map[string]string{ConfirmPath: confirmLink(t, "p1"), PreferencesPath: preferencesLink(t, "p1"), ViewPath: viewLink(t, "p1")}[path]
			status, page := http.StatusBadRequest, pageDocument("Link not valid", linkInvalidCopy)
			if path == ViewPath && field == "accountId" {
				// Another organization's people are not shown to the page at all.
				status, page = http.StatusNotFound, pageDocument("Email unavailable", linkUnavailableCopy)
			}
			if rr := askLink(t, w, http.MethodGet, path, token, ""); rr.Code != status || rr.Body.String() != page {
				t.Errorf("%s with another %s: %d\n%s\nwant %d and\n%s", path, field, rr.Code, rr.Body, status, page)
			}
			wroteNothing(t, e, path)
		}
	}

	// unsubscribedWithOptOut is r1 unsubscribed, the account's opt-out
	// standing: a person subscribing again lifts it.
	unsubscribedWithOptOut := func(e *sendEngine) {
		setPersonStatus(e, "r1", "unsubscribed")
		e.setOrganizationOptOut("self", "person@example.test", "unsubscribed")
	}
	for field, value := range changes {
		w, e, _, _ := pageWorker(t)
		e.change("recipient", "p1", func(row map[string]any) { row[field] = value })
		if rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), ""); rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
			t.Errorf("confirming with another %s: %d\n%s\nwant 400 and the invalid page", field, rr.Code, rr.Body)
		}
		wroteNothing(t, e, "confirming with another "+field)

		w, e, _, _ = pageWorker(t)
		unsubscribedWithOptOut(e)
		e.change("recipient", "r1", func(row map[string]any) { row[field] = value })
		if rr := askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "subscribe"); rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
			t.Errorf("subscribing again with another %s: %d\n%s\nwant 400 and the invalid page", field, rr.Code, rr.Body)
		}
		wroteNothing(t, e, "subscribing again with another "+field)
	}

	// toClientB moves the person into an audience of client-b, whose owner is
	// owner-1 too: every row the person's write names is then in client-b,
	// and only the account the write states is not.
	toClientB := func(e *sendEngine, recipientID string) func(context.Context, string) {
		e.setRow("audience", audienceRow("b1", "client-b", nil))
		return func(context.Context, string) {
			e.change("recipient", recipientID, func(row map[string]any) {
				row["accountId"], row["audienceId"] = "v1:accounts:account:client-b", "v1:campaigns:audience:b1"
			})
		}
	}
	// Moved once the grant is written: the confirmation states self.
	w, e, _, _ := pageWorker(t)
	e.after("mutation recordConsentGrant", toClientB(e, "p1"))
	rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), "")
	confirms := e.statements("mutation confirmRecipientSubscription")
	if rr.Code != http.StatusServiceUnavailable || len(confirms) != 1 || confirms[0].account != "self" {
		t.Errorf("moved while confirming: %d with confirmations %v, want 503 and one stating self", rr.Code, confirms)
	}
	if row := e.row("recipient", "p1"); str(row, "subscriptionStatus") != "pending" || str(row, "confirmedAt") != "" {
		t.Errorf("moved while confirming: client-b's person is %v, want them left pending", row)
	}

	// Moved once the opt-out is lifted: the new membership states self.
	w, e, _, _ = pageWorker(t)
	unsubscribedWithOptOut(e)
	e.after("mutation liftOrganizationSuppression", toClientB(e, "r1"))
	rr = askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "subscribe")
	rejoins := e.statements("mutation restartRecipientMembership")
	if rr.Code != http.StatusServiceUnavailable || len(rejoins) != 1 || rejoins[0].account != "self" {
		t.Errorf("moved while subscribing again: %d with new memberships %v, want 503 and one stating self", rr.Code, rejoins)
	}
	if row := e.row("recipient", "r1"); str(row, "subscriptionStatus") != "unsubscribed" || !templateTime(row["joinedAt"]).Equal(pageJoined) {
		t.Errorf("moved while subscribing again: client-b's person is %v, want them left unsubscribed in their membership", row)
	}
}

// TestViewShowsTheMessageAsSent -- the view renders the revision of the
// template its link names, for the person as they are, with the campaign and
// the sender the message named, whatever the template says now.
func TestViewShowsTheMessageAsSent(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	e.change("recipient", "r1", func(row map[string]any) { row["displayName"] = "Reader <One>" })
	e.change("template", "t1", func(row map[string]any) {
		row["subject"], row["htmlBody"] = "Old subject", "<p>Old content {{displayName}} / {{campaignName}}</p>"
	})
	e.editTemplate("t1", templateStored.Add(time.Hour), func(row map[string]any) {
		row["subject"], row["textBody"], row["htmlBody"] = "New subject", "new text", "<p>new text</p>"
	})
	rr := askLink(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), "")
	body := rr.Body.String()
	if rr.Code != http.StatusOK || !strings.Contains(body, "Old content Reader &lt;One&gt; / Original campaign") ||
		!strings.Contains(body, "Original sender") || strings.Contains(body, "new text") {
		t.Fatalf("status = %d\n%s", rr.Code, body)
	}
	wroteNothing(t, e, "a view")
	if csp := rr.Header().Get("Content-Security-Policy"); csp != viewCSP || rr.Header().Get("Cache-Control") != "no-store" ||
		rr.Header().Get("Referrer-Policy") != "no-referrer" || rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("the view's headers are %v", rr.Header())
	}
	if head := askLink(t, w, http.MethodHead, ViewPath, viewLink(t, "r1"), ""); head.Code != http.StatusOK || head.Body.Len() != 0 ||
		head.Header().Get("Content-Length") != rr.Header().Get("Content-Length") {
		t.Errorf("HEAD: %d with %d bytes and Content-Length %q, want a GET's headers alone", head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
}

// TestViewEscapesTextAndRefusesPost -- a message with no HTML part is shown as
// its text, escaped. A POST to the view is 405, GET and HEAD allowed, before
// its token is read: nothing is run, held or spent.
func TestViewEscapesTextAndRefusesPost(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	e.change("template", "t1", func(row map[string]any) { row["textBody"], row["htmlBody"] = "<script>alert(1)</script>", "" })
	token := viewLink(t, "r1")
	rr := askLink(t, w, http.MethodGet, ViewPath, token, "")
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "<script>") || !strings.Contains(rr.Body.String(), "<pre>&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("status = %d\n%s", rr.Code, rr.Body)
	}
	before := len(e.statements(""))
	for _, form := range []url.Values{nil, {"token": {token}}} {
		limit := &fakeLimit{}
		rr = sendPageRequest(t, w, limit, http.MethodPost, ViewPath, token, form, selfSite, nil)
		if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, HEAD" || rr.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("POST: %d, Allow %q, Cache-Control %q; want 405, GET and HEAD, no-store", rr.Code, rr.Header().Get("Allow"), rr.Header().Get("Cache-Control"))
		}
		if limit.spent() || len(e.statements("")) != before || len(g.events()) != 0 {
			t.Errorf("POST: spent %v, ran %d statements, took keys %v; want nothing", limit.spent(), len(e.statements(""))-before, g.events())
		}
	}
}

func TestAConfirmTokenCannotView(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	if rr := askLink(t, w, http.MethodGet, ViewPath, confirmLink(t, "r1"), ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	ranNothing(t, e, g, "a confirm token on the view page")
}

// TestPreferencesRetryAfterLiftRetainsConsentAndFinishes -- a subscribe-again
// that failed after its consent and its lift finishes on the retry, with the
// consent it recorded the first time.
func TestPreferencesRetryAfterLiftRetainsConsentAndFinishes(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	setPersonStatus(e, "r1", "unsubscribed")
	e.setOrganizationOptOut("self", "person@example.test", "unsubscribed")
	e.failOnce("mutation restartRecipientMembership", errors.New("storage unavailable"))
	token := preferencesLink(t, "r1")
	if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "subscribe"); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}
	if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "subscribe"); rr.Code != http.StatusOK ||
		given(e, "mutation recordConsentGrant") != 1 || str(e.row("recipient", "r1"), "subscriptionStatus") != "subscribed" {
		t.Fatalf("the retry: %d with writes %v and r1 %v, want 200, one grant and r1 subscribed", rr.Code, writeNames(e), e.row("recipient", "r1"))
	}
	if lifted := str(e.row("suppression", organizationSuppressionID("self", pageDigest("r1"))), "liftedAt"); lifted == "" {
		t.Error("the account's opt-out is not lifted")
	}
	// The grant is the subscribe-again's own, by the opt-out's time, which
	// its lift keeps, and names the person.
	grant := e.statements("mutation recordConsentGrant")[0]
	if id := sha256Hex("email-preferences\x00r1\x00" + templateStored.Format(time.RFC3339Nano)); str(grant.args, "eventId") != id ||
		str(grant.args, "recipientId") != "r1" || str(grant.args, "source") != ConsentSourcePreferences {
		t.Errorf("the grant is %v, want the id %s, naming r1, from the preferences page", grant.args, id)
	}
}

// TestEmailChoiceRefusesWritesAfterLosingItsGate -- a choice whose keys were
// lost before it wrote asks to be tried again and writes nothing.
func TestEmailChoiceRefusesWritesAfterLosingItsGate(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		hold, err := g.hold(ctx, keys...)
		if err == nil {
			g.end(keys[0])
		}
		return hold, err
	}
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rr.Code)
	}
	wroteNothing(t, e, "a choice that lost its keys")
}

// TestLateConfirmationNeverReopensAnOldMembership -- a run of an earlier
// membership that gave up waiting is that membership's: confirming the
// membership the person has now never moves it on.
func TestLateConfirmationNeverReopensAnOldMembership(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	setPersonStatus(e, "p1", "subscribed")
	e.removeRow("journeyEnrollment", pageRunID)
	earlier := pageRunRow("j1", pageJoined.Add(-time.Hour), "exited")
	earlier["exitReason"] = "not confirmed"
	e.setRow("journeyEnrollment", earlier)
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), ""); rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if given(e, "query waitingEnrollmentsForRecipient") != 1 {
		t.Fatal("precondition: the person's waiting runs were not read")
	}
	if given(e, "mutation advanceJourneyEnrollment") != 0 || given(e, "mutation nudgeJourneyEnrollment") != 0 {
		t.Fatalf("an earlier membership's run was moved on: %v", writeNames(e))
	}
}

// TestTheNudgeLeavesARunItMayNotMove -- a confirmation nudges only a run it
// may move: not one of an automation that was archived, not one whose owner
// is not the automation's or that names none, and not one whose address a
// do-not-mail list stops by the time it is nudged. Each is left as it was,
// and the person is told they are subscribed all the same.
func TestTheNudgeLeavesARunItMayNotMove(t *testing.T) {
	// The request a node serves may carry an identity of its own: a run that
	// names no owner must not be read as it.
	instance, err := asInstance(context.Background(), "nodes")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		arrange func(e *sendEngine)
		request context.Context
	}{
		"an archived automation": {func(e *sendEngine) {
			e.change("journey", "j1", func(row map[string]any) { row["status"] = "archived" })
		}, context.Background()},
		"an automation another owner holds now": {func(e *sendEngine) {
			e.change("journey", "j1", func(row map[string]any) { row["ownerUserId"] = "v1:identity:user:owner-2" })
		}, context.Background()},
		"a run that names no owner": {func(e *sendEngine) {
			e.change("journeyEnrollment", pageRunID, func(row map[string]any) { row["ownerUserId"] = " " })
		}, instance},
		"an address stopped after the confirmation": {func(e *sendEngine) {
			e.after("mutation confirmRecipientSubscription", func(context.Context, string) { e.setShared(pageDigest("p1"), "hard_bounce") })
		}, context.Background()},
	} {
		w, e, _, _ := pageWorker(t)
		c.arrange(e)
		if rr := postWith(c.request, w, confirmLink(t, "p1")); rr.Code != http.StatusOK || rr.Body.String() != pageDocument("Confirm your subscription to Shop", linkSubscribedCopy) {
			t.Fatalf("%s: status = %d\n%s\nwant 200 and the subscribed page", name, rr.Code, rr.Body)
		}
		if given(e, "query journeyEnrollmentById") != 1 {
			t.Fatalf("%s: precondition: the nudge did not read the run", name)
		}
		if moved := given(e, "mutation nudgeJourneyEnrollment") + given(e, "mutation advanceJourneyEnrollment"); moved != 0 {
			t.Errorf("%s: the run was moved on: %v", name, writeNames(e))
		}
	}
}

// TestANudgeForARequestAlreadyOverTakesNoKeys -- a confirmation is recorded
// and its keys given back before the person's runs are nudged. A request over
// by then takes none of a run's keys, as a choice already over takes none
// (holdChoice): the nudge refuses it, and moves nothing.
func TestANudgeForARequestAlreadyOverTakesNoKeys(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	request, leave := context.WithCancel(context.Background())
	defer leave()
	e.after("query waitingEnrollmentsForRecipient", func(context.Context, string) { leave() })
	rr := postWith(request, w, confirmLink(t, "p1"))
	if status := str(e.row("recipient", "p1"), "subscriptionStatus"); status != "subscribed" {
		t.Fatalf("precondition: p1 is %s, want the confirmation recorded before the request ended", status)
	}
	nudge := journeyLock("j1") + " " + recipientLock("p1") + " campaign-journey:enrollment:" + pageRunID
	if events := g.events(); slices.ContainsFunc(events, func(event string) bool { return strings.HasSuffix(event, nudge) }) {
		t.Errorf("the nudge of a request already over took keys: %v", events)
	}
	if moved := given(e, "mutation nudgeJourneyEnrollment") + given(e, "mutation advanceJourneyEnrollment"); moved != 0 {
		t.Errorf("a request already over moved the run: %v", writeNames(e))
	}
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503: the nudge was refused", rr.Code)
	}
}

// TestTheNudgeReadsEveryPageOfWaitingRuns -- a person can wait on more runs
// than one page of the scan holds: every page is read, and each run is
// nudged. A scan whose next page is named by the cursor it was just given
// cannot finish: the page asks to be tried again, and nudges nothing.
func TestTheNudgeReadsEveryPageOfWaitingRuns(t *testing.T) {
	// waitOnMore gives p1 a run waiting at confirm in each of the automations
	// named, each like j1, and answers p1's waiting runs a page each, j1's
	// first, each page naming the cursor its function gives.
	waitOnMore := func(e *sendEngine, cursor func(page int) string, journeys ...string) {
		pages := []fakeAnswer{{rows: []map[string]any{e.row("journeyEnrollment", pageRunID)}}}
		for _, id := range journeys {
			e.setRow("journey", pageJourneyRow(id))
			run := pageRunRow(id, pageJoined, "waiting")
			e.setRow("journeyEnrollment", run)
			pages = append(pages, fakeAnswer{rows: []map[string]any{run}})
		}
		for i := range len(pages) - 1 {
			pages[i].hasMore, pages[i].cursor = true, cursor(i)
		}
		e.answerPages(func(s sendStatement) bool { return s.name == "waitingEnrollmentsForRecipient" }, pages...)
	}

	w, e, _, _ := pageWorker(t)
	waitOnMore(e, func(page int) string { return "after-" + strconv.Itoa(page) }, "j2", "j3")
	if rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), ""); rr.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
	if scans, nudges := given(e, "query waitingEnrollmentsForRecipient"), given(e, "mutation nudgeJourneyEnrollment"); scans != 3 || nudges != 3 {
		t.Errorf("%d pages read and %d runs nudged, want 3 and 3", scans, nudges)
	}

	w, e, _, logs := pageWorker(t)
	waitOnMore(e, func(int) string { return "the same page" }, "j2", "j3")
	rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), "")
	if rr.Code != http.StatusServiceUnavailable || rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
		t.Fatalf("a scan that repeats its cursor: %d\n%s\nwant 503 and the retry page", rr.Code, rr.Body)
	}
	if nudges := given(e, "mutation nudgeJourneyEnrollment"); nudges != 0 {
		t.Errorf("a scan that could not finish nudged %d runs", nudges)
	}
	if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["page"] != "confirm" || records[0]["error"] != "failed" {
		t.Errorf("ERROR records %v, want one for the confirm page whose error is the class failed", records)
	}
}
