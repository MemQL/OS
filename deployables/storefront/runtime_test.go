package storefront

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MemQL/Engine/app"
)

func TestBoundStoreConfigAndHeadersUseOnlyTheBoundRow(t *testing.T) {
	const token = "test-public-value"
	const id = "v1:deployables:store:demo-store"
	for _, tc := range []struct {
		name, kind, binding, ref, domain, state string
		found, resolve, wantToken               bool
	}{
		{"bound", "shopify_storefront", "demo-store", "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN", "demo-store.myshopify.com", "connected", true, true, true},
		{"bound with canonical id", "shopify_storefront", id, "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN", "demo-store.myshopify.com", "connected", true, true, true},
		{"unbound", "shopify_storefront", "", "", "", "unbound", false, false, false},
		{"missing row", "shopify_storefront", "demo-store", "", "", "unavailable", false, false, false},
		{"mismatched reference", "shopify_storefront", "demo-store", "SHOPIFY_OTHER_STOREFRONT_TOKEN", "demo-store.myshopify.com", "unavailable", true, false, false},
		{"empty reference", "shopify_storefront", "demo-store", "", "demo-store.myshopify.com", "unavailable", true, false, false},
		{"unreadable secret", "shopify_storefront", "demo-store", "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN", "demo-store.myshopify.com", "unavailable", true, true, false},
		{"invalid domain", "shopify_storefront", "demo-store", "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN", "invalid domain", "unavailable", true, false, false},
		{"ordinary site", "spa", "demo-store", "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN", "demo-store.myshopify.com", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := app.Row{Fields: map[string]any{
				"hostname": "site.example.test", "kind": tc.kind, "accountId": "self", "binding": map[string]any{"storeId": tc.binding},
				"settings": map[string]any{"root": "yes", "channel": "default"}, "storeSettings": map[string]any{"demo-store": map[string]any{"channel": "bound"}},
			}}
			reads, secrets := 0, 0
			rt := &Runtime{
				get: func(_ context.Context, concept, queryID string) (app.Row, bool, error) {
					reads++
					if concept != "v1:deployables:store" || queryID != id {
						t.Fatalf("unexpected store read %s, %s", concept, queryID)
					}
					return app.Row{ID: id, Fields: map[string]any{"accountId": "self", "domain": tc.domain, "storefrontTokenRef": tc.ref, "apiVersion": "2026-07"}}, tc.found, nil
				},
				resolve: func(_ context.Context, name string) (string, error) {
					secrets++
					if name != "SHOPIFY_DEMO-STORE_STOREFRONT_TOKEN" {
						t.Fatalf("resolved %q", name)
					}
					if !tc.wantToken {
						return "", errors.New("private resolver error")
					}
					return token, nil
				},
			}
			rr := httptest.NewRecorder()
			rr.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:")
			if !rt.Serve(rr, httptest.NewRequest("GET", "http://site.example.test/runtime-config.json", nil), site) {
				t.Fatal("did not serve config")
			}
			if rr.Code != 200 || rr.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(rr.Result().Status, rr.Header())
			}
			var doc struct {
				Storefront *struct{ Kind, ConnectionState, StoreDomain, StorefrontToken string }
				Settings   map[string]string
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if tc.kind == "shopify_storefront" {
				if doc.Storefront == nil || doc.Storefront.Kind != tc.kind || doc.Storefront.ConnectionState != tc.state || (doc.Storefront.StorefrontToken == token) != tc.wantToken {
					t.Fatalf("wrong storefront %+v", doc.Storefront)
				}
			} else if doc.Storefront != nil {
				t.Fatal("unexpected storefront")
			}
			if (reads > 0) != (tc.kind == "shopify_storefront" && tc.binding != "") || (secrets == 1) != tc.resolve {
				t.Fatalf("unexpected lookups rows=%d secrets=%d", reads, secrets)
			}
			if doc.Settings["root"] != "yes" || (doc.Settings["channel"] == "bound") != (tc.kind == "shopify_storefront" && tc.binding != "") {
				t.Fatalf("settings: %v", doc.Settings)
			}
			if tc.wantToken && doc.Settings["storefrontApiVersion"] != "2026-07" {
				t.Fatal(doc.Settings)
			}
			policy := rr.Header().Get("Content-Security-Policy")
			wantHost := tc.kind == "shopify_storefront" && tc.found && tc.domain == "demo-store.myshopify.com"
			if strings.Contains(policy, "https://demo-store.myshopify.com") != wantHost || !strings.Contains(policy, "script-src 'self';") || strings.Contains(policy, "invalid domain") {
				t.Fatalf("unexpected policy %q", policy)
			}
			if strings.Contains(rr.Body.String(), "SHOPIFY_") || strings.Contains(rr.Body.String(), "private resolver error") {
				t.Fatal("configuration exposed a private detail")
			}
			before := secrets
			if rt.Serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://site.example.test/style.css", nil), site) {
				t.Fatal("intercepted bundle file")
			}
			if secrets != before {
				t.Fatal("opened a secret to serve a file")
			}
			head := httptest.NewRecorder()
			if !rt.Serve(head, httptest.NewRequest(http.MethodHead, "/runtime-config.json", nil), site) || head.Body.Len() != 0 || secrets != before {
				t.Fatal("HEAD read credential or returned body")
			}
		})
	}
}

func TestPreviouslyWrittenInvalidSettingsAreExcluded(t *testing.T) {
	row := app.Row{Fields: map[string]any{"kind": "static", "settings": map[string]any{"apiBase": "public", "privateRef": "internal-name", "bad-key": "invalid"}}}
	rr := httptest.NewRecorder()
	(&Runtime{}).Serve(rr, httptest.NewRequest("GET", "/runtime-config.json", nil), row)
	if strings.Contains(rr.Body.String(), "internal-name") || strings.Contains(rr.Body.String(), "bad-key") || !strings.Contains(rr.Body.String(), "apiBase") {
		t.Fatal("config exposed an invalid stored setting")
	}
}
