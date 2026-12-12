package packages

import (
	"fmt"
	"testing"
)

func TestAssetLimitsFillOnlyMissingBounds(t *testing.T) {
	limits := Limits{MaxSourceBytes: 80, MaxFileCount: -1}.normalized()
	if limits.MaxSourceBytes != 80 || limits.MaxFileBytes != 25<<20 || limits.MaxFileCount != 20000 {
		t.Fatalf("normalized limits = %+v", limits)
	}
	if got := (Limits{}).normalized().MaxSourceBytes; got != 500<<20 {
		t.Fatalf("default total bytes = %d", got)
	}
}

func TestRefusalCarriesItsCodeScopeAndDetail(t *testing.T) {
	for _, tc := range []struct {
		refusal *Refusal
		want    string
	}{
		{refuse(CodeManifestInvalid, "invalid field %q", "foo"), "package_manifest_invalid: invalid field \"foo\""},
		{refuseScoped(CodeSourceTooLarge, "sample", "limit %d", 10), "source_too_large (sample): limit 10"},
	} {
		if got := tc.refusal.Error(); got != tc.want {
			t.Errorf("refusal = %q, want %q", got, tc.want)
		}
		if got := RefusalCode(tc.refusal); got != tc.refusal.Code {
			t.Errorf("code = %q, want %q", got, tc.refusal.Code)
		}
	}
	if got := RefusalCode(fmt.Errorf("read failed")); got != "" {
		t.Fatalf("unexpected refusal code %q", got)
	}
}
