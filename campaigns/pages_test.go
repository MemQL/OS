package campaigns

// pages_test.go -- what every page an email links to shares. A token answers
// on every site of the account it names and on no other; a link that names no
// account or no mailbox is not valid; a node that reads no link key asks to be
// tried again, and never calls a link bad; a page spends a budget only once it
// has checked its token, a verified token from its link's budget and anything
// else from its address's; no page logs a token, a person's id or a
// mailbox's digest; and the sites node serves the pages through the shopper
// surface, under the budgets it keeps.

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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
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

// pageLinkToken is r1's token for the link page at path, in account (none
// when account is ""), sealed under key: a confirm link expires when a window
// that opened at pageJoined closes, and a view link names t1 as it stood at
// templateStored.
func pageLinkToken(t *testing.T, path, account, key string) string {
	t.Helper()
	p := pagePayload("r1")
	p.AccountID = account
	switch path {
	case ConfirmPath:
		p.ExpiresAt = pageJoined.Add(confirmLinkLifetime).Unix()
		return linkToken(t, LinkConfirm, p, key)
	case PreferencesPath:
		return linkToken(t, LinkPreferences, p, key)
	case ViewPath:
		p.TemplateID, p.TemplateRevision = "t1", templateStored.Format(time.RFC3339Nano)
		return linkToken(t, LinkView, p, key)
	}
	t.Fatalf("no link page at %s", path)
	return ""
}

// linkPaths are the paths of the pages a link token opens.
var linkPaths = []string{ConfirmPath, PreferencesPath, ViewPath}

// TestAnotherAccountsTokenIs404 -- a token answers only on a site of the
// account it names. On another account's site, and on a site with no account,
// it is the plain 404 of a path no site serves, whatever the method, and
// nothing is read, held or written for it.
func TestAnotherAccountsTokenIs404(t *testing.T) {
	type tokenCase struct {
		name  string
		path  string
		token string
		site  pageSite
	}
	cases := []tokenCase{
		{"client-b's token on self's site", UnsubscribePath, unsubscribeToken(t, "r1", "client-b", linkSecretA), selfSite},
		{"self's token on client-b's site", UnsubscribePath, unsubscribeToken(t, "r1", "self", linkSecretA), clientBSite},
		{"self's token on a site with no account", UnsubscribePath, unsubscribeToken(t, "r1", "self", linkSecretA), noAccountSite},
	}
	expired := pagePayload("r1")
	expired.AccountID, expired.ExpiresAt = "client-b", signupNow.Add(-time.Hour).Unix()
	cases = append(cases, tokenCase{"client-b's expired confirm token on self's site", ConfirmPath, linkToken(t, LinkConfirm, expired, linkSecretA), selfSite})
	for _, path := range linkPaths {
		cases = append(cases,
			tokenCase{"client-b's token on self's site", path, pageLinkToken(t, path, "client-b", linkSecretA), selfSite},
			tokenCase{"self's token on client-b's site", path, pageLinkToken(t, path, "self", linkSecretA), clientBSite},
			tokenCase{"self's token on a site with no account", path, pageLinkToken(t, path, "self", linkSecretA), noAccountSite},
		)
	}
	for _, c := range cases {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			if c.path == ViewPath && method == http.MethodPost {
				continue // the view takes no POST (TestViewEscapesTextAndRefusesPost)
			}
			w, e, g, _ := pageWorker(t)
			var form url.Values
			if method == http.MethodPost {
				form = oneClickForm()
			}
			rr := askPage(t, w, method, c.path, c.token, form, c.site, nil)
			if rr.Code != http.StatusNotFound || rr.Body.String() != "404 page not found\n" || rr.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s, %s: %d, Cache-Control %q, %q; want the plain no-store 404", c.path, c.name, method, rr.Code, rr.Header().Get("Cache-Control"), rr.Body)
			}
			if len(e.statements("")) != 0 || len(g.events()) != 0 {
				t.Errorf("%s %s, %s: ran %d statements and took keys %v", c.path, c.name, method, len(e.statements("")), g.events())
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
	// A page link always names its mailbox (C3's parser refuses one that does
	// not); one that names no account is not valid either.
	for _, path := range linkPaths {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
			if path == ViewPath && method == http.MethodPost {
				continue
			}
			w, e, g, _ := pageWorker(t)
			rr := askPage(t, w, method, path, pageLinkToken(t, path, "", linkSecretA), nil, selfSite, nil)
			want := pageDocument("Link not valid", linkInvalidCopy)
			if method == http.MethodHead {
				want = ""
			}
			if rr.Code != http.StatusBadRequest || rr.Body.String() != want {
				t.Errorf("%s with no account, %s: %d\n%s\nwant 400 and the invalid page", path, method, rr.Code, rr.Body)
			}
			if len(e.statements("")) != 0 || len(g.events()) != 0 {
				t.Errorf("%s with no account, %s: ran %d statements and took keys %v", path, method, len(e.statements("")), g.events())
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

	// The link pages, the same way, each by its own path.
	for _, path := range linkPaths {
		good := pageLinkToken(t, path, "self", linkSecretA)
		payload, err := ParseLinkToken([]string{linkSecretA}, map[string]LinkKind{ConfirmPath: LinkConfirm, PreferencesPath: LinkPreferences, ViewPath: LinkView}[path], good, signupNow)
		if err != nil {
			t.Fatal(err)
		}
		key := pageTokenKey(path, payload)
		if key == pageTokenKey(UnsubscribePath, payload) || strings.Contains(key, good) {
			t.Errorf("%s: the link's budget key is %q, want one of its own path and payload", path, key)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w, e, _, _ := pageWorker(t)
			limit := &fakeLimit{}
			rr := sendPageRequest(t, w, limit, method, path, good, nil, selfSite, nil)
			if rr.Code != http.StatusOK || limit.unverified != 0 || !slices.Equal(limit.verified, []string{key}) || len(e.writes()) != 0 {
				t.Errorf("%s %s: %d, %d unverified, verified %v, %d writes; want 200 and one of the link's budget", path, method, rr.Code, limit.unverified, limit.verified, len(e.writes()))
			}
		}
		for name, bad := range map[string]string{
			"no token":                "",
			"a forged token":          "forged",
			"a token with no account": pageLinkToken(t, path, "", linkSecretA),
			"a token under a key the node never held": pageLinkToken(t, path, "self", linkSecretC),
			"another page's token":                    unsubscribeToken(t, "r1", "self", linkSecretA),
		} {
			w, e, _, _ := pageWorker(t)
			limit := &fakeLimit{}
			rr := sendPageRequest(t, w, limit, http.MethodGet, path, bad, nil, selfSite, nil)
			if rr.Code != http.StatusBadRequest || limit.unverified != 1 || len(limit.verified) != 0 || len(e.statements("")) != 0 {
				t.Errorf("%s, %s: %d, %d unverified, verified %v, %d statements; want 400 and one of the address's budget alone", path, name, rr.Code, limit.unverified, limit.verified, len(e.statements("")))
			}
		}
		w, e, g, logs := pageWorker(t)
		limit := &fakeLimit{}
		if rr := sendPageRequest(t, w, limit, http.MethodGet, path, pageLinkToken(t, path, "client-b", linkSecretA), nil, selfSite, nil); rr.Code != http.StatusNotFound || limit.spent() {
			t.Errorf("%s, another account's token: %d, and spent %d unverified and %v verified; want the 404 and neither", path, rr.Code, limit.unverified, limit.verified)
		}
		limit = &fakeLimit{refuse: true}
		if rr := sendPageRequest(t, w, limit, http.MethodGet, path, good, nil, selfSite, nil); rr.Code != http.StatusTooManyRequests || rr.Body.String() != "rate limited\n" {
			t.Errorf("%s refused: %d %q, want the 429 alone", path, rr.Code, rr.Body)
		}
		if len(e.statements("")) != 0 || len(g.events()) != 0 || logs.Len() != 0 {
			t.Errorf("%s: ran %d statements, took keys %v, logged %q", path, len(e.statements("")), g.events(), logs)
		}
	}

	// An expired confirm link verified: of the site's account, it spends one
	// of its link's budget before its 410; of another account, it is the
	// plain 404 and spends nothing. A POST to the view, which takes none,
	// spends nothing.
	expired := pagePayload("r1")
	expired.ExpiresAt = signupNow.Add(-time.Hour).Unix()
	w, _, _, _ := pageWorker(t)
	limit := &fakeLimit{}
	if rr := sendPageRequest(t, w, limit, http.MethodGet, ConfirmPath, linkToken(t, LinkConfirm, expired, linkSecretA), nil, selfSite, nil); rr.Code != http.StatusGone ||
		limit.unverified != 0 || !slices.Equal(limit.verified, []string{pageTokenKey(ConfirmPath, expired)}) {
		t.Errorf("self's expired confirm link: %d, %d unverified, verified %v; want 410 after one of its link's budget", rr.Code, limit.unverified, limit.verified)
	}
	expired.AccountID = "client-b"
	limit = &fakeLimit{}
	if rr := sendPageRequest(t, w, limit, http.MethodGet, ConfirmPath, linkToken(t, LinkConfirm, expired, linkSecretA), nil, selfSite, nil); rr.Code != http.StatusNotFound || limit.spent() {
		t.Errorf("client-b's expired confirm link: %d, and spent %d unverified and %v verified; want the 404 and neither", rr.Code, limit.unverified, limit.verified)
	}
	limit = &fakeLimit{}
	if rr := sendPageRequest(t, w, limit, http.MethodPost, ViewPath, pageLinkToken(t, ViewPath, "self", linkSecretA), nil, selfSite, nil); rr.Code != http.StatusMethodNotAllowed || limit.spent() {
		t.Errorf("a POST to the view: %d, and spent %d unverified and %v verified; want 405 and neither", rr.Code, limit.unverified, limit.verified)
	}

	// A preferences choice is read from the form once the token in the
	// address has verified: a form that does not parse, or one over 16 KiB,
	// is the invalid page after one of the link's budget, and an action the
	// page does not have is the invalid page too. None holds a key or
	// writes.
	prefs := pageLinkToken(t, PreferencesPath, "self", linkSecretA)
	prefsPayload, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, prefs, signupNow)
	if err != nil {
		t.Fatal(err)
	}
	for name, post := range map[string]func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder{
		"a form that does not parse": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "https://"+selfSite.Host+PreferencesPath+"?token="+url.QueryEscape(prefs), strings.NewReader("action=%zz"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rr := httptest.NewRecorder()
			limit.rw = rr
			w.servePage(rr, r, selfSite, limit)
			return rr
		},
		"a form over 16 KiB": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return sendPageRequest(t, w, limit, http.MethodPost, PreferencesPath, prefs, url.Values{"action": {"unsubscribe"}, "padding": {strings.Repeat("a", 17<<10)}}, selfSite, nil)
		},
		"an action the page does not have": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return sendPageRequest(t, w, limit, http.MethodPost, PreferencesPath, prefs, url.Values{"action": {"delete"}}, selfSite, nil)
		},
		"no action": func(w *Worker, limit *fakeLimit) *httptest.ResponseRecorder {
			return sendPageRequest(t, w, limit, http.MethodPost, PreferencesPath, prefs, nil, selfSite, nil)
		},
	} {
		w, e, g, _ := pageWorker(t)
		limit := &fakeLimit{}
		rr := post(w, limit)
		if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) ||
			limit.unverified != 0 || !slices.Equal(limit.verified, []string{pageTokenKey(PreferencesPath, prefsPayload)}) {
			t.Errorf("%s: %d, %d unverified, verified %v\n%s\nwant 400 and the invalid page after one of the link's budget", name, rr.Code, limit.unverified, limit.verified, rr.Body)
		}
		if len(e.writes()) != 0 || len(g.events()) != 0 {
			t.Errorf("%s: wrote %d and took keys %v", name, len(e.writes()), g.events())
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

	// The link pages, the same way: the failures that log, a node with no
	// key, and each token on each site with each method.
	e.failOnce("query recipientById", errors.New("storage unavailable"))
	askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "p1"), "")
	e.failOnce("mutation recordConsentGrant", errors.New("storage unavailable"))
	askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), "")
	e.failOnce("query templateAtRevision", errors.New("storage unavailable"))
	askLink(t, w, http.MethodGet, ViewPath, viewLink(t, "p1"), "")
	noLinkKey(w)
	for _, path := range linkPaths {
		askPage(t, w, http.MethodGet, path, pageLinkToken(t, path, "self", linkSecretA), nil, selfSite, nil)
	}
	w.secret = secret
	linkTokens := []string{
		confirmLink(t, "p1"), preferencesLink(t, "p1"), viewLink(t, "p1"),
		pageLinkToken(t, ConfirmPath, "client-b", linkSecretA), pageLinkToken(t, PreferencesPath, "", linkSecretA),
		pageLinkToken(t, ViewPath, "self", linkSecretC),
	}
	for _, token := range linkTokens {
		for _, site := range []pageSite{selfSite, clientBSite, noAccountSite} {
			for _, path := range linkPaths {
				for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
					askPage(t, w, method, path, token, nil, site, nil)
				}
				askPage(t, w, http.MethodPost, path, "", url.Values{"token": {token}, "action": {"unsubscribe"}}, site, nil)
			}
		}
	}
	tokens = append(tokens, linkTokens...)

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
	for _, said := range []string{pageDigest("r1"), "r1", "person@example.test", pageDigest("p1"), "p1", "joiner@example.test"} {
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

// TestNoGetOrHeadWritesOnAnyPage -- a mail scanner opens every link it finds,
// with GET and with HEAD, whatever state the person is in. Each page answers
// as the state gives, and nothing is written and no key taken: only a
// button's POST, or a provider's one-click, acts.
func TestNoGetOrHeadWritesOnAnyPage(t *testing.T) {
	states := []struct {
		name, person string
		arrange      func(w *Worker, e *sendEngine)
		expired      bool // the person's confirm link has expired
	}{
		{"r1 subscribed", "r1", nil, false},
		{"r1 unsubscribed, the account's opt-out standing", "r1", func(_ *Worker, e *sendEngine) {
			setPersonStatus(e, "r1", "unsubscribed")
			e.setOrganizationOptOut("self", "person@example.test", "unsubscribed")
		}, false},
		{"p1 inside its window", "p1", nil, false},
		{"p1 31 days on", "p1", func(w *Worker, _ *sendEngine) {
			w.now = func() time.Time { return pageJoined.Add(31 * 24 * time.Hour) }
		}, true},
		{"r1 behind a bounce", "r1", func(_ *Worker, e *sendEngine) { e.setShared(pageDigest("r1"), "hard_bounce") }, false},
	}
	for _, state := range states {
		links := map[string]string{
			UnsubscribePath: unsubscribeToken(t, state.person, "self", linkSecretA),
			ConfirmPath:     confirmLink(t, state.person),
			PreferencesPath: preferencesLink(t, state.person),
			ViewPath:        viewLink(t, state.person),
		}
		for path, token := range links {
			w, e, g, _ := pageWorker(t)
			if state.arrange != nil {
				state.arrange(w, e)
			}
			want := http.StatusOK
			if path == ConfirmPath && state.expired {
				want = http.StatusGone
			}
			get := askPage(t, w, http.MethodGet, path, token, nil, selfSite, nil)
			head := askPage(t, w, http.MethodHead, path, token, nil, selfSite, nil)
			if get.Code != want || head.Code != want || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) {
				t.Errorf("%s, %s: GET %d, HEAD %d with %d bytes and Content-Length %q; want %d twice, and HEAD a GET's length with no body",
					state.name, path, get.Code, head.Code, head.Body.Len(), head.Header().Get("Content-Length"), want)
			}
			if writes := writeNames(e); len(writes) != 0 || len(g.events()) != 0 {
				t.Errorf("%s, %s: wrote %v and took keys %v", state.name, path, writes, g.events())
			}
		}
	}
}

// TestEveryPageOpensWithThePreviousKey -- after a rotation a link signed
// before it opens every page, and the links a page makes, its way back and a
// view's links, are signed with the current key alone. A node that reads no
// key asks to be tried again, spends no budget and never calls the link bad.
func TestEveryPageOpensWithThePreviousKey(t *testing.T) {
	pages := map[string]string{
		UnsubscribePath: unsubscribeToken(t, "r1", "self", linkSecretA),
		ConfirmPath:     confirmLink(t, "p1"),
		PreferencesPath: preferencesLink(t, "r1"),
		ViewPath:        viewLink(t, "p1"),
	}
	for path, token := range pages {
		w, _, _, _ := pageWorker(t)
		rotatedTo(w, linkSecretB, linkSecretA)
		if rr := askPage(t, w, http.MethodGet, path, token, nil, selfSite, nil); rr.Code != http.StatusOK {
			t.Errorf("%s under the previous key: %d %s", path, rr.Code, rr.Body)
		}
	}

	opensUnderBAlone := func(t *testing.T, what string, kind LinkKind, token string) {
		t.Helper()
		if _, err := ParseLinkToken([]string{linkSecretB}, kind, token, signupNow); err != nil {
			t.Errorf("%s does not open under the current key alone: %v", what, err)
		}
		if _, err := ParseLinkToken([]string{linkSecretA}, kind, token, signupNow); !errors.Is(err, errUnknownLinkKey) {
			t.Errorf("%s under the previous key: err = %v, want errUnknownLinkKey", what, err)
		}
	}

	// The preferences page's unsubscribe offers its way back.
	w, _, _, _ := pageWorker(t)
	rotatedTo(w, linkSecretB, linkSecretA)
	rr := askLink(t, w, http.MethodPost, PreferencesPath, pages[PreferencesPath], "unsubscribe")
	if rr.Code != http.StatusOK {
		t.Fatalf("the unsubscribe from the preferences page: %d %s", rr.Code, rr.Body)
	}
	opensUnderBAlone(t, "the way back", LinkPreferences, tokenFromLinkURL(t, wayBackIn(rr.Body.String()), "https://shop.example.test"+PreferencesPath))

	// A view of a pending person's confirmation shows working links.
	w, e, _, _ := pageWorker(t)
	rotatedTo(w, linkSecretB, linkSecretA)
	e.change("template", "t1", func(row map[string]any) {
		row["textBody"] = "Confirm: {{confirmUrl}}\r\nPreferences: {{preferencesUrl}}\r\nOnline: {{viewUrl}}\r\nLeave: {{unsubscribeUrl}}"
	})
	view := askPage(t, w, http.MethodGet, ViewPath, pages[ViewPath], nil, selfSite, nil)
	if view.Code != http.StatusOK {
		t.Fatalf("the view: %d %s", view.Code, view.Body)
	}
	body := view.Body.String()
	opensUnderBAlone(t, "the view's confirm link", LinkConfirm, linkInText(t, body, "https://shop.example.test"+ConfirmPath))
	opensUnderBAlone(t, "the view's preferences link", LinkPreferences, linkInText(t, body, "https://shop.example.test"+PreferencesPath))
	opensUnderBAlone(t, "the view's own link", LinkView, linkInText(t, body, "https://shop.example.test"+ViewPath))
	leave := linkInText(t, body, "https://shop.example.test"+UnsubscribePath)
	if _, err := ParseUnsubscribeToken([]string{linkSecretB}, leave); err != nil {
		t.Errorf("the view's unsubscribe link does not open under the current key alone: %v", err)
	}
	if _, err := ParseUnsubscribeToken([]string{linkSecretA}, leave); err == nil {
		t.Error("the view's unsubscribe link opens under the previous key")
	}

	// A key the node never held: the invalid page, and one warning naming
	// the page and the key's id.
	for path, kind := range map[string]LinkKind{ConfirmPath: LinkConfirm, PreferencesPath: LinkPreferences, ViewPath: LinkView} {
		w, e, g, logs := pageWorker(t)
		rr := askPage(t, w, http.MethodGet, path, pageLinkToken(t, path, "self", linkSecretC), nil, selfSite, nil)
		if rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Link not valid", linkInvalidCopy) {
			t.Errorf("%s under a key never held: %d\n%s\nwant 400 and the invalid page", path, rr.Code, rr.Body)
		}
		warns := recordsAt(t, logs, "WARN")
		if len(warns) != 1 || warns[0]["page"] != string(kind) || warns[0]["keyId"] != LinkKeyID(linkSecretC) {
			t.Errorf("%s under a key never held: warned %v, want one warning for the page naming %s", path, warns, LinkKeyID(linkSecretC))
		}
		ranNothing(t, e, g, path+" under a key never held")
	}

	// No key read: the retry page, and neither budget spent.
	for path, token := range pages {
		if path == UnsubscribePath {
			continue // TestAPageWithoutTheLinkKeyAsksToRetry
		}
		w, e, g, _ := pageWorker(t)
		noLinkKey(w)
		limit := &fakeLimit{}
		rr := sendPageRequest(t, w, limit, http.MethodGet, path, token, nil, selfSite, nil)
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" ||
			rr.Body.String() != pageDocument("Please try again", linkRetryCopy) || limit.spent() {
			t.Errorf("%s with no key: %d, Retry-After %q, spent %v\n%s\nwant 503, 30, the retry page and nothing spent",
				path, rr.Code, rr.Header().Get("Retry-After"), limit.spent(), rr.Body)
		}
		ranNothing(t, e, g, path+" with no key")
	}
}

// TestAViewWhoseLinksCannotBeBuiltIsUnavailable -- a view shows the message
// with its links. With no link host the links cannot be made, and the email
// is not available; when the link host cannot be read, or the node no longer
// reads its key by the time it makes the links, the page asks to be tried
// again and never calls the email unavailable. Any other reason the links
// cannot be made is unavailable too, and logged by its class.
func TestAViewWhoseLinksCannotBeBuiltIsUnavailable(t *testing.T) {
	w, e, _, logs := pageWorker(t)
	e.removeRow("emailLinks", "self")
	rr := askPage(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), nil, selfSite, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != pageDocument("Email unavailable", linkUnavailableCopy) {
		t.Errorf("with no link host: %d\n%s\nwant 404 and the unavailable page", rr.Code, rr.Body)
	}
	if text := logs.String(); strings.Contains(text, "r1") || strings.Contains(text, pageDigest("r1")) {
		t.Errorf("the log names the person: %s", text)
	}

	w, e, _, _ = pageWorker(t)
	e.failOnce("query emailLinksForAccount", errors.New("storage unavailable"))
	rr = askPage(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), nil, selfSite, nil)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" || rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
		t.Errorf("with the link host unread: %d\n%s\nwant 503 and the retry page", rr.Code, rr.Body)
	}

	// The node loses its link key while the page decides: the page opened
	// the link, and the read the links make finds no key.
	w, e, _, logs = pageWorker(t)
	secret := w.secret
	var lost atomic.Bool
	w.secret = func(ctx context.Context, name string) (string, error) {
		if lost.Load() {
			return "", memql.ErrVariableNotFound
		}
		return secret(ctx, name)
	}
	e.after("query templateAtRevision", func(context.Context, string) { lost.Store(true) })
	rr = askPage(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), nil, selfSite, nil)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" || rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
		t.Errorf("with the key lost by the time the links are made: %d\n%s\nwant 503 and the retry page", rr.Code, rr.Body)
	}
	if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["page"] != "view" || records[0]["error"] != "no_link_key" {
		t.Errorf("with the key lost: ERROR records %v, want one for the view whose error is the class no_link_key", records)
	}

	// A link host no link may be built on: here one in another spelling than
	// hostnames are kept in, though its row, its site and the register all
	// hold it so. No read failed and nothing refused, yet the links cannot be
	// made.
	w, e, _, logs = pageWorker(t)
	const spelled = "Shop.Example.Test"
	e.setRow("emailLinks", emailLinksRow("self", "s1", spelled))
	e.change("site", "s1", func(row map[string]any) { row["hostname"] = spelled })
	w.holder = registerHolder(map[string]string{spelled: "v1:deployables:site:s1"})
	rr = askPage(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), nil, selfSite, nil)
	if rr.Code != http.StatusNotFound || rr.Body.String() != pageDocument("Email unavailable", linkUnavailableCopy) {
		t.Errorf("with a link host no link is built on: %d\n%s\nwant 404 and the unavailable page", rr.Code, rr.Body)
	}
	if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["msg"] != "campaigns: the view page could not make the message's links" ||
		records[0]["page"] != "view" || records[0]["error"] != "failed" {
		t.Errorf("with a link host no link is built on: ERROR records %v, want one for the view whose error is the class failed", records)
	}
}

// TestAViewWhoseMessageCannotRenderAsksToRetry -- the revision a view link
// names is rendered as it was sent; a revision that no longer renders, here
// one with a person's link in its subject, makes the page ask to be tried
// again, logged by its class, as the source answered.
func TestAViewWhoseMessageCannotRenderAsksToRetry(t *testing.T) {
	w, e, _, logs := pageWorker(t)
	e.change("template", "t1", func(row map[string]any) { row["subject"] = "News {{preferencesUrl}}" })
	rr := askPage(t, w, http.MethodGet, ViewPath, viewLink(t, "r1"), nil, selfSite, nil)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" || rr.Body.String() != pageDocument("Please try again", linkRetryCopy) {
		t.Errorf("a revision that does not render: %d\n%s\nwant 503 and the retry page", rr.Code, rr.Body)
	}
	if records := recordsAt(t, logs, "ERROR"); len(records) != 1 || records[0]["msg"] != "campaigns: could not complete an email page request" ||
		records[0]["page"] != "view" || records[0]["error"] != "failed" {
		t.Errorf("ERROR records %v, want one for the view whose error is the class failed", records)
	}
}

// TestPagesNameAnOrganizationTheOwnerDidNotCreate -- an organization is often
// made by someone other than the owner of its automations, and the owner a
// page borrows sees no account row it did not make. The page names the
// organization its token names all the same: the name is read as the
// instance's system:campaigns:accounts, never as the owner.
func TestPagesNameAnOrganizationTheOwnerDidNotCreate(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	rr := askLink(t, w, http.MethodGet, PreferencesPath, preferencesLink(t, "r1"), "")
	body := rr.Body.String()
	if rr.Code != http.StatusOK || !strings.Contains(body, "<title>Shop email preferences</title>") || !strings.Contains(body, "Unsubscribe from all Shop emails") {
		t.Fatalf("the page does not name the organization: %d\n%s", rr.Code, body)
	}
	reads := e.statements("query clientAccountById")
	if len(reads) == 0 {
		t.Fatal("the organization's name was never read")
	}
	for _, read := range reads {
		if read.user != "system:campaigns:accounts" || !read.synthetic {
			t.Errorf("the name was read as %q (synthetic %v), want the instance's system:campaigns:accounts", read.user, read.synthetic)
		}
	}
}

// TestTheRegisteredPagesAreTheLinksPaths -- the sites node admits the paths
// the app registers, and they are the four a message's links name, and no
// other under them.
func TestTheRegisteredPagesAreTheLinksPaths(t *testing.T) {
	for _, path := range []string{UnsubscribePath, ConfirmPath, PreferencesPath, ViewPath} {
		if !shopper.IsPagePath(path) {
			t.Errorf("%s is not a page the sites node admits", path)
		}
	}
	if shopper.IsPagePath("/_memql/email/other") {
		t.Error("/_memql/email/other is a page the sites node admits")
	}
}

// TestTheBoundServerServesTheSiteAsFound -- the server a sites node binds
// serves the site the node found for the request's host: r1's unsubscribe
// page, and its way back on that host, whichever of the account's it is. On a
// site of another account, the plain 404.
func TestTheBoundServerServesTheSiteAsFound(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	h := pageSurface(t, w)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	if rr := askSurface(t, h, surfaceSite, http.MethodGet, UnsubscribePath, token, nil, ""); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Unsubscribe me") {
		t.Fatalf("GET: %d\n%s\nwant 200 and the button", rr.Code, rr.Body)
	}
	rr := oneClickThrough(t, h, token, "")
	if rr.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Fatalf("POST: %d with %d writes, want 200 and 3", rr.Code, len(e.writes()))
	}
	back := tokenFromLinkURL(t, wayBackIn(rr.Body.String()), "https://shop.example.test"+PreferencesPath)
	if _, err := ParseLinkToken([]string{linkSecretA}, LinkPreferences, back, signupNow); err != nil {
		t.Errorf("the way back on shop.example.test does not open: %v", err)
	}
	more := shopper.Site{ID: moreSite.ID, AccountID: moreSite.AccountID, Host: moreSite.Host}
	rr = askSurface(t, h, more, http.MethodPost, UnsubscribePath, token, oneClickForm(), "")
	if rr.Code != http.StatusOK {
		t.Fatalf("POST on more.example.test: %d, want 200", rr.Code)
	}
	tokenFromLinkURL(t, wayBackIn(rr.Body.String()), "https://more.example.test"+PreferencesPath)
	other := surfaceSite
	other.AccountID = clientBSite.AccountID
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		var form url.Values
		if method == http.MethodPost {
			form = oneClickForm()
		}
		rr := askSurface(t, h, other, method, UnsubscribePath, token, form, "")
		if rr.Code != http.StatusNotFound || rr.Body.String() != "404 page not found\n" || rr.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s on client-b's site: %d, Cache-Control %q, %q; want the plain no-store 404", method, rr.Code, rr.Header().Get("Cache-Control"), rr.Body)
		}
	}
	if len(e.writes()) != 3 {
		t.Errorf("client-b's site wrote %d more", len(e.writes())-3)
	}
}

// TestAProvidersOneClickBurstIsNeverLimited -- a mail provider posts many
// people's one-click unsubscribes from a few addresses. Each link verifies,
// so none spends its address's budget: 200 from one address all unsubscribe.
func TestAProvidersOneClickBurstIsNeverLimited(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	h := pageSurface(t, w)
	var tokens []string
	for i := 1; i <= 200; i++ {
		id := fmt.Sprintf("r%03d", i)
		address := id + "@example.test"
		row := sendRecipientRow(id, "self", address, "subscribed")
		row["audienceId"] = "v1:campaigns:audience:a1"
		row["joinedAt"] = pageJoined.Format(time.RFC3339Nano)
		e.setRow("recipient", row)
		tokens = append(tokens, mustMintUnsubscribe(t, linkSecretA, UnsubscribePayload{
			OwnerUserID: stepOwner, RecipientID: id, AccountID: "self", EmailDigest: EmailDigest(address),
		}))
	}
	for i, token := range tokens {
		if rr := oneClickThrough(t, h, token, ""); rr.Code != http.StatusOK {
			t.Fatalf("one-click %d of 200: %d %s, want 200", i+1, rr.Code, rr.Header().Get("X-Memql-Shopper-Refusal"))
		}
	}
	written := map[string]int{}
	for _, s := range e.writes() {
		written[s.name]++
	}
	if want := map[string]int{"recordOrganizationSuppression": 200, "recordConsentWithdraw": 200, "setRecipientSubscription": 200}; !maps.Equal(written, want) {
		t.Fatalf("the burst wrote %v, want %v", written, want)
	}
}

// TestOneLinkPastItsOwnBudgetIs429 -- one link spends its own budget, 10 a
// minute, from every address: the eleventh POST is the surface's 429, for
// which nothing is read but the key ring and nothing is held or written.
// Another link from that address still answers, and the link does again a
// minute on.
func TestOneLinkPastItsOwnBudgetIs429(t *testing.T) {
	w, e, g, _ := pageWorker(t)
	h := pageSurface(t, w)
	token := unsubscribeToken(t, "r1", "self", linkSecretA)
	from := func(i int) string { return fmt.Sprintf("198.51.100.%d:40000", i) }
	for i := 1; i <= 10; i++ {
		if rr := oneClickThrough(t, h, token, from(i)); rr.Code != http.StatusOK {
			t.Fatalf("one-click %d from its own address: %d, want 200", i, rr.Code)
		}
	}
	ran, held := len(e.statements("")), len(g.events())
	rr := oneClickThrough(t, h, token, from(11))
	if rr.Code != http.StatusTooManyRequests || rr.Header().Get("X-Memql-Shopper-Refusal") != "rate_limited" {
		t.Fatalf("the eleventh one-click: %d with the refusal %q, want 429 rate_limited", rr.Code, rr.Header().Get("X-Memql-Shopper-Refusal"))
	}
	if len(e.statements("")) != ran || len(g.events()) != held {
		t.Fatalf("the refused one-click ran %d statements and took keys %v", len(e.statements(""))-ran, g.events()[held:])
	}
	var names []string
	for _, s := range e.writes() {
		names = append(names, s.name)
	}
	if want := []string{"recordOrganizationSuppression", "recordConsentWithdraw", "setRecipientSubscription"}; !slices.Equal(names, want) {
		t.Fatalf("the link wrote %v, want the first one-click's %v alone", names, want)
	}
	if rr := oneClickThrough(t, h, unsubscribeToken(t, "p1", "self", linkSecretA), from(11)); rr.Code != http.StatusOK {
		t.Fatalf("p1's one-click from the eleventh address: %d, want 200", rr.Code)
	}
	w.now = func() time.Time { return signupNow.Add(time.Minute) }
	if rr := oneClickThrough(t, h, token, from(11)); rr.Code != http.StatusOK {
		t.Fatalf("r1's one-click a minute on: %d, want 200", rr.Code)
	}
}

// TestBadTokensFromOneAddressAre429OnThe121st -- a link that does not verify
// spends its address's budget, 120 a minute: the 121st from one address is
// the surface's 429. A link that verifies from that address still answers, as
// a bad one from another address does.
func TestBadTokensFromOneAddressAre429OnThe121st(t *testing.T) {
	w, e, _, _ := pageWorker(t)
	h := pageSurface(t, w)
	tampered := func() string {
		token := unsubscribeToken(t, "r1", "self", linkSecretA)
		return token[:len(token)-1]
	}
	for i := 1; i <= 121; i++ {
		rr := oneClickThrough(t, h, tampered(), "")
		if i <= 120 && (rr.Code != http.StatusBadRequest || rr.Body.String() != pageDocument("Unsubscribe", unsubscribeInvalidCopy)) {
			t.Fatalf("tampered token %d: %d\n%s\nwant 400 and the invalid page", i, rr.Code, rr.Body)
		}
		if i == 121 && (rr.Code != http.StatusTooManyRequests || rr.Header().Get("X-Memql-Shopper-Refusal") != "rate_limited") {
			t.Fatalf("tampered token 121: %d with the refusal %q, want 429 rate_limited", rr.Code, rr.Header().Get("X-Memql-Shopper-Refusal"))
		}
	}
	if len(e.statements("")) != 0 {
		t.Fatalf("tampered tokens ran %d statements", len(e.statements("")))
	}
	if rr := oneClickThrough(t, h, unsubscribeToken(t, "r1", "self", linkSecretA), ""); rr.Code != http.StatusOK || len(e.writes()) != 3 {
		t.Fatalf("r1's one-click from that address: %d with %d writes, want 200 and 3", rr.Code, len(e.writes()))
	}
	if rr := oneClickThrough(t, h, tampered(), "198.51.100.99:40000"); rr.Code != http.StatusBadRequest {
		t.Fatalf("a tampered token from another address: %d, want 400", rr.Code)
	}
}
