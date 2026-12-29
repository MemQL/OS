package storefront

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestExpectedDomainMustMatchBeforeTheTokenProbe(t *testing.T) {
	discoverytest.BothWays(t, testExpectedDomainMustMatchBeforeTheTokenProbe)
}

func testExpectedDomainMustMatchBeforeTheTokenProbe(t *testing.T) {
	f := newTokenFixture(t)
	f.setter.probe = func(context.Context, string, string, string) bool {
		t.Fatal("token was submitted to an unexpected destination")
		return false
	}
	rows, err := f.setter.handle(f.ctx, map[string]any{"siteId": "s", "token": "private-fixture", "expectedDomain": "other.myshopify.com"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if len(rows) != 1 || json.Unmarshal(rows[0].Payload, &out) != nil || out["reason"] != "store_domain_mismatch" {
		t.Fatal("missing domain mismatch refusal")
	}
}

func TestStoreRegistrationComparesTheManifestAndPreservesAnExistingStore(t *testing.T) {
	discoverytest.BothWays(t, testStoreRegistrationComparesTheManifestAndPreservesAnExistingStore)
}

func testStoreRegistrationComparesTheManifestAndPreservesAnExistingStore(t *testing.T) {
	f := newTokenFixture(t)
	const domain = "demo.myshopify.com"
	var mu sync.Mutex
	var store map[string]any
	writes := 0
	f.setter.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch op {
		case "query storeById":
			if store == nil {
				return nil, nil
			}
			return []map[string]any{store}, nil
		case "mutation createStore":
			if args["domain"] != domain || args["storeId"] != "demo" || args["apiVersion"] != "2026-07" {
				t.Error("wrong store registration")
			}
			writes++
			store = map[string]any{"id": "v1:deployables:store:demo", "accountId": "self", "domain": domain, "apiVersion": "2026-07", "storefrontTokenRef": "SHOPIFY_DEMO_STOREFRONT_TOKEN"}
			return nil, nil
		default:
			return f.call(ctx, op, args)
		}
	}
	ensure := func(ctx context.Context, expected, version string) (map[string]any, error) {
		return f.setter.ensureStore(ctx, "s", expected, version)
	}
	r, err := ensure(f.ctx, "other.myshopify.com", "2026-07")
	if err != nil || r["reason"] != "store_domain_mismatch" || writes != 0 {
		t.Fatal("registered a different domain")
	}
	if _, err := ensure(auth.ContextWithClaims(auth.ContextWithAccess(f.ctx, &auth.AccessContext{UserId: "person", Role: auth.RoleDeveloper}), map[string]any{"sub": "person"}), domain, "2026-07"); err == nil || writes != 0 {
		t.Fatal("developer registered a store")
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			r, err := ensure(f.ctx, domain, "2026-07")
			if err != nil || r["reason"] != "ok" || r["shopDomain"] != domain {
				t.Errorf("register: %v %v", r, err)
			}
		})
	}
	wg.Wait()
	if writes != 1 || store["storefrontTokenRef"] != "SHOPIFY_DEMO_STOREFRONT_TOKEN" {
		t.Fatal("existing store was overwritten")
	}
	r, err = ensure(f.ctx, domain, "2026-01")
	if err != nil || r["reason"] != "store_version_mismatch" || writes != 1 {
		t.Fatal("silently changed version")
	}
	store["domain"] = "occupied.myshopify.com"
	r, err = ensure(f.ctx, domain, "")
	if err != nil || r["reason"] == "ok" || writes != 1 {
		t.Fatal("overwrote occupied store id")
	}
}
