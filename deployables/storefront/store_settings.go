package storefront

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

func (s *tokenSetter) handleSettings(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return tokenResult(s.setSettings(ctx, field(args, "siteId"), object(args, "storeSettings")))
}

// setSettings replaces the settings that a site has per store. The site's own guard holds them to
// their form.
func (s *tokenSetter) setSettings(ctx context.Context, siteID string, settings map[string]any) (map[string]any, error) {
	if settings == nil {
		return nil, fmt.Errorf("%w: storeSettings must be an object", memql.ErrInvalidArgument)
	}
	ctx = memql.ContextWithFreshRead(ctx)
	by, reason, err := s.writer(ctx, siteID) // where places decide, in a session of the person's own
	if err != nil || reason != "" {
		return tokenReply(reason, "", ""), err
	}
	var sites []map[string]any
	if err := by.reads(ctx, false, func(ctx context.Context) (err error) {
		sites, err = s.call(ctx, "query siteById", map[string]any{"siteId": siteID})
		return err
	}); err != nil {
		return nil, err
	}
	if len(sites) != 1 || by.account != "" && !sameAccount(field(sites[0], "accountId"), by.account) {
		return tokenReply("site_not_writable", "", ""), nil
	}
	when := siteVersion(sites[0])
	if when.IsZero() {
		return tokenReply("site_not_writable", "", ""), nil
	}
	// The version holds the site to the account that was asked about.
	guarded := memql.ContextWithRowVersionFence(by.stores(ctx), "v1:deployables:site", siteID, when)
	if _, err := s.call(guarded, "mutation updateSiteStoreSettings", map[string]any{"siteId": siteID, "storeSettings": settings}); err != nil {
		return nil, err
	}
	return tokenReply("ok", "", ""), nil
}

func (s *tokenSetter) handleDetails(ctx context.Context, args map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	return tokenResult(s.setDetails(ctx, args))
}

// setDetails sets a store's API version and whether it is for development, whichever is given.
// Its token goes by a call of its own. Where places decide, whoever has the permission for stores
// in the store's account sets them in a session of their own, and the instance writes. Elsewhere
// it is updateStore, made as the caller.
func (s *tokenSetter) setDetails(ctx context.Context, args map[string]any) (map[string]any, error) {
	id := field(args, "storeId")
	fields := map[string]any{"storeId": id}
	if version, given := args["apiVersion"].(string); given {
		if version != "" && !apiVersionForm.MatchString(version) {
			return nil, fmt.Errorf("%w: an API version is a year and a month such as 2026-07", memql.ErrInvalidArgument)
		}
		fields["apiVersion"] = version
	}
	if development, given := args["isDevelopment"].(bool); given {
		fields["isDevelopment"] = development
	}
	if len(fields) == 1 {
		return nil, fmt.Errorf("%w: name the API version, isDevelopment or both", memql.ErrInvalidArgument)
	}
	if !discovery.NeedsDataRight() {
		if _, err := auth.RequirePersonSession(ctx); err != nil {
			return nil, err
		}
		var store map[string]any
		var by storeWriter
		if err := discovery.Reads(ctx, func(ctx context.Context) error {
			stores, err := s.call(memql.ContextWithFreshRead(ctx), "query storeById", map[string]any{"storeId": id})
			if err != nil {
				return err
			}
			if len(stores) != 1 || siteVersion(stores[0]).IsZero() {
				return errNoStores()
			}
			store = stores[0]
			if by.account = field(store, "accountId"); by.account == "" || !discovery.Permitted(ctx, s.asker, by.account, "deployables/store") {
				return errNoStores()
			}
			return nil
		}); err != nil {
			return nil, err
		}
		// The version holds the store to the account that was asked about.
		ctx = memql.ContextWithRowVersionFence(by.stores(ctx), storeConcept, field(store, "id"), siteVersion(store))
	}
	if _, err := s.call(ctx, "mutation updateStore", fields); err != nil {
		return nil, err
	}
	return map[string]any{"storeId": bareID(id)}, nil
}
