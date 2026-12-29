package deploycmd

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Somebody who may not see who gets the emails is told how many there are, and nothing of
// one person.
func TestSomebodyWhoSeesNoPeopleIsToldNumbers(t *testing.T) {
	instance := &answering{t: t, answers: map[string]func(map[string]any) []map[string]any{
		"builtin campaignCount": func(args map[string]any) []map[string]any {
			if args["of"] == "subscribers" {
				return always(map[string]any{"reason": "ok", "count": 2, "atLeast": true})(args)
			}
			return always(map[string]any{"reason": "ok", "count": 3, "atLeast": false})(args)
		},
	}}
	call := WithCounts(instance.call)
	args := map[string]any{"audienceId": "a1"}
	if n, past, err := counted(t.Context(), call, "query audienceRosterSize", args); n != 3 || past || err != nil {
		t.Errorf("people: %d, %v, %v", n, past, err)
	}
	if n, past, err := counted(t.Context(), call, "query audienceSubscriberCount", args); n != 2 || !past || err != nil {
		t.Errorf("subscribers: %d, %v, %v", n, past, err)
	}
	opened := map[string]any{"journeyId": "n1", "kind": "opened"}
	if n, _, err := counted(t.Context(), call, "query newsletterEngagementCounts", opened); n != 3 || err != nil {
		t.Errorf("opened: %d, %v", n, err)
	}
	if want := []recorded{{"builtin campaignCount", map[string]any{"audienceId": "a1", "of": "people"}},
		{"builtin campaignCount", map[string]any{"audienceId": "a1", "of": "subscribers"}},
		{"builtin campaignCount", map[string]any{"journeyId": "n1", "kind": "opened", "of": "engagement"}}}; !reflect.DeepEqual(instance.calls, want) {
		t.Errorf("asked %v, want %v", instance.calls, want)
	}
	instance.answers["builtin campaignCount"] = always(map[string]any{"reason": "refused", "message": "Not this one."})
	if _, _, err := counted(t.Context(), call, "query audienceRosterSize", args); err == nil || err.Error() != "Not this one." {
		t.Errorf("a refusal printed %v", err)
	}

	instance.answers["builtin campaignAddPerson"] = always(map[string]any{"reason": "ok", "audienceId": "a1", "message": "They are asked to confirm."})
	if got, err := EmailAdd(t.Context(), instance.call, "a1", "ada@example.test", ""); err != nil || !reflect.DeepEqual(got, map[string]any{"audienceId": "a1", "message": "They are asked to confirm."}) {
		t.Errorf("adding printed %v, %v", got, err)
	}
	instance.answers["builtin campaignTestEmail"] = always(map[string]any{"reason": "ok", "templateId": "t1", "note": "It may get nothing."})
	if got, err := EmailTest(t.Context(), instance.call, "t1", "snd1", "me@example.test"); err != nil || got["note"] != "It may get nothing." {
		t.Errorf("a test printed %v, %v", got, err)
	}
	if got, _ := EmailTest(t.Context(), instance.call, "t1", "snd1", "me@example.test"); got["status"] != "handed over" {
		t.Errorf("a test printed %v", got)
	}

	// An instance that does not know the call is older, and is not told to have nobody.
	delete(instance.answers, "builtin campaignCount")
	older := WithCounts(func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		if op == "builtin campaignCount" {
			return nil, emailRefused
		}
		return instance.call(ctx, op, args)
	})
	if _, _, err := counted(t.Context(), older, "query audienceRosterSize", args); !errors.Is(err, emailRefused) || !strings.Contains(err.Error(), "older than this os-deploy") {
		t.Errorf("an older instance: %v", err)
	}

	// Why emails failed is told of the runs, which they are not shown.
	hidden := countingInstance(t, "active", map[string]int{"n1 failed": 2})
	hidden.answers["query journeyEnrollmentsByStatus"] = func(map[string]any) []map[string]any { return nil }
	if got, err := NewsletterStatus(t.Context(), hidden.call, "n1"); err != nil || !reflect.DeepEqual(got["failures"], []string{failuresNeed}) {
		t.Errorf("newsletter-status printed %v, %v", got["failures"], err)
	}

	n := map[string]int{}
	if err := countMove(n, map[string]any{"outcome": "taken"}); err != nil || n["taken"] != 1 {
		t.Errorf("moving counted %v, %v", n, err)
	}
}
