package sites

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/filestore"
)

// A custom domain answers with what its site serves to everyone: the promoted
// version, never the candidate, and never a sandbox.
func TestCustomDomainServesTheSitesLiveVersion(t *testing.T) {
	store, err := filestore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	site := app.Row{ID: "v1:deployables:site:sample", Fields: map[string]any{"hostname": "sample.example.test", "kind": "static", "status": "live"}}
	live, err := UploadBundle(ctx, store, site.ID, map[string][]byte{"index.html": []byte("live"), "help.html": []byte("help")})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := UploadBundle(ctx, store, site.ID, map[string][]byte{"index.html": []byte("candidate")})
	if err != nil {
		t.Fatal(err)
	}
	site.Fields["bundleRef"], site.Fields["candidateRef"] = live, candidate
	var asked []string
	h := Handler{
		Files: store,
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
			return site, host == site.Fields["hostname"], nil
		},
		Alias: func(_ context.Context, host string) (app.Row, bool, error) {
			asked = append(asked, host)
			return site, host == "www.example.com", nil
		},
		AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
	}
	get := func(host, path string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
		return w.Code, w.Body.String()
	}
	if code, body := get("www.example.com", "/"); code != http.StatusOK || body != "live" {
		t.Fatalf("custom domain: got %d %q, want the live version", code, body)
	}
	if code, body := get("WWW.Example.com:443", "/help"); code != http.StatusOK || body != "help" {
		t.Fatalf("custom domain with a port and capitals: got %d %q", code, body)
	}
	if code, _ := get("other.example.com", "/"); code != http.StatusNotFound {
		t.Fatalf("a host nothing holds: got %d, want 404", code)
	}
	asked = nil
	if code, _ := get(SandboxPrefix+"www.example.com", "/"); code != http.StatusNotFound {
		t.Fatalf("a sandbox at a custom domain: got %d, want 404", code)
	}
	if len(asked) != 0 {
		t.Fatalf("a sandbox request asked for an alias: %v", asked)
	}
	// The site's own hostname never goes through the alias.
	asked = nil
	if code, body := get("sample.example.test", "/"); code != http.StatusOK || body != "live" || len(asked) != 0 {
		t.Fatalf("the site's own host: got %d %q, alias asked %v", code, body, asked)
	}
	site.Fields["status"] = "draft"
	if code, _ := get("www.example.com", "/"); code != http.StatusNotFound {
		t.Fatalf("a site that is not live: got %d, want 404", code)
	}
	site.Fields["status"] = "disabled"
	if code, _ := get("www.example.com", "/"); code != http.StatusServiceUnavailable {
		t.Fatalf("a disabled site: got %d, want 503", code)
	}
}

// The site's runtime sees the request's own host, so what it derives from the
// host (such as the sign-in client registered for that origin) is the custom
// domain's, while the stored site row is left as it is.
func TestCustomDomainRuntimeSeesTheRequestHost(t *testing.T) {
	store, err := filestore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := app.Row{ID: "v1:deployables:site:sample", Fields: map[string]any{"hostname": "sample.example.test", "kind": "spa", "status": "live"}}
	ref, err := UploadBundle(context.Background(), store, site.ID, map[string][]byte{"index.html": []byte("app")})
	if err != nil {
		t.Fatal(err)
	}
	site.Fields["bundleRef"] = ref
	var seen any
	h := Handler{
		Files:  store,
		Lookup: func(context.Context, string) (app.Row, bool, error) { return app.Row{}, false, nil },
		Alias:  func(context.Context, string) (app.Row, bool, error) { return site, true, nil },
		Runtime: func(_ http.ResponseWriter, _ *http.Request, row app.Row) bool {
			seen = row.Fields["hostname"]
			return false
		},
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://www.example.com/", nil))
	if w.Code != http.StatusOK || seen != "www.example.com" {
		t.Fatalf("got %d, runtime saw host %v", w.Code, seen)
	}
	if site.Fields["hostname"] != "sample.example.test" {
		t.Fatalf("the stored site row changed: %v", site.Fields["hostname"])
	}
}

func TestCustomDomainLookupFailureIsUnavailable(t *testing.T) {
	h := Handler{
		Lookup: func(context.Context, string) (app.Row, bool, error) { return app.Row{}, false, nil },
		Alias: func(context.Context, string) (app.Row, bool, error) {
			return app.Row{}, false, errors.New("register down")
		},
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://www.example.com/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d, want 503", w.Code)
	}
}

func TestHealthIsForPublicAliasesOnly(t *testing.T) {
	n := 0
	h := Handler{
		Lookup: func(context.Context, string) (app.Row, bool, error) { return app.Row{}, false, nil },
		Alias: func(context.Context, string) (app.Row, bool, error) {
			return app.Row{ID: SiteConcept + ":sample", Fields: map[string]any{"status": "disabled", "accountId": "v1:accounts:account:self"}}, true, nil
		},
		Observe: func(account, site string, status int, size int64, _ time.Duration, _ bool) {
			n++
			if status != 503 || size == 0 || site != "sample" || account != "v1:accounts:account:self" {
				t.Fatalf("unexpected observation %q %q %d %d", site, account, status, size)
			}
		},
	}
	for _, host := range []string{"shop.example.test", "test--shop.example.test"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "https://"+host+"/?private", nil))
	}
	if n != 1 {
		t.Fatalf("%d requests", n)
	}
}

func TestDeclaredAutomation(t *testing.T) {
	for _, agent := range []string{"ExampleBot/2", "preview Spider", "Crawler", "headlesschrome/124"} {
		if !declaredBot(agent) {
			t.Fatal("missed automation")
		}
	}
	if declaredBot("Mozilla/5.0 Safari/123") || declaredBot("") {
		t.Fatal("unidentified user agent classified as bot")
	}
}
