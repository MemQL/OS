package storefront_test

import (
	"context"
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// A store names the token that its sites serve with, and a client may write that name
// with a mutation or in the row itself. The row's guard asks each write that changes it
// whether the person came as themselves, so no badge of theirs and no program that runs for
// them gives a store its token or takes it away. A write that leaves the name alone is not
// asked. The writes run at internal origin, where the Engine asks for no role and only the
// guard is left to refuse.
func TestNoWriteByABadgeOrAProgramChangesAStoresToken(t *testing.T) {
	discoverytest.BothWays(t, testNoWriteByABadgeOrAProgramChangesAStoresToken)
}

func testNoWriteByABadgeOrAProgramChangesAStoresToken(t *testing.T) {
	store := func(id, token string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:deployables:store", ID: id, Fields: map[string]any{
			"accountId": "v1:accounts:account:self", "domain": id + ".myshopify.com", "storefrontTokenRef": token}}
	}
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", store("demo", "SHOPIFY_DEMO_STOREFRONT_TOKEN"), store("plain", ""))
	own := auth.ContextWithInternalOrigin(discoverytest.CallIn(auth.RoleOwner, "self", nil))
	callers := map[string]context.Context{}
	for who, claims := range map[string]map[string]any{
		"a badge":   {"class": "badge", "role_ceiling": "owner"},
		"a program": {"class": "app_session"},
	} {
		claims["sub"], claims["role"] = discoverytest.Person, "owner"
		callers[who] = auth.ContextWithInternalOrigin(auth.ContextWithAccess(
			discoverytest.CallIn(auth.RoleOwner, "self", claims), auth.FallbackFromClaims(claims)))
	}
	for write, changes := range map[string]bool{
		`mutation updateStore(storeId="plain", storefrontTokenRef="SHOPIFY_PLAIN_STOREFRONT_TOKEN")`:                         true,
		`mutation updateStore(storeId="demo", storefrontTokenRef="")`:                                                        true,
		`mutation createStore(storeId="new", domain="new.myshopify.com", storefrontTokenRef="SHOPIFY_NEW_STOREFRONT_TOKEN")`: true,
		`insert("v1:deployables:store", id="demo", payload={"storefrontTokenRef": ""})`:                                      true,
		`mutation updateStore(storeId="demo", storefrontTokenRef="SHOPIFY_DEMO_STOREFRONT_TOKEN")`:                           false,
		`mutation updateStore(storeId="demo", apiVersion="2026-07")`:                                                         false,
		`mutation createStore(storeId="new", domain="new.myshopify.com")`:                                                    false,
	} {
		if _, err := e.Execute(own, write); err != nil {
			t.Errorf("%s by the person: %v", write, err)
		}
		for who, call := range callers {
			// Where places decide a badge has no more than its person's permissions leave it, and
			// may be refused the whole write.
			if _, err := e.Execute(call, write); auth.PlacesDecide() {
				if no := errors.Is(err, memql.ErrCapabilityNotHeld) || auth.IsPersonSessionRequired(err); changes && !no || err != nil && !no {
					t.Errorf("%s by %s: %v, want its refusal: %t", write, who, err, changes)
				}
			} else if changes && !auth.IsPersonSessionRequired(err) || !changes && err != nil {
				t.Errorf("%s by %s: %v, want its refusal: %t", write, who, err, changes)
			}
		}
	}
}
