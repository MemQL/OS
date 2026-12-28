package shopper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/memql"
)

// recordingExecutor records every statement and the context it ran under, so
// "nothing ran" is an assertion rather than an inference.
//
// A builtin is answered as the Engine answers nobody: its handler runs and finds
// nodes, and none of them are in the result.
type recordingExecutor struct {
	calls  []string
	ctxs   []context.Context
	err    error
	result *memql.ExecuteResult
	nodes  []memorynodes.MemoryNode
	// forPeople is a builtin whose handler no app wrote for visitors.
	forPeople bool
}

func (e *recordingExecutor) Execute(ctx context.Context, query string) (*memql.ExecuteResult, error) {
	e.calls = append(e.calls, query)
	e.ctxs = append(e.ctxs, ctx)
	if !strings.HasPrefix(query, "builtin ") {
		return e.result, e.err
	}
	handler := func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error) { return e.nodes, e.err }
	if !e.forPeople {
		handler = AnswersVisitors(handler)
	}
	if _, err := handler(ctx, nil, 0); err != nil {
		return nil, err
	}
	return memql.NewResultWithOutput(map[string]memorynodes.MemoryNode{}), nil
}

func (e *recordingExecutor) assertNothingRan(t *testing.T) {
	t.Helper()
	if len(e.calls) != 0 {
		t.Fatalf("executed %v, want nothing", e.calls)
	}
}

// only is the one statement that ran.
func (e *recordingExecutor) only(t *testing.T) string {
	t.Helper()
	if len(e.calls) != 1 {
		t.Fatalf("executed %v, want one call", e.calls)
	}
	return e.calls[0]
}

const (
	testHost      = "shop.example.com"
	testPeer      = "198.51.100.7:40000"
	reviewForm    = "/_memql/forms/reviews/review"
	publishedRead = "/_memql/reads/reviews/published?productHandle=boot"
	goodReview    = "productHandle=boot&body=nice"
)

// readySite is a site every check passes: switched on, owned, in an account
// and bound to a store.
func readySite() Site {
	return Site{ID: "site1", OwnerUserID: "user-merchant", AccountID: "acct-merchant",
		StoreID: "store-live", Enabled: true}
}

// newHandler is a handler over exec, with limits no test reaches unless it
// means to.
func newHandler(exec Executor) Handler {
	return Handler{Engine: exec, Limits: NewLimits(100, 100), Logger: slog.New(slog.DiscardHandler)}
}

// fixture declares a review form and a published read, and answers a handler
// over a recording executor.
func fixture(t *testing.T) (Handler, *recordingExecutor) {
	t.Helper()
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{
		App: "reviews", Name: "review", Construct: "submitReview",
		Fields: []Field{
			{Name: "productHandle", Required: true, MaxLength: 200},
			{Name: "body", Required: true, MaxLength: 4000},
			{Name: "rating", Numeric: true, MaxLength: 2},
			{Name: "authorName", MaxLength: 120},
		},
		RedirectOK: "/reviews/thanks", RedirectError: "/reviews/problem",
	})
	RegisterRead(Read{
		App: "reviews", Name: "published", Construct: "reviewsPublishedForProduct", Kind: KindBuiltin,
		Fields: []Field{{Name: "productHandle", Required: true, MaxLength: 200}},
	})
	exec := &recordingExecutor{}
	return newHandler(exec), exec
}

// formRequest is a form post as a browser sends it from the site's own page.
func formRequest(target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "https://"+testHost+target, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", "https://"+testHost)
	req.RemoteAddr = testPeer
	return req
}

func readRequest(target string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "https://"+testHost+target, nil)
	req.RemoteAddr = testPeer
	return req
}

func serve(h Handler, site Site, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.Serve(rec, req, site)
	return rec
}

func post(h Handler, site Site, target, body string) *httptest.ResponseRecorder {
	return serve(h, site, formRequest(target, strings.NewReader(body)))
}

func get(h Handler, site Site, target string) *httptest.ResponseRecorder {
	return serve(h, site, readRequest(target))
}

// assertRedirect holds a form's answer: a 303, because the reply to a post
// must be fetched with GET, to the declared page with the reason if any, and
// never kept by a cache.
func assertRedirect(t *testing.T, rec *httptest.ResponseRecorder, path, reason string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
	}
	want := path
	if reason != "" {
		want += "?reason=" + reason
	}
	if loc := rec.Header().Get("Location"); loc != want {
		t.Fatalf("Location = %q, want %q", loc, want)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store on every form answer", cc)
	}
}

// assertPlainNotFound holds what every other /_memql/ path gets from the
// sites node: a plain 404, kept by no cache, naming no refusal.
func assertPlainNotFound(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if got := rec.Header().Get(refusalHeader); got != "" {
		t.Fatalf("%s = %q, want none: a refusal header tells a prober the surface exists", refusalHeader, got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Body.String(); got != "404 page not found\n" {
		t.Fatalf("body = %q, want the plain 404", got)
	}
}

// assertRefused holds a refusal page of kind k.
func assertRefused(t *testing.T, rec *httptest.ResponseRecorder, k refusalPage) {
	t.Helper()
	if rec.Code != k.status {
		t.Fatalf("status = %d, want %d", rec.Code, k.status)
	}
	if got := rec.Header().Get(refusalHeader); got != k.code {
		t.Fatalf("%s = %q, want %q", refusalHeader, got, k.code)
	}
	if got := rec.Body.String(); got != document(k) {
		t.Fatalf("body is not the %s page: %q", k.code, got)
	}
}

// A surface path is exactly two segments after its prefix, each a name an app
// or a route can have: a third is a route the registry can never name.
func TestASurfacePathTakesExactlyTwoSegments(t *testing.T) {
	type want struct{ form, ok bool }
	for p, w := range map[string]want{
		"/_memql/forms/reviews/review":                     {true, true},
		"/_memql/reads/reviews/published":                  {false, true},
		"/_memql/reads/a/b":                                {false, true},
		"/_memql/forms/reviews/" + strings.Repeat("a", 40): {true, true},
		"/_memql/forms/reviews":                            {},
		"/_memql/forms/reviews/review/extra":               {},
		"/_memql/forms/":                                   {},
		"/_memql/forms/reviews/":                           {},
		"/_memql/forms//review":                            {},
		"/_memql/forms":                                    {},
		"/_memql/ws":                                       {},
		"/_memql/sandbox/enter":                            {},
		"/_memql/formsx/reviews/review":                    {},
		"/forms/reviews/review":                            {},
		"/_memql/forms/Reviews/review":                     {},
		"/_memql/forms/reviews/re-view":                    {},
		"/_memql/forms/reviews/re.view":                    {},
		"/_memql/forms/9reviews/review":                    {},
		"/_memql/forms/reviews/review\n":                   {},
		"/_memql/forms/reviews/" + strings.Repeat("a", 41): {},
	} {
		form, ok := IsSurfacePath(p)
		if form != w.form || ok != w.ok {
			t.Errorf("IsSurfacePath(%q) = %v, %v; want %v, %v", p, form, ok, w.form, w.ok)
		}
	}
}

// An undeclared route is the plain 404 and runs nothing: the shape a disabled
// app takes, since its declarations are never made.
func TestAnUndeclaredRouteExecutesNothing(t *testing.T) {
	h, exec := fixture(t)
	site := readySite()
	assertPlainNotFound(t, post(h, site, "/_memql/forms/reviews/nosuchform", "body=nice"))
	assertPlainNotFound(t, get(h, site, "/_memql/reads/reviews/nosuchread?productHandle=boot"))
	// A form's name is no read, and a read's is no form.
	assertPlainNotFound(t, get(h, site, "/_memql/reads/reviews/review?productHandle=boot"))
	assertPlainNotFound(t, post(h, site, "/_memql/forms/reviews/published", "productHandle=boot"))
	// Not a surface path at all.
	assertPlainNotFound(t, post(h, site, reviewForm+"/extra", goodReview))
	exec.assertNothingRan(t)
}

// The declared routes are what the surface is: once the declaration is gone,
// so is the route.
func TestTheSurfaceIsExactlyWhatIsDeclared(t *testing.T) {
	h, exec := fixture(t)
	ResetForTest()
	assertPlainNotFound(t, post(h, readySite(), reviewForm, goodReview))
	assertPlainNotFound(t, get(h, readySite(), publishedRead))
	exec.assertNothingRan(t)
}

// Off is the plain 404, not a refusal: a site that has not turned the surface
// on must look as if it has no such path, so its answer is the one an
// undeclared route gets, whatever else is wrong with the request.
func TestTheSurfaceIsOffUnlessTheSiteTurnsItOn(t *testing.T) {
	h, exec := fixture(t)
	off := readySite()
	off.Enabled = false
	assertPlainNotFound(t, post(h, off, reviewForm, goodReview))
	assertPlainNotFound(t, get(h, off, publishedRead))
	assertPlainNotFound(t, post(h, Site{ID: "site1"}, reviewForm, goodReview))
	assertPlainNotFound(t, get(h, off, reviewForm))

	declared := post(h, off, reviewForm, goodReview)
	undeclared := post(h, readySite(), "/_memql/forms/reviews/nosuchform", goodReview)
	if !reflect.DeepEqual(declared.Header(), undeclared.Header()) || declared.Body.String() != undeclared.Body.String() {
		t.Fatalf("an off site's route answers %v %q, an undeclared route %v %q: a prober can tell them apart",
			declared.Header(), declared.Body, undeclared.Header(), undeclared.Body)
	}
	exec.assertNothingRan(t)
}

// A site with no owner has nobody on whose record what its forms make would
// stay, so the surface is refused.
func TestUnownedSiteAnswers404(t *testing.T) {
	for _, owner := range []string{"", "  "} {
		h, exec := fixture(t)
		site := readySite()
		site.OwnerUserID = owner
		assertRefused(t, post(h, site, reviewForm, goodReview), notAvailable)
		assertRefused(t, get(h, site, publishedRead), notAvailable)
		exec.assertNothingRan(t)
	}
}

// A site with no store in force is refused on every host before any construct
// runs: a row written with no store is one no storefront read can ever scope
// to, and on a sandbox host only the preview binding's store is in force.
func TestASiteWithoutAStoreIsRefused(t *testing.T) {
	sandbox := readySite()
	sandbox.Sandbox, sandbox.StoreID = true, ""
	production := readySite()
	production.StoreID = ""
	for name, site := range map[string]Site{"sandbox": sandbox, "production": production} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			assertRefused(t, post(h, site, reviewForm, goodReview), notAvailable)
			assertRefused(t, get(h, site, publishedRead), notAvailable)
			exec.assertNothingRan(t)
		})
	}
}

// A GET must never write: link scanners and prefetchers follow links. A form
// takes POST and nothing else.
func TestAFormRouteRefusesGet(t *testing.T) {
	h, exec := fixture(t)
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions} {
		req := formRequest(reviewForm, strings.NewReader(goodReview))
		req.Method = method
		assertRefused(t, serve(h, readySite(), req), notAvailable)
	}
	exec.assertNothingRan(t)
}

// A read takes GET and nothing else.
func TestAReadRouteRefusesPost(t *testing.T) {
	h, exec := fixture(t)
	for _, method := range []string{http.MethodPost, http.MethodHead, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions} {
		req := formRequest(publishedRead, strings.NewReader("productHandle=boot"))
		req.Method = method
		assertRefused(t, serve(h, readySite(), req), notAvailable)
	}
	exec.assertNothingRan(t)
}

// A form post must come from the site's own pages, as the browser says. The
// rule is net/http's CrossOriginProtection: Sec-Fetch-Site when the browser
// sends it, else Origin against the request's host. A sandbox page sends no
// referrer, so a browser posts its native form with Origin: null, and with
// Sec-Fetch-Site: same-origin beside it.
func TestCrossOriginFormPostsAreRefused(t *testing.T) {
	type headers struct{ fetchSite, origin string }
	request := func(hd headers) *http.Request {
		req := formRequest(reviewForm, strings.NewReader(goodReview))
		req.Header.Del("Sec-Fetch-Site")
		req.Header.Del("Origin")
		if hd.fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", hd.fetchSite)
		}
		if hd.origin != "" {
			req.Header.Set("Origin", hd.origin)
		}
		return req
	}
	for name, hd := range map[string]headers{
		"cross-site":                            {fetchSite: "cross-site"},
		"same-site":                             {fetchSite: "same-site"},
		"another origin and no Sec-Fetch-Site":  {origin: "https://elsewhere.example"},
		"a null origin and no Sec-Fetch-Site":   {origin: "null"},
		"cross-site with the site's own origin": {fetchSite: "cross-site", origin: "https://" + testHost},
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			h, exec := fixture(t)
			assertRefused(t, serve(h, readySite(), request(hd)), crossOrigin)
			exec.assertNothingRan(t)
		})
	}
	for name, hd := range map[string]headers{
		"same-origin with a null origin":            {fetchSite: "same-origin", origin: "null"},
		"the request's own origin, no fetch site":   {origin: "https://" + testHost},
		"neither header, as a non-browser posts":    {},
		"same-origin with the request's own origin": {fetchSite: "same-origin", origin: "https://" + testHost},
	} {
		t.Run("reaches: "+name, func(t *testing.T) {
			h, exec := fixture(t)
			assertRedirect(t, serve(h, readySite(), request(hd)), "/reviews/thanks", "")
			exec.only(t)
		})
	}
}

// unreadBody fails the test if anything reads it.
type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("the body was read")
	return 0, io.EOF
}

// chunked is a form post of body with no Content-Length, as a chunked body
// arrives.
func chunked(target, body string) *http.Request {
	req := formRequest(target, io.MultiReader(strings.NewReader(body)))
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	return req
}

// The cap is enforced twice, and each answers a different question: an honest
// Content-Length over it is refused before a byte is read, and a body that
// grows past it while it is read is refused when it does.
func TestOversizeBodies(t *testing.T) {
	t.Setenv(maxBodyBytesEnv, "")
	t.Run("an honest Content-Length over the cap", func(t *testing.T) {
		h, exec := fixture(t)
		req := formRequest(reviewForm, unreadBody{t})
		req.ContentLength = 65537
		assertRefused(t, serve(h, readySite(), req), tooLarge)
		exec.assertNothingRan(t)
	})
	t.Run("a chunked body that grows past the cap", func(t *testing.T) {
		h, exec := fixture(t)
		prefix := "productHandle=boot&body="
		req := chunked(reviewForm, prefix+strings.Repeat("x", 65537-len(prefix)))
		assertRedirect(t, serve(h, readySite(), req), "/reviews/problem", "too_large")
		exec.assertNothingRan(t)
	})
	t.Run("a body at the cap is read", func(t *testing.T) {
		h, exec := fixture(t)
		prefix := goodReview + "&padding="
		req := chunked(reviewForm, prefix+strings.Repeat("x", 65536-len(prefix)))
		assertRedirect(t, serve(h, readySite(), req), "/reviews/thanks", "")
		exec.only(t)
	})
}

// The refusals that come before the limit spend none of it: a flood of posts
// that are refused anyway must not use up a visitor's budget.
func TestRefusalsBeforeTheLimitSpendNothing(t *testing.T) {
	h, exec := fixture(t)
	h.Limits = NewLimits(1, 1)
	site := readySite()

	wrongMethod := readRequest(reviewForm)
	assertRefused(t, serve(h, site, wrongMethod), notAvailable)
	crossSite := formRequest(reviewForm, strings.NewReader(goodReview))
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	assertRefused(t, serve(h, site, crossSite), crossOrigin)
	oversize := formRequest(reviewForm, unreadBody{t})
	oversize.ContentLength = 1 << 20
	assertRefused(t, serve(h, site, oversize), tooLarge)
	readByPost := formRequest(publishedRead, strings.NewReader(""))
	assertRefused(t, serve(h, site, readByPost), notAvailable)

	assertRedirect(t, post(h, site, reviewForm, goodReview), "/reviews/thanks", "")
	if rec := get(h, site, publishedRead); rec.Code != http.StatusOK {
		t.Fatalf("the read answered %d after refusals that come before the limit", rec.Code)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("executed %v, want the post and the read", exec.calls)
	}
}

// Posts are limited per site and client address, and reads keep a budget of
// their own: a page that reads a lot never uses up a visitor's posts.
func TestFormsAreRateLimitedPerSiteAndAddress(t *testing.T) {
	h, exec := fixture(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h.Limits = NewLimits(defaultFormRate, 2)
	h.Now = func() time.Time { return now }
	site := readySite()

	allowed := 0
	var last *httptest.ResponseRecorder
	for i := 0; i < defaultFormRate+3; i++ {
		last = post(h, site, reviewForm, goodReview)
		if last.Code == http.StatusSeeOther {
			allowed++
		}
	}
	if allowed != defaultFormRate {
		t.Fatalf("allowed %d posts, want exactly the burst of %d", allowed, defaultFormRate)
	}
	assertRefused(t, last, rateLimited)
	if len(exec.calls) != defaultFormRate {
		t.Fatalf("executed %d calls, want %d: a refused post must not reach the construct",
			len(exec.calls), defaultFormRate)
	}

	for i := 0; i < 2; i++ {
		if rec := get(h, site, publishedRead); rec.Code != http.StatusOK {
			t.Fatalf("read %d answered %d after the posts spent their own budget", i+1, rec.Code)
		}
	}
	assertRefused(t, get(h, site, publishedRead), rateLimited)

	other := site
	other.ID = "site2"
	assertRedirect(t, post(h, other, reviewForm, goodReview), "/reviews/thanks", "")
	elsewhere := formRequest(reviewForm, strings.NewReader(goodReview))
	elsewhere.RemoteAddr = "198.51.100.99:40000"
	assertRedirect(t, serve(h, site, elsewhere), "/reviews/thanks", "")

	now = now.Add(time.Minute)
	assertRedirect(t, post(h, site, reviewForm, goodReview), "/reviews/thanks", "")
}

// A form's body is application/x-www-form-urlencoded, as a plain HTML form
// posts it, and nothing else: a body in another encoding is not read, so a
// form whose fields are all optional never runs with none of them.
func TestAFormBodyIsURLEncodedOnly(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{App: "notes", Name: "note", Construct: "leaveNote",
		Fields:     []Field{{Name: "note", MaxLength: 200}},
		RedirectOK: "/notes/thanks", RedirectError: "/notes/problem"})
	for _, contentType := range []string{"", "text/plain", "multipart/form-data; boundary=x",
		"application/json", "application/x-www-form-urlencoded; charset"} {
		exec := &recordingExecutor{}
		req := formRequest("/_memql/forms/notes/note", strings.NewReader("note=hi"))
		req.Header.Set("Content-Type", contentType)
		assertRedirect(t, serve(newHandler(exec), readySite(), req), "/notes/problem", "invalid")
		exec.assertNothingRan(t)
	}
	exec := &recordingExecutor{}
	req := formRequest("/_memql/forms/notes/note", strings.NewReader("note=hi"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	assertRedirect(t, serve(newHandler(exec), readySite(), req), "/notes/thanks", "")
	if call := exec.only(t); !strings.Contains(call, `note: "hi"`) {
		t.Fatalf("the note did not reach the construct: %q", call)
	}
}

// A form's fields come from its body. A value in the query string of a post
// is no field, whatever its name.
func TestAFormTakesItsFieldsFromTheBodyOnly(t *testing.T) {
	h, exec := fixture(t)
	assertRedirect(t, post(h, readySite(), reviewForm+"?productHandle=fromQuery&authorName=fromQuery", goodReview),
		"/reviews/thanks", "")
	if call := exec.only(t); strings.Contains(call, "fromQuery") {
		t.Fatalf("a value from the query string reached the construct: %q", call)
	}
	assertRedirect(t, post(h, readySite(), reviewForm+"?productHandle=boot", "body=nice"),
		"/reviews/problem", "invalid")
}

// What reaches a construct is exactly what the declaration allows: an
// undeclared field never does, and a posted value under a stamped name never
// replaces the stamp.
func TestUndeclaredFieldsNeverReachTheConstruct(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{App: "news", Name: "signup", Construct: "subscribe",
		Fields:     []Field{{Name: "email", Required: true, MaxLength: 320, Format: FormatEmail}},
		RedirectOK: "/news/thanks", RedirectError: "/news/problem"})
	exec := &recordingExecutor{}
	h := newHandler(exec)
	site := readySite()

	assertRedirect(t, post(h, site, "/_memql/forms/news/signup", "email=a%40b.co&role=owner&storeId=forged"),
		"/news/thanks", "")
	call := exec.only(t)
	for _, want := range []string{"a@b.co", site.StoreID} {
		if !strings.Contains(call, want) {
			t.Errorf("the statement %q does not carry %q", call, want)
		}
	}
	for _, unwanted := range []string{"role", "forged"} {
		if strings.Contains(call, unwanted) {
			t.Errorf("the statement %q carries %q", call, unwanted)
		}
	}

	t.Run("no stamped name is taken from a form or a read", func(t *testing.T) {
		RegisterForm(Form{App: "news", Name: "assent", Construct: "assent", Kind: KindBuiltin,
			Fields:         []Field{{Name: "email", Required: true, MaxLength: 320, Format: FormatEmail}},
			AcceptsAccount: true, Evidence: true,
			RedirectOK: "/news/thanks", RedirectError: "/news/problem"})
		RegisterRead(Read{App: "news", Name: "issues", Construct: "newsIssues", Kind: KindQuery,
			Fields: []Field{{Name: "topic", MaxLength: 40}}})
		forged := url.Values{}
		for name := range reserved {
			forged.Set(name, "forged")
		}
		exec := &recordingExecutor{}
		h := newHandler(exec)
		assertRedirect(t, post(h, site, "/_memql/forms/news/assent", "email=a%40b.co&"+forged.Encode()),
			"/news/thanks", "")
		forged.Set("topic", "boots")
		if rec := get(h, site, "/_memql/reads/news/issues?"+forged.Encode()); rec.Code != http.StatusOK {
			t.Fatalf("the read answered %d", rec.Code)
		}
		if len(exec.calls) != 2 {
			t.Fatalf("executed %v, want the form and the read", exec.calls)
		}
		for _, call := range exec.calls {
			if strings.Contains(call, "forged") {
				t.Errorf("a posted value under a stamped name reached the construct: %q", call)
			}
			for _, stamp := range []string{`storeId: "store-live"`, `siteId: "site1"`} {
				if !strings.Contains(call, stamp) {
					t.Errorf("the statement %q does not carry the stamp %s", call, stamp)
				}
			}
		}
		if !strings.Contains(exec.calls[0], `accountId: "acct-merchant"`) {
			t.Errorf("the form's statement %q does not carry the site's account", exec.calls[0])
		}
		if !strings.Contains(exec.calls[1], `topic: "boots"`) {
			t.Errorf("the read's statement %q does not carry its declared field", exec.calls[1])
		}
	})
}

// An undeclared input is dropped, not refused: a browser posts what the page
// contains, and a hidden token or a stray input must not turn every
// submission into an error.
func TestAnUndeclaredInputIsDropped(t *testing.T) {
	h, exec := fixture(t)
	assertRedirect(t, post(h, readySite(), reviewForm, goodReview+"&csrf=abc&storeId=store-somebody-elses"),
		"/reviews/thanks", "")
	call := exec.only(t)
	if strings.Contains(call, "csrf") {
		t.Fatal("an undeclared input reached the construct")
	}
	if !strings.Contains(call, `storeId: "store-live"`) || strings.Contains(call, "store-somebody-elses") {
		t.Fatalf("a posted storeId overrode the stamp: %q", call)
	}
}

// A declared field that fails its own rule is refused: that is the
// declaration's contract broken, and the visitor can fix it. A value that is
// not UTF-8 text, or that carries a NUL, is refused the same way, before
// anything runs: the renderer would put a replacement character where the
// bytes were, and a NUL is a byte no stored text can hold.
func TestADeclaredFieldThatFailsItsRuleIsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"missing required": "body=nice",
		"over max length":  "productHandle=boot&body=" + strings.Repeat("x", 4001),
		"not a number":     "productHandle=boot&body=nice&rating=five",
		"blank required":   "productHandle=&body=nice",
		"a malformed body": "productHandle=boot&body=%zz",
		"not UTF-8":        "productHandle=boot&body=nice%FF",
		"a NUL":            "productHandle=boot&body=ni%00ce",
		"an optional NUL":  "productHandle=boot&body=nice&authorName=S%00m",
	} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			assertRedirect(t, post(h, readySite(), reviewForm, body), "/reviews/problem", "invalid")
			exec.assertNothingRan(t)
		})
	}
	t.Run("a read", func(t *testing.T) {
		h, exec := fixture(t)
		for _, target := range []string{
			"/_memql/reads/reviews/published",
			"/_memql/reads/reviews/published?productHandle=" + strings.Repeat("x", 201),
			"/_memql/reads/reviews/published?productHandle=boot%FF",
			"/_memql/reads/reviews/published?productHandle=bo%00ot",
		} {
			rec := get(h, readySite(), target)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"invalid"}` {
				t.Fatalf("%s answered %d %s, want 400 {\"error\":\"invalid\"}", target, rec.Code, rec.Body)
			}
		}
		exec.assertNothingRan(t)
	})
}

// A good post: the declared fields reach the construct, the stamps are added,
// and the call is written with its keyword.
func TestAGoodPostReachesItsConstruct(t *testing.T) {
	h, exec := fixture(t)
	rec := post(h, readySite(), reviewForm, "productHandle=boot&body=Great+boots&rating=5&authorName=Sam")
	assertRedirect(t, rec, "/reviews/thanks", "")
	call := exec.only(t)
	if !strings.HasPrefix(call, "builtin submitReview(") {
		t.Fatalf("call %q is not the declared builtin", call)
	}
	for _, want := range []string{
		`authorName: "Sam"`, `body: "Great boots"`, `productHandle: "boot"`, "rating: 5",
		`siteId: "site1"`, `storeId: "store-live"`, `submissionId: "`,
	} {
		if !strings.Contains(call, want) {
			t.Errorf("call %q does not contain %q", call, want)
		}
	}
	asNobody(t, "the form", exec.ctxs[0], "acct-merchant")
}

// asNobody fails the test unless ctx is what a visitor's post or read runs
// under: nobody is signed in, whoever else the context has a name for, the
// call is a client's, and it acts in the site's account.
func asNobody(t *testing.T, what string, ctx context.Context, account string) {
	t.Helper()
	ac, _ := auth.AccessFromContext(ctx)
	if !ac.IsAnonymousActor() || auth.ActorFromContext(ctx) != "" {
		t.Errorf("%s runs as %+v, by the token %q, want nobody", what, ac, auth.ActorFromContext(ctx))
	}
	if auth.OriginFromContext(ctx) != auth.OriginClient {
		t.Errorf("%s runs with origin %v, want a client's", what, auth.OriginFromContext(ctx))
	}
	if got, stated := auth.CallAccountFromContext(ctx); got != account || stated != (account != "") {
		t.Errorf("%s acts in account %q (%v), want %q", what, got, stated, account)
	}
}

var submissionID = regexp.MustCompile(`submissionId: "([^"]*)"`)

// One submission, one id: each post is stamped with a new one, and a read is
// stamped with none.
func TestEachFormPostHasASubmissionIdOfItsOwn(t *testing.T) {
	h, exec := fixture(t)
	post(h, readySite(), reviewForm, goodReview)
	post(h, readySite(), reviewForm, goodReview)
	get(h, readySite(), publishedRead)
	if len(exec.calls) != 3 {
		t.Fatalf("executed %v, want two posts and a read", exec.calls)
	}
	first, second := submissionID.FindStringSubmatch(exec.calls[0]), submissionID.FindStringSubmatch(exec.calls[1])
	if first == nil || second == nil || first[1] == "" || first[1] == second[1] {
		t.Fatalf("submission ids %q and %q, want two different ones", first, second)
	}
	if strings.Contains(exec.calls[2], "submissionId") {
		t.Fatalf("a read was stamped with a submission id: %q", exec.calls[2])
	}
}

// The store is the one the site's binding in force holds, as the sites node
// hands it over: on a sandbox host, the preview binding's, so a row written
// while previewing is invisible to every live read.
func TestTheStoreInForceIsStamped(t *testing.T) {
	h, exec := fixture(t)
	sandbox := readySite()
	sandbox.Sandbox, sandbox.StoreID = true, "store-dev"
	assertRedirect(t, post(h, sandbox, reviewForm, goodReview), "/reviews/thanks", "")
	if rec := get(h, sandbox, publishedRead); rec.Code != http.StatusOK {
		t.Fatalf("the read answered %d", rec.Code)
	}
	for _, call := range exec.calls {
		if !strings.Contains(call, `storeId: "store-dev"`) || strings.Contains(call, "store-live") {
			t.Fatalf("call %q does not carry the preview store alone", call)
		}
	}
}

// A construct runs as nobody, in the site's account, and never with internal
// origin, which would put every server-only construct within reach of a public
// form. The site a form's construct may act for is on its context, for that
// construct alone, and a read's likewise.
func TestAConstructRunsAsNobody(t *testing.T) {
	for name, arrives := range map[string]func(context.Context) context.Context{
		"a plain request":                          func(ctx context.Context) context.Context { return ctx },
		"a request whose context arrived internal": auth.ContextWithInternalOrigin,
		"a request that names somebody signed in": func(ctx context.Context) context.Context {
			return auth.ContextWithUserActor(ctx, "user-merchant")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			site := readySite()
			form := formRequest(reviewForm, strings.NewReader(goodReview))
			read := readRequest(publishedRead)
			form, read = form.WithContext(arrives(form.Context())), read.WithContext(arrives(read.Context()))
			assertRedirect(t, serve(h, site, form), "/reviews/thanks", "")
			if rec := serve(h, site, read); rec.Code != http.StatusOK {
				t.Fatalf("the read answered %d", rec.Code)
			}
			if len(exec.ctxs) != 2 {
				t.Fatalf("executed %v, want the form and the read", exec.calls)
			}
			for i, kind := range []string{"the form", "the read"} {
				asNobody(t, kind, exec.ctxs[i], site.AccountID)
			}
			if got, ok := FormSite(exec.ctxs[0], "submitReview"); !ok || got != site {
				t.Errorf("the form's construct is told of the site %+v (%v), want %+v", got, ok, site)
			}
			if got, ok := FormSite(exec.ctxs[0], "anotherConstruct"); ok {
				t.Errorf("another construct is told of the site %+v", got)
			}
			if got, ok := FormSite(exec.ctxs[1], "reviewsPublishedForProduct"); ok {
				t.Errorf("a read passes for a form's post, on the site %+v", got)
			}
			if got, ok := ReadSite(exec.ctxs[1]); !ok || got != site {
				t.Errorf("the read's construct is told of the site %+v (%v), want %+v", got, ok, site)
			}
			if got, ok := ReadSite(exec.ctxs[0]); ok {
				t.Errorf("a form's post passes for a read, on the site %+v", got)
			}
		})
	}
}

// The site's account, in whichever spelling the row holds it, and none when
// the site has none.
func TestAConstructActsInTheSitesAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		stored, want string
	}{
		"bare":                   {"acct-merchant", "acct-merchant"},
		"canonical":              {"v1:accounts:account:acct-merchant", "acct-merchant"},
		"the primary account":    {"self", "self"},
		"a site with no account": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			site := readySite()
			site.AccountID = tc.stored
			post(h, site, reviewForm, goodReview)
			get(h, site, publishedRead)
			if len(exec.ctxs) != 2 {
				t.Fatalf("executed %v, want the form's write and the read", exec.calls)
			}
			for i, kind := range []string{"the form's write", "the read"} {
				asNobody(t, kind, exec.ctxs[i], tc.want)
			}
		})
	}
}

// Nothing the request sent can name the account: a form field or a query
// parameter of that name is an undeclared input, and dropped.
func TestAVisitorCannotNameTheAccount(t *testing.T) {
	h, exec := fixture(t)
	post(h, readySite(), reviewForm, goodReview+"&accountId=acct-somebody-elses")
	call := exec.only(t)
	if got, _ := auth.CallAccountFromContext(exec.ctxs[0]); got != "acct-merchant" {
		t.Fatalf("a posted accountId placed the write in %q", got)
	}
	if strings.Contains(call, "accountId") {
		t.Fatalf("an undeclared accountId reached the construct: %q", call)
	}
}

// accountForm declares a form whose construct asks for the site's account,
// beside the fixture's review form, which does not.
func accountForm() {
	RegisterForm(Form{
		App: "trade", Name: "apply", Construct: "submitTradeApplication",
		Fields:         []Field{{Name: "company", Required: true, MaxLength: 200}},
		AcceptsAccount: true,
		RedirectOK:     "/trade/thanks", RedirectError: "/trade/problem",
	})
}

// The site's account is stamped into the arguments of a form that asks for
// it, as its store and its id are, so the rows its construct writes carry the
// account whose people may read them.
func TestTheHandlerStampsTheSitesAccountIntoAFormThatAcceptsIt(t *testing.T) {
	h, exec := fixture(t)
	accountForm()
	site := readySite()
	site.AccountID = "acct-north"
	assertRedirect(t, post(h, site, "/_memql/forms/trade/apply", "company=Example+Ltd"), "/trade/thanks", "")
	if call := exec.only(t); !strings.Contains(call, `accountId: "acct-north"`) {
		t.Fatalf("the site's account was not stamped into a form that asks for it: %q", call)
	}
}

// A form that does not ask is handed none, whatever the site's account; the
// account it acts in is on the context either way.
func TestAFormThatDoesNotAskForTheAccountIsHandedNone(t *testing.T) {
	h, exec := fixture(t)
	site := readySite()
	site.AccountID = "acct-north"
	post(h, site, reviewForm, goodReview)
	if call := exec.only(t); strings.Contains(call, "accountId") {
		t.Fatalf("a form that does not ask was handed an accountId: %q", call)
	}
	if got, _ := auth.CallAccountFromContext(exec.ctxs[0]); got != "acct-north" {
		t.Fatalf("the construct acts in account %q, want the site's", got)
	}
}

// A posted accountId loses to the site's: it is not a declared field, so it is
// dropped, and the stamp is written after the declared fields, so it could
// not win if it got that far.
func TestAFormCannotSupplyItsOwnAccountId(t *testing.T) {
	h, exec := fixture(t)
	accountForm()
	site := readySite()
	site.AccountID = "acct-north"
	post(h, site, "/_memql/forms/trade/apply", "company=Example+Ltd&accountId=acct-other")
	call := exec.only(t)
	if strings.Contains(call, "acct-other") {
		t.Fatalf("a posted accountId reached the construct: %q", call)
	}
	if !strings.Contains(call, `accountId: "acct-north"`) {
		t.Fatalf("the site's account was not stamped: %q", call)
	}
}

// sandboxForm declares a form whose construct asks which host it was posted
// on, beside the fixture's review form, which does not.
func sandboxForm() {
	RegisterForm(Form{
		App: "letters", Name: "join", Construct: "lettersJoin", Kind: KindBuiltin,
		Fields:         []Field{{Name: "email", Required: true, MaxLength: 254}},
		AcceptsSandbox: true,
		RedirectOK:     "/letters/thanks", RedirectError: "/letters/problem",
	})
}

// onSandbox is readySite as its sandbox host finds it: the store in force is
// the preview binding's.
func onSandbox() Site {
	site := readySite()
	site.Sandbox, site.StoreID = true, "store-dev"
	return site
}

// A form that asks is told which host it was posted on, as the argument
// sandbox: true on the site's sandbox host, false on any other, so its
// construct can keep what a test of the site writes apart from what the
// site's visitors write. What the visitor posts under the name plays no part:
// it is not a declared field, so it is dropped, and the stamp is written after
// the declared fields.
func TestTheHandlerTellsAFormThatAsksWhetherItWasPostedOnTheSandbox(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		site             Site
	}{
		{"the sandbox host", "email=a%40example.test", "sandbox: true", onSandbox()},
		{"the live host", "email=a%40example.test", "sandbox: false", readySite()},
		{"the live host, the visitor saying sandbox", "email=a%40example.test&sandbox=true", "sandbox: false", readySite()},
		{"the sandbox host, the visitor saying not", "email=a%40example.test&sandbox=false", "sandbox: true", onSandbox()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, exec := fixture(t)
			sandboxForm()
			assertRedirect(t, post(h, tc.site, "/_memql/forms/letters/join", tc.body), "/letters/thanks", "")
			call := exec.only(t)
			if strings.Count(call, "sandbox:") != 1 || !strings.Contains(call, tc.want) {
				t.Fatalf("the form was handed %q, want %s and no other sandbox", call, tc.want)
			}
		})
	}
}

// A form that does not ask is handed no sandbox argument on either host, even
// when the visitor posts one.
func TestAFormThatDoesNotAskForTheSandboxIsHandedNone(t *testing.T) {
	for name, site := range map[string]Site{"the sandbox host": onSandbox(), "the live host": readySite()} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			sandboxForm()
			post(h, site, reviewForm, goodReview+"&sandbox=true")
			if call := exec.only(t); strings.Contains(call, "sandbox") {
				t.Fatalf("a form that does not ask was handed a sandbox: %q", call)
			}
		})
	}
}

// evidenceFixture declares one form that asks for evidence and one that does
// not.
func evidenceFixture(t *testing.T) (Handler, *recordingExecutor) {
	t.Helper()
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterForm(Form{
		App: "wholesale", Name: "acceptance", Construct: "wholesaleAcceptTerms", Kind: KindBuiltin,
		Fields: []Field{
			{Name: "signedName", Required: true, MaxLength: 120},
			{Name: "acceptTerms", Required: true, MaxLength: 8, Enum: []string{"on"}},
			{Name: "termsSha256", Required: true, MaxLength: 64, Format: FormatSHA256},
		},
		Evidence:   true,
		RedirectOK: "/wholesale/accepted", RedirectError: "/wholesale/link-problem",
	})
	RegisterForm(Form{
		App: "reviews", Name: "review", Construct: "submitReview",
		Fields:     []Field{{Name: "body", Required: true, MaxLength: 4000}},
		RedirectOK: "/reviews/thanks", RedirectError: "/reviews/problem",
	})
	exec := &recordingExecutor{}
	return newHandler(exec), exec
}

const acceptanceForm = "/_memql/forms/wholesale/acceptance"

var acceptance = "signedName=A+Person&acceptTerms=on&termsSha256=" + strings.Repeat("a", 64)

// evidenceOf is the evidence the i'th statement ran with.
func evidenceOf(t *testing.T, exec *recordingExecutor, i int) Evidence {
	t.Helper()
	if len(exec.ctxs) <= i {
		t.Fatalf("executed %v, want a statement %d", exec.calls, i)
	}
	ev, ok := EvidenceFrom(exec.ctxs[i])
	if !ok {
		t.Fatalf("statement %d ran with no evidence", i)
	}
	return ev
}

// An evidence form carries the address the request is attributed to and what
// the browser sent, on the context the construct runs under and nowhere a
// form can reach: the right-most forwarded address, the one the hop in front
// wrote, never the caller's own claim to its left; the User-Agent cut to 512
// bytes.
func TestAnEvidenceFormCarriesTheClientAddressAndTheBrowserOnItsContext(t *testing.T) {
	h, exec := evidenceFixture(t)
	req := formRequest(acceptanceForm, strings.NewReader(acceptance+"&clientAddress=203.0.113.9&userAgent=forged"))
	req.RemoteAddr = "10.0.0.9:40000"
	req.Header.Set("X-Forwarded-For", "203.0.113.250, 198.51.100.7")
	req.Header.Set("User-Agent", strings.Repeat("a", 600))
	assertRedirect(t, serve(h, readySite(), req), "/wholesale/accepted", "")
	ev := evidenceOf(t, exec, 0)
	if ev.ClientAddress != "198.51.100.7" || ev.UserAgent != strings.Repeat("a", 512) {
		t.Fatalf("the evidence is %q and %d bytes, want 198.51.100.7 and 512 bytes", ev.ClientAddress, len(ev.UserAgent))
	}
	if call := exec.only(t); strings.Contains(call, "clientAddress") || strings.Contains(call, "forged") {
		t.Fatalf("a posted copy of the evidence reached the construct: %s", call)
	}
}

// A User-Agent cut mid-character is cut at the character before it.
func TestAnEvidenceUserAgentIsCutOnACharacterBoundary(t *testing.T) {
	h, exec := evidenceFixture(t)
	req := formRequest(acceptanceForm, strings.NewReader(acceptance))
	req.Header.Set("User-Agent", strings.Repeat("a", 511)+"é")
	serve(h, readySite(), req)
	if got := evidenceOf(t, exec, 0).UserAgent; got != strings.Repeat("a", 511) {
		t.Fatalf("the User-Agent was cut to %d bytes, want the 511 before the cut character", len(got))
	}
}

// A form that did not ask for evidence is given none.
func TestANonEvidenceFormIsGivenNoEvidence(t *testing.T) {
	h, exec := evidenceFixture(t)
	req := formRequest(reviewForm, strings.NewReader("body=nice"))
	req.Header.Set("User-Agent", "Example Browser/1.0")
	assertRedirect(t, serve(h, readySite(), req), "/reviews/thanks", "")
	exec.only(t)
	if ev, ok := EvidenceFrom(exec.ctxs[0]); ok {
		t.Fatalf("a form that asked for none carried evidence: %+v", ev)
	}
}

// The evidence address is an address in its canonical spelling or nothing:
// text that is not one is recorded as nothing, not as text, and not as the
// caller's claim from further left.
func TestAnEvidenceAddressIsAnAddressOrNothing(t *testing.T) {
	for name, tc := range map[string]struct{ forwarded, peer, want string }{
		"text and no peer address":          {"any text the caller likes", "not-an-address", ""},
		"a claim left of text, no peer":     {"203.0.113.250, any text the caller likes", "not-an-address", ""},
		"text with a peer address":          {"any text the caller likes", "198.51.100.8:40000", "198.51.100.8"},
		"an IPv4-mapped peer is IPv4":       {"", "[::ffff:198.51.100.9]:40000", "198.51.100.9"},
		"the right-most forwarded address":  {"203.0.113.250, 198.51.100.10", "10.0.0.9:40000", "198.51.100.10"},
		"a forwarded IPv4-mapped address":   {"::ffff:198.51.100.11", "10.0.0.9:40000", "198.51.100.11"},
		"no forwarded header: the peer":     {"", "198.51.100.12:40000", "198.51.100.12"},
		"a zoned forwarded entry: the peer": {"fe80::1%eth0", "198.51.100.13:40000", "198.51.100.13"},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec := evidenceFixture(t)
			req := formRequest(acceptanceForm, strings.NewReader(acceptance))
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			req.RemoteAddr = tc.peer
			assertRedirect(t, serve(h, readySite(), req), "/wholesale/accepted", "")
			if got := evidenceOf(t, exec, 0).ClientAddress; got != tc.want {
				t.Fatalf("the evidence address is %q, want %q", got, tc.want)
			}
		})
	}
}

// The limit counts the address the evidence records, so the two never
// disagree about who a visitor is: a different claim to the left of the
// forwarded address is the same visitor, and so is the same address spelled
// as IPv4-mapped.
func TestTheLimitCountsTheAddressTheEvidenceRecords(t *testing.T) {
	h, exec := evidenceFixture(t)
	h.Limits = NewLimits(1, 1)
	send := func(forwarded string) *httptest.ResponseRecorder {
		req := formRequest(acceptanceForm, strings.NewReader(acceptance))
		req.RemoteAddr = "10.0.0.9:40000"
		req.Header.Set("X-Forwarded-For", forwarded)
		return serve(h, readySite(), req)
	}
	assertRedirect(t, send("203.0.113.1, 198.51.100.7"), "/wholesale/accepted", "")
	assertRefused(t, send("203.0.113.2, 198.51.100.7"), rateLimited)
	assertRedirect(t, send("203.0.113.1, 198.51.100.8"), "/wholesale/accepted", "")
	assertRefused(t, send("::ffff:198.51.100.8"), rateLimited)
	if a, b := evidenceOf(t, exec, 0).ClientAddress, evidenceOf(t, exec, 1).ClientAddress; a != "198.51.100.7" || b != "198.51.100.8" {
		t.Fatalf("the evidence recorded %q and %q", a, b)
	}
}

// A construct's invalid is not forwarded: every undeclared code is failed, on
// a form and on a read alike.
func TestAConstructsInvalidIsStillFailed(t *testing.T) {
	h, exec := evidenceFixture(t)
	exec.err = fmt.Errorf("wholesale: %w", NewRefusal("invalid", "a box is not on"))
	assertRedirect(t, post(h, readySite(), acceptanceForm, acceptance), "/wholesale/link-problem", "failed")
	RegisterRead(Read{App: "wholesale", Name: "terms", Construct: "wholesaleTermsForLink", Kind: KindBuiltin,
		Fields: []Field{{Name: "requestToken", Required: true}}, Private: true})
	rec := get(h, readySite(), "/_memql/reads/wholesale/terms?requestToken=t")
	if rec.Code != http.StatusBadGateway || rec.Body.String() != `{"error":"failed"}` {
		t.Fatalf("the read answered %d %s, want 502 failed", rec.Code, rec.Body)
	}
}

// The handler refuses a box that is not on and a fingerprint that is not 64
// hexadecimal characters before the construct runs: the field rules are the
// declaration's, and the refusal is the surface's own invalid.
func TestTheHandlerRefusesABoxAndAFingerprintBeforeTheConstructRuns(t *testing.T) {
	for name, body := range map[string]string{
		"a box that is not on":   "signedName=A+Person&acceptTerms=yes&termsSha256=" + strings.Repeat("a", 64),
		"63 hex characters":      "signedName=A+Person&acceptTerms=on&termsSha256=" + strings.Repeat("a", 63),
		"64 characters, not hex": "signedName=A+Person&acceptTerms=on&termsSha256=" + strings.Repeat("g", 64),
	} {
		h, exec := evidenceFixture(t)
		rec := post(h, readySite(), acceptanceForm, body)
		if loc := rec.Header().Get("Location"); loc != "/wholesale/link-problem?reason=invalid" || len(exec.calls) != 0 {
			t.Fatalf("%s: redirected to %q after %d calls", name, loc, len(exec.calls))
		}
	}
	h, exec := evidenceFixture(t)
	assertRedirect(t, post(h, readySite(), acceptanceForm, acceptance), "/wholesale/accepted", "")
	exec.only(t)
}

// The handler refuses an address that is not one before the construct runs: a
// field declaring the email format is judged by the declaration, and the
// refusal is the surface's own invalid.
func TestTheHandlerRefusesAMalformedAddressBeforeTheConstructRuns(t *testing.T) {
	fixture := func() (Handler, *recordingExecutor) {
		t.Cleanup(ResetForTest)
		ResetForTest()
		RegisterForm(Form{
			App: "wholesale", Name: "application", Construct: "wholesaleSubmitApplication", Kind: KindBuiltin,
			Fields: []Field{
				{Name: "companyName", Required: true, MaxLength: 200},
				{Name: "applicantEmail", Required: true, MaxLength: 320, Format: FormatEmail},
			},
			RedirectOK: "/wholesale/thank-you", RedirectError: "/wholesale/problem",
		})
		exec := &recordingExecutor{}
		return newHandler(exec), exec
	}
	for _, email := range []string{"not+an+address", "a%40b%40example.com", "a+b%40example.com", "%40example.com", "a%40"} {
		h, exec := fixture()
		rec := post(h, readySite(), "/_memql/forms/wholesale/application", "companyName=Example+Co&applicantEmail="+email)
		if loc := rec.Header().Get("Location"); loc != "/wholesale/problem?reason=invalid" || len(exec.calls) != 0 {
			t.Errorf("%s: redirected to %q after %d calls", email, loc, len(exec.calls))
		}
	}
	h, exec := fixture()
	rec := post(h, readySite(), "/_memql/forms/wholesale/application",
		"companyName=Example+Co&applicantEmail=+someone%40example.com+")
	assertRedirect(t, rec, "/wholesale/thank-you", "")
	if call := exec.only(t); !strings.Contains(call, `applicantEmail: "someone@example.com"`) {
		t.Fatalf("the address did not reach the construct trimmed: %q", call)
	}
}

// A downstream refusal is a redirect, not a 500: the visitor sees the site's
// own page saying it did not go through.
func TestARefusedWriteRedirectsWithAReason(t *testing.T) {
	h, exec := fixture(t)
	exec.err = context.DeadlineExceeded
	assertRedirect(t, post(h, readySite(), reviewForm, goodReview), "/reviews/problem", "failed")
}

// refusalFixture declares a form and a read that name their refusals.
func refusalFixture(t *testing.T) (Handler, *recordingExecutor) {
	t.Helper()
	t.Cleanup(ResetForTest)
	ResetForTest()
	codes := []string{"link_expired", "link_used", "link_invalid"}
	RegisterForm(Form{
		App: "reviews", Name: "review", Construct: "reviewsSubmitFromLink", Kind: KindBuiltin,
		Fields: []Field{
			{Name: "requestToken", Required: true, MaxLength: 200},
			{Name: "productHandle", Required: true, MaxLength: 200},
			{Name: "body", Required: true, MaxLength: 4000},
		},
		RedirectOK: "/reviews/thank-you", RedirectError: "/reviews/problem",
		Refusals: codes,
	})
	RegisterRead(Read{
		App: "reviews", Name: "draft", Construct: "reviewsDraftForLink", Kind: KindBuiltin,
		Fields:   []Field{{Name: "requestToken", Required: true, MaxLength: 200}},
		Refusals: codes,
	})
	exec := &recordingExecutor{}
	return newHandler(exec), exec
}

const linkPost = "requestToken=t0k3n&productHandle=boot&body=nice"

// A refusal the form declared reaches the visitor by name, so the site's page
// can say what happened.
func TestADeclaredRefusalRedirectsWithItsOwnCode(t *testing.T) {
	h, exec := refusalFixture(t)
	exec.err = fmt.Errorf("reviews: %w", NewRefusal("link_expired", "expired 2026-11-01"))
	assertRedirect(t, post(h, readySite(), reviewForm, linkPost), "/reviews/problem", "link_expired")
}

// Anything undeclared is still failed, so an app cannot put an arbitrary error
// on a site's page.
func TestAnUndeclaredRefusalIsStillFailed(t *testing.T) {
	h, exec := refusalFixture(t)
	exec.err = NewRefusal("store_on_fire", "x")
	assertRedirect(t, post(h, readySite(), reviewForm, linkPost), "/reviews/problem", "failed")
}

func TestTheBuiltinFormIsCalledAsABuiltin(t *testing.T) {
	h, exec := refusalFixture(t)
	assertRedirect(t, post(h, readySite(), reviewForm, linkPost), "/reviews/thank-you", "")
	if call := exec.only(t); !strings.HasPrefix(call, "builtin reviewsSubmitFromLink(") {
		t.Fatalf("executed %q, want one builtin call", call)
	}
}

// A read answers a declared refusal as 422: the request was understood, and
// the answer is a reason the caller can act on, not a fault.
func TestAReadAnswersADeclaredRefusalAsJSON(t *testing.T) {
	h, exec := refusalFixture(t)
	exec.err = NewRefusal("link_used", "published")
	rec := get(h, readySite(), "/_memql/reads/reviews/draft?requestToken=t0k3n")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 for a refusal the caller can be told: %s", rec.Code, rec.Body)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "link_used" {
		t.Fatalf("body = %s, want {\"error\":\"link_used\"}", rec.Body)
	}
}

func TestAReadAnswersJSON(t *testing.T) {
	h, exec := fixture(t)
	rec := get(h, readySite(), publishedRead)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Body.String(); got != `{"data":[]}` {
		t.Fatalf("body = %s, want an empty data array", got)
	}
	call := exec.only(t)
	if !strings.HasPrefix(call, "builtin reviewsPublishedForProduct(") {
		t.Fatalf("executed %q", call)
	}
	for _, want := range []string{`productHandle: "boot"`, `siteId: "site1"`, `storeId: "store-live"`} {
		if !strings.Contains(call, want) {
			t.Errorf("the read %q does not carry %s", call, want)
		}
	}
	asNobody(t, "the read", exec.ctxs[0], "acct-merchant")
}

// Execute answers an envelope whose output is unexported. A plain map fake
// could not catch the envelope encoded whole, which yields its bookkeeping and
// loses every row.
func TestAReadSerializesEngineOutputRows(t *testing.T) {
	for _, tc := range []struct {
		name        string
		kind        string
		nodes       []memorynodes.MemoryNode // of a builtin
		output      any                      // of a query
		wantRows    int
		wantPayload string
		wantQuery   bool
	}{
		{
			name: "builtin hidden reviews", kind: KindBuiltin,
			nodes: []memorynodes.MemoryNode{{
				ID: "published", Concept: "v1:reviews:published",
				Payload: json.RawMessage(`{"productHandle":"boot","reviews":[],"count":0}`),
			}},
			wantRows: 1, wantPayload: `{"productHandle":"boot","reviews":[],"count":0}`,
		},
		{
			name: "builtin populated public projection", kind: KindBuiltin,
			nodes: []memorynodes.MemoryNode{{
				ID: "published", Concept: "v1:reviews:published",
				Payload: json.RawMessage(`{"productHandle":"boot","reviews":[{"id":"review1","title":"Comfortable","body":"Fits well","authorName":"A visitor"}],"count":1}`),
			}},
			wantRows:    1,
			wantPayload: `{"productHandle":"boot","reviews":[{"id":"review1","title":"Comfortable","body":"Fits well","authorName":"A visitor"}],"count":1}`,
		},
		{
			name: "query projected array", kind: KindQuery,
			output:   []any{map[string]any{"id": "review1", "title": "Projected title"}},
			wantRows: 1, wantQuery: true,
		},
		{name: "builtin that found nothing", kind: KindBuiltin},
		{name: "empty query array", kind: KindQuery, output: []any{}},
		{name: "nil engine output", kind: KindQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, exec := fixture(t)
			RegisterRead(Read{
				App: "reviews", Name: "result", Construct: "publicProjection", Kind: tc.kind,
				Fields: []Field{{Name: "productHandle", Required: true, MaxLength: 200}},
			})
			result := memql.NewResultWithOutput(tc.output)
			if tc.wantQuery {
				// A query may keep a raw graph for the engine's bookkeeping. Only
				// its selected output belongs in a public answer.
				result.Bundle = &memqlv1.GraphBundle{RootIds: []string{"private-unprojected-row"}}
			}
			exec.result, exec.nodes = result, tc.nodes
			rec := get(h, readySite(), "/_memql/reads/reviews/result?productHandle=boot")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			var body struct {
				Data []map[string]any `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("data must be an array of output rows: %v; body=%s", err, rec.Body)
			}
			if body.Data == nil || len(body.Data) != tc.wantRows {
				t.Fatalf("data = %#v, want a non-null array of %d rows", body.Data, tc.wantRows)
			}
			if strings.Contains(rec.Body.String(), `"Bundle"`) || strings.Contains(rec.Body.String(), "private-unprojected-row") {
				t.Fatalf("the engine's own graph leaked into a public answer: %s", rec.Body)
			}
			if tc.wantPayload != "" {
				var want map[string]any
				if err := json.Unmarshal([]byte(tc.wantPayload), &want); err != nil {
					t.Fatal(err)
				}
				if body.Data[0]["id"] != "published" || !reflect.DeepEqual(body.Data[0]["payload"], want) {
					t.Fatalf("the builtin's node or its public payload changed: %#v", body.Data)
				}
			}
			if tc.wantQuery && !reflect.DeepEqual(body.Data, []map[string]any{{"id": "review1", "title": "Projected title"}}) {
				t.Fatalf("the query's projection changed: %#v", body.Data)
			}
			call := exec.only(t)
			if !strings.HasPrefix(call, CallPrefix(tc.kind)+"publicProjection(") {
				t.Fatalf("the declared call changed: %q", call)
			}
		})
	}
}

// What a builtin finds reaches a visitor only when its handler was written to
// answer them. One that was not answers a failure and says so in the log: an
// empty answer would read as "there is nothing".
func TestABuiltinThatIsNotForVisitorsTellsThemNothing(t *testing.T) {
	h, exec := fixture(t)
	var log strings.Builder
	h.Logger = slog.New(slog.NewTextHandler(&log, nil))
	exec.forPeople = true
	exec.nodes = []memorynodes.MemoryNode{{ID: "1", Concept: "v1:reviews:review", Payload: json.RawMessage(`{"body":"waiting"}`)}}
	rec := get(h, readySite(), publishedRead)
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"error":"failed"}` {
		t.Fatalf("the read answered %d %s, want 500 failed", rec.Code, rec.Body)
	}
	if !strings.Contains(log.String(), "reviewsPublishedForProduct") || strings.Contains(log.String(), "waiting") {
		t.Fatalf("the log says %q, want the construct and nothing of what it found", log.String())
	}
}

// An answer that cannot be encoded is a failure, not a 200 with half a body.
func TestAReadThatCannotBeEncodedFails(t *testing.T) {
	h, exec := fixture(t)
	RegisterRead(Read{App: "reviews", Name: "rated", Construct: "reviewsRated", Kind: KindQuery, Fields: []Field{{Name: "productHandle"}}})
	exec.result = memql.NewResultWithOutput([]any{map[string]any{"rating": math.NaN()}})
	rec := get(h, readySite(), "/_memql/reads/reviews/rated")
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"error":"failed"}` {
		t.Fatalf("the read answered %d %s, want 500 failed", rec.Code, rec.Body)
	}
}

// A read that answers per secret is never cached. A draft read's answer is one
// person's own words, keyed by the token in their link: a shared cache must
// not keep it, and the link must not leak through a Referer. A published read
// is the same for everyone and stays cacheable.
func TestAPrivateReadIsNeverCachedAndLeaksNoReferrer(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	exec := &recordingExecutor{}
	h := newHandler(exec)
	RegisterRead(Read{
		App: "reviews", Name: "draft", Construct: "reviewsDraftForLink", Kind: KindBuiltin,
		Fields:  []Field{{Name: "requestToken", Required: true, MaxLength: 200}},
		Private: true, Refusals: []string{"link_used"},
	})
	RegisterRead(Read{
		App: "reviews", Name: "published", Construct: "reviewsPublishedForProduct", Kind: KindBuiltin,
		Fields: []Field{{Name: "productHandle", Required: true, MaxLength: 200}},
	})
	draft := get(h, readySite(), "/_memql/reads/reviews/draft?requestToken=t0k3n")
	if cc := draft.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("draft Cache-Control = %q, want private, no-store", cc)
	}
	if rp := draft.Header().Get("Referrer-Policy"); rp != "no-referrer" {
		t.Fatalf("draft Referrer-Policy = %q, want no-referrer", rp)
	}
	if cc := get(h, readySite(), publishedRead).Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Fatalf("published Cache-Control = %q, want it still cacheable", cc)
	}
	// A private read's refusal is not cached either, and leaks no referrer.
	exec.err = NewRefusal("link_used", "x")
	refused := get(h, readySite(), "/_memql/reads/reviews/draft?requestToken=t0k3n")
	if refused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("the refusal answered %d", refused.Code)
	}
	if cc, rp := refused.Header().Get("Cache-Control"), refused.Header().Get("Referrer-Policy"); cc != "private, no-store" || rp != "no-referrer" {
		t.Fatalf("a private read's refusal answered Cache-Control %q and Referrer-Policy %q", cc, rp)
	}
}

// A private read, and every read on a sandbox host, never carries a public
// cache header, whatever the sites node set before the handler ran; a public
// read on a production site does.
func TestPrivateAndSandboxReadsAreNeverPublic(t *testing.T) {
	t.Cleanup(ResetForTest)
	ResetForTest()
	RegisterRead(Read{
		App: "reviews", Name: "draft", Construct: "reviewsDraftForLink", Kind: KindBuiltin,
		Fields:  []Field{{Name: "requestToken", Required: true, MaxLength: 200}},
		Private: true,
	})
	RegisterRead(Read{
		App: "reviews", Name: "published", Construct: "reviewsPublishedForProduct", Kind: KindBuiltin,
		Fields: []Field{{Name: "productHandle", Required: true, MaxLength: 200}},
	})
	exec := &recordingExecutor{}
	h := newHandler(exec)
	answer := func(site Site, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		rec.Header().Set("Cache-Control", "no-cache")
		h.Serve(rec, readRequest(target), site)
		return rec
	}
	sandbox := readySite()
	sandbox.Sandbox, sandbox.StoreID = true, "store-dev"
	const draft, invalid = "/_memql/reads/reviews/draft?requestToken=t0k3n", "/_memql/reads/reviews/published"

	for name, tc := range map[string]struct {
		site   Site
		target string
		status int
	}{
		"a private read":                    {readySite(), draft, http.StatusOK},
		"a private read refused as invalid": {readySite(), "/_memql/reads/reviews/draft", http.StatusBadRequest},
		"a public read on a sandbox host":   {sandbox, publishedRead, http.StatusOK},
		"a private read on a sandbox host":  {sandbox, draft, http.StatusOK},
		"an invalid read on a sandbox host": {sandbox, invalid, http.StatusBadRequest},
	} {
		rec := answer(tc.site, tc.target)
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.status)
		}
		if cc, rp := rec.Header().Get("Cache-Control"), rec.Header().Get("Referrer-Policy"); cc != "private, no-store" || rp != "no-referrer" {
			t.Errorf("%s: Cache-Control %q and Referrer-Policy %q, want private, no-store and no-referrer", name, cc, rp)
		}
	}

	if cc := answer(readySite(), publishedRead).Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("a public read on a production site: Cache-Control = %q, want public, max-age=60", cc)
	}
	if cc := answer(readySite(), invalid).Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("a public read's refusal on a production site: Cache-Control = %q, want no-store", cc)
	}
	exec.err = context.DeadlineExceeded
	if rec := answer(readySite(), publishedRead); rec.Code != http.StatusBadGateway || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a public read's failure on a production site: %d, Cache-Control = %q, want 502 and no-store",
			rec.Code, rec.Header().Get("Cache-Control"))
	}
}

// Every refusal the handler answers before a construct runs is constant text:
// nothing from the request reaches it, which is what makes escaping impossible
// to get wrong on a page served on somebody else's origin.
func TestTheRefusalPageCarriesNothingFromTheRequest(t *testing.T) {
	const script = "<script>alert(1)</script>"
	hostile := func(body io.Reader) *http.Request {
		req := formRequest(reviewForm+"?x="+url.QueryEscape(script), body)
		req.Header.Set("User-Agent", script)
		req.Header.Set("Referer", "https://"+testHost+"/?"+url.QueryEscape(script))
		return req
	}
	unowned := readySite()
	unowned.OwnerUserID = ""
	off := readySite()
	off.Enabled = false
	for name, tc := range map[string]struct {
		site    Site
		request func(t *testing.T) *http.Request
		limits  func(*testing.T, *Limits)
		page    *refusalPage
	}{
		"not available": {site: unowned, page: &notAvailable,
			request: func(*testing.T) *http.Request { return hostile(strings.NewReader("body=" + url.QueryEscape(script))) }},
		"the wrong method": {site: readySite(), page: &notAvailable,
			request: func(*testing.T) *http.Request {
				req := hostile(nil)
				req.Method = http.MethodGet
				return req
			}},
		"another origin": {site: readySite(), page: &crossOrigin,
			request: func(*testing.T) *http.Request {
				req := hostile(strings.NewReader("body=" + url.QueryEscape(script)))
				req.Header.Set("Sec-Fetch-Site", "cross-site")
				req.Header.Set("Origin", "https://elsewhere.example/"+script)
				return req
			}},
		"too large": {site: readySite(), page: &tooLarge,
			request: func(t *testing.T) *http.Request {
				req := hostile(unreadBody{t})
				req.ContentLength = 1 << 20
				return req
			}},
		"rate limited": {site: readySite(), page: &rateLimited,
			limits: func(t *testing.T, l *Limits) {
				// Spend the form budget, and no more than a fixed number of
				// posts: a limit that never refuses fails here rather than
				// spinning forever.
				const most = 100
				for spent := 0; l.AllowForm("site1", netip.MustParseAddr("198.51.100.7"), time.Now()); spent++ {
					if spent == most {
						t.Fatalf("the form budget of 5 allowed more than %d posts", most)
					}
				}
			},
			request: func(*testing.T) *http.Request { return hostile(strings.NewReader("body=" + url.QueryEscape(script))) }},
		"off": {site: off,
			request: func(*testing.T) *http.Request { return hostile(strings.NewReader("body=" + url.QueryEscape(script))) }},
	} {
		t.Run(name, func(t *testing.T) {
			h, exec := fixture(t)
			h.Limits = NewLimits(5, 5)
			if tc.limits != nil {
				tc.limits(t, h.Limits)
			}
			rec := serve(h, tc.site, tc.request(t))
			if tc.page != nil {
				assertRefused(t, rec, *tc.page)
			} else {
				assertPlainNotFound(t, rec)
			}
			if body := rec.Body.String(); strings.Contains(body, "<script") || strings.Contains(body, "alert(1)") {
				t.Fatalf("the refusal reflected request content: %q", body)
			}
			exec.assertNothingRan(t)
		})
	}
}
