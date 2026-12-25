package commerce

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type paidShop func(*http.Request) (*http.Response, error)

func (f paidShop) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const paidOrder = `{"id":"gid://shopify/Order/7","test":true,"processedAt":"2026-12-01T10:00:00Z","cancelledAt":null,"displayFinancialStatus":"REFUNDED",
 "email":"buyer@example.test","totalPriceSet":{"shopMoney":{"amount":"12.50","currencyCode":"USD"}},
 "lineItems":{"nodes":[
  {"title":"First","isGiftCard":false,"sellingPlan":null,"product":{"handle":"first"},"discountedUnitPriceAfterAllDiscountsSet":{"shopMoney":{"amount":"12.5","currencyCode":"USD"}}},
  {"title":"Gone","isGiftCard":true,"sellingPlan":{"name":"Monthly"},"product":null,"discountedUnitPriceAfterAllDiscountsSet":{"shopMoney":{"amount":"0.00","currencyCode":"USD"}}}]}}`

// The reader answers, over a socket that only its own user can open, the orders
// of one short window and one order as it is now, from the pinned shop alone.
func TestPaidOrders(t *testing.T) {
	development, asked := true, []string{}
	reply := `{"data":{"orders":{"nodes":[` + paidOrder + `],"pageInfo":{"hasNextPage":false}}}}`
	shop := paidShop(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.String() != "https://sample.myshopify.com/admin/api/2026-07/graphql.json" || r.Header.Get("X-Shopify-Access-Token") != "fixture-token" {
			t.Errorf("asked %s", r.URL)
		}
		body := reply
		switch {
		case strings.Contains(string(raw), "StoreIdentity"):
			body = `{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"USD","ianaTimezone":"America/Denver","plan":{"partnerDevelopment":` + map[bool]string{true: "true", false: "false"}[development] + `}}}}`
		default:
			asked = append(asked, string(raw))
			if strings.Contains(string(raw), "PaidOrder(") {
				body = `{"data":{"order":` + paidOrder + `}}`
				if strings.Contains(string(raw), "Order/8") {
					body = `{"data":{"order":null}}`
				}
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	// A socket's name is short: the system's limit is about a hundred bytes.
	dir, err := os.MkdirTemp("", "paid")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "o.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: &PaidReader{Binding: Binding{"sample.myshopify.com", true}, Transport: shop, Token: func(context.Context) (string, error) { return "fixture-token", nil }}}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })

	source, ctx := PaidSource(socket), t.Context()
	to := time.Now().UTC().Truncate(time.Second).Add(-21 * 24 * time.Hour)
	want := PaidOrder{ID: "gid://shopify/Order/7", Email: "buyer@example.test", Financial: "REFUNDED", Processed: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), Total: 1250,
		Lines: []PaidLine{{Handle: "first", Title: "First", Amount: 1250}, {Title: "Gone", GiftCard: true, Subscription: true}}}
	got, _, err := source.Window(ctx, to.Add(-72*time.Hour), to)
	if err != nil || !reflect.DeepEqual(got, []PaidOrder{want}) {
		t.Fatalf("window %+v, %v", got, err)
	}
	if one, err := source.One(ctx, want.ID); err != nil || !reflect.DeepEqual(one, want) {
		t.Fatalf("order %+v, %v", one, err)
	}
	if _, err := source.One(ctx, "gid://shopify/Order/8"); err == nil {
		t.Fatal("an order that is gone was answered")
	}
	var vars struct{ Variables map[string]any }
	if json.Unmarshal([]byte(asked[0]), &vars) != nil || vars.Variables["search"] != "processed_at:>='"+stamp(to.Add(-72*time.Hour))+"' processed_at:<='"+stamp(to)+"'" {
		t.Fatalf("searched %v", vars.Variables)
	}

	// No more than one catch-up window, never a recent order, and no other id.
	asked = nil
	for _, span := range [][2]time.Time{{to.Add(-80 * time.Hour), to}, {to, to.Add(-time.Hour)}, {time.Now().Add(-time.Hour), time.Now()}} {
		if _, _, err := source.Window(ctx, span[0], span[1]); err == nil {
			t.Errorf("read %v", span)
		}
	}
	for _, id := range []string{"", "7", "gid://shopify/Customer/7", `gid://shopify/Order/7"`} {
		if _, err := source.One(ctx, id); err == nil {
			t.Errorf("read %q", id)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("asked the shop %v", asked)
	}
	whole0 := reply
	// One order that cannot be used is left out and counted, and the others
	// are answered. Extra decimals on a unit price (3 for 10.00) are no fault,
	// and a price below a minor unit is still not free.
	odd := strings.Replace(paidOrder, "Order/7", "Order/9", 1)
	page := func(row string) string {
		return `{"data":{"orders":{"nodes":[` + paidOrder + `,` + row + `],"pageInfo":{"hasNextPage":false}}}}`
	}
	for name, bad := range map[string]string{
		"no payment status": strings.Replace(odd, `"REFUNDED"`, "null", 1),
		"no products":       strings.Replace(odd, `"lineItems":{`, `"other":{`, 1),
		"not an amount":     strings.Replace(odd, `"amount":"12.5"`, `"amount":"twelve"`, 1),
	} {
		reply = page(bad)
		if got, left, err := source.Window(ctx, to.Add(-72*time.Hour), to); err != nil || len(got) != 1 || left != 1 {
			t.Errorf("%s: %d orders, %d left out, %v", name, len(got), left, err)
		}
	}
	for amount, want := range map[string]int64{"3.3333": 333, "0.001": 1, "0.0000": 0} {
		reply = page(strings.Replace(odd, `"amount":"12.5"`, `"amount":"`+amount+`"`, 1))
		if got, left, err := source.Window(ctx, to.Add(-72*time.Hour), to); err != nil || left != 0 || len(got) != 2 || got[1].Lines[0].Amount != want {
			t.Errorf("a unit price of %s: %+v, %v", amount, got, err)
		}
	}
	reply = whole0

	// A page that is not whole, a refused field and a shop that turns live
	// answer nothing.
	whole := reply
	for _, bad := range []string{strings.Replace(whole, "false}}}", "true}}}", 1), strings.Replace(whole, "buyer@example.test\"", "buyer@example.test\"", 1)[:len(whole)-1] + `,"errors":[{"message":"not approved"}]}`} {
		reply = bad
		if _, _, err := source.Window(ctx, to.Add(-72*time.Hour), to); err == nil {
			t.Errorf("answered %s", bad[len(bad)-60:])
		}
	}
	reply, development = whole, false
	if _, _, err := source.Window(ctx, to.Add(-72*time.Hour), to); err == nil {
		t.Fatal("a live shop was read as a development one")
	}
}

// Shopify says to slow down with an answer, not a failure of the shop: the same
// page is asked for again, a few times, and then the reading fails.
func TestPaidOrdersWaitsWhenThrottled(t *testing.T) {
	was := throttlePause
	throttlePause = time.Millisecond
	t.Cleanup(func() { throttlePause = was })
	const throttled = `{"errors":[{"message":"Throttled","extensions":{"code":"THROTTLED"}}]}`
	for name, tc := range map[string]struct {
		status, refusals, asked int
		body                    string
		ok                      bool
	}{
		"once":            {200, 1, 3, throttled, true},
		"as a 429":        {429, 2, 4, "", true},
		"over and over":   {200, 100, 5, throttled, false},
		"another refusal": {200, 100, 2, `{"errors":[{"message":"no","extensions":{"code":"ACCESS_DENIED"}}]}`, false},
	} {
		asked, left := 0, tc.refusals
		s := source{client: &http.Client{Transport: paidShop(func(r *http.Request) (*http.Response, error) {
			asked++
			status, body := 200, `{"data":{"orders":{"nodes":[`+paidOrder+`],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}`
			if asked > 1 { // the second page
				body = strings.Replace(body, `"hasNextPage":true`, `"hasNextPage":false`, 1)
				if left > 0 {
					left, status, body = left-1, tc.status, tc.body
				}
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}, domain: "sample.myshopify.com", token: "fixture-token"}
		got, err := (&PaidReader{}).window(t.Context(), s, time.Now().Add(-time.Hour), time.Now())
		if (err == nil) != tc.ok || tc.ok && len(got.Orders) != 2 || asked != tc.asked {
			t.Errorf("%s: %d orders after %d requests, %v", name, len(got.Orders), asked, err)
		}
	}
}
