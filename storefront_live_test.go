//go:build live

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/secret"
)

func requireStoreSetup(t *testing.T, data []byte) {
	t.Helper()
	page := string(data)
	if !strings.Contains(page, "Assign and connect a Shopify store") || strings.Contains(page, "storefront fixture") || strings.Contains(page, "myshopify.com") || strings.Contains(page, "<script") {
		t.Fatal("expected only the store setup notice")
	}
}

// verifyLiveStorefront exercises the actual sites node and a sealed secret on
// the fresh instance. The token is a fixture and is never sent to a vendor.
func verifyLiveStorefront(t *testing.T, ctx context.Context, owner *livePerson, sitesHTTP, siteID, hostname string) {
	t.Helper()
	const storeID = "runtime-test-store"
	const domain = "runtime-test-store.myshopify.com"
	const tokenName = "SHOPIFY_RUNTIME-TEST-STORE_STOREFRONT_TOKEN"
	const token = "fixture-public-storefront-value"

	get := func(path string) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+sitesHTTP+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = hostname
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s status %s", path, resp.Status)
		}
		return resp.Header, b
	}
	config := func(wantState string) {
		t.Helper()
		headers, data := get("/runtime-config.json")
		if headers.Get("Cache-Control") != "no-store" {
			t.Fatal("config must not be cached")
		}
		if strings.Contains(string(data), tokenName) {
			t.Fatal("config disclosed secret reference")
		}
		var doc struct {
			Storefront struct{ Kind, ConnectionState, StoreDomain, StorefrontToken string }
			Settings   map[string]string
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Storefront.Kind != "shopify_storefront" || doc.Storefront.ConnectionState != wantState {
			t.Fatalf("store state = %q, want %q", doc.Storefront.ConnectionState, wantState)
		}
		if wantState == "connected" {
			if doc.Storefront.StoreDomain != domain || doc.Storefront.StorefrontToken != token || doc.Settings["storefrontApiVersion"] != "2026-07" || doc.Settings["customerAccountClientId"] != "fixture-channel" {
				t.Fatal("config did not match the bound store")
			}
		} else if doc.Storefront.StorefrontToken != "" || doc.Storefront.StoreDomain != "" || len(doc.Settings) != 0 {
			t.Fatal("incomplete setup exposed store details or settings")
		}
	}
	run := func(name string, args map[string]any) {
		t.Helper()
		if _, err := owner.queries.ExecuteNamed(ctx, name, call(t, "mutation "+name, args)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	config("unbound")
	headers, initial := get("/")
	requireStoreSetup(t, initial)
	if !strings.Contains(headers.Get("Cache-Control"), "no-store") || strings.Contains(headers.Get("Content-Security-Policy"), domain) {
		t.Fatal("unexpected unbound site response")
	}
	cipher, fingerprint, err := secret.Encrypt(token)
	if err != nil {
		t.Fatal(err)
	}
	run("createStore", map[string]any{"storeId": storeID, "domain": domain, "storefrontTokenRef": tokenName, "apiVersion": "2026-07", "isDevelopment": true})
	run("updateSiteStoreSettings", map[string]any{"siteId": siteID, "storeSettings": map[string]any{storeID: map[string]any{"customerAccountClientId": "fixture-channel"}}})
	run("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": storeID})
	// A binding and credential name alone do not make a store ready.
	config("unavailable")
	_, pending := get("/")
	requireStoreSetup(t, pending)
	run("setGlobalSecret", map[string]any{"id": "runtime-storefront-fixture", "name": tokenName, "encryptedValue": cipher, "fingerprint": fingerprint, "kind": "vendor_api_key"})
	config("connected")
	headers, serving := get("/")
	if string(serving) != "storefront fixture" || !strings.Contains(headers.Get("Content-Security-Policy"), "https://"+domain) {
		t.Fatal("bound site did not serve its bundle with the store's policy")
	}
	wrong := fmt.Sprintf("insert(%s, id=%s, payload={\"storefrontTokenRef\":\"SHOPIFY_OTHER_STOREFRONT_TOKEN\"})", parser.QuoteString("v1:deployables:store"), parser.QuoteString(storeID))
	_, err = owner.queries.ExecuteNamed(ctx, "insert", wrong)
	requireLiveValidationError(t, err)
	config("connected")
	run("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": ""})
	config("unbound")
	headers, after := get("/")
	if string(initial) != string(after) || strings.Contains(headers.Get("Content-Security-Policy"), domain) {
		t.Fatal("clearing the binding failed to restore the original setup notice or kept the store in its policy")
	}
}
