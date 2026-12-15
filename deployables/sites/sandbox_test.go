package sites

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/filestore"
)

func TestSandboxHostIsReservedAndUnambiguous(t *testing.T) {
	for host, want := range map[string]string{
		"demo.example.test":                       "test--demo.example.test",
		"test--demo.example.test":                 "",
		"demo.example.test:443":                   "",
		"-demo.example.test":                      "",
		"demo":                                    "",
		strings.Repeat("a", 58) + ".example.test": "",
	} {
		if got := SandboxHost(host); got != want {
			t.Errorf("SandboxHost(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestMissingShopperCallsNeverReachFilesOrTheSPAFallback(t *testing.T) {
	const public = "demo.example.test"
	files, err := filestore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
		"hostname": public, "kind": "shopify_storefront", "status": "live", "resolutionTail": "fallback",
	}}
	ref, err := UploadBundle(context.Background(), files, site.ID, map[string][]byte{
		"index.html": []byte("shell"), "_memql/reads/reviews/published": []byte("shadow"),
	})
	if err != nil {
		t.Fatal(err)
	}
	site.Fields["candidateRef"], site.Fields["bundleRef"] = ref, ref
	calls := 0
	h := Handler{
		Files:            files,
		Lookup:           func(_ context.Context, host string) (app.Row, bool, error) { return site, host == public, nil },
		AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
		Runtime:          func(http.ResponseWriter, *http.Request, app.Row) bool { calls++; return false },
	}
	for _, host := range []string{public, "test--" + public} {
		for _, target := range []string{
			"/_memql", "/_memql/reads/reviews/published?productHandle=demo", "/_memql/reads/reviews/draft",
			"/_memql/reads/wholesale/priceSheet", "/_memql/reads/wholesale/terms",
			"/_memql/forms/wholesale/application", "/_memql/forms/wholesale/acceptance",
			"/_memql/forms/reviews/review", "/_memql/forms/campaigns/subscribe",
			"/%5Fmemql/reads/reviews/published", "/_memql%2freads%2freviews%2fdraft", "/%2F_memql/reads/reviews/draft",
		} {
			for _, method := range []string{"GET", "HEAD", "POST"} {
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, httptest.NewRequest(method, "https://"+host+target, nil))
				if rr.Code != http.StatusNotFound || strings.Contains(rr.Body.String(), "shell") || strings.Contains(rr.Body.String(), "shadow") {
					t.Fatalf("%s %s%s = %d %q", method, host, target, rr.Code, rr.Body)
				}
			}
		}
	}
	if calls != 0 {
		t.Fatalf("%d runtime reads for unavailable calls", calls)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "https://"+public+"/_memql-docs", nil))
	if rr.Code != 200 || rr.Body.String() != "shell" {
		t.Fatal("unrelated SPA route refused")
	}
}

func TestSandboxRequiresAccessToEveryCandidateResponse(t *testing.T) {
	const public = "demo.example.test"
	const sandbox = "test--" + public
	files, err := filestore.OpenDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
		"hostname": public, "status": "draft", "kind": "spa", "accountId": "self",
		"binding": map[string]any{"storeId": "live"}, "previewBinding": map[string]any{"storeId": "test"},
		"settings": map[string]any{"label": "live"}, "sandboxSettings": map[string]any{"label": "test"},
	}}
	upload := func(label string) string {
		ref, err := UploadBundle(context.Background(), files, site.ID, map[string][]byte{
			"index.html": []byte(label), "main.js": []byte(label + "-asset"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	live, candidate := upload("live"), upload("test")
	site.Fields["bundleRef"], site.Fields["candidateRef"] = live, candidate
	checks, runtimeCalls := 0, 0
	allowed := false
	h := Handler{
		Files: files,
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
			if strings.HasPrefix(host, "test--") {
				t.Fatalf("looked up reserved hostname %q", host)
			}
			return site, host == public, nil
		},
		AuthorizeSandbox: func(w http.ResponseWriter, r *http.Request, original app.Row) bool {
			checks++
			if original.ID != site.ID || original.Fields["hostname"] != public || original.Fields["accountId"] != "self" {
				t.Fatalf("checked access to the wrong site %+v", original)
			}
			if r.Method == http.MethodPost && !allowed {
				w.WriteHeader(http.StatusNoContent)
				return false
			}
			if !allowed {
				w.WriteHeader(http.StatusUnauthorized)
			}
			return allowed
		},
		Runtime: func(w http.ResponseWriter, r *http.Request, row app.Row) bool {
			runtimeCalls++
			if r.URL.Path != "/runtime-config.json" {
				return false
			}
			label := row.Fields["settings"].(map[string]any)["label"].(string)
			store := row.Fields["binding"].(map[string]any)["storeId"].(string)
			_, _ = w.Write([]byte(row.Fields["hostname"].(string) + "/" + label + "/" + store))
			return true
		},
	}
	request := func(method, host, path string, status int, body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "https://"+host+path, nil))
		if rec.Code != status || (status == 200 && rec.Body.String() != body) || (status != 200 && strings.Contains(rec.Body.String(), "asset")) {
			t.Fatalf("%s %s%s = %d %q, want %d %q", method, host, path, rec.Code, rec.Body, status, body)
		}
		if strings.HasPrefix(strings.ToLower(host), "test--") && !strings.Contains(rec.Result().Header.Get("Cache-Control"), "no-store") {
			t.Fatalf("cacheable sandbox response for %s%s", host, path)
		}
	}
	for _, path := range []string{"/", "/main.js", "/route", "/runtime-config.json"} {
		request("GET", sandbox, path, 401, "")
		request("HEAD", sandbox, path, 401, "")
		request("GET", public, path, 404, "")
	}
	if checks != 8 || runtimeCalls != 0 {
		t.Fatalf("before access: checks=%d runtime calls=%d", checks, runtimeCalls)
	}
	request("POST", sandbox, "/_memql/sandbox/enter", 204, "")
	request("POST", public, "/_memql/sandbox/enter", 405, "")
	request("POST", sandbox, "/main.js", 405, "")
	allowed = true
	request("POST", sandbox, "/_memql/sandbox/enter", 405, "")
	request("GET", "TEST--DEMO.EXAMPLE.TEST:8443", "/", 200, "test")
	request("GET", sandbox, "/main.js", 200, "test-asset")
	request("HEAD", sandbox, "/main.js", 200, "")
	request("GET", sandbox, "/route", 200, "test")
	request("GET", sandbox, "/runtime-config.json", 200, sandbox+"/test/test")
	site.Fields["status"] = "live"
	request("GET", public, "/", 200, "live")
	request("GET", public, "/runtime-config.json", 200, public+"/live/live")
	request("GET", sandbox, "/", 200, "test")
	allowed = false
	request("GET", sandbox, "/main.js", 401, "")
	allowed = true
	request("GET", "test--"+sandbox, "/", 404, "")
	request("GET", "test--unknown.example.test", "/", 404, "")
	for _, bad := range []string{"", "blob://sites/other/version/"} {
		site.Fields["candidateRef"] = bad
		request("GET", sandbox, "/", 404, "")
		request("GET", sandbox, "/runtime-config.json", 404, "")
		request("GET", public, "/", 200, "live")
	}
	site.Fields["candidateRef"] = candidate
	site.Fields["status"] = "disabled"
	request("GET", sandbox, "/", 503, "")
	site.Fields["status"] = "archived"
	request("GET", sandbox, "/", 404, "")
	site.Fields["status"], site.Fields["deleted"] = "live", true
	request("GET", sandbox, "/", 404, "")
	site.Fields["deleted"] = false
	h.AuthorizeSandbox = nil
	request("GET", sandbox, "/", 404, "")
	request("GET", public, "/", 200, "live")
}

// enterHandler serves one draft site whose gate admits no one and records
// every request it sees.
func enterHandler(t *testing.T) (Handler, *int) {
	t.Helper()
	site := app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
		"hostname": "demo.example.test", "status": "draft", "kind": "spa", "candidateRef": "blob://sites/demo/v1",
	}}
	gated := 0
	return Handler{
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) {
			return site, host == "demo.example.test", nil
		},
		AuthorizeSandbox: func(w http.ResponseWriter, r *http.Request, _ app.Row) bool {
			gated++
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusNoContent)
				return false
			}
			w.WriteHeader(http.StatusUnauthorized)
			return false
		},
	}, &gated
}

func TestEnterPageNeedsNoPass(t *testing.T) {
	h, gated := enterHandler(t)
	for target, media := range map[string]string{
		"/_memql/sandbox/enter":    "text/html; charset=utf-8",
		"/_memql/sandbox/enter.js": "text/javascript; charset=utf-8",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "https://test--demo.example.test"+target, nil))
		if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != media {
			t.Fatalf("%s: %d %q", target, rr.Code, rr.Header().Get("Content-Type"))
		}
		if rr.Header().Get("Cache-Control") != "no-store" || len(rr.Result().Cookies()) != 0 {
			t.Fatalf("%s: cacheable or sets a cookie: Cache-Control %q, %d cookies", target, rr.Header().Get("Cache-Control"), len(rr.Result().Cookies()))
		}
		for name, value := range map[string]string{
			"Referrer-Policy": "no-referrer", "Cross-Origin-Resource-Policy": "same-origin", "X-Robots-Tag": "noindex, nofollow",
			"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff",
		} {
			if rr.Header().Get(name) != value {
				t.Fatalf("%s: %s = %q, want %q", target, name, rr.Header().Get(name), value)
			}
		}
		policy := rr.Header().Get("Content-Security-Policy")
		if !strings.Contains(policy, "script-src 'self';") || strings.Contains(policy, "unsafe-inline") || !strings.Contains(policy, "worker-src 'none'") || !strings.Contains(policy, "connect-src 'self'") {
			t.Fatalf("%s: policy %q", target, policy)
		}
		body := rr.Body.Bytes()
		if target == "/_memql/sandbox/enter" {
			for _, want := range []string{"<title>Opening the sandbox</title>", `<p id="state" role="status">Opening the sandbox.</p>`, `<script src="/_memql/sandbox/enter.js"></script>`} {
				if !strings.Contains(string(body), want) {
					t.Fatalf("the page lacks %q", want)
				}
			}
			if inlineScriptHashes(body) != "" || strings.Contains(string(body), "<script>") || strings.Contains(string(body), "style=") || strings.Contains(string(body), "<style") {
				t.Fatal("the page holds an inline script or style")
			}
		} else if !bytes.Equal(body, enterScript) {
			t.Fatal("the script is not enter.js")
		}
	}
	if *gated != 0 {
		t.Fatalf("the page went through the gate %d times", *gated)
	}
}

func TestEnterPageOnlyOnASandbox(t *testing.T) {
	h, gated := enterHandler(t)
	h.Lookup = func(_ context.Context, host string) (app.Row, bool, error) {
		return app.Row{ID: SiteConcept + ":demo", Fields: map[string]any{
			"hostname": "demo.example.test", "status": "live", "kind": "spa", "bundleRef": "blob://sites/demo/v1", "candidateRef": "blob://sites/demo/v1",
		}}, host == "demo.example.test", nil
	}
	for _, target := range []string{
		"https://demo.example.test/_memql/sandbox/enter", "https://demo.example.test/_memql/sandbox/enter.js",
		"https://test--demo.example.test/_memql/sandbox/enter?ticket=x", "https://test--demo.example.test/_memql/sandbox/enter.js?v=1",
		"https://test--demo.example.test/_memql/sandbox/enter?", "https://test--demo.example.test/_memql/sandbox/enter.js?",
		"https://test--demo.example.test/_memql/sandbox/other", "https://test--demo.example.test/_memql/sandbox/enter/",
		"https://test--demo.example.test/_memql/sandbox/enter.html", "https://test--demo.example.test/_memql/sandbox/%65nter",
		"https://test--demo.example.test/_memql/sandbox//enter", "https://test--unknown.example.test/_memql/sandbox/enter",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(method, target, nil))
			if rr.Code != http.StatusNotFound || strings.Contains(rr.Body.String(), "sandbox") {
				t.Fatalf("%s %s = %d %q", method, target, rr.Code, rr.Body)
			}
		}
	}
	if *gated != 0 {
		t.Fatalf("%d requests reached the gate", *gated)
	}
}

func TestEnterScriptPostsFromItsOwnAddress(t *testing.T) {
	script := string(enterScript)
	for _, want := range []string{
		`referrerPolicy: "same-origin"`, `credentials: "same-origin"`, `"Content-Type": "application/json"`,
		`location.replace("/")`, `history.replaceState(null, "", location.pathname)`, `/^[0-9a-f]{64}$/.test(ticket)`,
		`fetch("/_memql/sandbox/enter", {`, `method: "POST"`, `answer.status === 204`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("enter.js lacks %s", want)
		}
	}
}

func TestThePostToEnterIsUnchanged(t *testing.T) {
	h, gated := enterHandler(t)
	for _, tc := range []struct {
		target string
		status int
		gated  int
	}{
		{"https://test--demo.example.test/_memql/sandbox/enter", http.StatusNoContent, 1},
		{"https://test--demo.example.test/_memql/sandbox/enter?x=1", http.StatusNoContent, 2},
		{"https://test--demo.example.test/_memql/sandbox/enter.js", http.StatusNotFound, 2},
		{"https://demo.example.test/_memql/sandbox/enter", http.StatusMethodNotAllowed, 2},
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(`{"ticket":""}`)))
		if rr.Code != tc.status || *gated != tc.gated {
			t.Fatalf("POST %s = %d after %d gate calls, want %d after %d", tc.target, rr.Code, *gated, tc.status, tc.gated)
		}
	}
}
