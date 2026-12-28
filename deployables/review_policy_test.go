package deployables

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The store's named approver turns the display on and may name another person.
// The organization's owner names the first one, or replaces one who is gone.
// A moderator who is neither is offered nothing, and an operator never is.
func TestReviewPolicyOffers(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	site := map[string]any{"id": "v1:deployables:site:web", "createdAt": "2026-12-20T09:00:00Z"}
	parts := func(held ...string) func(string) bool {
		return func(key string) bool {
			return strings.Contains(strings.Join(held, " "), strings.TrimPrefix(key, partPrefix))
		}
	}
	for name, tc := range map[string]struct {
		moderator, approver string
		owner, display      bool
		can                 func(string) bool
		want                string
	}{
		"the owner of a store with no policy":  {"head", "", true, false, parts("reviews", "publish"), "setApprover"},
		"the owner beside a named approver":    {"head", "lead", true, false, parts("reviews", "publish"), "setApprover"},
		"the named approver":                   {"lead", "lead", false, false, parts("reviews", "publish"), "showReviews setApprover"},
		"the named approver, reviews shown":    {"lead", "lead", false, true, parts("reviews", "publish"), "setApprover"},
		"a moderator":                          {"staff", "lead", false, false, parts("reviews", "publish"), ""},
		"a moderator of a store with none":     {"staff", "", false, false, parts("reviews", "publish"), ""},
		"the named approver, not to publish":   {"lead", "lead", false, false, parts("reviews"), ""},
		"the owner, who may not publish":       {"head", "", true, false, parts("reviews"), ""},
		"an operator who owns the instance":    {"", "", true, false, parts("reviews", "publish"), ""},
		"an operator beside a named approver ": {"", "lead", true, false, parts("reviews", "publish"), ""},
	} {
		r := inventoryReader{moderator: tc.moderator, owner: tc.owner, can: tc.can,
			recheckReview: func(context.Context, map[string]any, string, bool) error { return nil }}
		v := &operationPage{changes: map[string]operation{}}
		r.reviewPolicy(v, site, reviewFilter{}, tc.display, tc.approver, "")
		var got []string
		for _, row := range v.Records {
			got = append(got, row.ID)
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: offered %q, want %q", name, got, tc.want)
		}
		if (tc.want == "") != (v.moderate == nil) {
			t.Errorf("%s: a change can be made that is not offered", name)
		}
	}
}

// Naming an approver takes one person, judged by the organization's own rules
// before anything is written.
func TestReviewApproverIsJudged(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	site := map[string]any{"id": "v1:deployables:site:web", "createdAt": "2026-12-20T09:00:00Z"}
	refused := errors.New("not one of the organization's moderators")
	var judged []string
	page := func() *operationPage {
		r := inventoryReader{moderator: "head", owner: true, can: func(string) bool { return true },
			recheckReview:  func(context.Context, map[string]any, string, bool) error { return nil },
			judgesApprover: func(_ context.Context, person string) error { judged = append(judged, person); return refused }}
		v := &operationPage{Revision: "read", changes: map[string]operation{}}
		r.reviewPolicy(v, site, reviewFilter{}, false, "", "")
		return v
	}
	for _, entry := range []string{"", "a b", "v1:identity:user:lead"} {
		if _, err := page().apply(context.Background(), map[string]any{"operation": "setApprover", "revision": "read", "entry": entry}, nil); err == nil || len(judged) != 0 {
			t.Errorf("%q: err %v, judged %v", entry, err, judged)
		}
	}
	if _, err := page().apply(context.Background(), map[string]any{"operation": "setApprover", "revision": "read", "entry": "outsider"}, nil); !errors.Is(err, refused) || strings.Join(judged, " ") != "outsider" {
		t.Errorf("err %v, judged %v", err, judged)
	}
}
