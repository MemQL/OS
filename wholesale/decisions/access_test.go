package decisions

import (
	"slices"
	"testing"
)

func TestAccessTransitions(t *testing.T) {
	for _, tc := range []struct {
		events          []string
		decision, queue string
		actions         []string
	}{
		{nil, "Submitted", "", []string{"approve", "reject"}},
		{[]string{"reject"}, "Rejected", "", nil},
		{[]string{"approve"}, "Approved", "accessPending", []string{"revoke", "grantVerified", "grantFailed"}},
		{[]string{"approve", "grantFailed"}, "Approved", "accessFailed", []string{"revoke", "grantVerified", "grantRetry"}},
		{[]string{"approve", "grantFailed", "grantRetry"}, "Approved", "accessPending", []string{"revoke", "grantVerified", "grantFailed"}},
		{[]string{"approve", "grantVerified"}, "Approved", "", []string{"revoke"}},
		{[]string{"approve", "revoke"}, "Revoked", "accessPending", []string{"removalVerified", "removalFailed"}},
		{[]string{"approve", "grantFailed", "revoke", "removalFailed"}, "Revoked", "accessFailed", []string{"removalVerified", "removalRetry"}},
		{[]string{"approve", "grantVerified", "revoke", "removalFailed", "removalRetry", "removalFailed", "removalVerified"}, "Revoked", "", nil},
	} {
		got := Assess(tc.events)
		if got.Decision != tc.decision || got.Queue != tc.queue || !slices.Equal(got.Actions, tc.actions) {
			t.Errorf("%v: %#v", tc.events, got)
		}
	}
	for _, events := range [][]string{{"grantVerified"}, {"reject", "grantVerified"}, {"approve", "grantRetry"}, {"approve", "revoke", "grantVerified"}, {"approve", "grantFailed", "grantFailed"}, {"approve", "grantVerified", "grantVerified"}, {"approve", "removalFailed"}, {"approve", "revoke", "removalVerified", "removalRetry"}} {
		if Assess(events).Decision != "" {
			t.Errorf("invalid history allowed %v", events)
		}
	}
}

func TestPositionCheckedBeforeAppending(t *testing.T) {
	if !Allows("lead", nil, "approve", "") || !Allows("lead", []string{"approve"}, "revoke", "") {
		t.Fatal("legacy decisions")
	}
	for _, events := range [][]string{{"approve"}, {"approve", "grantFailed", "grantRetry"}} {
		key := Key("lead", len(events))
		if !Allows("lead", events, "grantFailed", key) || Allows("lead", events, "grantFailed", "") || Allows("lead", events, "grantFailed", "other-2") || Allows("lead", events, "grantFailed", "lead-3") {
			t.Fatal("position", key)
		}
	}
	if Allows("lead", []string{"approve", "grantFailed", "grantRetry"}, "grantFailed", "lead-2") {
		t.Fatal("stale failure replay")
	}
}

func TestPageRequiresExactScopedPositions(t *testing.T) {
	rows := []map[string]any{{"id": Concept + ":one-1", "applicationId": "one", "transition": "approve", "accountId": "self", "storeId": "shop", "siteId": "web", "decidedAt": "2026-10-01T00:00:00Z"}}
	check := func(want []string, results []map[string]any) error {
		_, err := Page(want, "web", "shop", "self", func(keys []string) ([]map[string]any, error) { return results, nil })
		return err
	}
	if check([]string{"one", "one"}, nil) == nil || check([]string{"other"}, rows) == nil || check([]string{"one"}, append(rows, rows[0])) == nil || check([]string{"one"}, rows) == nil {
		t.Fatal("duplicate, unrequested or stale position accepted")
	}
	n := 0
	states, err := Page([]string{"one", "two"}, "web", "shop", "self", func(keys []string) ([]map[string]any, error) {
		n++
		if n == 1 && slices.Equal(keys, []string{Concept + ":one-1", Concept + ":two-1"}) {
			return rows, nil
		}
		if n == 2 && slices.Equal(keys, []string{Concept + ":one-2"}) {
			return nil, nil
		}
		t.Fatal("wrong batch", keys)
		return nil, nil
	})
	if err != nil || n != 2 || states["one"].Queue != "accessPending" || states["two"].Decision != "Submitted" {
		t.Fatal("page disagrees with individual histories", states, err)
	}
}
