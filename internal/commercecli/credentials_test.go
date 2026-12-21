package commercecli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type exchangeTest func(*http.Request) (*http.Response, error)

func (f exchangeTest) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPrivateExchange(t *testing.T) {
	const host = "sample.myshopify.com"
	const pair = `{"client_id":"test-client","client_secret":"private-test-value"}`
	valid := `{"access_token":"sample-token","scope":"read_orders","expires_in":86399}`
	calls := 0
	body, status := valid, http.StatusOK
	transport := exchangeTest(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://"+host+"/admin/oauth/access_token" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil ||
			r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("client_id") != "test-client" || r.PostForm.Get("client_secret") != "private-test-value" || len(r.PostForm) != 3 {
			t.Fatal("unexpected destination or exchange parameters")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"https://elsewhere.invalid/"}}}, nil
	})
	token, err := exchange(context.Background(), transport, host, []byte(pair))
	if err != nil || token != "sample-token" || calls != 1 {
		t.Fatal("exchange failed")
	}
	for _, raw := range []string{"", "{}", pair + pair, strings.Replace(pair, "client_id", "unknown", 1), strings.Replace(pair, "test-client", " ", 1)} {
		if _, err := exchange(context.Background(), transport, host, []byte(raw)); err == nil {
			t.Fatal("invalid secret accepted")
		}
	}
	for _, bad := range []string{"", "https://sample.myshopify.com", "other.example.com", "sample.myshopify.com/elsewhere", "a.myshopify.com@elsewhere.invalid"} {
		if _, err := exchange(context.Background(), transport, bad, []byte(pair)); err == nil {
			t.Fatal("unexpected destination")
		}
	}
	if calls != 1 {
		t.Fatal("invalid inputs sent")
	}
	for _, tc := range []struct {
		status int
		body   string
	}{
		{200, strings.Replace(valid, "read_orders", "read_orders,write_orders", 1)},
		{200, strings.Replace(valid, "read_orders", "read_all_orders", 1)},
		{200, strings.Replace(valid, "86399", "10", 1)},
		{200, strings.Replace(valid, "sample-token", "", 1)},
		{200, valid + "x"},
		{200, valid + strings.Repeat(" ", 64000)},
		{307, valid},
		{401, `{"error":"private-test-value"}`},
	} {
		status, body = tc.status, tc.body
		before := calls
		token, err := exchange(context.Background(), transport, host, []byte(pair))
		if err != invalid || token != "" || calls != before+1 {
			t.Fatal("unsafe exchange, redirect, or provider diagnostic escaped")
		}
	}
}

func TestRefreshFromPrivatePipe(t *testing.T) {
	const host = "sample.myshopify.com"
	dir := t.TempDir()
	// The command refuses a directory other users can reach, and t.TempDir's mode follows the umask.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"-client-credentials", "-account", "one", "-store", "first", "-domain", host, "-directory", dir}
	grant := "read_orders"
	calls := 0
	rt := exchangeTest(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != host || r.URL.Scheme != "https" {
			t.Fatal("destination")
		}
		response := func(s string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(s))}, nil
		}
		if r.URL.Path == "/admin/oauth/access_token" {
			return response(`{"access_token":"fixture-token","expires_in":86399,"scope":"` + grant + `"}`)
		}
		if r.Header.Get("X-Shopify-Access-Token") != "fixture-token" {
			t.Fatal("grant missing")
		}
		b, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(b), "private-value") {
			t.Fatal("secret reached the orders request")
		}
		if strings.Contains(string(b), "StoreIdentity") {
			return response(`{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/New_York","plan":{"partnerDevelopment":true}}}}`)
		}
		return response(`{"data":{"orders":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`)
	})
	refresh := func() error {
		return collect(context.Background(), rt, args, strings.NewReader(`{"client_id":"sample-client","client_secret":"private-value"}`))
	}
	if err := refresh(); err != nil || calls != 3 {
		t.Fatal("first snapshot", err)
	}
	path := filepath.Join(dir, "one.first.sales.json")
	before, err := os.ReadFile(path)
	if err != nil || len(before) == 0 || strings.Contains(string(before), "private-value") || strings.Contains(string(before), "fixture-token") {
		t.Fatal("unsafe snapshot")
	}
	grant = "write_orders"
	if refresh() == nil || calls != 4 {
		t.Fatal("unapproved grant used")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("a failure replaced good data")
	}
}

func TestExactReferenceScope(t *testing.T) {
	for _, tc := range []struct {
		scope                string
		enabled, want, grant bool
	}{
		{"read_orders", false, false, true}, {"read_orders", true, false, true},
		{"read_orders,read_customers,read_products", false, false, false},
		{"read_products,read_orders,read_customers", true, true, true},
		{"read_orders,read_customers", true, false, false},
		{"read_orders,read_products,read_customers,write_orders", true, false, false},
		{"read_orders,read_orders,read_customers", true, false, false},
	} {
		details, ok := referenceScope(tc.scope, tc.enabled)
		if details != tc.want || ok != tc.grant {
			t.Error("permission mismatch", tc.scope)
		}
	}
}
