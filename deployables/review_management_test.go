package deployables

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

func TestReviewManagementSections(t *testing.T) {
	s := map[string]any{"id": "v1:deployables:site:web", "accountId": "v1:accounts:account:self", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}
	r := inventoryReader{reviews: new(sql.DB), can: func(key string) bool { return key == partPrefix+"reviews" }, read: func(_ context.Context, query string, _ map[string]any) ([]map[string]any, error) {
		if query == "siteById" {
			return []map[string]any{s}, nil
		}
		if query != "customDomainsForSite" {
			t.Fatal("unexpected lookup")
		}
		return nil, nil
	}}
	check := func(want bool) {
		t.Helper()
		v, err := r.one(context.Background(), "v1:accounts:account:self", "web", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, section := range []string{"reviewSettings", "reviewFollowup", "declinedReviews", "removedReviews"} {
			if strings.Contains(fmt.Sprint(v["sections"]), section) != want {
				t.Fatal("wrong section visibility", section)
			}
			_, err := reviewSearch(section, "", "term")
			if (err == nil) != (section != "reviewSettings") {
				t.Fatal("wrong search capability", section)
			}
		}
	}
	check(true)
	work := func(want bool) {
		page, err := r.one(context.Background(), "v1:accounts:account:self", "web", "")
		if err != nil || strings.Contains(fmt.Sprint(page["sections"]), "reviewWork") != want {
			t.Fatal("moderator scope", err)
		}
	}
	work(false)
	r.moderator = "merchant"
	r.recheckReview = func(context.Context, map[string]any, string, bool) error { return nil }
	work(true)
	if search, err := reviewSearch("reviewWork", "", " Item "); err != nil || search != "Item" {
		t.Fatal("work search")
	}
	s["status"] = "archived"
	work(false)
	check(false)
	s["status"] = "live"
	r.reviews = nil
	check(false)
}

func TestReviewReasonParity(t *testing.T) {
	reasons := "spam_or_advertising,profanity,harassing_or_obscene,discriminatory,personal_information,defamatory,false_or_dangerous,believed_fake,unrelated,confidential,undisclosed_connection"
	for _, tc := range []struct {
		state, act, want string
		approver         bool
	}{
		{"waiting", "declineReview", reasons, false}, {"waiting", "askToFix", reasons, false},
		{"published", "removeReview", reasons + ",reviewer_request", true}, {"published", "removeReview", "", false},
	} {
		var got []string
		for _, option := range reviewChoices(tc.state, tc.approver) {
			if option.action == tc.act {
				got = append(got, option.reason)
			}
		}
		if strings.Join(got, ",") != tc.want {
			t.Fatal("wrong review reasons", tc.act)
		}
	}
	if len(reviewReason) != 12 {
		t.Fatal("unexpected withholding rationale")
	}
}

func TestReviewPolicyAuthority(t *testing.T) {
	discoverytest.RolesDecide(t)
	r := inventoryReader{moderator: "merchant", can: func(key string) bool { return key == partPrefix+"publish" || key == partPrefix+"reviews" }}
	if !r.canHideReviews("merchant", true) {
		t.Fatal("authorized approver missing")
	}
	if r.canHideReviews("merchant", false) || r.canHideReviews("other", true) || r.canHideReviews("", true) {
		t.Fatal("wrong policy or actor")
	}
	// Whoever owns the instance needs nobody to name them.
	r.ownsInstance = true
	if !r.canHideReviews("other", true) || !r.canHideReviews("", true) || r.canHideReviews("other", false) {
		t.Fatal("wrong authority of whoever owns the instance")
	}
	r.can = func(key string) bool { return key == partPrefix+"reviews" }
	if r.canHideReviews("merchant", true) {
		t.Fatal("missing publish authority")
	}
	r.moderator = ""
	if r.canHideReviews("", true) {
		t.Fatal("reader allowed to change display")
	}
}

func TestFollowupResolutionIsSeparateFromVisibility(t *testing.T) {
	for _, state := range []string{"waiting", "published", "removed", "declined"} {
		for _, open := range []bool{true, false} {
			got := 0
			for _, c := range reviewManagementChoices(state, false, open) {
				if c.action == "resolveFollowup" {
					got++
					if c.next != state || c.reason != "" {
						t.Fatal("follow-up changed review state")
					}
				}
			}
			if got != 0 && !open || got != 1 && open {
				t.Fatal("wrong follow-up choices", state, open)
			}
		}
	}
}

// Without the app nobody is told that they lack a right to its reviews.
func TestAChangeToReviewsSaysThatTheAppIsNotThere(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	licensetest.Names(t)
	check := inventoryReader{}.reviewWriteCheck(discoverytest.Instance(t, auth.RoleDeveloper, false, ""), "self", discoverytest.Person)
	if err := check(discoverytest.CallIn(auth.RoleDeveloper, "self", nil), map[string]any{"id": "shop"}, "store", true); !errors.Is(err, memql.ErrNotLicensed) {
		t.Error(err)
	}
}
