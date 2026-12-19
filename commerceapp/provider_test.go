package commerce

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSnapshotIsolation(t *testing.T) {
	now := time.Date(2026, 3, 11, 17, 0, 0, 0, time.UTC)
	d := Dataset{Currency: "USD", Zone: "America/Denver", Since: now.AddDate(0, 0, -59), AsOf: now, Events: []Event{{At: now.Add(-time.Hour), Total: 450, Gross: 450, Order: true, Units: 1, Product: "Example"}}}
	dir := t.TempDir()
	key := Store{Account: "self", ID: "one", Binding: Binding{Domain: "demo.myshopify.com", Development: true}}
	if err := Publish(dir, key, d); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir, key, "week", now); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir, key, "week", now.Add(time.Hour)); err == nil {
		t.Fatal("stale")
	}
	for _, bad := range []Store{{Account: "other", ID: key.ID, Binding: key.Binding}, {Account: key.Account, ID: "two", Binding: key.Binding}, {Account: key.Account, ID: key.ID, Binding: Binding{Domain: key.Domain}}, {Account: "../self", ID: key.ID, Binding: key.Binding}} {
		if _, err := Read(dir, bad, "week", now); err == nil {
			t.Fatal("scope")
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("unexpected files")
	}
	site := map[string]any{"accountId": "v1:accounts:account:self", "id": "v1:deployables:site:shop", "kind": "shopify_storefront", "binding": map[string]any{"storeId": "one"}, "previewBinding": map[string]any{"storeId": "one"}}
	reader := func(_ context.Context, name string, args map[string]any) (map[string]any, error) {
		if name == "siteById" {
			return site, nil
		}
		return map[string]any{"id": "one", "accountId": "self", "domain": key.Domain, "isDevelopment": true}, nil
	}
	got, shared, err := resolve(context.Background(), reader, "self", "shop", "sandbox")
	if err != nil || got != key || !shared {
		t.Fatal("binding", err)
	}
	for _, bad := range []string{"", "other", "one", "../"} {
		if _, _, err := resolve(context.Background(), reader, "self", "shop", bad); err == nil {
			t.Fatal("placement")
		}
	}
	site["accountId"] = "other"
	if _, _, err := resolve(context.Background(), reader, "self", "shop", "production"); err == nil {
		t.Fatal("foreign account")
	}
}

func TestDevelopmentReportingPin(t *testing.T) {
	key := Store{Account: "self", ID: "demo", Binding: Binding{Domain: "sample.myshopify.com"}}
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "self/demo/sample.myshopify.com")
	got, ok := reportStore(key)
	if !ok || !got.Development || key.Development {
		t.Fatal("report classification")
	}
	for _, k := range []Store{{"other", "demo", key.Binding}, {"self", "other", key.Binding}, {"self", "demo", Binding{Domain: "other.myshopify.com"}}} {
		if _, ok := reportStore(k); ok {
			t.Fatal("report pin crossed store")
		}
	}
}
