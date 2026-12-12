package storefront

import "testing"

func TestStoreWriteKeepsReferenceBoundToItsOwnID(t *testing.T) {
	for _, tc := range []struct {
		id, old, next string
		exists, want  bool
	}{
		{"demo", "", "SHOPIFY_DEMO_STOREFRONT_TOKEN", false, true},
		{"v1:deployables:store:demo", "", "SHOPIFY_DEMO_STOREFRONT_TOKEN", false, true},
		{"Demo", "", "", false, false},
		{"demo", "", "OTHER", false, false},
		{"demo", "", "SHOPIFY_OTHER_STOREFRONT_TOKEN", true, false},
		{"demo", "OTHER", "", true, true},
		{"demo", "OTHER", "OTHER", true, true},
	} {
		if got := validateStoreWrite(tc.id, tc.exists, tc.old, tc.next) == nil; got != tc.want {
			t.Errorf("id=%s existing=%v old=%s next=%s got %t", tc.id, tc.exists, tc.old, tc.next, got)
		}
	}
}
