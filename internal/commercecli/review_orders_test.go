package commercecli

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
)

// The reader serves one pinned shop over a socket in a private directory, with
// exactly the two read scopes, and a live shop only when that is allowed.
func TestReviewOrders(t *testing.T) {
	dir, err := os.MkdirTemp("", "orders") // a socket's name is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	credentials := filepath.Join(dir, "pair")
	if err := os.WriteFile(credentials, []byte(`{"client_id":"test-app","client_secret":"test-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	scope, development, exchanges := "read_products,read_orders", "true", 0
	rt := exchangeTest(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "sample.myshopify.com" {
			t.Error("wrong destination")
		}
		body := `{"data":{"orders":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`
		if r.URL.Path == "/admin/oauth/access_token" {
			exchanges++
			body = `{"access_token":"example","scope":"` + scope + `","expires_in":86399}`
		} else if raw, _ := io.ReadAll(r.Body); strings.Contains(string(raw), "StoreIdentity") {
			body = `{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":` + development + `}}}}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	to := time.Now().Add(-21 * 24 * time.Hour)
	read := func(live bool) error {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		done, private := make(chan error, 1), filepath.Join(dir, "p")
		go func() { done <- serveOrders(ctx, rt, credentials, private, "self/demo/sample.myshopify.com", live) }()
		defer func() {
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
		socket := filepath.Join(private, commerce.PaidOrdersSocket)
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(socket); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if fi, err := os.Stat(private); err != nil || fi.Mode().Perm() != 0700 {
			t.Errorf("the socket's directory is %v, %v", fi, err)
		}
		source := commerce.PaidSource(socket)
		_, _, err := source.Window(ctx, to.Add(-72*time.Hour), to)
		if err == nil {
			_, _, err = source.Window(ctx, to.Add(-72*time.Hour), to)
		}
		return err
	}
	if err := read(false); err != nil || exchanges != 1 {
		t.Fatalf("a development shop: %v after %d exchanges, want one token for both reads", err, exchanges)
	}
	development = "false"
	if read(false) == nil {
		t.Fatal("a live shop was read without being allowed")
	}
	if err := read(true); err != nil {
		t.Fatalf("an allowed live shop: %v", err)
	}
	for _, scope = range []string{"read_orders", "read_orders,read_products,read_customers", "read_all_orders,read_orders,read_products", "write_orders,read_products"} {
		if read(true) == nil {
			t.Errorf("read with the scope %s", scope)
		}
	}
	for _, pin := range []string{"", "self/demo", "self/demo/elsewhere.example.com", "se lf/demo/sample.myshopify.com"} {
		if serveOrders(t.Context(), rt, credentials, filepath.Join(dir, "q"), pin, false) == nil {
			t.Errorf("served %q", pin)
		}
	}
}
