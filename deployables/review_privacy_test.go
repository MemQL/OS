package deployables

import (
	"context"
	"testing"
)

func TestReviewPrivacyPolicy(t *testing.T) {
	r := inventoryReader{moderator: "named", can: func(string) bool { return true }, recheckReview: func(context.Context, map[string]any, string, bool) error { return nil }}
	t.Setenv("MEMQL_REVIEW_EXPORT", "")
	t.Setenv("MEMQL_REVIEW_ERASE", "")
	if r.privacyAllowed("named", "exportReviews") || r.privacyAllowed("named", "eraseReviewer") {
		t.Fatal("default")
	}
	t.Setenv("MEMQL_REVIEW_EXPORT", "on")
	if !r.privacyAllowed("named", "exportReviews") || r.privacyAllowed("named", "eraseReviewer") {
		t.Fatal("independent switches")
	}
	t.Setenv("MEMQL_REVIEW_ERASE", "on")
	for _, op := range []string{"eraseReviewer", "exportReviews"} {
		if !r.privacyAllowed("named", op) || r.privacyAllowed("", op) || r.privacyAllowed("other", op) || r.privacyAllowed("named", "unexpected") {
			t.Fatal("scope")
		}
		for _, grant := range []string{"publish", "reviews"} {
			denied := r
			denied.can = func(s string) bool { return s != partPrefix+grant }
			if denied.privacyAllowed("named", op) {
				t.Fatal("missing grant", grant)
			}
		}
	}
}
