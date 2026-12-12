package deployables

import (
	"errors"
	"testing"

	"github.com/MemQL/Engine/component/memql"
)

func TestSiteAccountChangeRechecksEachStoreBinding(t *testing.T) {
	for _, key := range []string{"binding", "previewBinding"} {
		t.Run(key, func(t *testing.T) {
			binding := map[string]any{"storeId": "demo"}
			old := map[string]any{"accountId": "v1:accounts:account:one", key: binding}
			next := map[string]any{"accountId": "v1:accounts:account:two", key: binding}
			err := checkBindingFields(old, next, func(id string) (bool, error) {
				if id != "demo" {
					t.Fatalf("wrong store read %q", id)
				}
				return false, nil
			})
			if !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Fatalf("site kept another account's store on move: %v", err)
			}
		})
	}
}

func TestOnlyReadableStoresMayBecomeSiteBindings(t *testing.T) {
	for _, f := range []string{"binding", "previewBinding"} {
		t.Run(f, func(t *testing.T) {
			prior := map[string]any{f: map[string]any{"storeId": "first"}}
			for _, tc := range []struct {
				value                 any
				readable, check, pass bool
			}{
				{map[string]any{"storeId": "first"}, false, false, true},
				{map[string]any{"storeId": "v1:deployables:store:first"}, false, false, true},
				{map[string]any{"storeId": ""}, false, false, true},
				{map[string]any{"storeId": "next"}, true, true, true},
				{map[string]any{"storeId": "next"}, false, true, false},
				{map[string]any{"storefrontTokenRef": "anything"}, true, false, false},
				{map[string]any{"storeId": 123}, true, false, false},
				{"next", true, false, false},
			} {
				called := false
				err := checkBindingFields(prior, map[string]any{f: tc.value}, func(id string) (bool, error) {
					called = true
					if id != "next" {
						t.Fatalf("unexpected lookup %q", id)
					}
					return tc.readable, nil
				})
				if !tc.pass && !tc.check && !errors.Is(err, memql.ErrInvalidArgument) {
					t.Errorf("malformed binding: %v", err)
				}
				if !tc.pass && tc.check && !errors.Is(err, memql.ErrCapabilityNotHeld) {
					t.Errorf("unreadable binding: %v", err)
				}
				if (err == nil) != tc.pass || called != tc.check {
					t.Errorf("value=%v err=%v lookup=%v", tc.value, err, called)
				}
			}
			failure := errors.New("store read unavailable")
			err := checkBindingFields(nil, map[string]any{f: map[string]any{"storeId": "next"}}, func(string) (bool, error) { return false, failure })
			if !errors.Is(err, failure) {
				t.Fatalf("swallowed store read error: %v", err)
			}
		})
	}
}

func TestFirstBindingRejectsAnOccupiedSiteAtTheWrite(t *testing.T) {
	for _, tc := range []struct{ mutation, key string }{
		{"bindSiteStoreIfUnbound", "binding"},
		{"bindSitePreviewStoreIfUnbound", "previewBinding"},
	} {
		t.Run(tc.mutation, func(t *testing.T) {
			row := func(id string) map[string]any {
				return map[string]any{"kind": "shopify_storefront", tc.key: map[string]any{"storeId": id}}
			}
			check := func(before, after string) error {
				return checkFirstStoreBinding(tc.mutation, row(before), row(after))
			}
			if err := check("v1:deployables:store:changed", "demo"); !errors.Is(err, memql.ErrInvalidArgument) {
				t.Fatal("setup overwrote an existing site binding")
			}
			if err := check("v1:deployables:store:demo", "demo"); err != nil {
				t.Fatal(err)
			}
			if err := check("", "demo"); err != nil {
				t.Fatal(err)
			}
			if err := check("demo", ""); err == nil {
				t.Fatal("setup detached an existing binding")
			}
		})
	}
}
