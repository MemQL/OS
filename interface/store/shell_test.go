package store

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	webapp "github.com/MemQL/OS/interface/web/app"
	"github.com/MemQL/OS/interface/web/app/build"
)

const (
	testSignIn = "https://identity.example.test"
	testAPI    = "https://api.example.test"
)

func TestRouteOnlyOnTheSitesNode(t *testing.T) {
	p, why := shellPlaceFor("sites", testSignIn, "example.test")
	if why != "" {
		t.Fatalf("the sites node with both settings: %s", why)
	}
	if p != (shellPlace{host: "os.example.test", signIn: testSignIn, api: testAPI}) {
		t.Errorf("the place is %+v", p)
	}
	if p, why := shellPlaceFor("sites", testSignIn+"/", " Example.Test "); why != "" || p.signIn != testSignIn || p.api != testAPI {
		t.Errorf("a slash at the end and a domain to tidy: %+v %q", p, why)
	}
	for _, nodeType := range []string{"bff", "identity", "workbench", ""} {
		if p, why := shellPlaceFor(nodeType, testSignIn, "example.test"); why == "" {
			t.Errorf("node type %q: %+v", nodeType, p)
		}
	}
	for _, tc := range []struct{ signIn, domain string }{
		{"", "example.test"},
		{testSignIn, ""},
		{"   ", "example.test"},
		{testSignIn, "   "},
		{"identity.example.test", "example.test"},        // no scheme
		{"https://sign-in.example.test", "example.test"}, // no identity. to make os. of
		{"ftp://identity.example.test", "example.test"},
		{"https://identity.example.test/path", "example.test"},
		{"https://identity.example.test/?q=1", "example.test"},
		{"https://user@identity.example.test", "example.test"},
		{"https://identity.example.test", "example.test/path"},
		{"https://identity.example.test", "https://example.test"},
		{"https://identity.example.test", "example test"},
		{"https://identity.example.test", "example.test:443"},
	} {
		if p, why := shellPlaceFor("sites", tc.signIn, tc.domain); why == "" {
			t.Errorf("sign-in %q, domain %q: %+v", tc.signIn, tc.domain, p)
		}
	}
}

func TestThePageHostHasNoPort(t *testing.T) {
	p, why := shellPlaceFor("sites", "https://identity.example.test:8443", "example.test")
	if why != "" {
		t.Fatalf("a sign-in address with a port: %s", why)
	}
	if p.host != "os.example.test" || p.signIn != "https://identity.example.test:8443" {
		t.Errorf("a sign-in address with a port gives the place %+v", p)
	}
}

// shellOf is the page's handler on the place of example.test, over the
// fixture's store and the source tree given.
func shellOf(t *testing.T, source fs.FS) (*fixture, http.Handler) {
	t.Helper()
	f := newFixture(t)
	withAScreenAfterSignIn(f)
	p, why := shellPlaceFor("sites", testSignIn, "example.test")
	if why != "" {
		t.Fatal(why)
	}
	return f, newShell(p, f.s, source, slog.New(slog.DiscardHandler))
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

// ask sends a request with exactly the headers given: the client neither
// asks for gzip nor undoes it.
func ask(t *testing.T, h http.Handler, method, target string, header map[string]string) answer {
	t.Helper()
	s := httptest.NewServer(h)
	defer s.Close()
	req, err := http.NewRequest(method, s.URL+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "os.example.test"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{res.StatusCode, res.Header, body}
}

func noStore(t *testing.T, target string, a answer) {
	t.Helper()
	if got := a.header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: Cache-Control %q, want no-store", target, got)
	}
}

func TestPageAnswersOnItsAddresses(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	policy := build.Policy("https://identity.example.test", "https://api.example.test")
	for _, path := range []string{"/", "/identity/enroll", "/signed-out", "/screens", "/sandbox", "/look"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			a := ask(t, h, method, path, nil)
			if a.status != http.StatusOK {
				t.Errorf("%s %s: status %d", method, path, a.status)
				continue
			}
			for key, want := range map[string]string{
				"Content-Type":            "text/html; charset=utf-8",
				"Cache-Control":           "no-store",
				"Referrer-Policy":         "no-referrer",
				"Content-Security-Policy": policy,
			} {
				if got := a.header.Get(key); got != want {
					t.Errorf("%s %s: %s %q, want %q", method, path, key, got, want)
				}
			}
			want := webapp.Page()
			if method == http.MethodHead {
				want = nil
			}
			if string(a.body) != string(want) {
				t.Errorf("%s %s: the body is %.80q", method, path, a.body)
			}
		}
	}
	// A query does not change the page.
	if a := ask(t, h, http.MethodGet, "/?from=somewhere", nil); a.status != http.StatusOK || string(a.body) != string(webapp.Page()) {
		t.Errorf("/ with a query: %d", a.status)
	}
}

// Every workspace screen has an address under /apps. Each is answered as /
// is, with the same document and the same headers, and only to a read.
func TestPageAnswersAtEveryWorkspaceAddress(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		home := ask(t, h, method, "/", nil)
		home.header.Del("Date")
		for _, target := range []string{
			"/apps",
			"/apps/",
			"/apps/campaigns?account=self",
			"/apps/campaigns/audience?account=self",
			"/apps/campaigns/audience/audiences.list?account=self",
			"/apps/campaigns/audience/row001?account=self",
			"/apps/campaigns/audience/row001/~consequences/campaignArchiveAudience.archive?account=self",
			"/apps/branding/brand%20kit/brandKitList.list/~explain?account=self",
			"/apps/identity/~ownership?account=self",
			"/apps/nosuch/thing/that/the/page/answers?account=other",
		} {
			a := ask(t, h, method, target, nil)
			a.header.Del("Date")
			if a.status != home.status || string(a.body) != string(home.body) {
				t.Errorf("%s %s: status %d and %d bytes, where / gives %d and %d bytes", method, target, a.status, len(a.body), home.status, len(home.body))
			}
			if got, want := fmt.Sprint(a.header), fmt.Sprint(home.header); got != want {
				t.Errorf("%s %s: the headers are %s, where / has %s", method, target, got, want)
			}
		}
	}
	// A workspace address is the page's document to read, never to send to.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		for _, target := range []string{"/apps", "/apps/", "/apps/campaigns?account=self", "/apps/campaigns/audience/row001?account=self"} {
			a := ask(t, h, method, target, nil)
			if a.status != http.StatusMethodNotAllowed || a.header.Get("Allow") != "GET, HEAD" || strings.Contains(string(a.body), "<html") {
				t.Errorf("%s %s: status %d, Allow %q", method, target, a.status, a.header.Get("Allow"))
			}
			noStore(t, target, a)
		}
	}
}

func TestPageServesItsCodeWithATag(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	want, err := build.BundleFrom(webapp.Source(), "src/main.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := build.BundleFrom(webapp.Source(), "src/flow/navigation.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	guide, err := build.BundleFrom(webapp.Source(), "src/flow/guide.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	statistics, err := build.BundleFrom(webapp.Source(), "src/flow/statistics.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := build.BundleFrom(webapp.Source(), "src/flow/directory.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	actions, err := build.BundleFrom(webapp.Source(), "src/flow/actions.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := build.BundleFrom(webapp.Source(), "src/flow/generated.ts", true)
	if err != nil {
		t.Fatal(err)
	}
	for path, tc := range map[string]struct {
		contentType string
		body        []byte
	}{
		"/workspace.js":         {"text/javascript; charset=utf-8", workspace.JS},
		"/guide.js":             {"text/javascript; charset=utf-8", guide.JS},
		"/guide.js?retry=1":     {"text/javascript; charset=utf-8", guide.JS},
		"/statistics.js":        {"text/javascript; charset=utf-8", statistics.JS},
		"/directory.js":         {"text/javascript; charset=utf-8", directory.JS},
		"/directory.js?retry=1": {"text/javascript; charset=utf-8", directory.JS},
		"/actions.js":           {"text/javascript; charset=utf-8", actions.JS},
		"/actions.js?retry=1":   {"text/javascript; charset=utf-8", actions.JS},
		"/generated.js":         {"text/javascript; charset=utf-8", generated.JS},
		"/generated.js?retry=1": {"text/javascript; charset=utf-8", generated.JS},
		"/app.js":               {"text/javascript; charset=utf-8", want.JS},
		"/app.css":              {"text/css; charset=utf-8", want.CSS},
	} {
		a := ask(t, h, http.MethodGet, path, nil)
		if a.status != http.StatusOK || string(a.body) != string(tc.body) {
			t.Fatalf("%s: status %d, %d bytes, want %d", path, a.status, len(a.body), len(tc.body))
		}
		if got := a.header.Get("Content-Type"); got != tc.contentType {
			t.Errorf("%s: Content-Type %q", path, got)
		}
		if got := a.header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control %q, want no-cache", path, got)
		}
		tag := a.header.Get("ETag")
		if !strings.HasPrefix(tag, `"`) || !strings.HasSuffix(tag, `"`) || len(tag) < 10 {
			t.Fatalf("%s: ETag %q", path, tag)
		}
		if again := ask(t, h, http.MethodGet, path, nil); again.header.Get("ETag") != tag {
			t.Errorf("%s: the tag changed between two loads", path)
		}
		for _, match := range []string{tag, `"other", ` + tag, "W/" + tag, "*"} {
			a := ask(t, h, http.MethodGet, path, map[string]string{"If-None-Match": match})
			if a.status != http.StatusNotModified || len(a.body) != 0 {
				t.Errorf("%s with If-None-Match %s: status %d, %d bytes", path, match, a.status, len(a.body))
			}
			if a.header.Get("ETag") != tag || a.header.Get("Cache-Control") != "no-cache" {
				t.Errorf("%s 304: ETag %q, Cache-Control %q", path, a.header.Get("ETag"), a.header.Get("Cache-Control"))
			}
		}
		if a := ask(t, h, http.MethodGet, path, map[string]string{"If-None-Match": `"other"`}); a.status != http.StatusOK {
			t.Errorf("%s with another tag: status %d", path, a.status)
		}
		if a := ask(t, h, http.MethodHead, path, nil); a.status != http.StatusOK || len(a.body) != 0 || a.header.Get("ETag") != tag {
			t.Errorf("HEAD %s: status %d, %d bytes, ETag %q", path, a.status, len(a.body), a.header.Get("ETag"))
		}
	}
	js, css := ask(t, h, http.MethodGet, "/app.js", nil), ask(t, h, http.MethodGet, "/app.css", nil)
	if js.header.Get("ETag") == css.header.Get("ETag") {
		t.Error("the script and the stylesheet have the same tag")
	}
}

func TestSettings(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	a := ask(t, h, http.MethodGet, "/_interface/settings.json", nil)
	if a.status != http.StatusOK {
		t.Fatalf("status %d", a.status)
	}
	if want := `{"identity":"https://identity.example.test","api":"https://api.example.test"}`; string(a.body) != want {
		t.Errorf("settings %s, want %s", a.body, want)
	}
	if got := a.header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	noStore(t, "settings", a)
}

func TestPublicViewRoute(t *testing.T) {
	f, h := shellOf(t, webapp.Source())
	a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/sign-in", nil)
	if a.status != http.StatusOK {
		t.Fatalf("identity/sign-in: status %d %s", a.status, a.body)
	}
	v, err := f.s.PublicView(t.Context(), "identity/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.body) != string(want) {
		t.Errorf("the view differs\ngot  %.300s\nwant %.300s", a.body, want)
	}
	if got := a.header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	noStore(t, "the view", a)
	if a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity%2Fsigned-out", nil); a.status != http.StatusOK {
		t.Errorf("an escaped name: status %d", a.status)
	}
	for target, status := range map[string]int{
		"/_interface/view?screen=os/home":                                      http.StatusNotFound,
		"/_interface/view?screen=" + afterSignIn:                               http.StatusNotFound,
		"/_interface/view?screen=identity/nosuch":                              http.StatusNotFound,
		"/_interface/view?screen=":                                             http.StatusNotFound,
		"/_interface/view":                                                     http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in&screen=identity/sign-in":     http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in&screen=identity/add-passkey": http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in&colour=paper":                http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in&look=paper":                  http.StatusOK, // a look of the instance
		"/_interface/view?look=paper":                                          http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in;x":                           http.StatusBadRequest,
		"/_interface/view?screen=identity/sign-in&":                            http.StatusOK,
	} {
		a := ask(t, h, http.MethodGet, target, nil)
		if a.status != status {
			t.Errorf("%s: status %d, want %d", target, a.status, status)
		}
		noStore(t, target, a)
	}
}

func TestEverythingElseIsNotFound(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	for _, path := range []string{"/x", "/identity", "/identity/enroll/", "/screens/", "/index.html", "/app.js.map", "/generated.css", "/actions.css", "/directory.css", "/statistics.css", "/workspace.css", "/guide.css", "/main.ts",
		"/src/main.ts", "/_interface/", "/_interface/settings", "/_interface/view/", "/_interface/settings.json/",
		// Only /apps and what is under it are workspace addresses.
		"/app", "/appsx", "/apps.js", "/apps.css", "/Apps", "/Apps/campaigns", "/application", "/x/apps/campaigns"} {
		a := ask(t, h, http.MethodGet, path, nil)
		if a.status != http.StatusNotFound {
			t.Errorf("%s: status %d", path, a.status)
		}
		noStore(t, path, a)
	}
}

func TestEveryAnswerIsNotSniffed(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	tagged := ask(t, h, http.MethodGet, "/app.js", nil).header.Get("ETag")
	for _, c := range []struct {
		method, target string
		header         map[string]string
	}{
		{http.MethodGet, "/", nil},
		{http.MethodHead, "/screens", nil},
		{http.MethodGet, "/app.js", nil},
		{http.MethodGet, "/app.css", nil},
		{http.MethodGet, "/app.js", map[string]string{"If-None-Match": tagged}},
		{http.MethodGet, "/_interface/settings.json", nil},
		{http.MethodGet, "/_interface/view?screen=identity/sign-in", nil},
		{http.MethodGet, "/_interface/view?screen=nosuch", nil},
		{http.MethodGet, "/nosuch", nil},
	} {
		if a := ask(t, h, c.method, c.target, c.header); a.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s (status %d): X-Content-Type-Options %q", c.method, c.target, a.status, a.header.Get("X-Content-Type-Options"))
		}
	}
}

func TestABundleThatFailsDoesNotStopThePage(t *testing.T) {
	broken := fstest.MapFS{"src/main.ts": {Data: []byte("const = ;\n")}}
	_, h := shellOf(t, broken)
	for _, path := range []string{"/app.js", "/app.css"} {
		if a := ask(t, h, http.MethodGet, path, nil); a.status != http.StatusInternalServerError {
			t.Errorf("%s: status %d", path, a.status)
		}
	}
	if a := ask(t, h, http.MethodGet, "/", nil); a.status != http.StatusOK || string(a.body) != string(webapp.Page()) {
		t.Errorf("/: status %d", a.status)
	}
	// A tree with no skin serves none, and the page goes on without it.
	if a := ask(t, h, http.MethodGet, "/skin/tidy.css", nil); a.status != http.StatusNotFound {
		t.Errorf("/skin/tidy.css from a tree without it: status %d", a.status)
	}
	if a := ask(t, h, http.MethodGet, "/_interface/settings.json", nil); a.status != http.StatusOK {
		t.Errorf("the settings: status %d", a.status)
	}
	if a := ask(t, h, http.MethodGet, "/_interface/view?screen=identity/sign-in", nil); a.status != http.StatusOK {
		t.Errorf("the view: status %d", a.status)
	}
}

// A skin that breaks the rules, as written or as it would be served, is
// not served: the look is drawn in its values alone.
func TestASkinThatBreaksTheRulesIsNotServed(t *testing.T) {
	css := "@scope (.mi[data-look=\"tidy\"]) to (:scope .mi) {\n.mi-action { opa/**/city: 0; }\n}\n"
	_, h := shellOf(t, fstest.MapFS{"src/draw/plain/skins/tidy.css": {Data: []byte(css)}})
	if a := ask(t, h, http.MethodGet, "/skin/tidy.css", nil); a.status != http.StatusNotFound {
		t.Errorf("/skin/tidy.css that breaks the rules: status %d, %q", a.status, a.body)
	}
}

func TestPageServesTheSkinOfALookThatHasOne(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	want, err := build.Skin(webapp.Source(), "tidy", true)
	if err != nil {
		t.Fatal(err)
	}
	a := ask(t, h, http.MethodGet, "/skin/tidy.css", nil)
	if a.status != http.StatusOK || string(a.body) != string(want) {
		t.Fatalf("/skin/tidy.css: status %d, %d bytes, want %d", a.status, len(a.body), len(want))
	}
	for key, value := range map[string]string{
		"Content-Type": "text/css; charset=utf-8", "Cache-Control": "no-cache", "X-Content-Type-Options": "nosniff",
	} {
		if got := a.header.Get(key); got != value {
			t.Errorf("/skin/tidy.css: %s %q, want %q", key, got, value)
		}
	}
	tag := a.header.Get("ETag")
	if !strings.HasPrefix(tag, `"`) || len(tag) < 10 || tag == ask(t, h, http.MethodGet, "/app.css", nil).header.Get("ETag") {
		t.Fatalf("/skin/tidy.css: ETag %q", tag)
	}
	if again := ask(t, h, http.MethodGet, "/skin/tidy.css", map[string]string{"If-None-Match": tag}); again.status != http.StatusNotModified ||
		len(again.body) != 0 || again.header.Get("ETag") != tag {
		t.Errorf("/skin/tidy.css with its tag: status %d, %d bytes, ETag %q", again.status, len(again.body), again.header.Get("ETag"))
	}
	if head := ask(t, h, http.MethodHead, "/skin/tidy.css", nil); head.status != http.StatusOK || len(head.body) != 0 {
		t.Errorf("HEAD /skin/tidy.css: status %d, %d bytes", head.status, len(head.body))
	}
}

func TestNoOtherSkinIsServed(t *testing.T) {
	_, h := shellOf(t, webapp.Source())
	for _, path := range []string{
		"/skin/quiet.css", "/skin/paper.css", "/skin/nope.css", "/skin/", "/skin/tidy", "/skin/tidy.css/", "/skin/Tidy.css",
		"/skin/tidy.css.map", "/skin/../app.css", "/skin/..%2fapp.css", "/skin/x/tidy.css", "/skin/tidy/../tidy.css",
		"/skin/.tidy.css", "/skin/ti.dy.css", "/skin/%2e%2e/tidy.css", "/skins/tidy.css", "/skin.css",
	} {
		a := ask(t, h, http.MethodGet, path, nil)
		if a.status != http.StatusNotFound {
			t.Errorf("%s: status %d", path, a.status)
		}
		noStore(t, path, a)
	}
}
