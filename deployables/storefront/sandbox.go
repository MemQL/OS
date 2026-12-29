package storefront

import (
	"context"
	"fmt"
	"strings"
	"time"

	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

func sandboxRequest(args map[string]any) (string, error) {
	ref := field(args, "candidateRef")
	if ref == "" {
		return "", fmt.Errorf("%w: sandbox setup needs a candidate", memql.ErrInvalidArgument)
	}
	return ref, nil
}
func (s *tokenSetter) sandboxEnsure(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ref, err := sandboxRequest(args)
	if err != nil {
		return nil, err
	}
	return tokenResult(s.ensureFor(ctx, field(args, "siteId"), field(args, "domain"), field(args, "apiVersion"), ref))
}
func (s *tokenSetter) sandboxSet(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ref, err := sandboxRequest(args)
	if err != nil {
		return nil, err
	}
	if field(args, "token") == "" || field(args, "expectedDomain") == "" {
		return nil, fmt.Errorf("%w: sandbox setup needs a token and expected domain", memql.ErrInvalidArgument)
	}
	return tokenResult(s.setFor(ctx, field(args, "siteId"), field(args, "token"), field(args, "expectedDomain"), ref))
}

func equalID(prefix, a, b string) bool {
	a = strings.TrimPrefix(a, prefix+":")
	return a != "" && !strings.Contains(a, ":") && a == strings.TrimPrefix(b, prefix+":")
}
func sameAccount(a, b string) bool { return equalID("v1:accounts:account", a, b) }

// A sandbox may exist before anything has ever been published. Resolve only
// the explicit testing binding of the successful run that staged this version.
func sandboxDomain(site map[string]any, runs []map[string]any, siteID, candidate string) string {
	if field(site, "status") == "archived" || !equalID("v1:deployables:site", field(site, "id"), siteID) || field(site, "candidateRef") != candidate {
		return ""
	}
	name := field(site, "packageDeployableName")
	for _, run := range runs {
		if field(run, "status") != "succeeded" || !equalID("v1:deployables:package", field(run, "packageId"), field(site, "packageId")) || !sameAccount(field(run, "accountId"), field(site, "accountId")) {
			continue
		}
		outcomes, _ := run["deployables"].([]any)
		for _, v := range outcomes {
			o, _ := v.(map[string]any)
			if !equalID("v1:deployables:site", field(o, "siteId"), siteID) || field(o, "name") != name || field(o, "candidateRef") != candidate {
				continue
			}
			entries, _ := object(run, "report")["deployables"].([]any)
			for _, v := range entries {
				d, _ := v.(map[string]any)
				if field(d, "name") == name && field(d, "kind") == storefrontKind {
					return storeDomain(field(object(object(d, "testing"), "binding"), "store"))
				}
			}
			return ""
		}
	}
	return ""
}

// siteVersion is the version of a site as it was read, or no time.
func siteVersion(site map[string]any) time.Time {
	when, ok := site["createdAt"].(time.Time)
	if !ok {
		when, _ = time.Parse(time.RFC3339Nano, field(site, "createdAt"))
	}
	return when
}

func (s *tokenSetter) sandboxTarget(ctx context.Context, by storeWriter, site map[string]any, store tokenTarget) (tokenTarget, string, error) {
	when := siteVersion(site)
	if when.IsZero() {
		return tokenTarget{}, "site_not_writable", nil
	}
	store.siteVersion = when
	if raw := site["previewBinding"]; raw != nil {
		binding := object(site, "previewBinding")
		if binding == nil {
			return tokenTarget{}, "store_not_connected", nil
		}
		if id := field(binding, "storeId"); id != "" {
			if !equalID(storeConcept, id, store.id) {
				return tokenTarget{}, "store_domain_mismatch", nil
			}
			store.bound = true
		}
	}
	// A store has one credential. A sandbox-only operation must not rotate
	// the token of a store already serving live traffic.
	rows, err := s.call(by.stores(ctx), "query sitesBoundToStore", map[string]any{"storeIds": []string{store.id, storeConcept + ":" + store.id}})
	if err != nil {
		return tokenTarget{}, "", err
	}
	for _, row := range rows {
		if field(row, "status") == "live" && equalID(storeConcept, field(object(row, "binding"), "storeId"), store.id) {
			return tokenTarget{}, "store_in_use", nil
		}
	}
	return store, "", nil
}
