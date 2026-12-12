package deployables

import (
	"errors"
	"github.com/MemQL/Engine/component/memql"
	"testing"
)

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
	row := func(id string) map[string]any {
		return map[string]any{"kind": "shopify_storefront", "binding": map[string]any{"storeId": id}}
	}
	if err := checkFirstStoreBinding(row("v1:deployables:store:changed"), row("demo")); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatal("setup overwrote an existing site binding")
	}
	if err := checkFirstStoreBinding(row("v1:deployables:store:demo"), row("demo")); err != nil {
		t.Fatal(err)
	}
	if err := checkFirstStoreBinding(row(""), row("demo")); err != nil {
		t.Fatal(err)
	}
	if err := checkFirstStoreBinding(row("demo"), row("")); err == nil {
		t.Fatal("setup detached an existing binding")
	}
}
