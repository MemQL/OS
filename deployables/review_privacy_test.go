package deployables

import (
	"context"
	"testing"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestReviewPrivacyPolicy(t *testing.T) {
	discoverytest.BothWays(t, testReviewPrivacyPolicy)
}

func testReviewPrivacyPolicy(t *testing.T) {
	r := inventoryReader{moderator: "named", can: func(string) bool { return true }, recheckReview: func(context.Context, map[string]any, string, bool) error { return nil }}
	r.leads = !discovery.NeedsDataRight() // the Owner and a Manager do, where places decide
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
		// Where places decide it takes nobody named by a store.
		if anybody := !discovery.NeedsDataRight(); !r.privacyAllowed("named", op) || r.privacyAllowed("", op) != anybody || r.privacyAllowed("other", op) != anybody || r.privacyAllowed("named", "unexpected") {
			t.Fatal("scope")
		}
		member := r
		if member.leads = false; member.privacyAllowed("named", op) != discovery.NeedsDataRight() {
			t.Fatal("a member with reviews ticked")
		}
		owner := r
		owner.moderator, owner.ownsInstance = "owner", true
		if !owner.privacyAllowed("named", op) || !owner.privacyAllowed("", op) {
			t.Fatal("whoever owns the instance")
		}
		grants := []string{"publish", "reviews"}
		if !discovery.NeedsDataRight() {
			grants = grants[1:]
		}
		for _, grant := range grants {
			denied := r
			denied.can = func(s string) bool { return s != partPrefix+grant }
			if denied.privacyAllowed("named", op) {
				t.Fatal("missing grant", grant)
			}
		}
	}
}
