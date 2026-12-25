// Package fakeshop is a Shopify store in memory for the tests of the worker that
// tags wholesale buyers. It answers the documents the worker sends and no others.
package fakeshop

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Customer is one of the store's.
type Customer struct {
	ID, Email string
	Verified  bool
	Tags      []string
}

// Shop is the store. Lock it to read or change what it holds while a worker runs.
type Shop struct {
	sync.Mutex
	Domain, Scope string
	Live          bool
	Customers     map[string]*Customer // by id
	Requests      []string             // the operations it was asked for, in order
	Fail          string               // the operation whose answer is lost after it was done
	Refuse        string               // the operation it answers with a user error
	Deny          string               // the operation it says the app has no access to
	Slow          string               // the operation it says to slow down at
	SlowStatus    int                  // 429 with Retry-After: 120, or 200 and THROTTLED
	Lags          bool                 // its look-up by address does not show its customers yet
	Other         []string             // requests to any other host
}

const Secret = "fixture-secret"

func New(domain string) *Shop {
	return &Shop{Domain: domain, Scope: "write_customers", Customers: map[string]*Customer{}}
}

// Add puts a customer in the store.
func (s *Shop) Add(email string, verified bool, tags ...string) *Customer {
	c := &Customer{fmt.Sprintf("gid://shopify/Customer/%d", 1001+len(s.Customers)), email, verified, tags}
	s.Customers[c.ID] = c
	return c
}

// Tagged are the addresses of the customers with a tag, sorted.
func (s *Shop) Tagged(tag string) []string {
	s.Lock()
	defer s.Unlock()
	out := []string{}
	for _, c := range s.Customers {
		if slices.Contains(c.Tags, tag) {
			out = append(out, c.Email)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Shop) RoundTrip(r *http.Request) (*http.Response, error) {
	s.Lock()
	defer s.Unlock()
	raw, _ := io.ReadAll(r.Body)
	answer := func(status int, v any) (*http.Response, error) {
		body, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
	}
	if r.URL.Scheme != "https" || r.URL.Host != s.Domain || r.Method != http.MethodPost {
		s.Other = append(s.Other, r.URL.Host)
		return answer(http.StatusNotFound, nil)
	}
	if r.URL.Path == "/admin/oauth/access_token" {
		s.Requests = append(s.Requests, "token")
		if form, err := url.ParseQuery(string(raw)); err != nil || form.Get("client_secret") != Secret {
			return answer(http.StatusUnauthorized, nil)
		}
		return answer(http.StatusOK, map[string]any{"access_token": "fixture-token", "scope": s.Scope, "expires_in": 86399})
	}
	var ask struct {
		Query     string
		Variables struct {
			ID    string
			Tags  []string
			At    struct{ EmailAddress string }
			Input struct{ Email string }
		}
	}
	if r.Header.Get("X-Shopify-Access-Token") != "fixture-token" || json.Unmarshal(raw, &ask) != nil {
		return answer(http.StatusUnauthorized, nil)
	}
	_, rest, _ := strings.Cut(ask.Query, " ")
	operation, _, _ := strings.Cut(strings.Replace(rest, " ", "(", 1), "(")
	s.Requests = append(s.Requests, operation)
	shown := func(c *Customer) any {
		if c == nil {
			return nil
		}
		return map[string]any{"id": c.ID, "verifiedEmail": c.Verified, "tags": append([]string{}, c.Tags...), "defaultEmailAddress": map[string]any{"emailAddress": c.Email}}
	}
	at := func(email string) *Customer {
		for c := range maps.Values(s.Customers) {
			if strings.EqualFold(c.Email, email) {
				return c
			}
		}
		return nil
	}
	no := []any{}
	if s.Refuse == operation {
		no = append(no, map[string]any{"message": "The store said no."})
	}
	if s.Slow == operation && s.SlowStatus == http.StatusTooManyRequests {
		slow, err := answer(s.SlowStatus, nil)
		slow.Header.Set("Retry-After", "120")
		return slow, err
	}
	if s.Slow == operation {
		return answer(http.StatusOK, map[string]any{"errors": []any{map[string]any{"message": "Throttled", "extensions": map[string]any{"code": "THROTTLED"}}}})
	}
	if s.Deny == operation {
		return answer(http.StatusOK, map[string]any{"data": nil, "errors": []any{map[string]any{"message": "This app is not approved.", "extensions": map[string]any{"code": "ACCESS_DENIED"}}}})
	}
	v := ask.Variables
	var data map[string]any
	switch operation {
	case "StoreIdentity":
		data = map[string]any{"shop": map[string]any{"myshopifyDomain": s.Domain, "currencyCode": "USD", "ianaTimezone": "Etc/UTC", "plan": map[string]any{"partnerDevelopment": !s.Live}}}
	case "WholesaleBuyer":
		data = map[string]any{"customer": shown(s.Customers[v.ID])}
	case "WholesaleBuyerAt":
		var seen *Customer
		if !s.Lags {
			seen = at(v.At.EmailAddress)
		}
		data = map[string]any{"customerByIdentifier": shown(seen)}
	case "WholesaleNewBuyer":
		var made any
		if len(no) == 0 {
			if at(v.Input.Email) != nil {
				no = append(no, map[string]any{"message": "Email has already been taken"})
			} else {
				made = map[string]any{"id": s.Add(v.Input.Email, true).ID}
			}
		}
		data = map[string]any{"customerCreate": map[string]any{"customer": made, "userErrors": no}}
	case "WholesaleBegin":
		if c := s.Customers[v.ID]; c != nil && len(no) == 0 {
			c.Tags = append(c.Tags, v.Tags...)
		}
		data = map[string]any{"tagsAdd": map[string]any{"userErrors": no}}
	case "WholesaleEnd":
		if c := s.Customers[v.ID]; c != nil && len(no) == 0 {
			c.Tags = slices.DeleteFunc(c.Tags, func(tag string) bool { return slices.Contains(v.Tags, tag) })
		}
		data = map[string]any{"tagsRemove": map[string]any{"userErrors": no}}
	default:
		return answer(http.StatusOK, map[string]any{"errors": []any{map[string]any{"message": "no such document"}}})
	}
	if s.Fail == operation {
		return nil, fmt.Errorf("the answer to %s was lost", operation)
	}
	return answer(http.StatusOK, map[string]any{"data": data})
}
