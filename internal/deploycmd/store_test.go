package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestStoreRegistersSealsAndVerifiesTheSiteBinding(t *testing.T) {
	const domain = "example-store.myshopify.com"
	const token = "fixture-token-from-environment"
	const site = "v1:deployables:site:shop"
	for _, initiallyBound := range []bool{false, true} {
		t.Run(fmt.Sprintf("bound=%t", initiallyBound), func(t *testing.T) {
			binding := ""
			if initiallyBound {
				binding = "v1:deployables:store:example-store"
			}
			calls := map[string]int{}
			caller := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				calls[op]++
				if op != "builtin shopifyStorefrontTokenSet" {
					b, _ := json.Marshal(args)
					if strings.Contains(string(b), token) {
						t.Fatal("token left sealing call")
					}
				}
				switch op {
				case "query siteById":
					return []map[string]any{{"id": site, "kind": "shopify_storefront", "binding": map[string]any{"storeId": binding}}}, nil
				case "builtin shopifyStorefrontStoreEnsure":
					if args["siteId"] != site || args["domain"] != domain || args["apiVersion"] != "2026-07" {
						t.Fatal("wrong registration target")
					}
				case "builtin shopifyStorefrontTokenSet":
					if args["siteId"] != site || args["expectedDomain"] != domain || args["token"] != token || calls["builtin shopifyStorefrontStoreEnsure"] != 1 {
						t.Fatal("incorrect secret destination or order")
					}
				case "mutation bindSiteStoreIfUnbound":
					if args["siteId"] != site || args["storeId"] != "example-store" || calls["builtin shopifyStorefrontTokenSet"] != 1 {
						t.Fatal("incorrect binding or order")
					}
					binding = "example-store"
					return nil, nil
				default:
					t.Fatalf("unexpected operation %s", op)
				}
				return []map[string]any{{"reason": "ok", "shopDomain": domain, "storeId": "example-store", "private": token}}, nil
			}
			result, err := Store(t.Context(), caller, site, domain, "2026-07", token)
			if err != nil || result["status"] != "bound" || result["storeId"] != "example-store" {
				t.Fatalf("store status %v", err)
			}
			b, _ := json.Marshal(result)
			if strings.Contains(string(b), token) || calls["query siteById"] < 2 || calls["mutation bindSiteStoreIfUnbound"] != map[bool]int{false: 1, true: 0}[initiallyBound] {
				t.Fatal("unsafe output, missing verification or unnecessary rebinding")
			}
		})
	}
}

func TestStoreRefusesUnsafeOrChangedTarget(t *testing.T) {
	const domain = "example-store.myshopify.com"
	for _, tc := range []struct {
		name, existing, ensureReason, ensureDomain string
		changeBinding                              bool
		wantToken                                  int
	}{
		{"wrong existing binding", "different", "ok", domain, false, 0},
		{"mismatched manifest", "", "store_domain_mismatch", domain, false, 0},
		{"mismatched reply", "", "ok", "other.myshopify.com", false, 0},
		{"concurrent rebind", "", "ok", domain, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posted := 0
			call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				switch op {
				case "query siteById":
					id := tc.existing
					if tc.changeBinding && posted > 0 {
						id = "different"
					}
					return []map[string]any{{"id": "s", "kind": "shopify_storefront", "binding": map[string]any{"storeId": id}}}, nil
				case "builtin shopifyStorefrontStoreEnsure":
					return []map[string]any{{"reason": tc.ensureReason, "shopDomain": tc.ensureDomain, "storeId": "example-store"}}, nil
				case "builtin shopifyStorefrontTokenSet":
					posted++
					return []map[string]any{{"reason": "ok", "shopDomain": domain, "storeId": "example-store"}}, nil
				}
				t.Fatalf("unexpected operation: %s", op)
				return nil, nil
			}
			if _, err := Store(t.Context(), call, "s", domain, "", "private-fixture"); err == nil || posted != tc.wantToken {
				t.Fatalf("unexpected write or response for %s", tc.name)
			}
		})
	}
}

func TestStoreRequiresTokenAndNeverPrintsAnUntrustedRefusal(t *testing.T) {
	const token = "fixture-sensitive-value"
	for _, input := range []string{"", token} {
		called := false
		call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			called = true
			if op == "query siteById" {
				return []map[string]any{{"kind": "shopify_storefront", "id": "s"}}, nil
			}
			if op == "builtin shopifyStorefrontStoreEnsure" {
				return []map[string]any{{"reason": token}}, nil
			}
			return nil, errors.New(token)
		}
		_, err := Store(t.Context(), call, "s", "example-store.myshopify.com", "", input)
		if err == nil || strings.Contains(err.Error(), token) || (input == "" && called) {
			t.Fatal("sensitive refusal or invalid clear operation")
		}
	}
}
