package deploycmd

import (
	"context"
	"reflect"
	"testing"
)

// The command sets the store up through the builtin, then reads the store's
// settings row back and reports it as the instance holds it.
func TestWholesaleSettingsCallsTheBuiltinAndReadsTheRowBack(t *testing.T) {
	for _, tc := range []struct {
		store string
		open  bool
	}{{"store-live", true}, {"v1:deployables:store:store-live", false}} {
		var seen []recorded
		call := fakeCall(map[string][]map[string]any{
			"builtin wholesaleSetSettings": {{"settingsId": "store-live", "storeId": "store-live", "siteId": "s1", "accountId": "self", "applicationsOpen": tc.open}},
			"query wholesaleSettingsById": {{"id": "store-live", "ownerUserId": "owner-1", "storeId": "store-live", "siteId": "s1",
				"accountId": "self", "applicationsOpen": tc.open, "createdAt": "2026-12-15T09:30:00Z"}},
		}, &seen)
		out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: tc.store, Open: tc.open})
		if err != nil {
			t.Fatal(err)
		}
		want := []recorded{
			{"builtin wholesaleSetSettings", map[string]any{"siteId": "v1:deployables:site:s1", "storeId": "store-live", "applicationsOpen": tc.open}},
			{"query wholesaleSettingsById", map[string]any{"settingsId": "store-live"}},
		}
		if !reflect.DeepEqual(seen, want) {
			t.Fatalf("%s: called %v, want %v", tc.store, seen, want)
		}
		if answer := map[string]any{"settingsId": "store-live", "storeId": "store-live", "siteId": "s1", "accountId": "self", "applicationsOpen": tc.open}; !reflect.DeepEqual(out, answer) {
			t.Fatalf("%s: answered %v, want %v", tc.store, out, answer)
		}
	}
}

func TestWholesaleSettingsRefusesABadSiteOrStore(t *testing.T) {
	for _, tc := range [][2]string{
		{"", "store-live"}, {"a/b", "store-live"}, {"v1:deployables:site:", "store-live"},
		{"s1", ""}, {"s1", "a/b"}, {"s1", "v1:deployables:store:"}, {"s1", " store-live"},
	} {
		var seen []recorded
		if _, err := WholesaleSettings(context.Background(), fakeCall(nil, &seen), WholesaleSettingsInput{SiteID: tc[0], StoreID: tc[1], Open: true}); err == nil || len(seen) != 0 {
			t.Errorf("site %q, store %q: err %v, calls %v", tc[0], tc[1], err, seen)
		}
	}
}

// A read-back that is not the store's settings row is refused, not reported.
func TestWholesaleSettingsRefusesAnotherRowReadBack(t *testing.T) {
	var seen []recorded
	call := fakeCall(map[string][]map[string]any{
		"builtin wholesaleSetSettings": {{"settingsId": "store-live"}},
		"query wholesaleSettingsById":  {{"id": "store-other", "storeId": "store-other", "applicationsOpen": true}},
	}, &seen)
	if out, err := WholesaleSettings(context.Background(), call, WholesaleSettingsInput{SiteID: "s1", StoreID: "store-live", Open: true}); err == nil {
		t.Fatalf("reported %v", out)
	}
}
