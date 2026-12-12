package deploycmd

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

var storeHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,54}[a-z0-9])?\.myshopify\.com$`)

// Store configures the store named by this published storefront's manifest.
// Only the dedicated token setter receives the token.
func Store(ctx context.Context, call Call, siteID, domain, version, token string) (map[string]any, error) {
	return configureStore(ctx, call, siteID, domain, version, token, false)
}

// SandboxStore selects only the reviewed candidate's testing store. Its
// server-side token operation performs the version-checked initial binding.
func SandboxStore(ctx context.Context, call Call, siteID, domain, version, token string) (map[string]any, error) {
	return configureStore(ctx, call, siteID, domain, version, token, true)
}
func configureStore(ctx context.Context, call Call, siteID, domain, version, token string, sandbox bool) (map[string]any, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	id := strings.TrimSuffix(domain, ".myshopify.com")
	if siteID == "" || !storeHost.MatchString(domain) || strings.TrimSpace(token) == "" {
		return nil, errors.New("store setup requires a site, a canonical shop domain and a storefront token")
	}
	key, ensure, set := "binding", "builtin shopifyStorefrontStoreEnsure", "builtin shopifyStorefrontTokenSet"
	var candidate string
	if sandbox {
		key, ensure, set = "previewBinding", "builtin shopifySandboxStoreEnsure", "builtin shopifySandboxTokenSet"
	}
	checkSite := func() (bool, error) {
		rows, err := call(ctx, "query siteById", map[string]any{"siteId": siteID})
		if err != nil {
			return false, err
		}
		if len(rows) != 1 || rows[0]["kind"] != "shopify_storefront" {
			return false, errors.New("store setup requires a readable storefront")
		}
		if got, ok := rows[0]["id"].(string); !ok || strings.TrimPrefix(got, "v1:deployables:site:") != strings.TrimPrefix(siteID, "v1:deployables:site:") {
			return false, errors.New("storefront lookup returned an unexpected site")
		}
		if sandbox {
			current := col(rows[0], "candidateRef")
			if current == "" || candidate != "" && current != candidate {
				return false, errors.New("sandbox candidate is missing or changed")
			}
			candidate = current
		}
		binding, ok := rows[0][key].(map[string]any)
		if !ok && rows[0][key] != nil {
			return false, errors.New("invalid store binding")
		}
		bound, _ := binding["storeId"].(string)
		bound = strings.TrimPrefix(bound, "v1:deployables:store:")
		if bound != "" && bound != id {
			return false, errors.New("storefront already has a different store")
		}
		return bound == id, nil
	}
	if _, err := checkSite(); err != nil {
		return nil, err
	}

	checkOperation := func(op string, args map[string]any) error {
		if sandbox {
			args["candidateRef"] = candidate
		}
		rows, err := call(ctx, op, args)
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			return errors.New("store operation returned an unexpected reply")
		}
		switch rows[0]["reason"] {
		case "ok":
			if rows[0]["shopDomain"] == domain && rows[0]["storeId"] == id {
				return nil
			}
			return errors.New("store operation returned a different store")
		case "store_domain_mismatch", "store_not_named":
			return errors.New("the selected storefront does not declare the requested shop domain")
		case "store_version_mismatch":
			return errors.New("the existing store uses a different API version")
		case "storefront_token_invalid":
			return errors.New("the store declined the storefront token")
		default:
			return errors.New("store setup was refused")
		}
	}
	args := map[string]any{"siteId": siteID, "domain": domain}
	if version != "" {
		args["apiVersion"] = version
	}
	if err := checkOperation(ensure, args); err != nil {
		return nil, err
	}
	if err := checkOperation(set, map[string]any{"siteId": siteID, "expectedDomain": domain, "token": token}); err != nil {
		return nil, err
	}
	already, err := checkSite()
	if err != nil {
		return nil, err
	}
	if !already && sandbox {
		return nil, errors.New("sandbox binding was not confirmed")
	}
	if !already {
		if _, err := call(ctx, "mutation bindSiteStoreIfUnbound", map[string]any{"siteId": siteID, "storeId": id}); err != nil {
			return nil, err
		}
		if bound, err := checkSite(); err != nil {
			return nil, err
		} else if !bound {
			return nil, errors.New("storefront binding was not confirmed")
		}
	}
	return map[string]any{"siteId": siteID, "storeId": id, "domain": domain, "status": "bound"}, nil
}
