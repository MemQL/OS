package commercecli

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerRechecksDevelopment(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "pair")
	if err := os.WriteFile(path, []byte(`{"client_id":"test-app","client_secret":"test-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var live bool
	orders := 0
	rt := exchangeTest(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "sample.myshopify.com" {
			t.Fatal("wrong destination")
		}
		result := `{"access_token":"example","scope":"read_orders","expires_in":86399}`
		if r.URL.Path != "/admin/oauth/access_token" {
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "StoreIdentity") {
				result = `{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/New_York","plan":{"partnerDevelopment":true}}}}`
				if live {
					result = strings.Replace(result, "true", "false", 1)
				}
			} else {
				orders++
				result = `{"data":{"orders":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(result))}, nil
	})
	dir := filepath.Join(d, "data")
	pass := func() error { return refresh(context.Background(), rt, path, dir, "self/demo/sample.myshopify.com") }
	if err := pass(); err != nil || orders != 1 {
		t.Fatal("initial read", err)
	}
	if err := pass(); err != nil || orders != 2 {
		t.Fatal("second read", err)
	}
	live = true
	if pass() == nil || orders != 2 {
		t.Fatal("live store contacted for orders")
	}
}

func TestReferencesAreOptInAndReversible(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pair")
	if err := os.WriteFile(path, []byte(`{"client_id":"test","client_secret":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	scope := "read_orders"
	var queried bool
	rt := exchangeTest(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		q := string(raw)
		body := `{"access_token":"fixture","scope":"` + scope + `","expires_in":7200}`
		if r.URL.Path != "/admin/oauth/access_token" {
			if strings.Contains(q, "StoreIdentity") {
				body = `{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":true}}}}`
			} else {
				queried = strings.Contains(q, "customer{id}") && strings.Contains(q, "product{id}")
				body = `{"data":{"orders":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}`
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	data := filepath.Join(dir, "data")
	collectOnce := func() error { return refresh(context.Background(), rt, path, data, "self/demo/sample.myshopify.com") }
	t.Setenv("MEMQL_COMMERCE_REFERENCES", "on")
	if collectOnce() != nil || queried {
		t.Fatal("old grant must continue serving")
	}
	scope = "read_products,read_orders,read_customers"
	if collectOnce() != nil || !queried {
		t.Fatal("missing approved fields")
	}
	t.Setenv("MEMQL_COMMERCE_REFERENCES", "")
	if collectOnce() == nil {
		t.Fatal("disabled reader accepted broader scope")
	}
	scope = "read_orders"
	if collectOnce() != nil || queried {
		t.Fatal("narrow grant should recover")
	}
}
