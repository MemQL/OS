package storefront

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
)

type bundleSpy struct{ reads int }

func (f *bundleSpy) ReadWithLimit(_ context.Context, key string, _ int64) ([]byte, error) {
	f.reads++
	return []byte("bundle contents " + key), nil
}

func TestStorefrontGateChangesWithTheBindingWithoutRestart(t *testing.T) {
	const host = "sample.example.test"
	const sandbox = "test--" + host
	site := app.Row{ID: sites.SiteConcept + ":sample", Fields: map[string]any{
		"hostname": host, "kind": storefrontKind, "accountId": "self", "status": "live",
		"candidateRef": "blob://sites/sample/candidate/", "bundleRef": "blob://sites/sample/live/",
		"settings": map[string]any{"label": "private-setting"}, "sandboxSettings": map[string]any{"label": "private-setting"},
	}}
	files := new(bundleSpy)
	allowed := false
	reads, opens := 0, 0
	store := app.Row{ID: storeConcept + ":demo", Fields: map[string]any{
		"domain": "demo.myshopify.com", "accountId": "self", "storefrontTokenRef": tokenName("demo"),
	}}
	value := "fixture-value"
	var readErr, resolveErr error
	rt := &Runtime{
		get: func(_ context.Context, concept, id string) (app.Row, bool, error) {
			reads++
			if concept != storeConcept || id != storeConcept+":demo" {
				t.Fatal("wrong store lookup")
			}
			return store, true, readErr
		},
		resolve: func(_ context.Context, name string) (string, error) {
			opens++
			if name != tokenName("demo") {
				t.Fatal("foreign credential lookup")
			}
			return value, resolveErr
		},
	}
	h := sites.Handler{Files: files, Runtime: rt.Serve,
		Lookup: func(_ context.Context, name string) (app.Row, bool, error) { return site, name == host, nil },
		AuthorizeSandbox: func(w http.ResponseWriter, _ *http.Request, _ app.Row) bool {
			if !allowed {
				w.WriteHeader(http.StatusUnauthorized)
			}
			return allowed
		},
	}
	request := func(method, domain, path string, status int, want string) *httptest.ResponseRecorder {
		t.Helper()
		before := files.reads
		req := httptest.NewRequest(method, "https://"+domain+path, nil)
		if strings.HasSuffix(path, ".js") {
			req.Header.Set("Range", "bytes=0-3")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status || !strings.Contains(w.Body.String(), want) || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatalf("%s %s%s: got %d %q, expected %d containing %q", method, domain, path, w.Code, w.Body, status, want)
		}
		if !strings.HasPrefix(want, "bundle contents") {
			if before != files.reads || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("read bundle or allowed caching while gated")
			}
			for _, detail := range []string{"private-setting", "demo.myshopify.com", "fixture-value", "SHOPIFY_", "sensitive", "bundle contents", "<script"} {
				if strings.Contains(w.Body.String(), detail) || strings.Contains(w.Header().Get("Content-Security-Policy"), detail) {
					t.Fatalf("exposed %q", detail)
				}
			}
		}
		return w
	}
	const notice = "Assign and connect a Shopify store"
	binding := map[string]any{"storeId": "demo"}
	site.Fields["previewBinding"] = binding
	request("GET", sandbox, "/", 401, "")
	if reads != 0 || opens != 0 {
		t.Fatal("store lookup before authorization")
	}
	delete(site.Fields, "previewBinding")
	allowed = true
	for _, domain := range []string{host, sandbox} {
		for _, p := range []string{"/", "/products/example?ref=sensitive", "/index.html"} {
			w := request("GET", domain, p, 200, notice)
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || strings.Contains(w.Body.String(), "ERR-") {
				t.Fatal("expected a self-contained setup notice")
			}
		}
		request("HEAD", domain, "/", 200, "")
		request("GET", domain, "/main.js", 404, "")
		request("GET", domain, "/images/photo.webp", 404, "")
		request("GET", domain, "/runtime-config.json", 200, `"connectionState":"unbound"`)
	}
	if reads != 0 || opens != 0 {
		t.Fatal("unbound site reached a store")
	}
	site.Fields["binding"] = binding
	request("GET", host, "/", 200, "bundle contents sites/sample/live/")
	request("GET", sandbox, "/", 200, notice)
	site.Fields["previewBinding"] = binding
	request("GET", sandbox, "/", 200, "bundle contents sites/sample/candidate/")
	delete(site.Fields, "binding")
	request("GET", host, "/", 200, notice)
	request("GET", sandbox, "/", 200, "bundle contents sites/sample/candidate/")
	for _, change := range []func(){
		func() { value = "  " },
		func() { value = "fixture-value"; resolveErr = memql.ErrVariableNotFound },
		func() { resolveErr = nil; store.Fields["storefrontTokenRef"] = "" },
		func() { store.Fields["storefrontTokenRef"] = tokenName("other") },
		func() { store.Fields["storefrontTokenRef"] = tokenName("demo"); store.Fields["domain"] = "invalid" },
		func() { store.Fields["domain"] = "demo.myshopify.com"; store.Fields["accountId"] = "other" },
		func() { store.Fields["accountId"] = "self"; store.Fields["deleted"] = true },
		func() { delete(store.Fields, "deleted"); store.ID = storeConcept + ":other" },
	} {
		change()
		request("GET", sandbox, "/", 200, notice)
		request("GET", sandbox, "/main.js", 404, "")
		request("GET", sandbox, "/runtime-config.json", 200, `"connectionState":"unavailable"`)
	}
	store.ID = storeConcept + ":demo"
	request("GET", sandbox, "/", 200, "bundle contents sites/sample/candidate/")
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	refPattern := regexp.MustCompile("ERR-[a-f0-9]{32}")
	seen := map[string]bool{}
	for _, cause := range []*error{&readErr, &resolveErr} {
		*cause = errors.New("sensitive technical details")
		for _, p := range []string{"/", "/runtime-config.json", "/main.js"} {
			logs.Reset()
			w := request("GET", sandbox, p, 503, "with this reference")
			id := refPattern.FindString(w.Body.String())
			if id == "" || seen[id] || strings.Count(logs.String(), id) != 1 || strings.Contains(logs.String(), "fixture-value") {
				t.Fatal("expected a fresh reference matching one private entry")
			}
			if p == "/runtime-config.json" && !json.Valid(w.Body.Bytes()) {
				t.Fatal("expected JSON error")
			}
			seen[id] = true
		}
		request("HEAD", sandbox, "/", 503, "")
		*cause = nil
	}
	request("GET", sandbox, "/", 200, "bundle contents sites/sample/candidate/")
	h.Runtime = nil
	request("GET", sandbox, "/", 503, "Tell whoever runs this website")
}
