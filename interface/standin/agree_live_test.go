//go:build live

package standin_test

// agree_live_test.go -- the stand-in and the live sign-in node, asked the same
// things, answer alike. `make test-live` starts the sign-in node and names it
// in LIVE_SIGNIN_HTTP, with https://os.test among the addresses it answers
// across.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/OS/interface/standin"
)

// shell is the page's address on the live run's instance.
const shell = "https://os.test"

// crossAddress are the headers that let a page on another address read an
// answer.
var crossAddress = []string{
	"Access-Control-Allow-Origin", "Vary", "Access-Control-Allow-Credentials", "Access-Control-Allow-Methods",
	"Access-Control-Allow-Headers", "Access-Control-Max-Age", "Access-Control-Expose-Headers",
}

// agreed is what must be equal in the two answers to one request.
type agreed struct {
	status  int
	keys    []string // every key path of the JSON body, sorted
	code    string   // errorCode, else error
	headers map[string][]string
}

// keyPaths lists the key paths of a JSON value's objects; arrays are not
// entered.
func keyPaths(prefix string, v any, out *[]string) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	for k, child := range m {
		*out = append(*out, prefix+k)
		keyPaths(prefix+k+".", child, out)
	}
}

func agreement(t *testing.T, res *http.Response) agreed {
	t.Helper()
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	a := agreed{status: res.StatusCode, headers: map[string][]string{}}
	if len(bytes.TrimSpace(body)) > 0 {
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("the answer is not JSON (%d bytes)", len(body))
		}
		keyPaths("", v, &a.keys)
		slices.Sort(a.keys)
		if m, ok := v.(map[string]any); ok {
			a.code, _ = m["errorCode"].(string)
			if a.code == "" {
				a.code, _ = m["error"].(string)
			}
		}
	}
	for _, name := range crossAddress {
		if values := res.Header.Values(name); len(values) > 0 {
			a.headers[name] = values
		}
	}
	return a
}

func TestStandInAgreesWithTheSignInNode(t *testing.T) {
	live := os.Getenv("LIVE_SIGNIN_HTTP")
	if live == "" {
		t.Fatal("LIVE_SIGNIN_HTTP names the script's sign-in node; run this through make test-live")
	}
	stand := httptest.NewServer(standin.New(standin.Options{AllowedOrigins: []string{shell}, RelyingParty: "identity.test"}))
	t.Cleanup(stand.Close)
	client := &http.Client{Timeout: 30 * time.Second}

	type request struct {
		name, method, path, body string
		header                   map[string]string
	}
	requests := []request{
		{"the preflight of login/begin", http.MethodOptions, "/auth/webauthn/login/begin", "",
			map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "content-type, authorization"}},
		{"the preflight of refresh", http.MethodOptions, "/auth/refresh", "",
			map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "content-type"}},
		{"login/begin with {\"firstParty\": true}", http.MethodPost, "/auth/webauthn/login/begin", `{"firstParty": true}`, nil},
		{"login/begin with {}", http.MethodPost, "/auth/webauthn/login/begin", `{}`, nil},
		{"login/finish with no credential", http.MethodPost, "/auth/webauthn/login/finish", `{"challengeId": "none"}`, nil},
		{"login/finish with no challengeId", http.MethodPost, "/auth/webauthn/login/finish", `{"credential": {"id": "AAAA", "type": "public-key"}}`, nil},
		{"register/begin with no Authorization", http.MethodPost, "/auth/webauthn/register/begin", `{"label": "Laptop"}`, nil},
		{"refresh with no cookie", http.MethodPost, "/auth/refresh", "", nil},
		{"logout", http.MethodPost, "/auth/logout", "", nil},
		{"/.well-known/webauthn", http.MethodGet, "/.well-known/webauthn", "", nil},
	}
	ask := func(address string, q request, origin string) agreed {
		t.Helper()
		var body io.Reader
		if q.body != "" {
			body = strings.NewReader(q.body)
		}
		r, err := http.NewRequestWithContext(t.Context(), q.method, address+q.path, body)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "identity.test"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Origin", origin)
		if q.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for k, v := range q.header {
			r.Header.Set(k, v)
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		return agreement(t, res)
	}
	for _, origin := range []string{shell, "https://other.test"} {
		for _, q := range requests {
			node, stood := ask("http://"+live, q, origin), ask(stand.URL, q, origin)
			if node.status != stood.status {
				t.Errorf("%s from %s: status %d from the sign-in node, %d from the stand-in", q.name, origin, node.status, stood.status)
			}
			if !slices.Equal(node.keys, stood.keys) {
				t.Errorf("%s from %s: keys %v from the sign-in node, %v from the stand-in", q.name, origin, node.keys, stood.keys)
			}
			if node.code != stood.code {
				t.Errorf("%s from %s: code %q from the sign-in node, %q from the stand-in", q.name, origin, node.code, stood.code)
			}
			for _, name := range crossAddress {
				if !slices.Equal(node.headers[name], stood.headers[name]) {
					t.Errorf("%s from %s: %s %q from the sign-in node, %q from the stand-in", q.name, origin, name, node.headers[name], stood.headers[name])
				}
			}
			t.Logf("%s from %s: both %d, code %q, %d keys, %d cross-address headers", q.name, origin, node.status, node.code, len(node.keys), len(node.headers))
		}
	}
}
