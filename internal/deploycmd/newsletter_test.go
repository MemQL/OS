package deploycmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// aPerson is one person of a list as campaignPeople answers them, with a field
// no command prints.
func aPerson(id, stands string) map[string]any {
	return map[string]any{"recipientId": id, "email": id + "@example.test", "displayName": "=1+1 <b>", "stands": stands, "why": "",
		"source": "signup", "joinedAt": "2026-12-01T09:00:00Z", "confirmedAt": "", "unsubscribedAt": "", "ownerUserId": "owner-1"}
}

func TestEmailPeopleReadsAPageCountsAndExports(t *testing.T) {
	const op = "builtin campaignPeople"
	instance := &answering{t: t}
	instance.answers = map[string]func(map[string]any) []map[string]any{op: func(args map[string]any) []map[string]any {
		row := map[string]any{"reason": "ok", "audienceId": "a1", "name": "Letters", "people": []any{aPerson("r1", "confirmed"), aPerson("r2", "pending")}, "next": "two"}
		switch {
		case args["countOnly"] == true:
			row = map[string]any{"reason": "ok", "audienceId": "a1", "name": "Letters", "total": 3, "counts": map[string]any{"confirmed": 3}}
		case args["after"] == "two":
			row["people"], row["next"] = []any{aPerson("r3", "confirmed")}, ""
		}
		return []map[string]any{row}
	}}
	page, err := EmailPeople(t.Context(), instance.call, "v1:campaigns:audience:a1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	people := page["people"].([]map[string]any)
	if len(people) != 2 || page["next"] != "two" || people[0]["email"] != "r1@example.test" || people[0]["ownerUserId"] != nil {
		t.Errorf("printed %v", page)
	}
	counted, err := EmailPeopleCount(t.Context(), instance.call, "a1")
	if err != nil || strings.Contains(fmt.Sprint(counted), "@") || fmt.Sprint(counted["total"]) != "3" {
		t.Errorf("counted %v, %v", counted, err)
	}

	instance.calls = nil
	var file bytes.Buffer
	wrote, err := EmailPeopleExport(t.Context(), instance.call, "a1", "confirmed", &file)
	if err != nil || wrote["written"] != 3 || strings.Contains(fmt.Sprint(wrote), "@") {
		t.Errorf("exported %v, %v", wrote, err)
	}
	lines := strings.Split(strings.TrimSpace(file.String()), "\n")
	var last map[string]any
	if len(lines) != 3 || json.Unmarshal([]byte(lines[2]), &last) != nil || last["email"] != "r3@example.test" || last["displayName"] != "=1+1 <b>" {
		t.Errorf("the file holds %q", file.String())
	}
	if want := []recorded{{op, map[string]any{"audienceId": "a1", "stands": "confirmed"}}, {op, map[string]any{"audienceId": "a1", "stands": "confirmed", "after": "two"}}}; !reflect.DeepEqual(instance.calls, want) {
		t.Errorf("asked %v, want %v", instance.calls, want)
	}

	instance.answers[op] = always(map[string]any{"reason": "ok", "audienceId": "a1", "people": []any{}, "next": "two"})
	if _, err := EmailPeopleExport(t.Context(), instance.call, "a1", "", &file); err == nil {
		t.Error("a list that never ends was taken for one that did")
	}
}
