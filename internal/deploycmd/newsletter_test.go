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

func TestEmailAddPrintsHowThePersonStands(t *testing.T) {
	const op = "builtin campaignAddPerson"
	instance := &answering{t: t, answers: map[string]func(map[string]any) []map[string]any{op: always(map[string]any{
		"reason": "ok", "audienceId": "a1", "recipientId": "r1", "added": true, "stands": "pending", "email": "ada@example.test",
	})}}
	got, err := EmailAdd(t.Context(), instance.call, "v1:campaigns:audience:a1", "ada@example.test", "")
	if want := (map[string]any{"audienceId": "a1", "recipientId": "r1", "added": true, "stands": "pending"}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("printed %v, %v, want %v", got, err, want)
	}
	if want := []recorded{{op, map[string]any{"audienceId": "a1", "email": "ada@example.test"}}}; !reflect.DeepEqual(instance.calls, want) {
		t.Errorf("asked %v, want %v", instance.calls, want)
	}
	instance.answers[op] = always(map[string]any{"reason": "refused", "message": "This list is full."})
	if _, err := EmailAdd(t.Context(), instance.call, "a1", "ada@example.test", "Ada"); err == nil || err.Error() != "This list is full." {
		t.Errorf("a refusal printed %v", err)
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

func TestNewsletterSendShowsThenStarts(t *testing.T) {
	const op = "builtin campaignSendNewsletter"
	shown := map[string]any{"reason": "ok", "journeyId": "n1", "status": "not started", "people": 2, "leftOut": map[string]any{"pending": 1},
		"audienceId": "a1", "audience": "Letters", "templateId": "t1", "revision": "2026-12-15T09:00:00Z", "name": "News", "subject": "News",
		"sender": "Shop <news@shop.example.test>", "tracked": false, "perHour": 60, "hours": 1, "confirm": "0123456789abcdef"}
	enrolled := 0
	instance := &answering{t: t}
	instance.answers = map[string]func(map[string]any) []map[string]any{op: func(args map[string]any) []map[string]any {
		if args["confirm"] == nil {
			return []map[string]any{shown}
		}
		enrolled++
		status := "preparing"
		if enrolled == 2 {
			status = "active"
		}
		return []map[string]any{{"reason": "ok", "journeyId": "n1", "status": status, "people": 2, "enrolled": enrolled, "started": "2026-12-15T10:00:00Z"}}
	}}
	got, err := NewsletterSend(t.Context(), instance.call, "v1:campaigns:template:t1", "a1", "snd1", "", false)
	if err != nil {
		t.Fatal(err)
	}
	want := emailJSON(shown).(map[string]any)
	delete(want, "reason")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("printed %v, want %v", got, want)
	}
	got, err = NewsletterSend(t.Context(), instance.call, "t1", "a1", "snd1", "0123456789abcdef", false)
	if err != nil || got["status"] != "sending" || got["journeyId"] != "n1" || len(instance.calls) != 3 {
		t.Errorf("started, it printed %v, %v after %d calls", got, err, len(instance.calls))
	}
	// An instance that enrolls nobody more does not keep the command forever.
	instance.answers[op] = always(map[string]any{"reason": "ok", "journeyId": "n1", "status": "preparing", "people": 2, "enrolled": 1})
	if _, err := NewsletterSend(t.Context(), instance.call, "t1", "a1", "snd1", "0123456789abcdef", false); err == nil {
		t.Error("a start that stands still was not told")
	}
	instance.answers[op] = always(map[string]any{"reason": "ok", "journeyId": "n1", "status": "archived", "started": "2026-12-15T10:00:00Z", "again": true})
	if got, err := NewsletterSend(t.Context(), instance.call, "t1", "a1", "snd1", "", false); err != nil || got["again"] != true || got["status"] != "ended" {
		t.Errorf("run again, it printed %v, %v", got, err)
	}
	if _, err := NewsletterSend(t.Context(), instance.call, "t1", "v1:campaigns:template:a1", "snd1", "", false); err == nil {
		t.Error("another concept's id was taken")
	}
}

// countingInstance answers journeyEnrollmentCounts and deliveryCounts from the
// counts given, by their arguments.
func countingInstance(t *testing.T, status string, counts map[string]int) *answering {
	count := func(keys ...string) func(map[string]any) []map[string]any {
		return func(args map[string]any) []map[string]any {
			parts := []string{}
			for _, key := range keys {
				if v, ok := args[key].(string); ok {
					parts = append(parts, v)
				}
			}
			// An engine counts no further than its window.
			n := counts[strings.Join(parts, " ")]
			return []map[string]any{{"count": n, "atLeast": n >= 5000}}
		}
	}
	return &answering{t: t, answers: map[string]func(map[string]any) []map[string]any{
		"query journeyById": always(map[string]any{"id": "v1:campaigns:journey:n1", "name": "News", "status": status, "activatedAt": "2026-12-15T10:00:00Z", "lastError": "",
			"trigger": map[string]any{"kind": "newsletter", "audienceId": "a1"},
			"steps":   []any{map[string]any{"id": "newsletter", "kind": "send", "templateId": "t1", "senderIdentityId": "snd1", "templateRevision": "2026-12-15T09:00:00Z", "sentAs": "Shop <news@shop.example.test>"}}}),
		"query journeyEnrollmentCounts": count("journeyId", "status", "exitReason"),
		"query journeyEnrollmentsByStatus": func(map[string]any) []map[string]any {
			return []map[string]any{{"lastError": "550 <ada@example.test> unknown"}, {"lastError": "550 <ivy@example.test> unknown"}}
		},
		"query deliveryCounts":             count("journeyId", "templateId", "status", "providerStatus"),
		"query newsletterEngagementCounts": count("journeyId", "kind"),
		"query templates": func(map[string]any) []map[string]any {
			return []map[string]any{
				{"id": "v1:campaigns:template:t1", "accountId": "v1:accounts:account:self", "name": "News", "subject": "News"},
				{"id": "v1:campaigns:template:t2", "accountId": "v1:accounts:account:self", "name": "Never sent", "subject": "Never sent"},
				{"id": "v1:campaigns:template:t3", "accountId": "v1:accounts:account:client-b", "name": "Theirs", "subject": "Theirs"},
			}
		},
		"query templateById": always(map[string]any{"id": "v1:campaigns:template:t2", "accountId": "v1:accounts:account:self", "name": "Never sent", "subject": "Never sent"}),
	}}
}

func TestNewsletterStatusSaysWhatBecameOfEverybody(t *testing.T) {
	instance := countingInstance(t, "active", map[string]int{
		"n1 active": 3, "n1 completed": 5, "n1 failed": 2, "n1 exited": 4, "n1 exited unsubscribed": 3,
		"n1 sent delivered": 3, "n1 sent bounced": 1,
	})
	got, err := NewsletterStatus(t.Context(), instance.call, "v1:campaigns:journey:n1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"journeyId": "n1", "name": "News", "status": "sending", "started": "2026-12-15T10:00:00Z", "lastError": "",
		"audienceId": "a1", "templateId": "t1", "revision": "2026-12-15T09:00:00Z", "sender": "Shop <news@shop.example.test>",
		"people": 14, "waiting": 3, "sent": 5, "failed": 2, "failures": []string{"550 <[address]> unknown"},
		"skipped": map[string]any{"unsubscribed": 3, "other": 1}, "reports": map[string]any{"delivered": 3, "bounced": 1, "noReport": 1}, "tracked": false}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("printed %v\nwant    %v", got, want)
	}

	// Tracked, it also counts what was opened and followed.
	tracked := countingInstance(t, "active", map[string]int{"n1 completed": 5, "n1 opened": 4, "n1 clicked": 2})
	row := tracked.answers["query journeyById"](nil)[0]
	row["steps"].([]any)[0].(map[string]any)["tracked"] = true
	tracked.answers["query journeyById"] = always(row)
	if got, err := NewsletterStatus(t.Context(), tracked.call, "n1"); err != nil || got["tracked"] != true || got["opened"] != 4 || got["clicked"] != 2 {
		t.Errorf("tracked, it printed %v, %v", got, err)
	}
	for _, tc := range []struct {
		stored string
		counts map[string]int
		want   string
	}{
		{"draft", map[string]int{"n1 active": 2}, "preparing"}, {"paused", map[string]int{"n1 active": 2}, "stopped"},
		{"active", map[string]int{"n1 completed": 1, "n1 failed": 1}, "finished"}, {"archived", map[string]int{"n1 completed": 2}, "finished"},
		{"archived", map[string]int{"n1 completed": 1, "n1 exited": 1, "n1 exited automation retired": 1}, "cancelled"},
		{"archived", map[string]int{"n1 completed": 1, "n1 active": 1}, "cancelled"},
	} {
		if got, err := NewsletterStatus(t.Context(), countingInstance(t, tc.stored, tc.counts).call, "n1"); err != nil || got["status"] != tc.want {
			t.Errorf("%s with %v prints %v, %v, want %s", tc.stored, tc.counts, got["status"], err, tc.want)
		}
	}
	instance.answers["query journeyById"] = always(map[string]any{"id": "v1:campaigns:journey:n1", "trigger": map[string]any{"kind": "joined", "audienceId": "a1"}, "steps": []any{}})
	if _, err := NewsletterStatus(t.Context(), instance.call, "n1"); err == nil {
		t.Error("an automation was read as a newsletter")
	}
}

func TestEmailReportCountsByTemplate(t *testing.T) {
	counts := map[string]int{"t1 sent": 9, "t1 failed": 1, "t1 skipped": 2, "t1 sent delivered": 8}
	got, err := EmailReport(t.Context(), countingInstance(t, "active", counts).call, "self", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"accountId": "self", "more": false, "emails": []map[string]any{{"templateId": "t1", "name": "News", "subject": "News",
		"sent": 9, "failed": 1, "skipped": 2, "reports": map[string]any{"delivered": 8, "noReport": 1}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("printed %v\nwant    %v", got, want)
	}
	if got, err := EmailReport(t.Context(), countingInstance(t, "active", counts).call, "self", "t2"); err != nil || len(got["emails"].([]map[string]any)) != 1 {
		t.Errorf("the one named, never sent: %v, %v", got, err)
	}
	if _, err := EmailReport(t.Context(), countingInstance(t, "active", counts).call, "client-b", "t2"); err == nil {
		t.Error("another organization's template was reported")
	}
}

// TestAReportInventsNothingFromACountThatStopped: past the engine's window a
// count is a floor, and what is left of one floor after another is no number.
func TestAReportInventsNothingFromACountThatStopped(t *testing.T) {
	for name, delivered := range map[string]int{"as many delivered as are counted": 5000, "fewer delivered": 4000} {
		want := map[string]any{"delivered": delivered, "bounced": 7}
		counts := map[string]int{"t1 sent": 5000, "t1 sent delivered": delivered, "t1 sent bounced": 7}
		got, err := EmailReport(t.Context(), countingInstance(t, "active", counts).call, "self", "")
		if err != nil {
			t.Fatal(err)
		}
		if email := got["emails"].([]map[string]any)[0]; email["atLeast"] != true || !reflect.DeepEqual(email["reports"], want) {
			t.Errorf("%s: email-report printed %v, want at least %v", name, email, want)
		}
		counts = map[string]int{"n1 completed": 5000, "n1 sent delivered": delivered, "n1 sent bounced": 7, "n1 exited": 2, "n1 exited unsubscribed": 2}
		got, err = NewsletterStatus(t.Context(), countingInstance(t, "active", counts).call, "n1")
		if err != nil || got["atLeast"] != true || !reflect.DeepEqual(got["reports"], want) || !reflect.DeepEqual(got["skipped"], map[string]any{"unsubscribed": 2}) {
			t.Errorf("%s: newsletter-status printed %v, %v, want at least %v", name, got, err, want)
		}
	}
}
