package storefront

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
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
		if !mayChangeStores(ctx, w) {
			return errNoStores
		}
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

// errNoStores names the permission as Deployables declares it.
var errNoStores = fmt.Errorf("%w: this takes the permission \"Connect a store\"", memql.ErrCapabilityNotHeld)

// Unasked is whom the guards of a store and of a custom domain do not ask for a permission: the
// instance with nobody behind it. Where places don't decide they ask nobody, since the kind's
// own rule keeps its records for the Instance Owner there, in every account.
func Unasked(ctx context.Context) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return discovery.NeedsDataRight() || ok && ac != nil && ac.Synthetic
}

// mayChangeStores asks for the permission to change stores in the account of the store, and in
// the one it moves to. One in no account yet is asked about in the instance's own. Unasked says
// who is not asked.
func mayChangeStores(ctx context.Context, w *memql.GuardedWrite) bool {
	if Unasked(ctx) {
		return true
	}
	next := cmp.Or(field(w.Row(), "accountId"), "self")
	for _, account := range []string{cmp.Or(field(w.Prior, "accountId"), next), next} {
		if !w.OrganizationCapable(account, auth.VerbExecute, "app:deployables/store") {
			return false
		}
	}
	return true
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
