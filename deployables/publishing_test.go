package deployables

import (
	"testing"
)

func TestAStalePromotionAndAnotherSitesBundleAreRefused(t *testing.T) {
	const site = "sample"
	const a = "blob://sites/sample/a/"
	const b = "blob://sites/sample/b/"
	prior := map[string]any{"kind": "shopify_storefront", "bundleRef": a, "candidateRef": b}
	for _, tc := range []struct {
		name, mutation, serving, candidate string
		valid                              bool
	}{
		{"stage separate storefront candidate", "setSiteCandidate", a, b, true},
		{"keep serving bundle as candidate", "setSiteCandidate", a, a, true},
		{"promote named candidate", "promoteSiteCandidate", b, "", true},
		{"stale promotion", "promoteSiteCandidate", a, "", false},
		{"other site bundle", "updateSiteBundle", "blob://sites/other/b/", b, false},
		{"other site candidate", "setSiteCandidate", a, "blob://sites/other/b/", false},
		{"direct promotion must match", "", a, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := map[string]any{"kind": "shopify_storefront", "bundleRef": tc.serving, "candidateRef": tc.candidate}
			fields := map[string]any{"candidateRef": tc.candidate, "bundleRef": tc.serving}
			err := validateSiteVersions(site, tc.mutation, prior, fields, row)
			if (err == nil) != tc.valid {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestGeneratedSiteHostname(t *testing.T) {
	for _, tc := range []struct {
		host  string
		valid bool
	}{
		{"sample.example.test", true}, {"test--sample.example.test", false}, {"api.example.test", false},
		{"grpc.example.test", false}, {"grpc-client.example.test", true},
		{"deep.sample.example.test", false}, {"example.test", false}, {"sample.other.test", false},
	} {
		if err := validateGeneratedHost(tc.host, "example.test"); (err == nil) != tc.valid {
			t.Errorf("hostname %q: %v", tc.host, err)
		}
	}
}
