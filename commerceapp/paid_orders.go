package commerce

// paid_orders.go -- the paid orders that review invitations start from. A
// reader in a container of its own holds the shop's credential, reads Shopify
// Admin and answers over a private socket; the node that sends the invitations
// asks it. Buyers' addresses are here, so nothing is written down on either
// side: the reader answers one short window, or one order as it is now, and
// forgets it.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// PaidOrdersPin is the setting that names the one store whose orders are read,
// as account/store/shop.myshopify.com, on the reader and on the node that asks
// it. PaidOrdersSocket is the socket's name in the directory the two share.
const (
	PaidOrdersPin    = "MEMQL_REVIEW_ORDERS_STORE"
	PaidOrdersSocket = "orders.sock"
)

// PaidStore is the store a pin names.
func PaidStore(pin string) (Store, bool) {
	parts := strings.Split(pin, "/")
	if len(parts) != 3 || !idPattern.MatchString(parts[0]) || !idPattern.MatchString(parts[1]) {
		return Store{}, false
	}
	s := Store{Account: parts[0], ID: parts[1], Binding: Binding{Domain: parts[2]}}
	return s, s.ValidDomain()
}

// PaidOrder is an order as Shopify holds it. Total and each line's Amount are
// in minor units, the line's for one unit after every discount: a free sample
// is zero, and a refund changes neither.
type PaidOrder struct {
	ID, Email, Financial string
	Processed            time.Time
	Test, Cancelled      bool
	Total                int64
	Lines                []PaidLine
}

// PaidLine is one line of an order. Handle is "" for a product that is gone.
type PaidLine struct {
	Handle, Title          string
	Amount                 int64
	GiftCard, Subscription bool
}

// An order is read with its first 25 lines, which keeps a page under the cost
// Shopify allows one query. A product further down earns no invitation.
const paidFields = `id test processedAt cancelledAt displayFinancialStatus email
 totalPriceSet{shopMoney{amount currencyCode}}
 lineItems(first:25){nodes{title isGiftCard sellingPlan{name} product{handle}
  discountedUnitPriceAfterAllDiscountsSet{shopMoney{amount currencyCode}}}}`
const paidWindow = `query PaidOrders($search:String!, $after:String) {
 orders(first:5,sortKey:PROCESSED_AT,query:$search,after:$after) {
  pageInfo{hasNextPage endCursor}
  nodes{` + paidFields + `}
 }
}`
const paidOne = `query PaidOrder($id:ID!) {order(id:$id){` + paidFields + `}}`

// paidPages bounds one window: 500 orders in three days. A shop that sells more
// needs a bulk read.
const paidPages = 100

var orderID = regexp.MustCompile("^gid://shopify/Order/[0-9]{1,24}$")

type paidRow struct {
	ID, DisplayFinancialStatus string
	Email                      *string
	Test                       *bool
	ProcessedAt                time.Time
	CancelledAt                *time.Time
	TotalPriceSet              bag
	LineItems                  struct {
		Nodes []struct {
			Title                                   string
			IsGiftCard                              *bool
			SellingPlan                             *struct{ Name string }
			Product                                 *struct{ Handle string }
			DiscountedUnitPriceAfterAllDiscountsSet bag
		}
	}
}

// order is the row, or an error when a field that decides who is written to is
// missing. A development shop's orders are all tests, so there a test counts.
func (r paidRow) order(development bool) (PaidOrder, error) {
	if !orderID.MatchString(r.ID) || r.Test == nil || r.ProcessedAt.IsZero() || r.DisplayFinancialStatus == "" || r.LineItems.Nodes == nil {
		return PaidOrder{}, incomplete
	}
	total, err := paidAmount(r.TotalPriceSet, r.TotalPriceSet.ShopMoney.CurrencyCode)
	if err != nil {
		return PaidOrder{}, err
	}
	o := PaidOrder{ID: r.ID, Financial: r.DisplayFinancialStatus, Processed: r.ProcessedAt.UTC(), Test: *r.Test && !development, Cancelled: r.CancelledAt != nil, Total: total}
	if r.Email != nil {
		o.Email = *r.Email
	}
	for _, l := range r.LineItems.Nodes {
		amount, err := paidAmount(l.DiscountedUnitPriceAfterAllDiscountsSet, l.DiscountedUnitPriceAfterAllDiscountsSet.ShopMoney.CurrencyCode)
		if err != nil || l.IsGiftCard == nil {
			return PaidOrder{}, incomplete
		}
		line := PaidLine{Title: l.Title, Amount: amount, GiftCard: *l.IsGiftCard, Subscription: l.SellingPlan != nil}
		if l.Product != nil {
			line.Handle = l.Product.Handle
		}
		o.Lines = append(o.Lines, line)
	}
	return o, nil
}

// paidAmount reads a total or a unit price. Only "more than zero" decides
// anything, so decimals beyond the currency's (3 for 10.00 is 3.3333 each) are
// cut off, and what is left of a price below a minor unit still counts as one.
func paidAmount(b bag, currency string) (int64, error) {
	scale, err := decimals(currency)
	whole, frac, _ := strings.Cut(b.ShopMoney.Amount, ".")
	if err != nil || len(frac) <= scale || !amountPattern.MatchString(b.ShopMoney.Amount) {
		return b.value(currency)
	}
	cut := b
	cut.ShopMoney.Amount = whole
	if scale > 0 {
		cut.ShopMoney.Amount += "." + frac[:scale]
	}
	v, err := cut.value(currency)
	if err == nil && v == 0 && whole[0] != '-' && strings.Trim(frac, "0") != "" {
		v = 1
	}
	return v, err
}

// paidAnswer is a window as the reader answers it: the orders, and how many of
// its rows were left out because they could not be used.
type paidAnswer struct {
	Orders  []PaidOrder
	LeftOut int
}

// PaidReader is the reader's side: one shop's paid orders over HTTP, for the
// socket it is served on. Token gives a current read token of that shop.
type PaidReader struct {
	Binding
	Transport http.RoundTripper
	Token     func(context.Context) (string, error)
}

func (p *PaidReader) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	answer, err := p.answer(ctx, r)
	if err != nil {
		http.Error(w, unavailable.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

func (p *PaidReader) answer(ctx context.Context, r *http.Request) (any, error) {
	if r.Method != http.MethodGet {
		return nil, unavailable
	}
	args := r.URL.Query()
	switch r.URL.Path {
	case "/orders":
		from, bad := time.Parse(time.RFC3339, args.Get("from"))
		to, err := time.Parse(time.RFC3339, args.Get("to"))
		// One window of the invitations' own, never recent orders at large.
		if bad != nil || err != nil || !from.Before(to) || to.Sub(from) > 73*time.Hour || time.Since(to) < 23*time.Hour {
			return nil, unavailable
		}
		s, err := p.source(ctx)
		if err != nil {
			return nil, err
		}
		return p.window(ctx, s, from, to)
	case "/order":
		id := args.Get("id")
		if !orderID.MatchString(id) {
			return nil, unavailable
		}
		s, err := p.source(ctx)
		if err != nil {
			return nil, err
		}
		var result struct{ Order *paidRow }
		if err := s.query(ctx, paidOne, map[string]any{"id": id}, &result); err != nil {
			return nil, err
		}
		if result.Order == nil || result.Order.ID != id {
			return nil, unavailable
		}
		return result.Order.order(p.Development)
	}
	return nil, unavailable
}

// source is a connection to the pinned shop, whose domain and kind are asked
// before any order is.
func (p *PaidReader) source(ctx context.Context) (source, error) {
	token, err := p.Token(ctx)
	if err != nil {
		return source{}, unavailable
	}
	s, _, err := connect(ctx, p.Transport, p.Binding, token)
	return s, err
}

// A row that cannot be used is left out and counted, so that one odd order does
// not hold back the others. A page that is not whole answers nothing.
func (p *PaidReader) window(ctx context.Context, s source, from, to time.Time) (paidAnswer, error) {
	vars := map[string]any{"search": fmt.Sprintf("processed_at:>='%s' processed_at:<='%s'", stamp(from), stamp(to)), "after": nil}
	out := paidAnswer{Orders: []PaidOrder{}}
	for page := 0; page < paidPages; page++ {
		var result struct{ Orders connection[paidRow] }
		if err := s.query(ctx, paidWindow, vars, &result); err != nil {
			return paidAnswer{}, err
		}
		if !result.Orders.valid() {
			return paidAnswer{}, incomplete
		}
		for _, row := range result.Orders.Nodes {
			o, err := row.order(p.Development)
			if err != nil {
				out.LeftOut++
				continue
			}
			out.Orders = append(out.Orders, o)
		}
		if !*result.Orders.PageInfo.HasNextPage {
			return out, nil
		}
		cursor := result.Orders.PageInfo.EndCursor
		if cursor == "" || vars["after"] == cursor {
			return paidAnswer{}, incomplete
		}
		vars["after"] = cursor
	}
	return paidAnswer{}, incomplete
}

// PaidOrders is the asking side of the socket.
type PaidOrders struct{ client http.Client }

// PaidSource asks the reader that listens on socket, an absolute path.
func PaidSource(socket string) *PaidOrders {
	return &PaidOrders{http.Client{Timeout: 50 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true, // a reader that restarted has a new socket
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		}}}}
}

// Window is every order processed from from to to, whatever it was paid, and
// how many more the reader left out because it could not use them.
func (p *PaidOrders) Window(ctx context.Context, from, to time.Time) ([]PaidOrder, int, error) {
	var out paidAnswer
	err := p.ask(ctx, "/orders", url.Values{"from": {stamp(from)}, "to": {stamp(to)}}, &out)
	return out.Orders, out.LeftOut, err
}

// One is one order as Shopify holds it now.
func (p *PaidOrders) One(ctx context.Context, id string) (PaidOrder, error) {
	var out PaidOrder
	err := p.ask(ctx, "/order", url.Values{"id": {id}}, &out)
	if err == nil && out.ID != id {
		err = unavailable
	}
	return out, err
}

func (p *PaidOrders) ask(ctx context.Context, path string, args url.Values, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://orders"+path+"?"+args.Encode(), nil)
	if err != nil {
		return unavailable
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(dest) != nil {
		return unavailable
	}
	return nil
}
