package storefront

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

var storeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,55}$`)

func bareID(raw string) string    { return strings.TrimPrefix(strings.TrimSpace(raw), storeConcept+":") }
func validStoreID(id string) bool { return storeIDPattern.MatchString(id) }
func tokenName(id string) string {
	if !validStoreID(id) {
		return ""
	}
	return "SHOPIFY_" + strings.ToUpper(id) + "_STOREFRONT_TOKEN"
}

func init() {
	memql.RegisterWriteGuard(storeConcept, func(ctx context.Context, w *memql.GuardedWrite) error {
		if first, _ := ctx.Value(registerOnly{}).(bool); first && w.Prior != nil {
			return fmt.Errorf("%w: store already registered", memql.ErrInvalidArgument)
		}
		prior, next := field(w.Prior, "storefrontTokenRef"), field(w.Row(), "storefrontTokenRef")
		// A client can change the token's name without the handler that asks this first.
		if prior != next {
			if err := auth.MayChangeAuthority(ctx); err != nil {
				return err
			}
		}
		return validateStoreWrite(w.ID, w.Prior != nil, prior, next)
	})
}

func validateStoreWrite(id string, exists bool, prior, next string) error {
	id = bareID(id)
	if !exists && id != "" && !validStoreID(id) {
		return fmt.Errorf("%w: invalid store id %q", memql.ErrInvalidArgument, id)
	}
	if next != "" && next != prior && next != tokenName(id) {
		return fmt.Errorf("%w: storefrontTokenRef must name this store's Storefront token", memql.ErrInvalidArgument)
	}
	return nil
}

// HasTokenReference reports whether this store has its own sealed credential
// reference. No secret is resolved during a deployment approval.
func HasTokenReference(store map[string]any) bool {
	expected := tokenName(bareID(field(store, "id")))
	return expected != "" && field(store, "storefrontTokenRef") == expected
}
