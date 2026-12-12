package deployables

import (
	"github.com/MemQL/OS/deployables/packages"
	"testing"
)

func TestPendingStoreRequiresTheSameDraftAndConnectedTestingStore(t *testing.T) {
	for _, change := range []string{"valid", "other package", "other account", "other binding", "new candidate", "live", "unsealed", "unexpected refusal", "other store", "other store account", "no testing", "changed host"} {
		t.Run(change, func(t *testing.T) {
			outcome := map[string]any{"name": "web", "hostname": "web.example.test", "siteId": "s", "candidateRef": "x", "refusal": map[string]any{"code": "deployable_store_unknown", "scope": "web"}}
			plan := packages.DeployableReport{Name: "web", Kind: packages.KindStorefront, Testing: &packages.ManifestTesting{Binding: &packages.ManifestBinding{Store: "demo.myshopify.com"}}}
			site := map[string]any{"id": "s", "accountId": "self", "packageId": "p", "hostname": "web.example.test", "packageDeployableName": "web", "candidateRef": "x", "kind": packages.KindStorefront, "previewBinding": map[string]any{"storeId": "demo"}, "status": "draft"}
			store := map[string]any{"id": "demo", "accountId": "self", "domain": "demo.myshopify.com", "storefrontTokenRef": "SHOPIFY_DEMO_STOREFRONT_TOKEN"}
			switch change {
			case "other package":
				site["packageId"] = "else"
			case "other account":
				site["accountId"] = "else"
			case "other binding":
				site["previewBinding"] = map[string]any{"storeId": "else"}
			case "new candidate":
				site["candidateRef"] = "other"
			case "live":
				site["status"] = "live"
			case "unsealed":
				delete(store, "storefrontTokenRef")
			case "unexpected refusal":
				outcome["refusal"] = map[string]any{"code": "deployable_skipped"}
			case "other store":
				store["domain"] = "other.myshopify.com"
			case "other store account":
				store["accountId"] = "other"
			case "no testing":
				plan.Testing = nil
			case "changed host":
				site["hostname"] = "other.example.test"
			}
			if resolvedSandbox("p", "self", plan, outcome, site, store) != (change == "valid") {
				t.Fatal("unexpected approval")
			}
		})
	}
}
