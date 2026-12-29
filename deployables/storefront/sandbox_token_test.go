package storefront

import (
	"context"
	"testing"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestSandboxRequiresSuccessfulMatchingPlanAndExplicitTestingStore(t *testing.T) {
	discoverytest.BothWays(t, testSandboxRequiresSuccessfulMatchingPlanAndExplicitTestingStore)
}

func testSandboxRequiresSuccessfulMatchingPlanAndExplicitTestingStore(t *testing.T) {
	for _, tc := range []string{"valid", "wrong site", "different candidate", "another app", "different source", "unsuccessful", "no testing", "no candidate", "other account", "already bound", "other store account", "archived", "live store", "changed during probe"} {
		t.Run(tc, func(t *testing.T) {
			f := newTokenFixture(t)
			site := map[string]any{"id": "s", "accountId": "self", "kind": storefrontKind, "packageId": "p", "packageDeployableName": "web", "candidateRef": "c", "status": "draft", "createdAt": "2026-01-01T00:00:00Z"}
			entry := map[string]any{"name": "web", "kind": storefrontKind, "binding": map[string]any{"store": "public.myshopify.com"}, "testing": map[string]any{"binding": map[string]any{"store": "demo.myshopify.com"}}}
			outcome := map[string]any{"name": "web", "siteId": "s", "candidateRef": "c"}
			run := map[string]any{"status": "succeeded", "accountId": "self", "packageId": "p", "deployables": []any{outcome}, "report": map[string]any{"deployables": []any{entry}}}
			store := map[string]any{"id": "demo", "accountId": "self", "domain": "demo.myshopify.com"}
			switch tc {
			case "wrong site":
				outcome["siteId"] = "else"
			case "different candidate":
				outcome["candidateRef"] = "d"
			case "another app":
				outcome["name"] = "else"
			case "different source":
				run["packageId"] = "q"
			case "unsuccessful":
				run["status"] = "failed"
			case "no testing":
				delete(entry, "testing")
			case "no candidate":
				delete(site, "candidateRef")
			case "other account":
				run["accountId"] = "other"
			case "already bound":
				site["previewBinding"] = map[string]any{"storeId": "public"}
			case "other store account":
				store["accountId"] = "other"
			case "archived":
				site["status"] = "archived"
			}
			probes, writes, bindings := 0, 0, 0
			f.setter.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				switch op {
				case "query siteById":
					return []map[string]any{site}, nil
				case "query packageDeployments":
					return []map[string]any{run}, nil
				case "query storeById":
					return []map[string]any{store}, nil
				case "query sitesBoundToStore":
					if tc == "live store" {
						return []map[string]any{{"status": "live", "binding": map[string]any{"storeId": "demo"}}}, nil
					}
					return nil, nil
				case "mutation bindSitePreviewStoreIfUnbound":
					if args["storeId"] != "demo" || !memql.HasRowVersionFence(ctx, "v1:deployables:site", "s") {
						t.Fatal("missing site fence")
					}
					bindings++
				case "mutation setGlobalSecret", "mutation updateStore":
					writes++
				default:
					t.Fatal(op)
				}
				return nil, nil
			}
			f.setter.probe = func(_ context.Context, host, _, _ string) bool {
				probes++
				if host != "demo.myshopify.com" {
					t.Fatal("used the serving store")
				}
				if tc == "changed during probe" {
					site["candidateRef"] = "d"
				}
				return true
			}
			reply, err := f.setter.setFor(f.ctx, "s", "fixture", "demo.myshopify.com", "c")
			if tc == "valid" {
				if err != nil || reply["reason"] != "ok" || probes != 1 || writes != 2 || bindings != 1 {
					t.Fatalf("setup: %v, %v probes=%d writes=%d bindings=%d", reply, err, probes, writes, bindings)
				}
			} else if err == nil && reply["reason"] == "ok" || writes+bindings != 0 || probes != 0 && tc != "changed during probe" {
				t.Fatalf("unsafe request reached store: %v %v", reply, err)
			}
		})
	}
}
