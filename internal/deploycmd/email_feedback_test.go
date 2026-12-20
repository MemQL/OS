package deploycmd

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestEmailFeedbackSendsTheSecretOnlyToItsBuiltin: the receiver's secret goes
// to the instance in one call, as the secret of builtin
// emailSetFeedbackReceiver, and comes back in no result and no error. A
// receiver set prints the receiver and the secret's fingerprint; each refusal,
// and a reason it does not know, is a fixed error of its own.
func TestEmailFeedbackSendsTheSecretOnlyToItsBuiltin(t *testing.T) {
	const (
		account      = "self"
		subscription = "test-feedback-subscription"
		topic        = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/test/providers/Microsoft.Communication/CommunicationServices/test"
		secret       = "fixture-feedback-secret-from-environment"
		fingerprint  = "...ment"
	)
	answering := func(t *testing.T, reason string) (call Call, calls, carried *[]string) {
		calls, carried = new([]string), new([]string)
		return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*calls = append(*calls, op)
			sent, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(op+string(sent), secret) {
				*carried = append(*carried, op)
			}
			want := map[string]any{"accountId": account, "subscription": subscription, "topic": topic, "secret": secret}
			if op != "builtin emailSetFeedbackReceiver" || !maps.Equal(args, want) {
				t.Errorf("the command called %s with %d arguments, want builtin emailSetFeedbackReceiver with the receiver and its secret", op, len(args))
			}
			row := map[string]any{"reason": reason, "private": secret}
			if reason == "ok" {
				row["accountId"], row["subscription"], row["topic"], row["fingerprint"] = account, subscription, topic, fingerprint
			}
			return []map[string]any{row}, nil
		}, calls, carried
	}

	call, calls, carried := answering(t, "ok")
	result, err := EmailFeedback(t.Context(), call, account, subscription, topic, secret)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"accountId": account, "subscription": subscription, "topic": topic, "status": "set", "fingerprint": fingerprint}; !maps.Equal(result, want) {
		printed, _ := json.Marshal(result)
		if strings.Contains(string(printed), secret) {
			t.Fatal("the receiver's result holds the secret")
		}
		t.Errorf("the receiver returned %s, want %v", printed, want)
	}
	if want := []string{"builtin emailSetFeedbackReceiver"}; !slices.Equal(*calls, want) || !slices.Equal(*carried, want) {
		t.Errorf("the command made the calls %v, and the secret went in %v, want both %v", *calls, *carried, want)
	}

	refusals := map[string]string{}
	reasons := []string{"account_invalid", "secret_invalid", "subscription_invalid", "topic_invalid", "secret_name_ambiguous"}
	for _, reason := range append(slices.Clone(reasons), "a reason it does not know", secret) {
		call, _, carried := answering(t, reason)
		result, err := EmailFeedback(t.Context(), call, account, subscription, topic, secret)
		switch {
		case err == nil || result != nil:
			t.Errorf("the refusal %s answered %v (%v), want an error", reason, result, err)
		case strings.Contains(err.Error(), secret):
			t.Errorf("a refusal's error holds the secret")
		case len(*carried) != 1:
			t.Errorf("the secret went in %d calls, want 1", len(*carried))
		default:
			refusals[reason] = err.Error()
		}
	}
	unknown := refusals["a reason it does not know"]
	if refusals[secret] != unknown {
		t.Errorf("two reasons the command does not know were told apart")
	}
	told := map[string]bool{unknown: true}
	for _, reason := range reasons {
		if told[refusals[reason]] {
			t.Errorf("the refusal %s is not an error of its own: %q", reason, refusals[reason])
		}
		told[refusals[reason]] = true
	}
}

// TestEmailFeedbackClear: clearing calls builtin emailClearFeedbackReceiver
// with nothing, and prints whether a receiver was cleared; two rows of the
// receiver's name are a fixed error.
func TestEmailFeedbackClear(t *testing.T) {
	for _, c := range []struct {
		row    map[string]any
		status string
	}{
		{map[string]any{"reason": "ok", "cleared": true}, "cleared"},
		{map[string]any{"reason": "ok", "cleared": false}, "none"},
		{map[string]any{"reason": "secret_name_ambiguous"}, ""},
		{map[string]any{"reason": "a reason it does not know"}, ""},
	} {
		var calls []string
		call := func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
			calls = append(calls, op)
			if op != "builtin emailClearFeedbackReceiver" || len(args) != 0 {
				t.Errorf("clearing called %s with %v, want builtin emailClearFeedbackReceiver with nothing", op, args)
			}
			return []map[string]any{c.row}, nil
		}
		result, err := EmailFeedbackClear(t.Context(), call)
		switch {
		case c.status == "" && (err == nil || result != nil):
			t.Errorf("clearing answered by %v printed %v (%v), want an error", c.row, result, err)
		case c.status != "" && (err != nil || !maps.Equal(result, map[string]any{"status": c.status})):
			t.Errorf("clearing answered by %v printed %v (%v), want the status %s", c.row, result, err, c.status)
		}
		if len(calls) != 1 {
			t.Errorf("clearing made %d calls, want 1", len(calls))
		}
	}
}
