package campaigns

// pages_test.go -- what every page an email links to shares. A token answers
// on every site of the account it names and on no other; a link that names no
// account or no mailbox is not valid; a node that reads no link key asks to be
// tried again, and never calls a link bad; a page spends a budget only once it
// has checked its token, a verified token from its link's budget and anything
// else from its address's; and no page logs a token, a person's id or a
// mailbox's digest.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

// noAccountSite is a site that names no account.
var noAccountSite = pageSite{ID: "v1:deployables:site:s9", Host: "loose.example.test"}

// postRaw POSTs body, as contentType, to the unsubscribe page for site, with
// no token in the address.
func postRaw(t *testing.T, w *Worker, limit *fakeLimit, site pageSite, body, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "https://"+site.Host+UnsubscribePath, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	rr := httptest.NewRecorder()
	limit.rw = rr
	w.servePage(rr, r, site, limit)
	return rr
}

// noLinkKey makes w read no link key: the secret is not found.
func noLinkKey(w *Worker) {
	w.secret = func(context.Context, string) (string, error) { return "", memql.ErrVariableNotFound }
}

// TestAnotherAccountsTokenIs404 -- a token answers only on a site of the
// account it names. On another account's site, and on a site with no account,
// it is the plain 404 of a path no site serves, whatever the method, and
// nothing is read, held or written for it.
func TestAnotherAccountsTokenIs404(t *testing.T) {
	cases := []struct {
		name  string
		token string
		site  pageSite
	}{
		{"client-b's token on self's site", unsubscribeToken(t, "r1", "client-b", linkSecretA), selfSite},
		{"self's token on client-b's site", unsubscribeToken(t, "r1", "self", linkSecretA), clientBSite},
		{"self's token on a site with no account", unsubscribeToken(t, "r1", "self", linkSecretA), noAccountSite},
	}
	for _, c := range cases {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			w, e, g, _ := pageWorker(t)
			var form url.Values
			if method == http.MethodPost {
				form = oneClickForm()
			}
			rr := askPage(t, w, method, UnsubscribePath, c.token, form, c.site, nil)
			if rr.Code != http.StatusNotFound || rr.Body.String() != "404 page not found\n" || rr.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s, %s: %d, Cache-Control %q, %q; want the plain no-store 404", c.name, method, rr.Code, rr.Header().Get("Cache-Control"), rr.Body)
			}
			if len(e.statements("")) != 0 || len(g.events()) != 0 {
				t.Errorf("%s, %s: ran %d statements and took keys %v", c.name, method, len(e.statements("")), g.events())
			}
		}
	}
}

// TestATokenOpensOnEveryHostOfItsAccount -- a link carries its account, not
// the host it was sent on, so it opens on every site of that account, and a
// changed link host strands no link already sent. The way back is on the host
// the request came to.
func TestATokenOpensOnEveryHostOfItsAccount(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	if rr := askPage(t, w, http.MethodGet, UnsubscribePath, token, nil, moreSite, nil); rr.Code != http.StatusOK {
		t.Fatalf("GET on more.example.test: %d %s", rr.Code, rr.Body)
	}
	rr := oneClick(t, w, token, moreSite)
	if rr.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Fatalf("POST on more.example.test: %d with %d writes, want 200 and 3", rr.Code, len(e.writes()))
	}
	back := tokenFromLinkURL(t, wayBackIn(rr.Body.String()), "https://more.example.test"+PreferencesPath)
	if _, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, back, signupNow); err != nil {
		t.Errorf("the way back on more.example.test does not open: %v", err)
	}
}

// TestALinkWithoutAccountOrDigestIsNotValid -- the opt-out is the account's
// of one mailbox, so a link that names no account, or neither an account nor
// a mailbox, cannot say whose it is: the invalid page, with nothing read,
// held or written. The parser refuses every other incomplete payload.
func TestALinkWithoutAccountOrDigestIsNotValid(t *testing.T) {
	tokens := map[string]string{
		"a digest and no account": unsubscribeToken(t, "r1", "", linkSecretA),
		"no account and no digest": mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{
			OwnerUserID: stepOwner, RecipientID: "r1",
		}),
	}
	for name, token := range tokens {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			w, e, g, _ := pageWorker(t)
			rr := askPage(t, w, method, UnsubscribePath, token, nil, selfSite, nil)
			if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Unsubscribe", unsubscribeInvalidCopy) {
				t.Errorf("%s, %s: %d\n%s\nwant 400 and the invalid page", name, method, rr.Code, rr.Body)
			}
			if len(e.statements("")) != 0 || len(g.events()) != 0 {
				t.Errorf("%s, %s: ran %d statements and took keys %v", name, method, len(e.statements("")), g.events())
			}
		}
	}
}

// TestAPageWithoutTheLinkKeyAsksToRetry -- a node that reads no link key
// cannot tell a good link from a bad one, so it never calls the link bad: it
// asks to be tried again, and logs why once.
func TestAPageWithoutTheLinkKeyAsksToRetry(t *testing.T) {
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	for name, unread := range map[string]func(*Worker){
		"not found": noLinkKey,
		"unreadable": func(w *Worker) {
			w.secret = func(context.Context, string) (string, error) { return "", errors.New("the vault did not answer") }
		},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			w, e, g, logs := pageWorker(t)
			unread(w)
			var rr *httptest.ResponseRecorder
			if method == http.MethodPost {
				rr = oneClick(t, w, token, selfSite)
			} else {
				rr = askPage(t, w, method, UnsubscribePath, token, nil, selfSite, nil)
			}
			if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
				rr.Body.String() != pageDocument("Unsubscribe", unsubscribeRetryCopy) {
				t.Errorf("%s, %s: %d, Retry-After %q\n%s\nwant 503, 30 and the retry page", name, method, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
			}
			records := logRecords(t, logs)
			if len(records) != 1 || records[0]["level"] != "ERROR" || records[0]["msg"] != "campaigns: could not complete an email page request" ||
				records[0]["page"] != "unsubscribe" || records[0]["error"] == nil {
				t.Errorf("%s, %s: logged %v, want one error record for the unsubscribe page", name, method, records)
			}
			if len(e.statements("")) != 0 || len(g.events()) != 0 {
				t.Errorf("%s, %s: ran %d statements and took keys %v", name, method, len(e.statements("")), g.events())
			}
		}
	}
}

// TestTheLimitComesAfterTheToken -- a page checks its token before it spends
// anything. A link that verifies for the site's account spends its own
// budget, once, by a key of its path and payload, and never its address's:
// providers send many people's one-click POSTs from a few addresses, and an
// unsubscribe must never be refused for that, nor for the body it came with.
// A request with no token, a form that does not parse or a token that does
// not verify spends its address's budget. Another account's token, a node
// with no key and a method no page takes spend neither. A budget that refuses
// leaves its 429 alone: nothing read but the key ring, nothing held, written
// or logged.
func TestTheLimitComesAfterTheToken(t *testing.T) {
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	payload, err := ParseUnsubscribeToken([]string{linkSecretA}, token)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	key := pageTokenKey(UnsubscribePath, payload)
	if key != sha256Hex(UnsubscribePath+"\x00"+string(sealed)) || strings.Contains(key, token) {
		t.Fatalf("the link's budget key is %q, want the SHA-256 of the path and the payload", key)
	}

	// Verified: one of the link's own, whatever the method or the body.
	verified := []struct {
		name, method, token string
		form                url.Values
		header              map[string]string
	}{
		{name: "GET", method: http.MethodGet, token: token},
		{name: "HEAD", method: http.MethodHead, token: token},
		{name: "one-click", method: http.MethodPost, token: token, form: oneClickForm()},
		{name: "the token with a space before it", method: http.MethodGet, token: " " + token},
		{name: "the button's form", method: http.MethodPost, form: url.Values{"token": {token}}},
		{name: "a multipart body", method: http.MethodPost, token: token, form: oneClickForm(), header: map[string]string{"Content-Type": "multipart/form-data; boundary=x"}},
		{name: "a content type whose parameters do not parse", method: http.MethodPost, token: token, form: oneClickForm(), header: map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset"}},
		{name: "no content type", method: http.MethodPost, token: token, form: oneClickForm(), header: map[string]string{"Content-Type": ""}},
		{name: "a body over 16 KiB", method: http.MethodPost, token: token, form: url.Values{"List-Unsubscribe": {"One-Click"}, "padding": {strings.Repeat("a", 17<<10)}}},
	}
	for _, c := range verified {
		w, e, _, _ := pageWorker(t)
		limit := &fakeLimit{}
		rr := sendPageRequest(t, w, limit, c.method, UnsubscribePath, c.token, c.form, selfSite, c.header)
		if rr.Code != http.StatusOK || limit.unverified != 0 || !slices.Equal(limit.verified, []string{key}) {
			t.Errorf("%s: %d, %d unverified, verified %v; want 200 and one of the link's budget", c.name, rr.Code, limit.unverified, limit.verified)
		}
		if writes := len(e.writes()); (c.method == http.MethodPost) != (writes == 3) {
			t.Errorf("%s: %d writes", c.name, writes)
		}
	}

	// Unverified: one of the address's, and the invalid page.
	unverified := map[string]func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder{
		"no token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodGet, UnsubscribePath, "", nil, selfSite)
		},
		"a one-click with no token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, "", oneClickForm(), selfSite)
		},
		"a form that does not parse": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return postRaw(t, w, limit, selfSite, "token=%zz", "application/x-www-form-urlencoded")
		},
		"a form over 16 KiB": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, "", url.Values{"token": {token}, "padding": {strings.Repeat("a", 17<<10)}}, selfSite)
		},
		"a tampered token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, tamperedTokens(t, token)["another owner under its tag"], oneClickForm(), selfSite)
		},
		"a token under a key the node never held": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, unsubscribeToken(t, "r1", "self", linkSecretC), oneClickForm(), selfSite)
		},
		"a token with no account": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodGet, UnsubscribePath, unsubscribeToken(t, "r1", "", linkSecretA), nil, selfSite)
		},
		"another page's token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodGet, UnsubscribePath, linkToken(t, LinkPreferences, LinkPayload{RecipientID: "r1", AccountID: "self"}, linkSecretA), nil, selfSite)
		},
	}
	for name, ask := range unverified {
		w, e, _, _ := pageWorker(t)
		limit := &fakeLimit{}
		rr := ask(w, limit)
		if rr.Code != http.StatusBadRequest || limit.unverified != 1 || len(limit.verified) != 0 {
			t.Errorf("%s: %d, %d unverified, verified %v; want 400 and one of the address's budget", name, rr.Code, limit.unverified, limit.verified)
		}
		if len(e.statements("")) != 0 {
			t.Errorf("%s: ran %d statements", name, len(e.statements("")))
		}
	}

	// Neither.
	neither := map[string]func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder{
		"another account's token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, unsubscribeToken(t, "r1", "client-b", linkSecretA), oneClickForm(), selfSite)
		},
		"a node with no key": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			noLinkKey(w)
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, token, oneClickForm(), selfSite)
		},
		"a node with no key and no token": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			noLinkKey(w)
			return askPageWith(t, w, limit, http.MethodGet, UnsubscribePath, "", nil, selfSite)
		},
		"a DELETE": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodDelete, UnsubscribePath, token, nil, selfSite)
		},
	}
	for name, ask := range neither {
		w, _, _, _ := pageWorker(t)
		limit := &fakeLimit{}
		if rr := ask(w, limit); limit.spent() {
			t.Errorf("%s: %d, and spent %d unverified and %v verified; want neither", name, rr.Code, limit.unverified, limit.verified)
		}
	}

	// Refused: the 429 alone.
	refused := map[string]func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder{
		"GET": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodGet, UnsubscribePath, token, nil, selfSite)
		},
		"one-click": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return askPageWith(t, w, limit, http.MethodPost, UnsubscribePath, token, oneClickForm(), selfSite)
		},
	}
	maps.Copy(refused, unverified)
	for name, ask := range refused {
		w, e, g, logs := pageWorker(t)
		limit := &fakeLimit{refuse: true}
		rr := ask(w, limit)
		if rr.Code != http.StatusTooManyRequests || rr.Body.String() != "rate limited\n" {
			t.Errorf("%s refused: %d %q, want the 429 alone", name, rr.Code, rr.Body)
		}
		if len(e.statements("")) != 0 || len(g.events()) != 0 || logs.Len() != 0 {
			t.Errorf("%s refused: ran %d statements, took keys %v, logged %q", name, len(e.statements("")), g.events(), logs)
		}
	}
}

// TestNoPageLogsItsToken -- a link is a capability, and an address and a
// mailbox's digest are what the links keep out of reach. Across every kind of
// request above, run on one page world, the log holds no token, whole or
// escaped or its sealed part, no person's id and no digest; and the warning
// about a key the node does not hold names the page and the key's id alone.
func TestNoPageLogsItsToken(t *testing.T) {
	w, e, _, logs := pageWorker(t)
	good := unsubscribeToken(t, "r1", "self", linkSecretA)

	// The failures that log: a suppression that fails, a withdraw that
	// fails, a node with no key.
	e.failOnce("mutation recordOrganizationSuppression", errors.New("storage unavailable"))
	oneClick(t, w, good, selfSite)
	e.failOnce("mutation recordConsentWithdraw", errors.New("storage unavailable"))
	oneClick(t, w, good, selfSite)
	secret := w.secret
	noLinkKey(w)
	askPage(t, w, http.MethodGet, UnsubscribePath, good, nil, selfSite, nil)
	oneClick(t, w, good, selfSite)
	w.secret = secret

	tokens := []string{
		good, " " + good,
		unsubscribeToken(t, "r1", "client-b", linkSecretA),
		unsubscribeToken(t, "r1", "", linkSecretA),
		mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{OwnerUserID: stepOwner, RecipientID: "r1"}),
		unsubscribeToken(t, "r1", "self", linkSecretC),
		linkToken(t, LinkPreferences, LinkPayload{RecipientID: "r1", AccountID: "self"}, linkSecretA),
	}
	for _, tampered := range tamperedTokens(t, good) {
		tokens = append(tokens, tampered)
	}
	for _, token := range tokens {
		for _, site := range []pageSite{selfSite, moreSite, clientBSite, noAccountSite} {
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodDelete} {
				askPage(t, w, method, UnsubscribePath, token, nil, site, nil)
			}
			oneClick(t, w, token, site)
			askPage(t, w, http.MethodPost, UnsubscribePath, "", url.Values{"token": {token}}, site, nil)
			askPageWith(t, w, &fakeLimit{refuse: true}, http.MethodPost, UnsubscribePath, token, oneClickForm(), site)
		}
	}
	postRaw(t, w, &fakeLimit{}, selfSite, "token=%zz", "application/x-www-form-urlencoded")

	text := logs.String()
	if text == "" {
		t.Fatal("precondition: nothing was logged")
	}
	for _, token := range tokens {
		forms := []string{token, url.QueryEscape(token)}
		if parts := strings.Split(strings.TrimSpace(token), "."); len(parts) == 3 && len(parts[2]) > 8 {
			forms = append(forms, parts[2])
		}
		for _, form := range forms {
			if form != "" && strings.Contains(text, form) {
				t.Errorf("the log holds a token, %q", form)
			}
		}
	}
	for _, said := range []string{pageDigest("r1"), "r1", "person@example.test"} {
		if strings.Contains(text, said) {
			t.Errorf("the log holds %q", said)
		}
	}
	warned := 0
	for _, record := range recordsAt(t, logs, "WARN") {
		if record["msg"] != "campaigns: refused an email link signed by a key this node does not hold; os-deploy email-link-key --rotate keeps the previous key" {
			continue
		}
		warned++
		if keys := slices.Sorted(maps.Keys(record)); !slices.Equal(keys, []string{"keyId", "level", "msg", "page", "time"}) {
			t.Errorf("an unknown key's warning carries %v, want the page and the key's id alone", keys)
		}
	}
	if warned == 0 {
		t.Error("precondition: no unknown key was warned of")
	}
}

// TestAPageLogsAnErrorsClassNotItsText -- the Engine names the rows a
// statement met in its errors: a person's id, a withdraw's id, the id of an
// organization's opt-out of a mailbox, which is a hash anyone holding the
// address can make. The store keeps that text when it wraps them. A page's
// log line says what kind of failure it met, and nothing the failure names.
func TestAPageLogsAnErrorsClassNotItsText(t *testing.T) {
	digest := pageDigest("r1")
	suppressionID := organizationSuppressionID("self", digest)
	eventID := withdrawID("r1", pageJoined)
	failures := []struct {
		name, statement, level string
		err                    error
	}{
		{"the person's update", "mutation setRecipientSubscription", "ERROR",
			fmt.Errorf("update(): no existing row for concept %q id %q (use insert() to create)", "recipient", "r1")},
		{"the opt-out's write", "mutation recordOrganizationSuppression", "ERROR",
			fmt.Errorf("read latest row for concept %q id %q: %w", "suppression", suppressionID, errors.New("storage unavailable"))},
		{"the withdraw's write", "mutation recordConsentWithdraw", "WARN",
			fmt.Errorf("read latest row for concept %q id %q: %w", "consentEvent", eventID, errors.New("storage unavailable"))},
	}
	for _, f := range failures {
		w, e, _, logs := pageWorker(t)
		e.failOnce(f.statement, f.err)
		oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
		text := logs.String()
		for _, named := range []string{"r1", suppressionID, eventID, digest, "person@example.test"} {
			if strings.Contains(text, named) {
				t.Errorf("%s failing: the log holds %q", f.name, named)
			}
		}
		if records := recordsAt(t, logs, f.level); len(records) != 1 || records[0]["error"] != "failed" {
			t.Errorf("%s failing: %s records %v, want one whose error is the class failed", f.name, f.level, records)
		}
	}

	w, _, _, logs := pageWorker(t)
	noLinkKey(w)
	oneClick(t, w, unsubscribeToken(t, "r1", "self", linkSecretA), selfSite)
	if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["error"] != "no_link_key" {
		t.Errorf("with no link key: ERROR records %v, want one whose error is the class no_link_key", records)
	}
}

// TestAWayBackThatCannotBeMadeIsLeftOut -- the link back to the member's
// preferences is a courtesy. When it cannot be made, the page says it is done
// without it, and warns of it by the class of what failed, whatever the
// failure's text names: no token, no person and no mailbox.
func TestAWayBackThatCannotBeMadeIsLeftOut(t *testing.T) {
	w, e, _, logs := pageWorker(t)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	digest := pageDigest("r1")
	secret := w.secret
	var unreadable atomic.Bool
	w.secret = func(ctx context.Context, name string) (string, error) {
		if unreadable.Load() {
			return "", fmt.Errorf("the vault could not read %s for r1 at %s, person@example.test, %s", name, digest, token)
		}
		return secret(ctx, name)
	}
	e.after("mutation setRecipientSubscription", func(context.Context, string) { unreadable.Store(true) })

	rr := oneClick(t, w, token, selfSite)
	if rr.Code != http.StatusOK || rr.Body.String() != pageDocument("Unsubscribe from Shop", unsubscribeDoneCopy) {
		t.Fatalf("status = %d\n%s\nwant 200 and the done page alone", rr.Code, rr.Body)
	}
	if strings.Contains(rr.Body.String(), "Changed your mind?") {
		t.Error("the page offers a way back it could not make")
	}
	if len(e.writes()) != 3 {
		t.Errorf("%d writes, want the opt-out, the withdraw and the person's", len(e.writes()))
	}
	warns := recordsAt(t, logs, "WARN")
	if len(warns) != 1 || warns[0]["msg"] != "campaigns: an email page could not build the link to the member's preferences" || warns[0]["error"] != "failed" {
		t.Errorf("WARN records %v, want one for the way back whose error is the class failed", warns)
	}
	text := logs.String()
	for _, named := range []string{token, url.QueryEscape(token), "r1", digest, "person@example.test"} {
		if strings.Contains(text, named) {
			t.Errorf("the log holds %q", named)
		}
	}
}

// TestTheMailboxsLockIsOneForItsAddressAndItsDigest -- a page holds a
// mailbox's digest, never its address, and takes the lock a sign-up takes
// from the address (mailboxLock), in any spelling of the address and of the
// account.
func TestTheMailboxsLockIsOneForItsAddressAndItsDigest(t *testing.T) {
	for _, account := range []string{"self", "v1:accounts:account:self"} {
		for _, address := range []string{"person@example.test", " Person@Example.TEST "} {
			if got, want := mailboxDigestLock(account, EmailDigest(address)), mailboxLock(account, address); got != want {
				t.Errorf("%s, %q: the digest's lock is %q, the address's %q", account, address, got, want)
			}
		}
	}
}
