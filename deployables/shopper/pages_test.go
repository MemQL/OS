package shopper

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
)

// emailPageNames are the pages the tests register under email, as the
// campaigns app registers its own.
var emailPageNames = []string{"unsubscribe", "confirm", "preferences", "view"}

const unsubscribePage = "/_memql/email/unsubscribe?token=t"

// pageCall is one request a page server was handed: the site, and the body
// as the server read it, whole.
type pageCall struct {
	site Site
	body string
}

// pageSpy is a page server that records what it is handed and answers 200,
// spending nothing.
func pageSpy(calls *[]pageCall) PageServer {
	return func(w http.ResponseWriter, r *http.Request, site Site, _ PageLimit) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, pageCall{site, string(body)})
		w.WriteHeader(http.StatusOK)
	}
}

// pageFixture is fixture with the email pages registered, and served by
// serve on the handler. Their Bind is never called here.
func pageFixture(t *testing.T, serve PageServer) (Handler, *recordingExecutor) {
	t.Helper()
	h, exec := fixture(t)
	RegisterPages(Pages{App: "email", Names: emailPageNames, Bind: func(*app.Wiring) (PageServer, error) { return serve, nil }})
	h.Pages = map[string]PageServer{"email": serve}
	return h, exec
}

// pageRequest is a request to a page as a mail client or a browser sends it,
// from testPeer: a POST with body as a form, a GET or a HEAD with none.
func pageRequest(method, target, body string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "https://"+testHost+target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.RemoteAddr = testPeer
	return req
}

// A page set is served under its own segment of /_memql/ on every site's
// host, so a set the surface could not serve, or one that would shadow a path
// the sites node already answers, is refused at init.
func TestRegisterPagesRefusesWhatItCannotServe(t *testing.T) {
	bind := func(*app.Wiring) (PageServer, error) { return nil, nil }
	for name, c := range map[string]struct {
		pages    Pages
		contains string
	}{
		"the forms' segment":           {Pages{App: "forms", Names: []string{"unsubscribe"}, Bind: bind}, `"forms"`},
		"the reads' segment":           {Pages{App: "reads", Names: []string{"unsubscribe"}, Bind: bind}, `"reads"`},
		"the sandbox's segment":        {Pages{App: "sandbox", Names: []string{"unsubscribe"}, Bind: bind}, `"sandbox"`},
		"an app in upper case":         {Pages{App: "Email", Names: []string{"unsubscribe"}, Bind: bind}, `"Email"`},
		"an app with a hyphen":         {Pages{App: "e-mail", Names: []string{"unsubscribe"}, Bind: bind}, `"e-mail"`},
		"no app":                       {Pages{Names: []string{"unsubscribe"}, Bind: bind}, `App ""`},
		"no pages":                     {Pages{App: "email", Bind: bind}, "no pages"},
		"a page that is not a segment": {Pages{App: "email", Names: []string{"unsubscribe", "con/firm"}, Bind: bind}, `"con/firm"`},
		"a page named in upper case":   {Pages{App: "email", Names: []string{"Confirm"}, Bind: bind}, `"Confirm"`},
		"a page named twice":           {Pages{App: "email", Names: []string{"confirm", "view", "confirm"}, Bind: bind}, "twice"},
		"no Bind":                      {Pages{App: "email", Names: []string{"unsubscribe"}}, "no Bind"},
		"an empty page name":           {Pages{App: "email", Names: []string{""}, Bind: bind}, `""`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetForTest)
			ResetForTest()
			expectPanic(t, c.contains, func() { RegisterPages(c.pages) })
		})
	}
	t.Run("a second set under one app", func(t *testing.T) {
		t.Cleanup(ResetForTest)
		ResetForTest()
		RegisterPages(Pages{App: "email", Names: []string{"unsubscribe"}, Bind: bind})
		expectPanic(t, "already declared", func() {
			RegisterPages(Pages{App: "email", Names: []string{"confirm"}, Bind: bind})
		})
	})
}

// A registration keeps its own copy of the names, so a caller that edits its
// slice afterwards cannot change what was checked.
func TestRegisterPagesKeepsItsOwnNames(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	names := []string{"confirm"}
	RegisterPages(Pages{App: "email", Names: names, Bind: func(*app.Wiring) (PageServer, error) { return nil, nil }})
	names[0] = "other"
	if !IsPagePath("/_memql/email/confirm") || IsPagePath("/_memql/email/other") {
		t.Fatal("editing the registered slice changed the pages")
	}
}

// The sites node binds every registered set once, by its app, and a set that
// cannot be bound stops the node, naming the set.
func TestBindPagesBindsEverySet(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	served := map[string]int{}
	for _, set := range []string{"email", "other"} {
		RegisterPages(Pages{App: set, Names: []string{"page"}, Bind: func(*app.Wiring) (PageServer, error) {
			return func(http.ResponseWriter, *http.Request, Site, PageLimit) { served[set]++ }, nil
		}})
	}
	servers, err := BindPages(nil)
	if err != nil || len(servers) != 2 {
		t.Fatalf("BindPages answered %d servers and %v, want both sets bound", len(servers), err)
	}
	for set, serve := range servers {
		serve(nil, nil, Site{}, nil)
		if served[set] != 1 {
			t.Fatalf("the server bound for %s is another set's: %v", set, served)
		}
	}
	RegisterPages(Pages{App: "broken", Names: []string{"page"}, Bind: func(*app.Wiring) (PageServer, error) {
		return nil, errors.New("no engine")
	}})
	if servers, err := BindPages(nil); err == nil || servers != nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "no engine") {
		t.Fatalf("BindPages with a set that cannot be bound answered %v and %v, want an error naming the set and its cause", servers, err)
	}
}

// A page path is exactly /_memql/<app>/<page> of a registered set, as the
// node cleans a request's path: nothing shorter, longer, of another case, or
// under the forms.
func TestIsPagePathIsExactlyARegisteredPage(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterPages(Pages{App: "email", Names: emailPageNames, Bind: func(*app.Wiring) (PageServer, error) { return nil, nil }})
	for p, want := range map[string]bool{
		"/_memql/email/confirm":       true,
		"/_memql/email/unsubscribe":   true,
		"/_memql/email":               false,
		"/_memql/email/":              false,
		"/_memql/email/other":         false,
		"/_memql/email/confirm/x":     false,
		"/_memql/Email/confirm":       false,
		"/_memql/forms/email/confirm": false,
		"/email/confirm":              false,
		"":                            false,
	} {
		if got := IsPagePath(p); got != want {
			t.Errorf("IsPagePath(%q) = %t, want %t", p, got, want)
		}
	}
}

// A mail provider posts RFC 8058's one-click from its own servers, often with
// no Origin and no Sec-Fetch-Site, and a mail client from a page of its own:
// the page is reached either way, with the body as it was sent, whatever its
// size, since the page caps its own form once it has its token. A form post
// is still held to the cross-origin rule.
func TestOneClickPostWithoutOriginPasses(t *testing.T) {
	for name, header := range map[string]map[string]string{
		"neither Origin nor Sec-Fetch-Site":         {},
		"Origin: null alone":                        {"Origin": "null"},
		"a cross-site post from a mail client page": {"Sec-Fetch-Site": "cross-site", "Origin": "https://mail.example.net"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []pageCall
			h, exec := pageFixture(t, pageSpy(&calls))
			req := pageRequest(http.MethodPost, unsubscribePage, "List-Unsubscribe=One-Click")
			for k, v := range header {
				req.Header.Set(k, v)
			}
			rec := serve(h, readySite(), req)
			if rec.Code != http.StatusOK || len(calls) != 1 || calls[0].body != "List-Unsubscribe=One-Click" {
				t.Fatalf("status %d after %d page calls, %v; want the page reached once with the body whole", rec.Code, len(calls), calls)
			}
			exec.assertNothingRan(t)
		})
	}
	t.Run("a body one byte over the forms' cap", func(t *testing.T) {
		t.Setenv(maxBodyBytesEnv, "")
		var calls []pageCall
		h, exec := pageFixture(t, pageSpy(&calls))
		prefix := "List-Unsubscribe=One-Click&padding="
		body := prefix + strings.Repeat("x", int(maxBodyBytes())+1-len(prefix))
		rec := serve(h, readySite(), pageRequest(http.MethodPost, unsubscribePage, body))
		if rec.Code != http.StatusOK || len(calls) != 1 || calls[0].body != body {
			t.Fatalf("status %d after %d page calls; want the page reached once with all %d bytes", rec.Code, len(calls), len(body))
		}
		exec.assertNothingRan(t)
	})
	var calls []pageCall
	h, exec := pageFixture(t, pageSpy(&calls))
	crossSite := formRequest(reviewForm, strings.NewReader(goodReview))
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	assertRefused(t, serve(h, readySite(), crossSite), crossOrigin)
	exec.assertNothingRan(t)
}

// A page answers whatever the site's switch says: the switch turns the forms
// and reads on, and a link in an email must open either way. A read on a
// site whose switch is off is still the plain 404.
func TestPagesAnswerWhateverTheSwitch(t *testing.T) {
	var calls []pageCall
	h, exec := pageFixture(t, pageSpy(&calls))
	for _, enabled := range []bool{false, true} {
		site := readySite()
		site.Enabled = enabled
		if rec := serve(h, site, pageRequest(http.MethodGet, unsubscribePage, "")); rec.Code != http.StatusOK {
			t.Fatalf("with the switch %t, the page answered %d", enabled, rec.Code)
		}
	}
	if len(calls) != 2 || calls[0].site.Enabled || !calls[1].site.Enabled {
		t.Fatalf("the page was handed %v, want the switch off then on", calls)
	}
	off := readySite()
	off.Enabled = false
	assertPlainNotFound(t, get(h, off, publishedRead))
	exec.assertNothingRan(t)
}

// A page's token is its only authority: a site with no owner and no store
// still serves it, and nothing is logged, where a form there is refused and
// logged.
func TestPagesNeedNoOwnerOrStore(t *testing.T) {
	var calls []pageCall
	h, exec := pageFixture(t, pageSpy(&calls))
	var logs bytes.Buffer
	h.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	bare := Site{ID: "site1", AccountID: "acct-merchant", Host: testHost}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		body := ""
		if method == http.MethodPost {
			body = "List-Unsubscribe=One-Click"
		}
		if rec := serve(h, bare, pageRequest(method, unsubscribePage, body)); rec.Code != http.StatusOK {
			t.Fatalf("%s on a site with no owner and no store answered %d", method, rec.Code)
		}
	}
	if len(calls) != 3 || calls[0].site != bare {
		t.Fatalf("the page was handed %v, want the site as found three times", calls)
	}
	if logs.Len() != 0 {
		t.Fatalf("serving a page logged %q", logs.String())
	}
	exec.assertNothingRan(t)
}

// A page takes GET, HEAD and POST. Any other method is 405 before the page
// is asked, kept by no cache.
func TestPagesTakeGetHeadAndPost(t *testing.T) {
	var calls []pageCall
	h, _ := pageFixture(t, pageSpy(&calls))
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		calls = nil
		if rec := serve(h, readySite(), pageRequest(method, unsubscribePage, "")); rec.Code != http.StatusOK || len(calls) != 1 {
			t.Fatalf("%s answered %d after %d page calls, want the page reached once", method, rec.Code, len(calls))
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		calls = nil
		rec := serve(h, readySite(), pageRequest(method, unsubscribePage, ""))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD, POST" ||
			rec.Header().Get("Cache-Control") != "no-store" || len(calls) != 0 {
			t.Fatalf("%s answered %d, Allow %q, Cache-Control %q after %d page calls; want 405, GET, HEAD, POST, no-store and no call",
				method, rec.Code, rec.Header().Get("Allow"), rec.Header().Get("Cache-Control"), len(calls))
		}
	}
}

// A page spends from two budgets of its own, and only once it has checked its
// token: the branch spends nothing itself. A request with no token or a bad
// one spends its site and address's budget, 120 a minute by default; one
// whose token verified spends its link's, 10 a minute by default, on every
// site and from every address. Past either the page is told so and the
// surface's 429 is written. Neither spends the other, nor a form's or a
// read's budget.
func TestPagesHaveTheirOwnLimit(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	// spending is a handler under NewLimits(1, 1) and a still clock, after one
	// form post from testPeer, whose pages spend by the request's query:
	// spend=unverified from the address's budget, key=<k> from the link k's,
	// and nothing otherwise. answers records what each spend answered.
	spending := func(t *testing.T) (Handler, *[]bool) {
		t.Helper()
		answers := &[]bool{}
		h, _ := pageFixture(t, func(w http.ResponseWriter, r *http.Request, _ Site, limit PageLimit) {
			allowed := true
			switch q := r.URL.Query(); {
			case q.Get("spend") == "unverified":
				allowed = limit.Unverified()
			case q.Get("key") != "":
				allowed = limit.Verified(q.Get("key"))
			}
			*answers = append(*answers, allowed)
			if allowed {
				w.WriteHeader(http.StatusOK)
			}
		})
		h.Limits = NewLimits(1, 1)
		h.Now = func() time.Time { return now }
		assertRedirect(t, post(h, readySite(), reviewForm, goodReview), "/reviews/thanks", "")
		return h, answers
	}
	ask := func(h Handler, site, peer, query string) *httptest.ResponseRecorder {
		req := pageRequest(http.MethodGet, "/_memql/email/confirm?"+query, "")
		req.RemoteAddr = peer
		s := readySite()
		s.ID = site
		return serve(h, s, req)
	}
	// spendAll asks n times and fails unless each was allowed.
	spendAll := func(t *testing.T, h Handler, n int, site, peer, query string) {
		t.Helper()
		for i := 0; i < n; i++ {
			if rec := ask(h, site, peer, query); rec.Code != http.StatusOK {
				t.Fatalf("%s from %s at %s, request %d of %d: %d, want it allowed", query, peer, site, i+1, n, rec.Code)
			}
		}
	}
	const otherPeer = "198.51.100.99:40000"

	t.Run("a page that spends nothing", func(t *testing.T) {
		h, _ := spending(t)
		spendAll(t, h, 200, "site1", testPeer, "token=t")
		if h.Limits.pages.size() != 0 || h.Limits.pageTokens.size() != 0 {
			t.Fatalf("the branch spent: %d address keys and %d link keys held", h.Limits.pages.size(), h.Limits.pageTokens.size())
		}
	})

	t.Run("the address's budget", func(t *testing.T) {
		h, answers := spending(t)
		spendAll(t, h, defaultPageRate, "site1", testPeer, "spend=unverified")
		assertRefused(t, ask(h, "site1", testPeer, "spend=unverified"), rateLimited)
		if got := *answers; len(got) != defaultPageRate+1 || got[defaultPageRate] {
			t.Fatalf("the page was told %d answers, the last %t; want %d allowed, then refused", len(got), got[len(got)-1], defaultPageRate)
		}
		spendAll(t, h, 1, "site2", testPeer, "spend=unverified")
		spendAll(t, h, 1, "site1", otherPeer, "spend=unverified")
		spendAll(t, h, 1, "site1", testPeer, "key=k")
		if rec := get(h, readySite(), publishedRead); rec.Code != http.StatusOK {
			t.Fatalf("a read from the address answered %d after its page budget was spent", rec.Code)
		}
	})

	t.Run("a link's budget", func(t *testing.T) {
		h, answers := spending(t)
		for i := 0; i < defaultPageTokenRate; i++ {
			spendAll(t, h, 1, fmt.Sprintf("site%d", i%3+1), fmt.Sprintf("198.51.100.%d:40000", i+10), "key=k")
		}
		assertRefused(t, ask(h, "site9", "203.0.113.9:40000", "key=k"), rateLimited)
		if got := *answers; len(got) != defaultPageTokenRate+1 || got[defaultPageTokenRate] {
			t.Fatalf("the page was told %d answers, the last %t; want %d allowed, then refused", len(got), got[len(got)-1], defaultPageTokenRate)
		}
		spendAll(t, h, 1, "site1", testPeer, "key=k2")
		// The link's spends took nothing from the address's budget, nor from a
		// read's.
		spendAll(t, h, defaultPageRate, "site1", testPeer, "spend=unverified")
		assertRefused(t, ask(h, "site1", testPeer, "spend=unverified"), rateLimited)
		if rec := get(h, readySite(), publishedRead); rec.Code != http.StatusOK {
			t.Fatalf("a read from the address answered %d after the page budgets were spent", rec.Code)
		}
	})
}

// A page never answers on a site's sandbox host: the plain 404, the page not
// asked and nothing spent.
func TestAPageOnASandboxIsNotFound(t *testing.T) {
	var calls []pageCall
	h, exec := pageFixture(t, pageSpy(&calls))
	sandbox := readySite()
	sandbox.Sandbox = true
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		assertPlainNotFound(t, serve(h, sandbox, pageRequest(method, unsubscribePage, "")))
	}
	if len(calls) != 0 {
		t.Fatalf("the page was asked %d times on a sandbox", len(calls))
	}
	if n := h.Limits.pages.size() + h.Limits.pageTokens.size() + h.Limits.forms.size() + h.Limits.reads.size(); n != 0 {
		t.Fatalf("a page on a sandbox spent from %d budgets", n)
	}
	exec.assertNothingRan(t)
}

// A handler with no page servers bound answers every registered page as a
// path it never had.
func TestUnboundPagesAreNotFound(t *testing.T) {
	var calls []pageCall
	h, exec := pageFixture(t, pageSpy(&calls))
	h.Pages = nil
	for _, name := range emailPageNames {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			assertPlainNotFound(t, serve(h, readySite(), pageRequest(method, "/_memql/email/"+name+"?token=t", "")))
		}
	}
	if len(calls) != 0 {
		t.Fatalf("an unbound page was asked %d times", len(calls))
	}
	exec.assertNothingRan(t)
}
