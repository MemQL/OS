package commerce

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReport(t *testing.T) {
	now := time.Date(2026, 3, 11, 17, 0, 0, 0, time.UTC)
	base := Dataset{Currency: "USD", Zone: "America/Denver", Since: now.AddDate(0, 0, -59), AsOf: now}
	base.Events = []Event{
		{At: now.AddDate(0, 0, -12), Order: true, Total: 450, Gross: 400, Units: 2, Product: "A"},
		{At: now.AddDate(0, 0, -5), Order: true, Total: 1020, Gross: 1000, Discount: 100, Units: 1, Product: "B"},
		{At: now.AddDate(0, 0, -2), Total: -450, Reversal: 400, Units: -2, Product: "A"},
	}
	w, err := base.Window("week")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Measures) != 8 || len(w.Measures[0].Points) != 7 || len(w.Measures[0].Before) != 7 || !w.Comparable {
		t.Fatal("series or previous period missing")
	}
	for _, c := range w.Totals {
		want := map[string]int64{"total": 570, "net": 500, "average": 900, "gross": 1000, "discounts": 100, "reversals": 400, "orders": 1, "units": -1}
		if c.Value == nil || *c.Value != want[c.ID] {
			t.Fatalf("bad %s: %v", c.ID, c.Value)
		}
		if c.ID == "total" && (c.Before == nil || *c.Before != 450 || c.Unit != "currency:USD:2") {
			t.Fatal("previous, unit")
		}
	}
	if w.Start != "2026-03-05T07:00:00Z" || w.Ranks["products"][0].Label != "B" {
		t.Fatal("local day or products")
	}
	month, _ := base.Window("month")
	if month.Comparable || len(month.Measures[0].Before) != 0 || month.Totals[0].Before != nil {
		t.Fatal("unavailable prior")
	}
	q, _ := base.Window("quarter")
	if q.Measures[0].Points[0].Value != nil || q.Totals[0].Value != nil {
		t.Fatal("partial history reported as complete")
	}
	if _, err := base.Window("bad"); err == nil {
		t.Fatal("interval")
	}
	base.Zone = "bad"
	if _, err := base.Window("week"); err == nil {
		t.Fatal("zone")
	}
}
func TestMinor(t *testing.T) {
	for _, x := range []struct {
		v    string
		n    int
		want int64
	}{{"123.45", 2, 12345}, {"-0.10", 2, -10}, {"2", 0, 2}, {"7.0890", 3, 7089}} {
		if v, e := minor(x.v, x.n); e != nil || v != x.want {
			t.Fatal(x, v, e)
		}
	}
	for _, x := range []string{"NaN", "1.001", "-", "9e9", "", "99999999999999999999"} {
		if _, e := minor(x, 2); e == nil {
			t.Fatal(x)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }
func fixture(raw string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}
}
func TestShopify(t *testing.T) {
	now := time.Date(2026, 3, 11, 17, 0, 0, 0, time.UTC)
	b := Binding{Domain: "sample.myshopify.com", Development: true}
	count := 0
	mock := transport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.URL.Host != b.Domain || r.Method != "POST" || r.URL.Scheme != "https" || r.Header.Get("X-Shopify-Access-Token") != "fixture" {
			t.Fatal("origin")
		}
		var input struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(input.Query, "email") || strings.Contains(input.Query, "customer") || strings.Contains(input.Query, "address") {
			t.Fatal("identity")
		}
		if strings.Contains(input.Query, "myshopifyDomain") {
			return fixture(`{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":true}}}}`), nil
		}
		if count == 2 {
			return fixture(`{"data":{"orders":{"pageInfo":{"hasNextPage":true,"endCursor":"more"},"nodes":[]}}}`), nil
		}
		if input.Variables["after"] != "more" {
			t.Fatal("pagination")
		}
		return fixture(orderFixture), nil
	})
	ds, err := Fetch(context.Background(), mock, b, "fixture", now)
	if err != nil {
		t.Fatal(err)
	}
	w, err := ds.Window("week")
	if err != nil || *w.Totals[0].Value != 1080 || *w.Totals[1].Value != 1000 || count != 3 {
		t.Fatal("sale totals", err, count)
	}
	b.Development = false
	if _, err = Fetch(context.Background(), mock, b, "fixture", now); err == nil {
		t.Fatal("wrong shop type")
	}
	for _, domain := range []string{"invalid", "shop.myshopify.com@evil.invalid", "example.test", "a.myshopify.com/b"} {
		if _, err = Fetch(context.Background(), mock, Binding{Domain: domain}, "fixture", now); err == nil {
			t.Fatal(domain)
		}
	}
	b.Development = true
	for _, body := range []string{`{"errors":[{"message":"fixture"}]}`, `{"data":{}}`, `<html>`} {
		_, err = Fetch(context.Background(), transport(func(*http.Request) (*http.Response, error) { return fixture(body), nil }), b, "fixture", now)
		if err == nil || strings.Contains(fmt.Sprint(err), "fixture") {
			t.Fatal("provider diagnostics escaped")
		}
	}
}

const orderFixture = `{"data":{"orders":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"order","test":true,"processedAt":"2026-03-10T20:00:00Z","agreements":{"pageInfo":{"hasNextPage":false},"nodes":[{"happenedAt":"2026-03-10T20:00:00Z","sales":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"s","lineType":"PRODUCT","actionType":"ORDER","quantity":1,"lineItem":{"title":"Example"},"totalAmount":{"shopMoney":{"amount":"10.8","currencyCode":"USD"}},"totalTaxAmount":{"shopMoney":{"amount":"0.80","currencyCode":"USD"}},"totalDiscountAmountBeforeTaxes":{"shopMoney":{"amount":"2","currencyCode":"USD"}}}]}}]}}]}}}`
