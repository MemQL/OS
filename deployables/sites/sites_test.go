package sites

import (
	"context"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/filestore"
)

func TestPublicHostnameTracksOnlyThePromotedVersion(t *testing.T) {
	root := t.TempDir()
	store, err := filestore.OpenDir(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	site := app.Row{ID: "v1:deployables:site:sample", Fields: map[string]any{"hostname": "sample.example.test", "kind": "static", "status": "live"}}
	lookup := func(_ context.Context, host string) (app.Row, bool, error) {
		return site, host == site.Fields["hostname"], nil
	}
	h := Handler{Lookup: lookup, Files: store}
	publish := func(version string) string {
		ref, err := UploadBundle(ctx, store, site.ID, map[string][]byte{"index.html": []byte(version), "help.html": []byte("help"), "guide/index.html": []byte("guide")})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	get := func(host, path string, status int, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
		if w.Code != status || (status == 200 && w.Body.String() != body) {
			t.Fatalf("%s%s: got %d %q", host, path, w.Code, w.Body.String())
		}
		if status == 200 && !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("missing CSP: %v", w.Header())
		}
	}
	a, b := publish("A"), publish("B")
	if a == b || publish("A") != a {
		t.Fatal("versions must address their contents")
	}
	site.Fields["bundleRef"] = a
	site.Fields["candidateRef"] = b
	get("sample.example.test", "/", 200, "A")
	get("sample.example.test", "/help", 200, "help")
	get("sample.example.test", "/guide", 200, "guide")
	get("unknown.example.test", "/", 404, "")
	get("sample.example.test", "/missing", 404, "")
	site.Fields["bundleRef"] = b
	get("sample.example.test", "/", 200, "B")
	site.Fields["kind"] = "spa"
	get("sample.example.test", "/docs", 200, "B")
	site.Fields["status"] = "draft"
	get("sample.example.test", "/", 404, "")
	site.Fields["status"] = "live"
	site.Fields["bundleRef"] = "blob://sites/other/version/"
	get("sample.example.test", "/", 404, "")
}

func TestAudienceOnlyOnEnabledLiveAliases(t *testing.T) {
	site := app.Row{ID: "v1:deployables:site:one", Fields: map[string]any{"status": "live", "hostname": "main.test", "accountId": "a"}}
	h := Handler{Lookup: func(_ context.Context, host string) (app.Row, bool, error) { return site, host == "main.test", nil }, Alias: func(_ context.Context, host string) (app.Row, bool, error) { return site, host == "public.test", nil }, Audience: func(w http.ResponseWriter, r *http.Request, account, id string) {
		if account != "a" || id != "one" {
			t.Fatal("scope")
		}
		w.WriteHeader(204)
	}}
	probe := func(host string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "https://"+host+"/_memql/audience", nil))
		if w.Code != status {
			t.Fatalf("%s %d", host, w.Code)
		}
	}
	probe("public.test", 404)
	site.Fields["settings"] = map[string]any{"consentBanner": "on", "audienceAnalytics": "on"}
	probe("main.test", 404)
	probe("test--main.test", 404)
	probe("unbound.test", 404)
	probe("public.test", 204)
}
