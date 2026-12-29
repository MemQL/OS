package storefront

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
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
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return nil, err
	}
	ctx = memql.ContextWithFreshRead(ctx)
	by, reason, err := s.writer(ctx, siteID)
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
