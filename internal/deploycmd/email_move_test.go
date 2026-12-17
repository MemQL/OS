package deploycmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/OS/campaigns"
)

// The addresses the files of these tests hold, as their owners typed them,
// what one of them typed into a sign-up's sentence, and a refusal as os-deploy
// shows the instance's.
const (
	moverOne    = "Xq7-Ana@Example.test"
	moverTwo    = "zw4-ben@example.test"
	moverThree  = "kj9-cy@example.test"
	moveWords   = "lilac kites"
	moveRefusal = "the instance refused or could not complete the operation; reference ERR-0123456789abcdef0123456789abcdef"
)

// moveRecord is a line of an email-move file for address, as the export
// writes it: subscribed, with a sign-up, a grant, no opt-out, and a run of
// welcome still open.
func moveRecord(address string) map[string]any {
	return map[string]any{
		"email": address, "status": "subscribed", "joinedAt": "2026-11-02T10:00:00.123456Z", "confirmedAt": "2026-11-02T10:05:00.654321Z", "unsubscribedAt": "",
		"signup": map[string]any{"consentText": "Yes, email me news of " + moveWords + ".", "consentRevision": "2026-11-01T09:30:00.123456Z",
			"requestedAt": "2026-11-02T10:00:00.123456Z", "status": "none"},
		"consent":     []any{map[string]any{"kind": "grant", "occurredAt": "2026-11-02T10:05:00Z"}},
		"suppression": nil,
		"runs":        []any{moveRun("welcome")},
	}
}

// moveRun is a record's run of the automation named by the slug journey, open
// at its second step.
func moveRun(journey string) map[string]any {
	return map[string]any{"journey": journey, "stepId": "send-welcome", "stepIndex": 1, "status": "active", "nextAt": "2026-11-03T10:05:00.654321Z",
		"exitReason": "", "enrolledAt": "2026-11-02T10:05:00.654321Z", "triggeredAt": "2026-11-02T10:05:00.654321Z", "completedAt": "", "attempts": 0, "inDoubt": false}
}

// moveFile is an email-move file of lines: each a record, or a line as it is.
func moveFile(t *testing.T, lines ...any) []byte {
	t.Helper()
	var file strings.Builder
	for _, line := range lines {
		text, ok := line.(string)
		if !ok {
			data, err := json.Marshal(line)
			if err != nil {
				t.Fatal(err)
			}
			text = string(data)
		}
		file.WriteString(text + "\n")
	}
	return []byte(file.String())
}

// movingInstance is the instance answering each campaignMovePerson by the
// address the person it carries has as written: answers holds, for each, the
// builtin's answer or an error. calls are the arguments of every call it was
// sent, in order.
func movingInstance(t *testing.T, answers map[string]any) (Call, *[]map[string]any) {
	calls := new([]map[string]any)
	return func(_ context.Context, op string, args map[string]any) ([]map[string]any, error) {
		if op != "builtin campaignMovePerson" {
			t.Errorf("email-move called %s", op)
		}
		*calls = append(*calls, args)
		person, _ := args["person"].(map[string]any)
		switch answer := answers[fmt.Sprint(person["email"])].(type) {
		case error:
			return nil, answer
		case map[string]any:
			return []map[string]any{answer}, nil
		}
		return nil, errors.New("no answer for this person")
	}, calls
}

// moveAnswer is the builtin's answer: the outcome and its nine counts, in the
// order recipients, signups, consents, suppressions, runs, open, inDoubt,
// optOuts and differs, as numbers come back from the instance.
func moveAnswer(outcome string, counts ...float64) map[string]any {
	row := map[string]any{"outcome": outcome}
	for i, key := range []string{"recipients", "signups", "consents", "suppressions", "runs", "open", "inDoubt", "optOuts", "differs"} {
		row[key] = counts[i]
	}
	return row
}

// emailMoveRefusal is a file EmailMove refuses before it sends anything, and
// the refusal.
type emailMoveRefusal struct {
	name string
	file []byte
	says string
}

// emailMoveRefusals are the files EmailMove refuses, one for each refusal: a
// record it can move, then one it cannot, which carries the addresses and the
// sentence the refusal may not repeat.
func emailMoveRefusals(t *testing.T) []emailMoveRefusal {
	with := func(change func(record map[string]any)) map[string]any {
		record := moveRecord(moverTwo)
		change(record)
		return record
	}
	firstRun := func(record map[string]any) map[string]any { return record["runs"].([]any)[0].(map[string]any) }
	var refusals []emailMoveRefusal
	for _, c := range []struct {
		name   string
		second any
		says   string
	}{
		{"a line that does not parse", `{"email": "` + moverTwo + `" "status": "subscribed"}`, "record 2 does not read as a person"},
		{"a field it does not know, named by an address", with(func(r map[string]any) { r[moverThree] = true }), "record 2 does not read as a person"},
		{"a run's field it does not know", with(func(r map[string]any) { firstRun(r)["lastError"] = "bounced at " + moverTwo }), "record 2 does not read as a person"},
		{"a line that is not a record", `["` + moverTwo + `"]`, "record 2 does not read as a person"},
		{"a status that is not text", with(func(r map[string]any) { r["status"] = 1 }), "record 2: status does not read"},
		{"a sentence that is not text", with(func(r map[string]any) { r["signup"].(map[string]any)["consentText"] = 7 }), "record 2: signup.consentText does not read"},
		{"a step that is not a number", with(func(r map[string]any) { firstRun(r)["stepIndex"] = moverTwo }), "record 2: runs.0.stepIndex does not read"},
		{"a run with no inDoubt", with(func(r map[string]any) { delete(firstRun(r), "inDoubt") }), "record 2: runs[0].inDoubt does not read"},
		{"a run whose inDoubt is null", with(func(r map[string]any) { firstRun(r)["inDoubt"] = nil }), "record 2: runs[0].inDoubt does not read"},
		{"a blank address", with(func(r map[string]any) { r["email"] = "  " }), "record 2 has no address"},
		{"no address", with(func(r map[string]any) { delete(r, "email") }), "record 2 has no address"},
		{"the first record's mailbox", with(func(r map[string]any) { r["email"] = " " + strings.ToUpper(moverOne) + " " }), "records 1 and 2 are one mailbox"},
		{"an empty slug", with(func(r map[string]any) { firstRun(r)["journey"] = "" }), "record 2: runs[0].journey names no automation"},
		{"a slug outside the pattern", with(func(r map[string]any) { r["runs"] = append(r["runs"].([]any), moveRun("Welcome")) }), "record 2: runs[1].journey names no automation"},
		{"a slug of 65 characters", with(func(r map[string]any) { firstRun(r)["journey"] = strings.Repeat("a", 65) }), "record 2: runs[0].journey names no automation"},
	} {
		refusals = append(refusals, emailMoveRefusal{c.name, moveFile(t, moveRecord(moverOne), c.second), c.says})
	}
	return refusals
}

// TestEmailMoveCallsTheBuiltinOncePerPerson: each record is one call of
// campaignMovePerson, in the file's order. It carries the site bare, the dry
// run as asked, and the person as written: each run's slug replaced by the id
// email-apply gave that journey in the account, and a sign-up or an opt-out
// that is null or absent, or a list that is empty, left out, which the builtin
// reads as none alike. The answers' outcomes are counted, and their counts
// summed.
func TestEmailMoveCallsTheBuiltinOncePerPerson(t *testing.T) {
	first, second, third := moveRecord(moverOne), moveRecord(moverTwo), moveRecord(moverThree)
	second["signup"], second["consent"] = nil, []any{} // added by hand there
	delete(second, "suppression")
	third["status"], third["unsubscribedAt"] = "unsubscribed", "2026-11-20T08:00:00Z"
	third["suppression"] = map[string]any{"reason": "unsubscribed", "at": "2026-11-20T08:00:00Z"}
	third["runs"] = []any{moveRun("welcome"), moveRun("later")}
	welcome, later := stableID("self", "journey", "welcome"), stableID("self", "journey", "later")
	// asSent is record as the call carries it, its runs' automations the ids
	// given.
	asSent := func(record map[string]any, journeys ...string) map[string]any {
		person := map[string]any{}
		for key, value := range record {
			if list, isList := value.([]any); value != nil && (!isList || len(list) > 0) {
				person[key] = value
			}
		}
		var runs []any
		for i, run := range record["runs"].([]any) {
			sent := maps.Clone(run.(map[string]any))
			delete(sent, "journey")
			sent["journeyId"] = journeys[i]
			runs = append(runs, sent)
		}
		person["runs"] = runs
		return person
	}
	wantPeople := []map[string]any{asSent(first, welcome), asSent(second, welcome), asSent(third, welcome, later)}
	file := moveFile(t, first, second, third)

	for _, dryRun := range []bool{true, false} {
		call, calls := movingInstance(t, map[string]any{
			moverOne:   moveAnswer("moved", 1, 1, 1, 0, 1, 1, 0, 0, 0),
			moverTwo:   moveAnswer("present", 0, 0, 0, 0, 0, 0, 0, 0, 0),
			moverThree: moveAnswer("completed", 0, 0, 1, 1, 2, 0, 1, 1, 1),
		})
		got, err := EmailMove(t.Context(), call, "v1:accounts:account:self", "v1:deployables:site:shop", file, dryRun)
		want := map[string]any{"people": 3, "moved": 1, "completed": 1, "unchanged": 0, "present": 1, "optOuts": 1, "differs": 1,
			"rows": map[string]any{"recipients": 1, "signups": 1, "consents": 2, "suppressions": 1, "runs": 3}, "open": 1, "inDoubt": 1, "dryRun": dryRun}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("dry run %v: email-move answered %v (%v), want %v", dryRun, got, err, want)
		}
		if len(*calls) != len(wantPeople) {
			t.Fatalf("dry run %v: email-move made %d calls, want one for each of the %d records", dryRun, len(*calls), len(wantPeople))
		}
		for i, args := range *calls {
			sent, _ := json.Marshal(args["person"])
			written, _ := json.Marshal(wantPeople[i])
			if len(args) != 3 || args["siteId"] != "shop" || args["dryRun"] != dryRun || string(sent) != string(written) {
				t.Errorf("dry run %v: call %d carried the site %v, the dry run %v and the person %s (%d arguments); want shop, %v and %s",
					dryRun, i+1, args["siteId"], args["dryRun"], sent, len(args), dryRun, written)
			}
		}
	}
}

// TestEmailMoveReadsTheWholeFileBeforeAnyCall: a file is read whole before
// anything is sent. A record it cannot move is refused by its number and by
// the name of a field, never a value or the decoder's own words, and no call
// is made, not even for the records before it.
func TestEmailMoveReadsTheWholeFileBeforeAnyCall(t *testing.T) {
	for _, c := range emailMoveRefusals(t) {
		call, calls := movingInstance(t, nil)
		got, err := EmailMove(t.Context(), call, "self", "shop", c.file, false)
		if err == nil || err.Error() != c.says || got != nil || len(*calls) != 0 {
			t.Errorf("%s: email-move answered %v (%v) after %d calls, want %q and no call", c.name, got, err, len(*calls), c.says)
		}
	}
	call, calls := movingInstance(t, nil)
	for account, site := range map[string]string{"": "shop", "x:y": "shop", "self": "", "self ": "a/b"} {
		if _, err := EmailMove(t.Context(), call, account, site, moveFile(t, moveRecord(moverOne)), false); err == nil || len(*calls) != 0 {
			t.Errorf("the account %q and the site %q: %v after %d calls, want a refusal and no call", account, site, err, len(*calls))
		}
	}
}

// TestEmailMoveStopsAtTheFirstRefusal: a refusal of the instance stops the
// run at its record, numbered, and no record after it is sent. An answer that
// names no outcome, or misses a count, stops it alike.
func TestEmailMoveStopsAtTheFirstRefusal(t *testing.T) {
	file := moveFile(t, moveRecord(moverOne), moveRecord(moverTwo), moveRecord(moverThree))
	for _, c := range []struct {
		name   string
		second any
		says   string
	}{
		{"a refusal", errors.New(moveRefusal), "record 2: " + moveRefusal},
		{"an answer with no outcome", map[string]any{"recipients": 1.0}, "record 2: the instance answered no outcome"},
		{"an answer with no count", map[string]any{"outcome": "moved"}, "record 2: the instance answered no recipients"},
	} {
		call, calls := movingInstance(t, map[string]any{
			moverOne: moveAnswer("moved", 1, 1, 1, 0, 1, 1, 0, 0, 0), moverTwo: c.second, moverThree: moveAnswer("moved", 1, 0, 0, 0, 0, 0, 0, 0, 0),
		})
		got, err := EmailMove(t.Context(), call, "self", "shop", file, false)
		if err == nil || err.Error() != c.says || got != nil || len(*calls) != 2 {
			t.Errorf("%s: email-move answered %v (%v) after %d calls, want %q after the second", c.name, got, err, len(*calls), c.says)
		}
	}
}

// TestEmailMovePrintsOnlyCounts: nothing EmailMove answers or refuses holds an
// address of the file, as written or normalized, its local part, its digest,
// or a word typed into a sign-up's sentence: not a refusal of the file, not a
// stop, not a run that moves everyone.
func TestEmailMovePrintsOnlyCounts(t *testing.T) {
	type secret struct{ what, value string }
	secrets := []secret{{"a word of a sign-up's sentence", moveWords}}
	for _, address := range []string{moverOne, moverTwo, moverThree} {
		local, _, _ := strings.Cut(address, "@")
		secrets = append(secrets, secret{"an address", address}, secret{"an address", strings.ToLower(address)},
			secret{"a local part", local}, secret{"a local part", strings.ToLower(local)}, secret{"a digest", campaigns.EmailDigest(address)})
	}
	shows := func(name string, got map[string]any, err error) {
		t.Helper()
		printed, _ := json.Marshal(got)
		text := string(printed)
		if err != nil {
			text += "\n" + err.Error()
		}
		for _, s := range secrets {
			if strings.Contains(text, s.value) {
				t.Errorf("%s: what email-move answered holds %s", name, s.what)
			}
		}
	}
	for _, c := range emailMoveRefusals(t) {
		call, _ := movingInstance(t, nil)
		got, err := EmailMove(t.Context(), call, "self", "shop", c.file, false)
		shows(c.name, got, err)
	}
	file := moveFile(t, moveRecord(moverOne), moveRecord(moverTwo), moveRecord(moverThree))
	call, _ := movingInstance(t, map[string]any{moverOne: moveAnswer("moved", 1, 1, 1, 0, 1, 1, 0, 0, 0), moverTwo: errors.New(moveRefusal)})
	got, err := EmailMove(t.Context(), call, "self", "shop", file, false)
	if err == nil {
		t.Fatal("the refusal of the second record stopped nothing")
	}
	shows("a stop", got, err)
	everyone := moveAnswer("moved", 1, 1, 1, 0, 1, 1, 0, 0, 0)
	call, _ = movingInstance(t, map[string]any{moverOne: everyone, moverTwo: everyone, moverThree: everyone})
	got, err = EmailMove(t.Context(), call, "self", "shop", file, false)
	if err != nil || got["moved"] != 3 {
		t.Fatalf("moving everyone answered %v (%v)", got, err)
	}
	shows("a run that moves everyone", got, err)
}
