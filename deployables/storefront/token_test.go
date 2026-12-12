package storefront

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/secret"
)

type roundtrip func(*http.Request) (*http.Response, error)

func (f roundtrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTokenProbeChecksTheStoreWithoutFollowingRedirects(t *testing.T) {
	const token = "TEST-PUBLIC-TOKEN"
	calls := 0
	transport := roundtrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://demo.myshopify.com/api/2026-07/graphql.json" || r.Header.Get("X-Shopify-Storefront-Access-Token") != token {
			t.Fatalf("wrong request target or header")
		}
		code, body, header := 200, `{"data":{"shop":{"name":"demo"}}}`, http.Header{}
		if calls == 2 {
			code = 302
			header.Set("Location", "https://other.example.test")
		}
		return &http.Response{StatusCode: code, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	if !probeToken(context.Background(), transport, "demo.myshopify.com", "2026-07", token) || probeToken(context.Background(), transport, "demo.myshopify.com", "2026-07", token) || calls != 2 {
		t.Fatal("valid token or redirect misclassified")
	}
	if probeToken(context.Background(), transport, "another.example.test", "2026-07", token) || probeToken(context.Background(), transport, "demo.myshopify.com", "bad/version", token) || calls != 2 {
		t.Fatal("unsafe endpoint contacted")
	}
}

func TestTokenSetterAuthorizationAndSealedWrites(t *testing.T) {
	const raw = "test-public-token"
	t.Setenv(secret.EnvMasterKey, strings.Repeat("ab", 32))
	for _, tc := range []struct {
		name, role, token      string
		live, valid, ambiguous bool
		want                   string
		writes                 int
	}{
		{"developer", "developer", raw, false, true, false, "denied", 0},
		{"owner sets", "owner", raw, false, true, false, "ok", 2},
		{"invalid", "owner", raw, false, false, false, "storefront_token_invalid", 0},
		{"ambiguous", "owner", raw, false, true, true, "secret_name_ambiguous", 0},
		{"live clear", "owner", "", true, false, false, "storefront_token_required", 0},
		{"draft clear", "owner", "", false, false, false, "ok", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "person-fixture", Role: auth.Role(tc.role)})
			var writes []map[string]any
			calls := 0
			ops := tokenSetter{gate: testTokenGate(), call: func(_ context.Context, fn string, args map[string]any) ([]map[string]any, error) {
				calls++
				switch fn {
				case "query siteById":
					return []map[string]any{{"id": "site", "kind": "shopify_storefront", "packageId": "pkg", "packageDeployableName": "web"}}, nil
				case "query packageDeployments":
					return []map[string]any{{"deployables": []any{map[string]any{"siteId": "v1:deployables:site:site"}}, "report": map[string]any{"deployables": []any{map[string]any{"name": "web", "binding": map[string]any{"store": "demo.myshopify.com"}}}}}}, nil
				case "query storeById":
					existingRef := ""
					if tc.token == "" {
						existingRef = tokenName("demo")
					}
					return []map[string]any{{"id": "v1:deployables:store:demo", "domain": "demo.myshopify.com", "apiVersion": "2026-07", "storefrontTokenRef": existingRef}}, nil
				case "query sitesBoundToStore":
					if tc.live {
						return []map[string]any{{"status": "live", "binding": map[string]any{"storeId": "v1:deployables:store:demo"}}}, nil
					}
					return nil, nil
				case "mutation setGlobalSecret", "mutation updateStore":
					writes = append(writes, args)
					return nil, nil
				}
				t.Fatalf("unexpected operation %q", fn)
				return nil, nil
			}, find: func(_ context.Context, name string) ([]string, error) {
				if name != "SHOPIFY_DEMO_STOREFRONT_TOKEN" {
					t.Fatal(name)
				}
				if tc.ambiguous {
					return []string{"a", "b"}, nil
				}
				return []string{"existing"}, nil
			}, probe: func(_ context.Context, domain, version, token string) bool {
				return tc.valid && domain == "demo.myshopify.com" && version == "2026-07" && token == raw
			}}
			reply, err := ops.set(ctx, "site", tc.token)
			if tc.want == "denied" {
				if err == nil || calls != 0 {
					t.Fatal("unexpected access")
				}
				return
			}
			if err != nil || reply["reason"] != tc.want || len(writes) != tc.writes {
				t.Fatalf("reason=%v err=%v writes=%d", reply["reason"], err, len(writes))
			}
			if tc.token != "" && tc.writes == 2 {
				row := writes[0]
				if row["id"] != "existing" || row["name"] != "SHOPIFY_DEMO_STOREFRONT_TOKEN" {
					t.Fatal("wrong secret row")
				}
				cipher, _ := row["encryptedValue"].(string)
				value, err := secret.Decrypt(cipher)
				if err != nil || value != raw {
					t.Fatal("token not sealed")
				}
				if writes[1]["storefrontTokenRef"] != row["name"] {
					t.Fatal("store ref did not name sealed row")
				}
			}
			if tc.token == "" && tc.writes == 1 && writes[0]["storefrontTokenRef"] != "" {
				t.Fatal("clear retained ref")
			}
			b, _ := json.Marshal([]any{reply, writes})
			if strings.Contains(string(b), raw) {
				t.Fatal("plaintext token returned or stored")
			}
		})
	}
}
