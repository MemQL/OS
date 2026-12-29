package deployables

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// The store's named approver turns the display on and may name another person.
// The organization's owner names the first one, or replaces one who is gone.
// A moderator who is neither is offered nothing, and an operator never is.
func TestReviewPolicyOffers(t *testing.T) {
	discoverytest.RolesDecide(t)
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

// Where places decide, whoever decides on reviews takes one down and hides them all. That
// doesn't make them the approver: they neither name one, themselves among them, nor show the
// reviews. The Owner and a Manager name one, and are asked again whether they still are that.
func TestDecidingOnReviewsNamesNoApprover(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	site := map[string]any{"id": "v1:deployables:site:web", "createdAt": "2026-12-20T09:00:00Z"}
	fine := func(context.Context, map[string]any, string, bool) error { return nil }
	reader := func(who string, leads bool) inventoryReader {
		return inventoryReader{moderator: who, leads: leads, recheckReview: fine, stillLeads: func(context.Context) error { return inventoryDenied },
			judgesApprover: func(context.Context, string) error { return nil },
			can:            func(key string) bool { return key == partPrefix+"reviews" }}
	}
	offers := func(r inventoryReader, approver string) (*operationPage, string) {
		v := &operationPage{Revision: "read", changes: map[string]operation{}}
		r.reviewPolicy(v, site, reviewFilter{}, false, approver, "")
		var got []string
		for _, row := range v.Records {
			got = append(got, row.ID)
		}
		return v, strings.Join(got, " ")
	}
	owner, client := reader("head", true), reader("staff", false)
	owner.ownsInstance, client.owner = true, true
	for name, c := range map[string]struct {
		r              inventoryReader
		approver, want string
	}{
		"whoever decides on reviews":                  {reader("staff", false), "lead", ""},
		"whoever decides, of a store with none":       {reader("staff", false), "", ""},
		"whoever decides, with the title of an owner": {client, "lead", ""},
		"the named approver":                          {reader("lead", false), "lead", "showReviews setApprover"},
		"a Manager":                                   {reader("runs", true), "lead", "setApprover"},
		"the Owner":                                   {owner, "lead", "setApprover"},
	} {
		if !c.r.canHideReviews(c.approver, true) {
			t.Errorf("%s does not take reviews down", name)
		}
		if _, got := offers(c.r, c.approver); got != c.want {
			t.Errorf("%s: offered %q, want %q", name, got, c.want)
		}
	}
	// A Manager who no longer is one when the change is made is refused it.
	page, _ := offers(reader("runs", true), "lead")
	if _, err := page.apply(context.Background(), map[string]any{"operation": "setApprover", "revision": "read", "entry": "runs"}, nil); !errors.Is(err, inventoryDenied) {
		t.Errorf("somebody who was a Manager names an approver: %v", err)
	}
}

// Naming an approver takes one person, judged by the organization's own rules
// before anything is written.
func TestReviewApproverIsJudged(t *testing.T) { discoverytest.BothWays(t, testReviewApproverIsJudged) }

func testReviewApproverIsJudged(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	site := map[string]any{"id": "v1:deployables:site:web", "createdAt": "2026-12-20T09:00:00Z"}
	refused := errors.New("not one of the organization's moderators")
	var judged []string
	page := func() *operationPage {
		r := inventoryReader{moderator: "head", owner: true, leads: true, can: func(string) bool { return true },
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
