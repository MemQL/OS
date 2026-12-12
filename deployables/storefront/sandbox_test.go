package storefront

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/OS/deployables/sites"
)

func TestSandboxConfigUsesOnlyItsExplicitStoreAndSettings(t *testing.T) {
	const host = "sample.example.test"
	const account = "v1:accounts:account:self"
	for _, tc := range []struct {
		name, previewID, storeAccount, state string
		found, deleted                       bool
	}{
		{"separate", "v1:deployables:store:preview", account, "connected", true, false},
		{"explicitly shared", "live", "self", "connected", true, false},
		{"unbound", "", account, "unbound", true, false},
		{"missing", "preview", account, "unavailable", false, false},
		{"deleted", "preview", account, "unavailable", true, true},
		{"another account", "preview", "v1:accounts:account:other", "unavailable", true, false},
		{"unowned", "preview", "", "unavailable", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := app.Row{ID: sites.SiteConcept + ":sample", Fields: map[string]any{
				"hostname": host, "status": "live", "kind": storefrontKind, "accountId": account,
				"bundleRef": "blob://sites/sample/active/", "candidateRef": "blob://sites/sample/candidate/",
				"binding": map[string]any{"storeId": "live"}, "settings": map[string]any{"root": "public-only"},
				"sandboxSettings": map[string]any{"sandbox": "yes"},
				"storeSettings":   map[string]any{"live": map[string]any{"store": "live"}, "preview": map[string]any{"store": "preview"}},
			}}
			if tc.previewID != "" {
				site.Fields["previewBinding"] = map[string]any{"storeId": tc.previewID}
			}
			id := bareID(tc.previewID)
			domain := id + ".myshopify.com"
			reads, opens := 0, 0
			rt := &Runtime{
				get: func(_ context.Context, concept, wanted string) (app.Row, bool, error) {
					reads++
					if id == "" || concept != storeConcept || wanted != storeConcept+":"+id {
						t.Fatalf("unrequested store read: %s %s", concept, wanted)
					}
					return app.Row{ID: wanted, Fields: map[string]any{
						"accountId": tc.storeAccount, "domain": domain, "apiVersion": "2026-07",
						"storefrontTokenRef": tokenName(id), "deleted": tc.deleted,
					}}, tc.found, nil
				},
				resolve: func(_ context.Context, name string) (string, error) {
					opens++
					if name != tokenName(id) {
						t.Fatalf("resolved another store's value")
					}
					return id + "-value", nil
				},
			}
			h := sites.Handler{
				Runtime:          rt.Serve,
				Lookup:           func(_ context.Context, name string) (app.Row, bool, error) { return site, name == host, nil },
				AuthorizeSandbox: func(http.ResponseWriter, *http.Request, app.Row) bool { return true },
			}
			request := func(method string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(method, "https://test--"+host+"/runtime-config.json", nil))
				return w
			}
			if rr := request("POST"); rr.Code != 405 || reads != 0 || opens != 0 {
				t.Fatal("unsupported method reached runtime")
			}
			wantOpens := 0
			if tc.state == "connected" {
				wantOpens = 1
			}
			if rr := request("HEAD"); rr.Code != 200 || rr.Body.Len() != 0 || opens != wantOpens {
				t.Fatal("HEAD skipped the connection check or returned content")
			}
			rr := request("GET")
			var doc document
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &doc) != nil || doc.Storefront == nil ||
				doc.Storefront.ConnectionState != tc.state || !strings.Contains(rr.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("unexpected config response %d %s", rr.Code, rr.Body)
			}
			if (doc.Settings["sandbox"] == "yes") != (tc.state == "connected") || doc.Settings["root"] != "" {
				t.Fatalf("sandbox did not isolate settings: %v", doc.Settings)
			}
			csp := rr.Header().Get("Content-Security-Policy")
			if tc.state == "connected" {
				if opens != 2 || doc.Storefront.StoreDomain != domain || doc.Storefront.StorefrontToken != id+"-value" ||
					doc.Settings["storefrontApiVersion"] != "2026-07" || doc.Settings["store"] != id || !strings.Contains(csp, "https://"+domain) {
					t.Fatal("sandbox did not select the configured store")
				}
			} else if len(doc.Settings) != 0 || opens != 0 || doc.Storefront.StoreDomain != "" || doc.Storefront.StorefrontToken != "" ||
				doc.Settings["storefrontApiVersion"] != "" || doc.Settings["store"] != "" || strings.Contains(csp, ".myshopify.com") {
				t.Fatal("a missing or inaccessible store influenced the sandbox")
			}
		})
	}
}
