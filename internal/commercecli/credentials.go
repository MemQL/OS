package commercecli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
)

// exchange runs once per scheduled collection. Neither the app credentials
// nor the resulting short-lived token belong in the report directory.
func exchange(ctx context.Context, rt http.RoundTripper, host string, raw []byte) (string, error) {
	return exchangeForRead(ctx, rt, host, raw, nil)
}

func referenceScope(scope string, enabled bool) (bool, bool) {
	if scope == "read_orders" {
		return false, true
	}
	if !enabled {
		return false, false
	}
	fields := strings.Split(scope, ",")
	sort.Strings(fields)
	ok := strings.Join(fields, ",") == "read_customers,read_orders,read_products"
	return ok, ok
}

// A nil option permits only the original order scope. A requested upgrade
// also accepts the old grant during rollout and immediately after revocation.
func exchangeForRead(ctx context.Context, rt http.RoundTripper, host string, raw []byte, references *bool) (string, error) {
	token, scope, err := exchangeGrant(ctx, rt, host, raw)
	if err != nil {
		return "", err
	}
	detailed, ok := referenceScope(scope, references != nil)
	if !ok {
		return "", invalid
	}
	if references != nil {
		*references = detailed
	}
	return token, nil
}

// exchangeGrant makes one client credentials exchange. The caller judges the
// scope that was granted before it uses the token.
func exchangeGrant(ctx context.Context, rt http.RoundTripper, host string, raw []byte) (token, scope string, err error) {
	binding := commerce.Binding{Domain: host}
	if !binding.ValidDomain() {
		return "", "", invalid
	}
	var credentials struct {
		ID     string `json:"client_id"`
		Secret string `json:"client_secret"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credentials) != nil || decoder.Decode(new(any)) != io.EOF ||
		!credentialValue(credentials.ID) || !credentialValue(credentials.Secret) {
		return "", "", invalid
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {credentials.ID}, "client_secret": {credentials.Secret}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/admin/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", invalid
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := http.Client{Transport: rt, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return "", "", invalid
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", "", invalid
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 16385))
	defer clear(body)
	var result struct {
		Token    string `json:"access_token"`
		Scope    string `json:"scope"`
		Lifetime int    `json:"expires_in"`
	}
	if err != nil || len(body) > 16384 || json.Unmarshal(body, &result) != nil || !credentialValue(result.Token) ||
		result.Lifetime < 120 {
		return "", "", invalid
	}
	return result.Token, result.Scope, nil
}

func credentialValue(s string) bool {
	return s != "" && strings.IndexFunc(s, func(c rune) bool { return c < '!' || c > '~' }) == -1
}
