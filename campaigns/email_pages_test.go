package campaigns

// email_pages_test.go -- what the link pages say and offer: the confirm button
// of a browser copy, the window to confirm, a new confirmation for a lapsed
// sign-up, the account's name, the way back after an unsubscribe, and the
// sentence every page that cannot help ends with.

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var pageHrefPattern = regexp.MustCompile(`href="([^"]+)"`)

// firstHref is the first link on a page.
func firstHref(t *testing.T, page string) *url.URL {
	t.Helper()
	m := pageHrefPattern.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no link in %s", page)
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func hasForm(page string) bool { return strings.Contains(page, "<form") }

// offersConfirm says whether a page carries a button that confirms.
func offersConfirm(page string) bool { return strings.Contains(page, `name="action" value="confirm"`) }

// offersRenewal says whether a page offers to send a new confirmation email.
func offersRenewal(page string) bool {
	return strings.Contains(page, `name="action" value="renew"`) && strings.Contains(page, "Send me a new confirmation email")
}

func TestTheViewPageOfAPendingConfirmationHasAWorkingConfirmLink(t *testing.T) {
	view := func(t *testing.T, status string, joined time.Time, suppressed bool) string {
		t.Helper()
		w, e, _, _ := pageWorker(t)
		setPersonStatus(e, "p1", status)
		setPersonJoined(e, "p1", joined)
		if suppressed {
			e.setShared(pageDigest("p1"), "hard_bounce")
		}
		e.change("template", "t1", func(row map[string]any) {
			row["subject"], row["htmlBody"] = "Confirm", `<p><a href="{{confirmUrl}}">Confirm</a></p>`
		})
		rr := askLink(t, w, http.MethodGet, ViewPath, viewLink(t, "p1"), "")
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d %s", rr.Code, rr.Body)
		}
		wroteNothing(t, e, "a view")
		return rr.Body.String()
	}

	t.Run("a pending member inside the window gets a confirm link that dies with the window", func(t *testing.T) {
		joined := signupNow.Add(-10 * 24 * time.Hour)
		link := firstHref(t, view(t, "pending", joined, false))
		if link.Host != "shop.example.test" || link.Path != ConfirmPath {
			t.Fatalf("link %s", link)
		}
		p, err := ParseLinkToken([]string{linkSecretA}, LinkConfirm, link.Query().Get("token"), signupNow)
		if err != nil {
			t.Fatal(err)
		}
		if want := joined.Add(confirmLinkLifetime).Unix(); p.ExpiresAt != want {
			t.Fatalf("expires %d, want the end of the member's window %d (viewing must not extend it)", p.ExpiresAt, want)
		}
		if p.RecipientID != "p1" || p.EmailDigest != pageDigest("p1") || p.AccountID != "self" || p.OwnerUserID != stepOwner {
			t.Fatalf("payload %+v", p)
		}
	})
	for name, c := range map[string]struct {
		status     string
		joined     time.Time
		suppressed bool
	}{
		"a pending member past the window":  {"pending", signupNow.Add(-31 * 24 * time.Hour), false},
		"a member who is already confirmed": {"subscribed", signupNow.Add(-time.Hour), false},
		"a suppressed pending member":       {"pending", signupNow.Add(-time.Hour), true},
	} {
		t.Run(name+" gets their preferences page", func(t *testing.T) {
			if link := firstHref(t, view(t, c.status, c.joined, c.suppressed)); link.Path != PreferencesPath {
				t.Fatalf("link %s", link)
			}
		})
	}
}

func TestThePreferencesPageDoesNotConfirmAnExpiredSignUp(t *testing.T) {
	token := preferencesLink(t, "p1")
	t.Run("inside the window it offers to confirm", func(t *testing.T) {
		w, _, _, _ := pageWorker(t)
		if body := askLink(t, w, http.MethodGet, PreferencesPath, token, "").Body.String(); !strings.Contains(body, "Confirm subscription") || !offersConfirm(body) {
			t.Fatal(body)
		}
	})
	t.Run("past it the sign-up has lapsed and nothing confirms", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		setPersonJoined(e, "p1", signupNow.Add(-confirmLinkLifetime-time.Hour))
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			rr := askLink(t, w, method, PreferencesPath, token, "subscribe")
			body := rr.Body.String()
			if rr.Code != http.StatusOK || offersConfirm(body) || !strings.Contains(body, "<h1>This sign-up has expired.</h1>") || !strings.Contains(body, "didn't confirm") {
				t.Fatal(method, rr.Code, body)
			}
		}
		wroteNothing(t, e, "an expired sign-up")
	})
}

// TestAnExpiredSignUpCanAskForANewConfirmationEmail: a pending member past the
// window to confirm is offered "Send me a new confirmation email". Pressing it
// starts a fresh pending membership, as "Subscribe again" does in an audience
// that asks people to confirm: the audience's joined automation mails the new
// confirmation, and the page says to check the inbox. Pressing it again, or
// anywhere it is not offered, writes nothing.
func TestAnExpiredSignUpCanAskForANewConfirmationEmail(t *testing.T) {
	token := preferencesLink(t, "p1")
	lapsed := signupNow.Add(-confirmLinkLifetime - time.Hour)
	expired := func(t *testing.T) (*Worker, *sendEngine) {
		w, e, _, _ := pageWorker(t)
		setPersonJoined(e, "p1", lapsed)
		return w, e
	}
	t.Run("the expired sign-up offers it and confirms nothing", func(t *testing.T) {
		w, _ := expired(t)
		body := askLink(t, w, http.MethodGet, PreferencesPath, token, "").Body.String()
		if !offersRenewal(body) || offersConfirm(body) || !strings.Contains(body, "<h1>This sign-up has expired.</h1>") {
			t.Fatal(body)
		}
	})
	t.Run("pressing it starts a new membership once", func(t *testing.T) {
		w, e := expired(t)
		for press := 1; press <= 2; press++ {
			rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "renew")
			if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Check your inbox to confirm.") {
				t.Fatal(press, rr.Code, rr.Body.String())
			}
		}
		restarts := e.statements("mutation restartRecipientMembership")
		if len(restarts) != 1 || str(restarts[0].args, "subscriptionStatus") != "pending" || !parseTime(str(restarts[0].args, "joinedAt")).After(lapsed) {
			t.Fatalf("pressing twice restarted the membership %d times, want once, pending, after it lapsed", len(restarts))
		}
		if str(e.row("recipient", "p1"), "subscriptionStatus") != "pending" || given(e, "mutation recordConsentGrant") != 0 || given(e, "mutation confirmRecipientSubscription") != 0 {
			t.Fatalf("a new confirmation email confirmed somebody: %v", writeNames(e))
		}
	})
	for name, arrange := range map[string]func(e *sendEngine){
		"inside the window":    func(e *sendEngine) { setPersonJoined(e, "p1", signupNow.Add(-time.Hour)) },
		"a suppressed address": func(e *sendEngine) { e.setShared(pageDigest("p1"), "hard_bounce") },
		"someone subscribed":   func(e *sendEngine) { setPersonStatus(e, "p1", "subscribed") },
		"someone who left":     func(e *sendEngine) { setPersonStatus(e, "p1", "unsubscribed") },
		"a provider's verdict": func(e *sendEngine) { setPersonStatus(e, "p1", "bounced") },
	} {
		t.Run("not for "+name, func(t *testing.T) {
			w, e := expired(t)
			arrange(e)
			if body := askLink(t, w, http.MethodGet, PreferencesPath, token, "").Body.String(); offersRenewal(body) {
				t.Fatal(body)
			}
			askLink(t, w, http.MethodPost, PreferencesPath, token, "renew")
			wroteNothing(t, e, "a renewal nobody was offered")
		})
	}
}

// TestEmailPagesCarryTheOrganizationsName -- each page is named for the
// account the link was sent for, in its title and its words, the name
// escaped; with no name to read, the titles are generic.
func TestEmailPagesCarryTheOrganizationsName(t *testing.T) {
	type page struct {
		name     string
		ask      func(t *testing.T, w *Worker) string
		generic  string
		title    string // with %s for the name
		heading  string // with %s for the name
		arranged func(e *sendEngine)
	}
	pages := []page{
		{name: "confirm", generic: "Confirm subscription", title: "Confirm your subscription to %s", heading: "<h1>Confirm your subscription to %s?</h1>",
			ask: func(t *testing.T, w *Worker) string {
				return askLink(t, w, http.MethodGet, ConfirmPath, confirmLink(t, "p1"), "").Body.String()
			}},
		{name: "confirmed", generic: "Confirm subscription", title: "Confirm your subscription to %s", heading: "<p>You'll get emails from %s.</p>",
			ask: func(t *testing.T, w *Worker) string {
				return askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), "").Body.String()
			}},
		{name: "preferences", generic: "Email preferences", title: "%s email preferences", heading: "<h1>Emails from %s</h1>",
			ask: func(t *testing.T, w *Worker) string {
				return askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "r1"), "").Body.String()
			}},
		{name: "unsubscribed", generic: "Unsubscribed", title: "Unsubscribe from %s", heading: "<p>You won't get emails from %s.</p>",
			ask: func(t *testing.T, w *Worker) string {
				return askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "unsubscribe").Body.String()
			}},
		{name: "unsubscribe", generic: "Unsubscribe", title: "Unsubscribe from %s", heading: "receive emails from %s.</p>",
			ask: func(t *testing.T, w *Worker) string {
				return askPage(t, w, http.MethodGet, UnsubscribePath, unsubscribeToken(t, "r1", "self", linkSecretA), nil, selfSite, nil).Body.String()
			}},
		{name: "expired", generic: "Link expired", title: "Link expired", heading: "<p>Your subscription wasn't confirmed, so you won't get emails from %s.</p>",
			ask: func(t *testing.T, w *Worker) string {
				p := pagePayload("p1")
				p.ExpiresAt = signupNow.Add(-time.Hour).Unix()
				return askLink(t, w, http.MethodGet, ConfirmPath, linkToken(t, LinkConfirm, p, linkSecretA), "").Body.String()
			}},
	}
	for _, name := range []string{"Shop", "<b>Shop</b>"} {
		for _, pg := range pages {
			w, e, _, _ := pageWorker(t)
			e.change("account", "self", func(row map[string]any) { row["name"] = name })
			body := pg.ask(t, w)
			escaped := html.EscapeString(name)
			if title := strings.ReplaceAll(pg.title, "%s", escaped); !strings.Contains(body, "<title>"+title+"</title>") {
				t.Errorf("%s named %q: no title %q in %s", pg.name, name, title, body)
			}
			if heading := strings.ReplaceAll(pg.heading, "%s", escaped); !strings.Contains(body, heading) {
				t.Errorf("%s named %q: no %q in %s", pg.name, name, heading, body)
			}
			if strings.Contains(body, "<b>") {
				t.Errorf("%s named %q: the name is not escaped: %s", pg.name, name, body)
			}
		}
	}
	for _, pg := range pages {
		w, e, _, _ := pageWorker(t)
		e.removeRow("account", "self")
		if body := pg.ask(t, w); !strings.Contains(body, "<title>"+pg.generic+"</title>") || strings.Contains(body, "Shop") {
			t.Errorf("%s with no name: %s, want the title %q", pg.name, body, pg.generic)
		}
	}
}

func TestTheUnsubscribedPageOffersAWayBack(t *testing.T) {
	wayBack := func(t *testing.T, body, recipientID string) {
		t.Helper()
		if !strings.Contains(body, "Changed your mind? <a ") || !strings.Contains(body, "Manage your email preferences.</a>") {
			t.Fatal(body)
		}
		link, err := url.Parse(wayBackIn(body))
		if err != nil {
			t.Fatal(err)
		}
		p, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, link.Query().Get("token"), signupNow)
		if link.Host != selfSite.Host || link.Path != PreferencesPath || err != nil || p != pagePayload(recipientID) {
			t.Fatalf("link %s %+v %v", link, p, err)
		}
	}
	t.Run("after the unsubscribe page", func(t *testing.T) {
		w, _, _, _ := pageWorker(t)
		rr := oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<h1>Unsubscribed</h1>") {
			t.Fatal(rr.Code, rr.Body.String())
		}
		wayBack(t, rr.Body.String(), "r1")
	})
	t.Run("a link naming no account is the invalid page, with no way back", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		rr := oneClick(t, w, unsubscribeToken(t, "r1", "", linkSecretA), selfSite)
		body := rr.Body.String()
		if rr.Code != http.StatusBadRequest || strings.Contains(body, "Changed your mind") || body != pageDocument("Unsubscribe", unsubscribeInvalidCopy) {
			t.Fatal(rr.Code, body)
		}
		wroteNothing(t, e, "a link naming no account")
	})
	t.Run("after the preferences page", func(t *testing.T) {
		w, _, _, _ := pageWorker(t)
		rr := askLink(t, w, http.MethodPost, PreferencesPath, preferencesLink(t, "r1"), "unsubscribe")
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "You're unsubscribed.") {
			t.Fatal(rr.Code, rr.Body.String())
		}
		wayBack(t, rr.Body.String(), "r1")
	})
	t.Run("confirming after unsubscribing says so and offers the same way back", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			w, e, _, _ := pageWorker(t)
			setPersonStatus(e, "p1", "unsubscribed")
			rr := askLink(t, w, method, ConfirmPath, confirmLink(t, "p1"), "")
			body := rr.Body.String()
			if rr.Code != http.StatusOK || !strings.Contains(body, "<h1>You've unsubscribed.</h1>") || !strings.Contains(body, "doesn't subscribe you again") || hasForm(body) {
				t.Fatal(method, rr.Code, body)
			}
			wayBack(t, body, "p1")
			wroteNothing(t, e, "confirming after unsubscribing")
		}
	})
	t.Run("every state that cannot send has a heading", func(t *testing.T) {
		for _, status := range []string{"bounced", "complained"} {
			w, e, _, _ := pageWorker(t)
			setPersonStatus(e, "p1", status)
			for path, token := range map[string]string{ConfirmPath: confirmLink(t, "p1"), PreferencesPath: preferencesLink(t, "p1")} {
				if body := askLink(t, w, http.MethodGet, path, token, "").Body.String(); !strings.Contains(body, "<h1>We can't email this address.</h1>") {
					t.Fatal(status, path, body)
				}
			}
		}
	})
}

// TestExpiredInvalidAndUnavailablePagesSayToReply -- a page that cannot help
// ends by saying the person can reply to the email the link came from, and a
// link that does not verify names no account.
func TestExpiredInvalidAndUnavailablePagesSayToReply(t *testing.T) {
	const end = `<p>You can reply to the email this link came from.</p></main></body></html>`
	expired := pagePayload("p1")
	expired.ExpiresAt = signupNow.Add(-time.Hour).Unix()
	missing := pagePayload("r1")
	missing.TemplateID, missing.TemplateRevision = "t1", templateStored.Add(-time.Hour).Format(time.RFC3339Nano)
	between := pagePayload("r1")
	between.TemplateID, between.TemplateRevision = "t1", templateStored.Add(time.Minute).Format(time.RFC3339Nano)
	cases := []struct {
		name    string
		status  int
		arrange func(e *sendEngine)
		ask     func(t *testing.T, w *Worker) *httptest.ResponseRecorder
	}{
		{"an expired confirm link", http.StatusGone, nil, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodPost, ConfirmPath, linkToken(t, LinkConfirm, expired, linkSecretA), "")
		}},
		{"a forged confirm link", http.StatusBadRequest, nil, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodPost, ConfirmPath, "forged", "")
		}},
		{"a forged view link", http.StatusBadRequest, nil, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, ViewPath, "forged", "")
		}},
		{"a verified link whose person is gone", http.StatusBadRequest, func(e *sendEngine) { e.removeRow("recipient", "p1") }, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "p1"), "")
		}},
		{"a view of a revision that never was", http.StatusNotFound, nil, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, ViewPath, linkToken(t, LinkView, missing, linkSecretA), "")
		}},
		{"a view of a revision the template never had", http.StatusNotFound, nil, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, ViewPath, linkToken(t, LinkView, between, linkSecretA), "")
		}},
		{"a view whose person is gone", http.StatusNotFound, func(e *sendEngine) { e.removeRow("recipient", "r1") }, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), "")
		}},
		{"an address that cannot be mailed", http.StatusOK, func(e *sendEngine) { setPersonStatus(e, "p1", "bounced") }, func(t *testing.T, w *Worker) *httptest.ResponseRecorder {
			return askLink(t, w, http.MethodGet, ConfirmPath, confirmLink(t, "p1"), "")
		}},
	}
	for _, c := range cases {
		w, e, _, _ := pageWorker(t)
		if c.arrange != nil {
			c.arrange(e)
		}
		rr := c.ask(t, w)
		if !strings.HasSuffix(rr.Body.String(), end) {
			t.Errorf("%s: the page does not end by saying to reply:\n%s", c.name, rr.Body)
		}
		if rr.Code != c.status {
			t.Errorf("%s: status %d, want %d", c.name, rr.Code, c.status)
		}
	}
	w, e, g, _ := pageWorker(t)
	if body := askLink(t, w, http.MethodGet, PreferencesPath, "forged", "").Body.String(); body != pageDocument("Link not valid", linkInvalidCopy) {
		t.Errorf("a forged link: %s, want the invalid page, naming nobody", body)
	}
	ranNothing(t, e, g, "a forged link")
}

func TestThePreferencesUnsubscribeSaysItCoversEveryEmail(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	if body := askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "r1"), "").Body.String(); !strings.Contains(body, "Unsubscribe from all Shop emails") {
		t.Fatal(body)
	}
	e.removeRow("account", "self")
	body := askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "r1"), "").Body.String()
	if !strings.Contains(body, "Unsubscribe from all emails") || strings.Contains(body, "Unsubscribe from all  ") {
		t.Fatal(body)
	}
}

func TestAPendingMemberWithNoJoinDateIsOutsideTheWindow(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	setPersonJoined(e, "p1", time.Time{})
	token := preferencesLink(t, "p1")
	rr := askLink(t, w, http.MethodGet, PreferencesPath, token, "")
	if offersConfirm(rr.Body.String()) || !strings.Contains(rr.Body.String(), "This sign-up has expired.") {
		t.Fatal(rr.Body.String())
	}
	if rr = askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm"); offersConfirm(rr.Body.String()) {
		t.Fatal(rr.Body.String())
	}
	wroteNothing(t, e, "a member with no join date")
}

// Only the confirm button confirms: "subscribe" from a pending member, "confirm"
// from anyone who is not pending or is past the window, change nothing.
func TestOnlyAnExplicitConfirmConfirmsFromThePreferencesPage(t *testing.T) {
	token := preferencesLink(t, "p1")
	t.Run("subscribe from a pending member", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "subscribe")
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Check your inbox to confirm.") || str(e.row("recipient", "p1"), "subscriptionStatus") != "pending" {
			t.Fatal(rr.Code, rr.Body.String())
		}
		wroteNothing(t, e, "subscribe from a pending member")
	})
	t.Run("the confirm button posts confirm", func(t *testing.T) {
		w, _, _, _ := pageWorker(t)
		if body := askLink(t, w, http.MethodGet, PreferencesPath, token, "").Body.String(); !offersConfirm(body) {
			t.Fatal(body)
		}
		if body := askLink(t, w, http.MethodGet, ConfirmPath, confirmLink(t, "p1"), "").Body.String(); !offersConfirm(body) {
			t.Fatal(body)
		}
	})
	t.Run("confirm inside the window confirms", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm")
		if rr.Code != http.StatusOK || str(e.row("recipient", "p1"), "subscriptionStatus") != "subscribed" || given(e, "mutation recordConsentGrant") != 1 {
			t.Fatal(rr.Code, rr.Body.String(), writeNames(e))
		}
		if source := str(e.statements("mutation recordConsentGrant")[0].args, "source"); source != ConsentSourcePreferences {
			t.Errorf("the grant's source is %q, want %q", source, ConsentSourcePreferences)
		}
	})
	for _, status := range []string{"unsubscribed", "bounced", "complained"} {
		t.Run("confirm from a member who is "+status+" changes nothing", func(t *testing.T) {
			w, e, _, _ := pageWorker(t)
			setPersonStatus(e, "p1", status)
			if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm"); rr.Code != http.StatusOK {
				t.Fatal(rr.Code)
			}
			wroteNothing(t, e, status)
		})
	}
	t.Run("confirm past the window changes nothing", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		setPersonJoined(e, "p1", signupNow.Add(-confirmLinkLifetime-time.Hour))
		if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm"); rr.Code != http.StatusOK {
			t.Fatal(rr.Code)
		}
		wroteNothing(t, e, "confirm past the window")
	})
	t.Run("a suppressed pending member cannot confirm", func(t *testing.T) {
		w, e, _, _ := pageWorker(t)
		e.setShared(pageDigest("p1"), "hard_bounce")
		if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm"); rr.Code != http.StatusOK {
			t.Fatal(rr.Code)
		}
		wroteNothing(t, e, "a suppressed pending member")
	})
}

func TestEachMembershipRecordsItsOwnConsentWhenItConfirms(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	token := preferencesLink(t, "p1")
	confirm := func() {
		t.Helper()
		if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "confirm"); rr.Code != http.StatusOK {
			t.Fatal(rr.Code, rr.Body.String())
		}
	}
	confirm()
	confirm() // a retry of the same membership's confirmation records nothing more
	if got := given(e, "mutation recordConsentGrant"); got != 1 {
		t.Fatalf("grants after a retry = %d", got)
	}
	setPersonStatus(e, "p1", "pending")
	setPersonJoined(e, "p1", signupNow.Add(-time.Minute))
	confirm()
	if got := given(e, "mutation recordConsentGrant"); got != 2 {
		t.Fatalf("a second membership's confirmation recorded %d consent events in all, want 2", got)
	}
}

func TestComingBackFailsClosedWhenTheAudienceCannotBeRead(t *testing.T) {
	setup := func(t *testing.T) (*Worker, *sendEngine) {
		w, e, _, _ := pageWorker(t)
		setPersonStatus(e, "r1", "unsubscribed")
		e.setOrganizationOptOut("self", "person@example.test", "unsubscribed")
		return w, e
	}
	token := preferencesLink(t, "r1")
	t.Run("a read error shows the retry page and writes nothing", func(t *testing.T) {
		w, e := setup(t)
		e.failOnce("query audienceById", errors.New("storage unavailable"))
		if rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "subscribe"); rr.Code != http.StatusServiceUnavailable {
			t.Fatal(rr.Code)
		}
		wroteNothing(t, e, "an unread audience")
	})
	t.Run("an audience that is not found is treated as confirmation-required", func(t *testing.T) {
		// The page reads no audience; the row is put back once it has read,
		// for the write's own check (C2's guard), which reads it as the same
		// owner. What is tested is the page's choice.
		w, e := setup(t)
		audience := e.row("audience", "a1")
		e.removeRow("audience", "a1")
		e.after("query audienceById", func(context.Context, string) { e.setRow("audience", audience) })
		rr := askLink(t, w, http.MethodPost, PreferencesPath, token, "subscribe")
		if rr.Code != http.StatusOK || str(e.row("recipient", "r1"), "subscriptionStatus") != "pending" || !strings.Contains(rr.Body.String(), "Check your inbox to confirm.") {
			t.Fatal(rr.Code, rr.Body.String(), e.row("recipient", "r1"))
		}
	})
}

// TestAPageWhoseOrganizationCannotBeReadAsksToRetry -- a page names the
// organization its link was made for, and a read of the name that fails
// decides nothing about the person: the page asks to be tried again, and
// writes nothing. An expired link's page goes without the name instead.
func TestAPageWhoseOrganizationCannotBeReadAsksToRetry(t *testing.T) {
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, ConfirmPath},
		{http.MethodPost, ConfirmPath},
		{http.MethodGet, PreferencesPath},
		{http.MethodGet, ViewPath},
	} {
		w, e, _, _ := pageWorker(t)
		e.failOnce("query clientAccountById", errors.New("storage unavailable"))
		token := map[string]string{ConfirmPath: confirmLink(t, "p1"), PreferencesPath: preferencesLink(t, "p1"), ViewPath: viewLink(t, "p1")}[c.path]
		rr := askLink(t, w, c.method, c.path, token, "")
		if rr.Code != http.StatusServiceUnavailable || rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
			t.Errorf("%s %s with the name unread: %d\n%s\nwant 503 and the retry page", c.method, c.path, rr.Code, rr.Body)
		}
		wroteNothing(t, e, c.method+" "+c.path)
	}

	w, e, _, _ := pageWorker(t)
	e.failOnce("query clientAccountById", errors.New("storage unavailable"))
	p := pagePayload("p1")
	p.ExpiresAt = signupNow.Add(-time.Hour).Unix()
	rr := askLink(t, w, http.MethodGet, ConfirmPath, linkToken(t, LinkConfirm, p, linkSecretA), "")
	want := pageDocument("Link expired", `<h1>This link has expired.</h1><p>Your subscription wasn't confirmed, so you won't get these emails.</p>`+
		`<p>You can reply to the email this link came from.</p>`)
	if rr.Code != http.StatusGone || rr.Body.String() != want {
		t.Errorf("an expired link with the name unread: %d\n%s\nwant 410 and the expired page naming nobody", rr.Code, rr.Body)
	}
}
