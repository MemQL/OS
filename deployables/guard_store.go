package deployables

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/storefront"
)

// Store reads in the guard use the writer's actor, or the instance's where places decide, and a
// fresh snapshot. The
// serving node's instance-scoped reader must never answer this question.
func checkSiteStoreBindings(ctx context.Context, w *memql.GuardedWrite) error {
	row := w.Row()
	if err := checkFirstStoreBinding(w.Mutation, w.Prior, row); err != nil {
		return err
	}
	return checkBindingFields(w.Prior, row, func(id string) (bool, error) {
		// Whoever changes a binding has been asked for the store's permission (checkSiteWrite).
		ctx, err := asInstanceByPlace(ctx, "store")
		if err != nil {
			return false, err
		}
		query, err := parser.RenderCall("query storeById", map[string]any{"storeId": id})
		if err != nil {
			return false, err
		}
		rows, err := w.Engine.Execute(memql.ContextWithFreshRead(ctx), query)
		if err != nil {
			return false, err
		}
		stores := memql.MaterializeRows(rows)
		return len(stores) == 1 && storefront.StoreInAccount(row, stores[0]), nil
	})
}

func checkFirstStoreBinding(mutation string, prior, row map[string]any) error {
	var key string
	switch mutation {
	case "bindSiteStoreIfUnbound":
		key = "binding"
	case "bindSitePreviewStoreIfUnbound":
		key = "previewBinding"
	default:
		return nil
	}
	bound := func(r map[string]any) string {
		m, _ := r[key].(map[string]any)
		id, _ := m["storeId"].(string)
		return strings.TrimPrefix(strings.TrimSpace(id), "v1:deployables:store:")
	}
	old, next := bound(prior), bound(row)
	if prior == nil || row["kind"] != "shopify_storefront" || next == "" || (old != "" && old != next) {
		return fmt.Errorf("%w: initial binding needs a storefront with an empty or matching store", memql.ErrInvalidArgument)
	}
	return nil
}

func checkBindingFields(prior, row map[string]any, readable func(string) (bool, error)) error {
	for _, key := range []string{"binding", "previewBinding"} {
		if row[key] == nil {
			continue
		}
		binding, ok := row[key].(map[string]any)
		if !ok {
			return fmt.Errorf("%w: %s must be an object naming a store", memql.ErrInvalidArgument, key)
		}
		for name := range binding {
			if name != "storeId" {
				return fmt.Errorf("%w: %s contains an unsupported field %q", memql.ErrInvalidArgument, key, name)
			}
		}
		id, ok := binding["storeId"].(string)
		if !ok && binding["storeId"] != nil {
			return fmt.Errorf("%w: %s.storeId must be a string", memql.ErrInvalidArgument, key)
		}
		id = strings.TrimSpace(id)
		old, _ := prior[key].(map[string]any)
		oldID, _ := old["storeId"].(string)
		sameStore := strings.TrimPrefix(id, "v1:deployables:store:") == strings.TrimPrefix(strings.TrimSpace(oldID), "v1:deployables:store:")
		if id == "" || (sameStore && prior["accountId"] == row["accountId"]) {
			continue
		}
		yes, err := readable(id)
		if err != nil {
			return fmt.Errorf("read %s store: %w", key, err)
		}
		if !yes {
			return fmt.Errorf("%w: %s must name a readable store in the site's account", memql.ErrCapabilityNotHeld, key)
		}
	}
	return nil
}

var storeSettingsID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func checkStoreSettings(raw any) error {
	if raw == nil {
		return nil
	}
	stores, ok := raw.(map[string]any)
	if !ok || len(stores) > 16 {
		return fmt.Errorf("storeSettings must be an object holding at most 16 stores")
	}
	total := 0
	for id, v := range stores {
		if !storeSettingsID.MatchString(id) {
			return fmt.Errorf("invalid storeSettings key %q", id)
		}
		settings, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("storeSettings[%q] must be a settings object", id)
		}
		if err := checkSettings("storeSettings", settings); err != nil {
			return err
		}
		for _, value := range settings {
			total += utf8.RuneCountInString(value.(string))
		}
		if total > maxSettings*maxSettingValue {
			return fmt.Errorf("storeSettings exceeds the per-site character limit")
		}
	}
	return nil
}
