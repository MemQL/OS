package commerce

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var shopHost = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.myshopify\\.com$")
var amountPattern = regexp.MustCompile("^-?[0-9]+([.][0-9]+)?$")
var currencyPattern = regexp.MustCompile("^[A-Z]{3}$")

type Binding struct {
	Domain      string
	Development bool
}

// ValidDomain restricts requests carrying private credentials to shop hosts.
func (b Binding) ValidDomain() bool { return shopHost.MatchString(b.Domain) }

func decimals(code string) (int, error) {
	if !currencyPattern.MatchString(code) {
		return 0, incomplete
	}
	switch code {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "UYI", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0, nil
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3, nil
	case "CLF", "UYW":
		return 4, nil
	default:
		return 2, nil
	}
}
func minor(s string, n int) (int64, error) {
	if n < 0 || n > 4 || len(s) > 40 || !amountPattern.MatchString(s) {
		return 0, incomplete
	}
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	if len(frac) > n {
		return 0, incomplete
	}
	v, err := strconv.ParseInt(whole+frac+strings.Repeat("0", n-len(frac)), 10, 64)
	if err != nil || v > maxSafe || v < -maxSafe {
		return 0, incomplete
	}
	return v, nil
}

type bag struct {
	ShopMoney struct{ Amount, CurrencyCode string }
}

func (b bag) value(currency string) (int64, error) {
	if b.ShopMoney.CurrencyCode != currency {
		return 0, incomplete
	}
	scale, err := decimals(currency)
	if err != nil {
		return 0, err
	}
	return minor(b.ShopMoney.Amount, scale)
}

type connection[T any] struct {
	PageInfo struct {
		HasNextPage *bool
		EndCursor   string
	}
	Nodes []T
}

func (c connection[T]) valid() bool { return c.PageInfo.HasNextPage != nil && c.Nodes != nil }

type sale struct {
	ID, ActionType, LineType string
	Quantity                 *int64
	LineItem                 struct {
		Title   string
		Product json.RawMessage
	}
	TotalAmount, TotalTaxAmount, TotalDiscountAmountBeforeTaxes bag
}
type agreement struct {
	HappenedAt time.Time
	Sales      connection[sale]
}
type order struct {
	Customer    json.RawMessage
	CancelledAt *time.Time
	ID          string
	Test        *bool
	ProcessedAt time.Time
	Agreements  connection[agreement]
}
type shop struct {
	MyshopifyDomain, CurrencyCode, IanaTimezone string
	Plan                                        struct{ PartnerDevelopment *bool }
}

const shopInfo = `query StoreIdentity {shop{myshopifyDomain currencyCode ianaTimezone plan{partnerDevelopment}}}`
const ordersQuery = `query SaleChanges($search:String!, $after:String) {
 orders(first:3,sortKey:UPDATED_AT,query:$search,after:$after) {
  pageInfo{hasNextPage endCursor}
  nodes{id test processedAt agreements(first:4){
    pageInfo{hasNextPage endCursor}
    nodes{happenedAt sales(first:15){
      pageInfo{hasNextPage endCursor}
      nodes{id actionType lineType quantity
       totalAmount{shopMoney{amount currencyCode}}
       totalTaxAmount{shopMoney{amount currencyCode}}
       totalDiscountAmountBeforeTaxes{shopMoney{amount currencyCode}}
       ... on ProductSale {lineItem{title}}
      }
    }}
  }}
 }
}`

type source struct {
	client        *http.Client
	domain, token string
}

var unavailable = errors.New("sales source unavailable")

// Throttled is the shop's answer to slow down, with how long it asked for, or 0.
type Throttled struct{ Wait time.Duration }

func (Throttled) Error() string { return "the shop says to slow down" }
func (Throttled) Unwrap() error { return unavailable }

// ErrDenied is the shop's answer that this app may not do what was asked: it was
// never approved for the data, or a permission was taken away. It will be the
// same answer tomorrow.
var ErrDenied = fmt.Errorf("%w: the shop denies the app access", unavailable)

func (s source) query(ctx context.Context, query string, vars map[string]any, dest any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+s.domain+"/admin/api/2026-07/graphql.json", bytes.NewReader(body))
	if err != nil {
		return unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Shopify-Access-Token", s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return Throttled{time.Duration(max(seconds, 0)) * time.Second}
	}
	if resp.StatusCode == http.StatusForbidden {
		return ErrDenied
	}
	if resp.StatusCode != http.StatusOK {
		return unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	if err != nil || len(raw) > 4<<20 {
		return unavailable
	}
	var reply struct {
		Data   json.RawMessage
		Errors []struct{ Extensions struct{ Code string } }
	}
	if json.Unmarshal(raw, &reply) != nil {
		return unavailable
	}
	for _, e := range reply.Errors {
		if e.Extensions.Code == "ACCESS_DENIED" {
			return ErrDenied
		}
		if e.Extensions.Code == "THROTTLED" {
			return Throttled{}
		}
	}
	if len(reply.Errors) != 0 || len(reply.Data) == 0 || json.Unmarshal(reply.Data, dest) != nil {
		return unavailable
	}
	return nil
}

// Fetch runs the complete bounded read before publishing any data. It requests
// no contact details, no customer profiles and no write access. Nested
// truncation, currency changes and unexpected entries invalidate the read.
func Fetch(ctx context.Context, rt http.RoundTripper, b Binding, token string, now time.Time) (Dataset, error) {
	return fetch(ctx, rt, b, token, now, false)
}

// FetchDetailed is enabled only for a reader explicitly authorized for both
// reference types. Resolve identities in memory and never persist them.
func FetchDetailed(ctx context.Context, rt http.RoundTripper, b Binding, token string, now time.Time) (Dataset, error) {
	return fetch(ctx, rt, b, token, now, true)
}

// connect checks that the shop answering is the one b names, and of its kind,
// before anything of it is read.
func connect(ctx context.Context, rt http.RoundTripper, b Binding, token string) (source, shop, error) {
	if !b.ValidDomain() || token == "" || strings.ContainsAny(token, "\r\n") {
		return source{}, shop{}, unavailable
	}
	s := source{&http.Client{Transport: rt, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, b.Domain, token}
	var identity struct{ Shop shop }
	if err := s.query(ctx, shopInfo, nil, &identity); err != nil {
		return source{}, shop{}, err
	}
	is := identity.Shop
	if is.MyshopifyDomain != b.Domain || is.Plan.PartnerDevelopment == nil || *is.Plan.PartnerDevelopment != b.Development || is.IanaTimezone == "" {
		return source{}, shop{}, unavailable
	}
	return s, is, nil
}
func fetch(ctx context.Context, rt http.RoundTripper, b Binding, token string, now time.Time, detailed bool) (Dataset, error) {
	query := strings.Replace(ordersQuery, "test processedAt", "test processedAt cancelledAt", 1)
	if detailed {
		query = strings.Replace(query, "processedAt cancelledAt", "processedAt cancelledAt customer{id}", 1)
		query = strings.Replace(query, "lineItem{title}", "lineItem{title product{id}}", 1)
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	s, shop, err := connect(ctx, rt, b, token)
	if err != nil {
		return Dataset{}, err
	}
	if _, err := time.LoadLocation(shop.IanaTimezone); err != nil {
		return Dataset{}, unavailable
	}
	if _, err := decimals(shop.CurrencyCode); err != nil {
		return Dataset{}, err
	}
	now = now.UTC().Truncate(time.Second)
	data := Dataset{References: detailed, Currency: shop.CurrencyCode, Zone: shop.IanaTimezone, Since: now.AddDate(0, 0, -59), AsOf: now}
	// Re-read recently updated orders as well, including a refund posted
	// against an older sale. Coverage remains limited by the shop's grant.
	search := fmt.Sprintf("updated_at:>='%s'", stamp(data.Since))
	vars := map[string]any{"search": search, "after": nil}
	seen := map[string]bool{}
	for page := 0; page < 100; page++ {
		var result struct{ Orders connection[order] }
		if err := s.query(ctx, query, vars, &result); err != nil {
			return Dataset{}, err
		}
		orders := result.Orders
		if !orders.valid() {
			return Dataset{}, incomplete
		}
		for _, o := range orders.Nodes {
			if o.ID == "" || o.Test == nil || o.ProcessedAt.IsZero() || seen[o.ID] {
				return Dataset{}, incomplete
			}
			seen[o.ID] = true
			if o.CancelledAt != nil || !b.Development && *o.Test {
				continue
			}
			if err := data.record(o); err != nil {
				return Dataset{}, err
			}
		}
		if !*orders.PageInfo.HasNextPage {
			return data, nil
		}
		cursor := orders.PageInfo.EndCursor
		if cursor == "" || vars["after"] == cursor {
			return Dataset{}, incomplete
		}
		vars["after"] = cursor
	}
	return Dataset{}, incomplete
}
func (d *Dataset) record(o order) error {
	if !o.Agreements.valid() || *o.Agreements.PageInfo.HasNextPage || len(o.Agreements.Nodes) == 0 {
		return incomplete
	}
	orderEvent := Event{At: o.ProcessedAt, Order: true}
	if d.References {
		id, err := reference(o.Customer, "Customer")
		if err != nil {
			return err
		}
		orderEvent.Buyer = id
	}
	d.Events = append(d.Events, orderEvent)
	seen := map[string]bool{}
	for _, a := range o.Agreements.Nodes {
		if a.HappenedAt.IsZero() || !a.Sales.valid() || *a.Sales.PageInfo.HasNextPage {
			return incomplete
		}
		for _, s := range a.Sales.Nodes {
			if s.ID == "" || seen[s.ID] {
				return incomplete
			}
			seen[s.ID] = true
			if s.LineType == "TIP" || s.LineType == "GIFT_CARD" {
				continue
			}
			v, err := s.TotalAmount.value(d.Currency)
			if err != nil {
				return err
			}
			e := Event{At: a.HappenedAt, Total: v}
			switch s.LineType {
			case "PRODUCT":
				tax, err := s.TotalTaxAmount.value(d.Currency)
				if err != nil {
					return err
				}
				net := v - tax
				label := strings.TrimSpace(s.LineItem.Title)
				if label == "" || !utf8.ValidString(label) {
					return incomplete
				}
				if d.References {
					id, err := reference(s.LineItem.Product, "Product")
					if err != nil {
						return err
					}
					e.ProductID = id
				}
				if e.ProductID == "" {
					e.ProductID = "title:" + label
				}
				if utf8.RuneCountInString(label) > 96 {
					label = string([]rune(label)[:95]) + "…"
				}
				e.Product = label
				if s.Quantity != nil {
					e.Units = *s.Quantity
				}
				switch s.ActionType {
				case "ORDER", "RETURN", "UPDATE":
				default:
					return incomplete
				}
				if net < 0 || s.ActionType == "RETURN" {
					if net > 0 {
						return incomplete
					}
					e.Reversal = -net
					if e.Units > 0 {
						e.Units = -e.Units
					}
				} else {
					discount, err := s.TotalDiscountAmountBeforeTaxes.value(d.Currency)
					if err != nil || discount < 0 {
						return incomplete
					}
					e.Discount = discount
					e.Gross = net + discount
				}
			case "SHIPPING", "FEE", "ADDITIONAL_FEE", "DUTY":
			case "ADJUSTMENT":
				// The product share of an unallocated adjustment is unknown.
				if v != 0 {
					return incomplete
				}
			default:
				return incomplete
			}
			d.Events = append(d.Events, e)
		}
	}
	return nil
}

func reference(raw json.RawMessage, kind string) (string, error) {
	if string(raw) == "null" {
		return "", nil
	}
	var ref struct{ ID string }
	if json.Unmarshal(raw, &ref) != nil {
		return "", incomplete
	}
	suffix, ok := strings.CutPrefix(ref.ID, "gid://shopify/"+kind+"/")
	if !ok || suffix == "" || len(suffix) > 24 || strings.Trim(suffix, "0123456789") != "" {
		return "", incomplete
	}
	return ref.ID, nil
}
