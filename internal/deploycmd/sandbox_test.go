package deploycmd

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestSandboxSetupNeverUsesServingBindingOrPublicOperations(t *testing.T) {
	for _, tc := range []string{"valid", "changed", "missing", "different store", "malformed"} {
		t.Run(tc, func(t *testing.T) {
			row := map[string]any{"id": "s", "kind": "shopify_storefront", "candidateRef": "candidate", "binding": map[string]any{"storeId": "public"}}
			switch tc {
			case "missing":
				delete(row, "candidateRef")
			case "different store":
				row["previewBinding"] = map[string]any{"storeId": "other"}
			case "malformed":
				row["previewBinding"] = "bad"
			}
			var ops []string
			call := func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
				if op == "query siteById" {
					return []map[string]any{row}, nil
				}
				ops = append(ops, op)
				if args["candidateRef"] != "candidate" {
					t.Fatal("did not pin candidate")
				}
				switch op {
				case "builtin shopifySandboxStoreEnsure":
					if args["token"] != nil {
						t.Fatal("token sent to registration")
					}
				case "builtin shopifySandboxTokenSet":
					if args["expectedDomain"] != "demo.myshopify.com" || args["token"] != "fixture-value" {
						t.Fatal("wrong destination")
					}
					row["previewBinding"] = map[string]any{"storeId": "demo"}
					if tc == "changed" {
						row["candidateRef"] = "replacement"
					}
				default:
					t.Fatal(op)
				}
				return []map[string]any{{"storeId": "demo", "shopDomain": "demo.myshopify.com", "reason": "ok", "token": "fixture-value"}}, nil
			}
			result, err := SandboxStore(t.Context(), call, "s", "demo.myshopify.com", "", "fixture-value")
			if (err == nil) != (tc == "valid") || strings.Contains(fmt.Sprint(result, err), "fixture-value") || (tc != "valid" && tc != "changed" && len(ops) > 0) {
				t.Fatalf("ops=%v err=%v", ops, err)
			}
		})
	}
}
