package commerce

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func exampleSales() Dataset {
	now := time.Date(2026, 3, 11, 17, 0, 0, 0, time.UTC)
	day := func(i int) time.Time { return now.AddDate(0, 0, i) }
	return Dataset{Currency: "USD", Zone: "America/Denver", AsOf: now, Since: day(-59), References: true, Events: []Event{
		{At: day(-61), Order: true, Buyer: "anonymous-outside"},
		{At: day(-36), Order: true, Buyer: "earlier-buyer"},
		{At: day(-10), Order: true, Buyer: "earlier-buyer", Product: "Old name", ProductID: "catalogue-one", Gross: 850, Units: 2},
		{At: day(-8), Order: true, Buyer: "repeat-buyer"},
		{At: day(-1), Order: true, Buyer: "repeat-buyer", Product: "Cup", ProductID: "catalogue-one", Gross: 1200, Discount: 200, Units: 2},
		{At: day(-4), Order: true, Buyer: "repeat-buyer"},
		{At: day(-2), Order: true, Buyer: "anonymous-outside", Product: "Cup", ProductID: "catalogue-two", Gross: 500, Units: 1},
		{At: day(-3), Order: true, Buyer: "anonymous-outside"},
		{At: day(-1), Order: true},
		{At: day(-1), Order: true},
		{At: day(-1), Product: "Cup", ProductID: "catalogue-one", Reversal: 400, Units: -1},
	}}
}
func TestObservedBuyers(t *testing.T) {
	d := exampleSales()
	w, e := d.Window("week")
	if e != nil || w.Buyers == nil || *w.Buyers != (Buyers{New: 1, Returning: 1, Unassigned: 2}) || w.PreviousBuyers == nil || *w.PreviousBuyers != (Buyers{New: 1, Returning: 1}) {
		t.Fatalf("distinct customers in each window, guests counted separately: %+v %+v %v", w.Buyers, w.PreviousBuyers, e)
	}
	if w.BuyerSince != stamp(d.Since) {
		t.Fatal("history origin missing")
	}
	q, _ := d.Window("quarter")
	if q.PreviousBuyers != nil || q.Buyers == nil || q.Buyers.New != 3 || q.Buyers.Returning != 0 || q.Buyers.Unassigned != 2 {
		t.Fatal("partial window")
	}
	d.References = false
	w, _ = d.Window("week")
	if w.Buyers != nil || w.PreviousBuyers != nil || w.BuyerSince != "" {
		t.Fatal("fabricated customer data without grant")
	}
}
func TestProductBreakdown(t *testing.T) {
	d := exampleSales()
	w, _ := d.Window("week")
	r := w.Ranks["products"]
	if len(r) != 2 || r[0].Label == r[1].Label || r[0].Key == "" || r[0].Value != 600 || r[1].Value != 500 {
		t.Fatal("stable products sharing a title", r)
	}
	detail, err := w.Select(r[0].Key)
	if err != nil || detail.Product != r[0].Label || detail.Buyers != nil || len(detail.Measures) != 5 || len(detail.Ranks) != 0 || len(detail.Products) != 0 {
		t.Fatal("detail projection", err)
	}
	for _, m := range detail.Totals {
		if m.Value == nil || m.Before == nil || *m.Value != map[string]int64{"net": 600, "gross": 1200, "discounts": 200, "reversals": 400, "units": 1}[m.ID] {
			t.Fatal("product metric", m.ID)
		}
		if m.ID == "net" && *m.Before != 850 {
			t.Fatal("old title must still match")
		}
	}
	for _, m := range detail.Measures {
		if len(m.Points) != 7 || len(m.Before) != 7 {
			t.Fatal("misaligned product trend")
		}
	}
	if _, err = w.Select("unknown"); err == nil {
		t.Fatal("unranked product")
	}
	all, err := w.Select("")
	if err != nil || len(all.Products) != 0 || len(all.Ranks["products"]) != 2 {
		t.Fatal("unexpected expansion")
	}
	q, _ := d.Window("quarter")
	if len(q.Ranks) != 0 || len(q.Recorded["products"]) != 2 {
		t.Fatal("partial product scope")
	}
	trend, err := q.Select(q.Recorded["products"][0].Key)
	if err != nil || trend.Totals[0].Value != nil || trend.Measures[0].Points[0].Value != nil || trend.Measures[0].Before != nil {
		t.Fatal("invented coverage")
	}
	dir := t.TempDir()
	store := Store{"account", "demo", Binding{"sample.myshopify.com", true}}
	if err := Publish(dir, store, d); err != nil {
		t.Fatal(err)
	}
	path, _ := store.file(dir)
	raw, _ := os.ReadFile(path)
	for _, v := range []string{"earlier-buyer", "repeat-buyer", "catalogue-one", "catalogue-two", "anonymous-outside"} {
		if bytes.Contains(raw, []byte(v)) {
			t.Fatal("raw reference in report")
		}
	}
	s, err := Read(dir, store, "week", d.AsOf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Windows["week"].Select(r[0].Key); err != nil {
		t.Fatal("unreadable product")
	}
}
func TestDetailedReferenceRead(t *testing.T) {
	now := exampleSales().AsOf
	sample := strings.Replace(orderFixture, `"test":true`, `"test":true,"customer":{"id":"gid://shopify/Customer/7"},"cancelledAt":null`, 1)
	sample = strings.ReplaceAll(sample, `"lineItem":{`, `"lineItem":{"product":{"id":"gid://shopify/Product/8"},`)
	mock := transport(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var body struct{ Query string }
		json.Unmarshal(b, &body)
		if strings.Contains(body.Query, "StoreIdentity") {
			return fixture(`{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":true}}}}`), nil
		}
		if !strings.Contains(body.Query, "customer{id}") || !strings.Contains(body.Query, "product{id}") || strings.Contains(body.Query, "email") || strings.Contains(body.Query, "address") {
			t.Fatal("query shape")
		}
		return fixture(sample), nil
	})
	get := func() (Dataset, error) {
		return FetchDetailed(context.Background(), mock, Binding{"sample.myshopify.com", true}, "test", now)
	}
	d, e := get()
	if e != nil || !d.References || len(d.Events) < 2 || d.Events[0].Buyer == "" || d.Events[1].ProductID == "" {
		t.Fatal("missing references", e)
	}
	sample = strings.Replace(sample, `"cancelledAt":null`, `"cancelledAt":"2026-03-11T14:00:00Z"`, 1)
	d, e = get()
	if e != nil || len(d.Events) != 0 {
		t.Fatal("cancelled order included")
	}
	sample = strings.Replace(sample, `"customer":{"id":"gid://shopify/Customer/7"},`, "", 1)
	sample = strings.Replace(sample, `"cancelledAt":"2026-03-11T14:00:00Z"`, `"cancelledAt":null`, 1)
	if _, e = get(); e == nil {
		t.Fatal("missing field treated as a guest")
	}
}

func TestOversizedSnapshotPreservesPrevious(t *testing.T) {
	d := exampleSales()
	dir := t.TempDir()
	store := Store{"account", "demo", Binding{"sample.myshopify.com", true}}
	if err := Publish(dir, store, d); err != nil {
		t.Fatal(err)
	}
	path, _ := store.file(dir)
	before, _ := os.ReadFile(path)
	d.Events[6].Product = strings.Repeat("a", 2<<20)
	if Publish(dir, store, d) == nil {
		t.Fatal("oversized snapshot replaced a readable report")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("invalid replacement")
	}
}

func TestEmptyAndUnavailable(t *testing.T) {
	d := exampleSales()
	d.Events = nil
	w, e := d.Window("week")
	if e != nil || w.Buyers == nil || *w.Buyers != (Buyers{}) {
		t.Fatal("an empty covered interval has zero buyers")
	}
	d.Events = []Event{{At: d.AsOf.Add(-time.Hour), Product: "Deleted product", Gross: 1200}}
	w, _ = d.Window("week")
	if len(w.Ranks["products"]) != 1 {
		t.Fatal("missing title fallback")
	}
	if _, err := w.Select(w.Ranks["products"][0].Key); err != nil {
		t.Fatal(err)
	}
}
