package deploycmd

import (
	"context"
	"maps"
	"reflect"
	"strings"
	"testing"
)

// newsletter_test.go -- the commands of an organization's newsletters.

// answering is an instance that answers each operation as told and keeps what
// it was asked; an operation it was not told of fails the test.
type answering struct {
	t       *testing.T
	answers map[string]func(args map[string]any) []map[string]any
	calls   []recorded
}

func (a *answering) call(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
	a.t.Helper()
	a.calls = append(a.calls, recorded{op, maps.Clone(args)})
	answer, ok := a.answers[op]
	if !ok {
		a.t.Errorf("the instance was asked %s", op)
		return nil, emailRefused
	}
	var rows []map[string]any
	for _, row := range answer(args) {
		rows = append(rows, emailJSON(row).(map[string]any))
	}
	return rows, nil
}

// always answers one row whatever it is asked with.
func always(row map[string]any) func(map[string]any) []map[string]any {
	return func(map[string]any) []map[string]any { return []map[string]any{row} }
}

func TestEmailTestSendsToTheAddressNamed(t *testing.T) {
	const op = "builtin campaignTestEmail"
	instance := &answering{t: t, answers: map[string]func(map[string]any) []map[string]any{op: always(map[string]any{
		"reason": "ok", "templateId": "t1", "revision": "2026-12-15T09:00:00Z", "templateStatus": "draft", "subject": "[Test] News",
		"sender": "news@shop.example.test", "unfilled": []string{"{{fields.city}}"}, "to": "me@example.test",
	})}}
	got, err := EmailTest(t.Context(), instance.call, "v1:campaigns:template:t1", "snd1", "me@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if want := (map[string]any{"status": "sent", "templateId": "t1", "revision": "2026-12-15T09:00:00Z", "templateStatus": "draft",
		"subject": "[Test] News", "sender": "news@shop.example.test", "unfilled": []any{"{{fields.city}}"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("printed %v, want %v", got, want)
	}
	if want := []recorded{{op, map[string]any{"templateId": "t1", "senderIdentityId": "snd1", "to": "me@example.test"}}}; !reflect.DeepEqual(instance.calls, want) {
		t.Errorf("asked %v, want %v", instance.calls, want)
	}

	instance.answers[op] = always(map[string]any{"reason": "refused", "message": "The sender is turned off."})
	if _, err := EmailTest(t.Context(), instance.call, "t1", "snd1", "me@example.test"); err == nil || err.Error() != "The sender is turned off." {
		t.Errorf("a refusal printed %v", err)
	}
	if _, err := EmailTest(t.Context(), instance.call, "v1:campaigns:audience:t1", "snd1", "me@example.test"); err == nil || !strings.Contains(err.Error(), "template ID") {
		t.Errorf("another concept's id: %v", err)
	}
}
