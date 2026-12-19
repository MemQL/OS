package deployables

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestStoreChoicesRechecked(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	account := "v1:accounts:account:self"
	rows := []map[string]any{
		{"accountId": account, "id": "v1:deployables:store:base", "domain": "one.myshopify.com", "storefrontTokenRef": "hidden-ref"},
		{"accountId": account, "id": "v1:deployables:store:next", "domain": "two.myshopify.com", "isDevelopment": true, "storefrontTokenRef": "hidden-ref"}}
	pkg := ""
	bound := rows
	calls := 0
	r := inventoryReader{can: func(c string) bool { return c == partPrefix+"store" }, read: func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{{"id": "v1:deployables:site:web", "accountId": account, "kind": "shopify_storefront", "packageId": pkg, "status": "live", "hostname": "demo.example", "createdAt": "2026-11-21T00:00:00Z", "binding": map[string]any{"storeId": "base"}, "previewBinding": map[string]any{"storeId": "next"}}}, nil
		case "storeById":
			if args["storeId"] == "next" {
				return bound[1:2], nil
			}
			return bound[:1], nil
		case "storeChoices":
			calls++
			if args["accountId"] != "self" {
				t.Fatal("wrong organization")
			}
			return rows, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	page := func() (*operationPage, error) {
		return r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "stores"})
	}
	v, err := page()
	if err != nil || len(v.Choices) != 2 || v.Choices[1].Label != "two.myshopify.com · Development store" || v.Choices[1].ID != "next" {
		t.Fatal("bad options", err)
	}
	warning := "Automatic builds can restore"
	if len(v.Records) != 2 || strings.Contains(v.Records[1].Note, warning) {
		t.Fatal("unexpected package warning")
	}
	pkg = "v1:deployables:package:example"
	packaged, err := page()
	if err != nil || len(packaged.Records) != 2 || packaged.Records[1].ID != "bindTest" || !strings.Contains(packaged.Records[1].Note, warning) || strings.Contains(packaged.Records[0].Note, warning) {
		t.Fatal("missing or misplaced package warning")
	}
	pkg = ""
	for _, pin := range []string{"self/base/one.myshopify.com", "other/base/one.myshopify.com", "self/next/one.myshopify.com", "self/base/different.myshopify.com"} {
		t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", pin)
		p, err := page()
		expected := pin == "self/base/one.myshopify.com"
		if err != nil || strings.Contains(p.Choices[0].Label, "Development store") != expected || len(p.Facts) == 0 || strings.Contains(p.Facts[0].Note, "Development store") != expected || (p.Revision != v.Revision) != expected {
			t.Fatal("wrong development label for reporting pin")
		}
	}
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "")
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "hidden-ref") {
		t.Fatal("credential reference in selector")
	}
	for _, input := range []string{"ghost", "", "v1:deployables:store:next"} {
		if _, err := v.apply(context.Background(), map[string]any{"operation": "bind", "entry": input, "revision": v.Revision}, nil); err == nil {
			t.Fatal("unlisted store accepted")
		}
	}
	rows[1]["domain"] = "changed.myshopify.com"
	next, err := page()
	if err != nil || v.Revision == next.Revision {
		t.Fatal("destination changed without review")
	}
	if _, err = next.apply(context.Background(), map[string]any{"operation": "bindTest", "entry": "next", "revision": v.Revision}, nil); err == nil {
		t.Fatal("stale review")
	}
	rows = append(rows, map[string]any{"accountId": account, "id": "v1:deployables:store:duplicate", "domain": "ONE.myshopify.com"})
	ambiguous, err := page()
	if err != nil || len(ambiguous.Choices) != 0 || len(ambiguous.Records) != 0 || len(ambiguous.changes) != 0 {
		t.Fatal("ambiguous store section must remain read-only", err)
	}
	facts := map[string]string{}
	for _, fact := range ambiguous.Facts {
		facts[fact.Label] = fact.Note
	}
	if facts["Production"] != "one.myshopify.com" || facts["Sandbox"] != "changed.myshopify.com · Development store" || !strings.Contains(facts["Store changes"], "same domain") {
		t.Fatal("missing bound stores or duplicate domain explanation")
	}
	for _, op := range []string{"bind", "bindTest"} {
		if _, err := ambiguous.apply(context.Background(), map[string]any{"operation": op, "entry": "next", "revision": next.Revision}, nil); err == nil {
			t.Fatal("ambiguous catalog accepted prior review")
		}
	}
	rows = append(rows, map[string]any{"accountId": "other", "id": "v1:deployables:store:other", "domain": "other.myshopify.com"})
	if _, err := page(); err == nil {
		t.Fatal("duplicate domain masked cross-account row")
	}
	rows = rows[:2]
	rows[1]["domain"] = "two.myshopify.com"
	rows[1]["isDevelopment"] = false
	live, err := page()
	if err != nil || live.Revision == v.Revision {
		t.Fatal("store type changed without review")
	}
	saved := rows
	rows = make([]map[string]any, 101)
	rows[0] = saved[0]
	if v, err := page(); err != nil || len(v.Choices) > 0 || len(v.Records) > 0 {
		t.Fatal("partial selector exposed")
	}
	rows = saved
	rows[1]["accountId"] = "other"
	if _, err = page(); err == nil {
		t.Fatal("cross-account option")
	}
	rows[1]["accountId"] = account
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	before := calls
	if p, err := page(); err != nil || len(p.Choices) != 0 || len(p.Records) != 0 || calls != before {
		t.Fatal("disabled picker read")
	}
	r.can = func(string) bool { return false }
	if _, err := page(); err == nil || calls != before {
		t.Fatal("ungranted catalog")
	}
}
