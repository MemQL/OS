package deploycmd

import (
	"context"
	"errors"
	"strings"
)

// wholesaleStoreType is the canonical prefix of a store id; the wholesale
// app holds store ids bare.
const wholesaleStoreType = "v1:deployables:store:"

// WholesaleSettingsInput opens or closes a store's wholesale applications
// through the site the store's program belongs to.
type WholesaleSettingsInput struct {
	SiteID, StoreID string
	Open            bool
}

// WholesaleSettings sets a store up through the settings builtin, then reports
// the store's settings as the instance holds them once the write is done:
// read back, not asked for.
func WholesaleSettings(ctx context.Context, c Call, in WholesaleSettingsInput) (map[string]any, error) {
	sid := normalizeID(siteType, in.SiteID)
	if sid == "" {
		return nil, errors.New("expected a site ID")
	}
	store := strings.TrimPrefix(normalizeID(wholesaleStoreType, in.StoreID), wholesaleStoreType)
	if store == "" {
		return nil, errors.New("expected a store ID")
	}
	if _, err := c(ctx, "builtin wholesaleSetSettings", map[string]any{"siteId": sid, "storeId": store, "applicationsOpen": in.Open}); err != nil {
		return nil, err
	}
	row, err := single(ctx, c, "query wholesaleSettingsById", map[string]any{"settingsId": store})
	if err != nil {
		return nil, err
	}
	if id := strings.TrimPrefix(col(row, "id"), "v1:wholesale:wholesaleSettings:"); id != store {
		return nil, errors.New("the settings read back are not this store's")
	}
	return map[string]any{
		"settingsId":       store,
		"storeId":          col(row, "storeId"),
		"siteId":           col(row, "siteId"),
		"accountId":        col(row, "accountId"),
		"applicationsOpen": row["applicationsOpen"] == true,
	}, nil
}
