//go:build live

package live

// campaigns_people_live_test.go -- on an instance where places decide, somebody who may see,
// write, send and set up newsletters and not see who gets them is told numbers alone. They are
// asked for all that the app answers, for the records themselves, for a live feed of them and
// through the door for agent providers, and no answer holds a word of a person on a list. The
// same with that permission holds them.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/campaigns"
)

// ofPeople are the kinds of record that are about the people of a list.
var ofPeople = []string{"v1:campaigns:recipient", "v1:campaigns:consentEvent", "v1:campaigns:delivery", "v1:campaigns:newsletterSignup",
	"v1:campaigns:journeyEnrollment", "v1:campaigns:suppression", receiptKind}

const receiptKind = "v1:campaigns:singleSendReceipt"

func TestWhoGetsThemLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	most := []string{"campaigns/write", "campaigns/send", "campaigns/set-up"}
	without, with := w.withTicks(t, most...), w.withTicks(t, append(slices.Clone(most), "campaigns/people")...)
	w.furnishesTicks(t, []*livePerson{w.owner, without, with}, 3)

	// Each record has a word of its own, which stands in its id and in every text of it.
	words := map[string]string{}
	for _, kind := range ofPeople {
		for whose, one := range w.records[kind] {
			words[one.word] = kind + " of " + whose
			words[campaigns.EmailDigest(one.word+"@example.test")] = "the digest of " + kind + " of " + whose
		}
	}
	if len(words) < 2*len(ofPeople) {
		t.Fatalf("the instance has only %v", words)
	}
	first := func(kind string) *held { return w.records[kind][inOrder(w.records[kind])[0]] }
	// Somebody is on a list as the app adds them: their id is made of their address. A receipt
	// that is on the record of the one without the permission names them by it, and another is
	// of the run that failed, whose sending nobody knows the end of.
	run := w.filled(w.records["v1:campaigns:journeyEnrollment"][aDevelopers])
	added := w.does(t, w.owner, "builtin campaignAddPerson", fm{"audienceId": w.fills("{v1:campaigns:audience}", run), "email": w.newWord() + "@example.test"})[0]
	hashed := fmt.Sprint(added["recipientId"])
	if len(hashed) != 64 {
		t.Fatalf("adding somebody answers %v", added)
	}
	words[hashed] = "the id of somebody on a list"
	own, ofTheRun := w.records[receiptKind][aMembers], w.records[receiptKind][aDevelopers]
	if own == nil || ofTheRun == nil {
		t.Fatalf("the receipts are %v", w.records[receiptKind])
	}
	result, _ := json.Marshal(fm{"result": fm{"sent": true, "recipientId": hashed}, "ownerUserId": userKind + ":" + without.id})
	w.runs(t, `UPDATE "`+theRecords+`" SET payload = payload || $1::jsonb, "createdBy" = $2 WHERE id = $3`,
		string(result), userKind+":"+without.id, receiptKind+":"+own.id)
	own.fields = nil
	owner := memql.BareShortId(fmt.Sprint(run.fields["ownerUserId"]))
	receiptID := digestOf("campaign-single-send\x00" + owner + "\x00journey-" + run.id + "-" + fmt.Sprint(run.fields["stepId"]))
	words[receiptID] = "the receipt of a run"
	attempt, _ := json.Marshal(fm{"status": "attempting", "result": fm{}, "ownerUserId": userKind + ":" + owner})
	w.runs(t, `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance)
		SELECT $1, "createdAt", $2, concept, type, schema, payload || $3::jsonb, provenance FROM "`+theRecords+`" WHERE id = $4`,
		receiptKind+":"+receiptID, userKind+":"+owner, string(attempt), receiptKind+":"+ofTheRun.id)

	names := func(body string) (out []string) {
		for word, what := range words {
			if strings.Contains(body, word) {
				out = append(out, what)
			}
		}
		slices.Sort(out)
		return out
	}
	// says asks one of them and puts back what that changed.
	says := func(p *livePerson, ask func() answered) answered {
		t.Helper()
		at := w.marks(t)
		got := ask()
		w.putBack(t, at, w.written(t, at))
		return got
	}
	saysNobody := func(what string, got answered) {
		t.Helper()
		if found := names(got.body + got.refused); len(found) > 0 {
			t.Errorf("%s names %v: %s", what, found, got.body)
		}
	}

	// Every call of the app, whichever permission it takes.
	for _, name := range inOrder(enough) {
		if !strings.HasPrefix(name, "campaigns/") {
			continue
		}
		told := 0
		for _, one := range enough[name] {
			w.people[theirs] = without
			saysNobody(one.text, says(without, func() answered { return w.answers(t, without, one) }))
			w.people[theirs] = with
			told += len(names(says(with, func() answered { return w.answers(t, with, one) }).body))
		}
		if name == "campaigns/people" && told == 0 {
			t.Error("with the permission nobody is named either")
		}
	}

	// The records themselves: whole, by an address, in the order of one, and counted.
	for _, kind := range ofPeople {
		one := w.filled(first(kind))
		if kind == receiptKind {
			one = w.filled(own)
		}
		field, value := "emailDigest", fmt.Sprint(one.fields["emailDigest"])
		if one.fields["emailDigest"] == nil {
			field, value = "email", fmt.Sprint(one.fields["email"])
		}
		if kind == receiptKind {
			field, value = "fingerprint", fmt.Sprint(one.fields["fingerprint"])
		}
		of := "concept==" + parser.QuoteString(kind)
		for _, asks := range []string{of, of + " && " + field + "==" + parser.QuoteString(value), fmt.Sprintf(`sort(paginate(%s, 500), %q, "asc")`, of, field),
			of + " && row.id==" + parser.QuoteString(kind+":"+one.id), fmt.Sprintf("count(%s && %s==%s)", of, field, parser.QuoteString(value))} {
			got, sees := w.asks(without, "read", asks), w.asks(with, "read", asks)
			saysNobody(asks, got)
			if strings.HasPrefix(asks, "count(") {
				if sees.refused != "" || sees.body == "" || tookMs.ReplaceAllString(got.body, "") == tookMs.ReplaceAllString(sees.body, "") {
					t.Errorf("%s, with the permission: %s %s, and without: %s %s", asks, sees.refused, sees.body, got.refused, got.body)
				}
			} else if len(names(sees.body)) == 0 {
				t.Errorf("%s, with the permission: %s %s", asks, sees.refused, sees.body)
			}
		}
	}

	// The app reads the receipts itself, whoever asks: a run whose email may have gone is not
	// started again by somebody who is shown none of them.
	again := says(without, func() answered {
		return w.asks(without, "campaignRetryEnrollments", call(t, "builtin campaignRetryEnrollments", fm{"journeyId": memql.BareShortId(fmt.Sprint(run.fields["journeyId"]))}))
	})
	if !strings.Contains(again.body, `"retried":0`) || !strings.Contains(again.body, `"unconfirmed":1`) {
		t.Errorf("a run whose email may have gone, started again: %s %s", again.refused, again.body)
	}

	// Why a series failed was kept with an address in it. A pass of the schedule takes it out.
	series, reason := first("v1:campaigns:journey"), func(address string) string {
		return "campaigns.sendToRecipient: email: permanent failure (status 400): no mailbox <" + address + ">"
	}
	kept, _ := json.Marshal(fm{"lastError": reason("somebody@example.test")})
	w.runs(t, `UPDATE "`+theRecords+`" SET payload = payload || $1::jsonb WHERE id = $2`, string(kept), "v1:campaigns:journey:"+series.id)
	schedule, err := memql.ContextAsInstance(ctx, "system:people-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.nodes[0].Engine().Execute(auth.ContextWithInternalOrigin(schedule), "builtin campaignJourneySweep()"); err != nil {
		t.Fatal(err)
	}
	if got := w.asks(without, "journeyById", call(t, "query journeyById", fm{"journeyId": series.id})); !strings.Contains(got.body, "no mailbox") ||
		!strings.Contains(got.body, "[address]") || strings.Contains(got.body, "somebody@") {
		t.Errorf("a series goes on saying whom it could not reach: %s %s", got.refused, got.body)
	}

	// What is done with an address says the same whoever it is of.
	someone, blocked := w.records["v1:campaigns:recipient"][aDevelopers], first("v1:campaigns:suppression")
	audience, template, sender := w.fills("{v1:campaigns:audience}", someone), w.fills("{v1:campaigns:template}", someone), w.fills("{v1:campaigns:senderIdentity}", someone)
	site := w.fills("{v1:deployables:site}", someone)
	for what, asks := range map[string]func(address string) string{
		"campaignAddPerson": func(address string) string {
			return call(t, "builtin campaignAddPerson", fm{"audienceId": audience, "email": address})
		},
		"campaignTestEmail": func(address string) string {
			return call(t, "builtin campaignTestEmail", fm{"templateId": template, "senderIdentityId": sender, "to": address})
		},
		"campaignMovePerson": func(address string) string {
			return call(t, "builtin campaignMovePerson", fm{"siteId": site, "person": fm{"email": address, "status": "subscribed", "joinedAt": earlier}, "dryRun": true})
		},
	} {
		answers := map[string]string{}
		for _, word := range []string{w.newWord(), someone.word, blocked.word} {
			got := says(without, func() answered { return w.asks(without, what, asks(word+"@example.test")) })
			saysNobody(what, got)
			if !strings.Contains(got.body, `"reason":"ok"`) && !strings.Contains(got.body, `"outcome":"taken"`) {
				t.Errorf("%s: %s %s", what, got.refused, got.body)
			}
			answers[payloadsOf(t, got)] = word
		}
		if len(answers) != 1 {
			t.Errorf("%s answers by whom it is about: %v", what, answers)
		}
	}

	// A live feed: with the permission they hear of somebody new, and without it of nobody.
	listens := func(p *livePerson, kind string) <-chan client.Event {
		t.Helper()
		manager := client.NewSubscriptionManager(p.conn.Dispatcher())
		id, events, err := manager.SubscribeGraph(ctx, client.GraphSubscribeOptions{Concept: kind})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { manager.Unsubscribe(id) })
		return events
	}
	hears := func(events <-chan client.Event, word string, wait time.Duration) bool {
		until := time.After(wait)
		for {
			select {
			case event, more := <-events:
				if !more {
					return false
				}
				if text, _ := json.Marshal(event.Payload); strings.Contains(string(text), word) {
					return true
				}
			case <-until:
				return false
			}
		}
	}
	sees, seesOne, seesAny := listens(with, ofPeople[0]), listens(without, ofPeople[0]), listens(without, "")
	time.Sleep(time.Second) // a feed is open a moment after it is asked for
	word := w.newWord()
	w.does(t, w.owner, "builtin campaignAddPerson", fm{"audienceId": audience, "email": word + "@example.test"})
	if !hears(sees, word, 20*time.Second) {
		t.Error("with the permission nobody is heard of")
	}
	if hears(seesOne, word, time.Second) || hears(seesAny, word, time.Second) {
		t.Error("without the permission somebody new is heard of")
	}

	// The app offers them the numbers. The reads of the people behind these are the app's own. Its door for agent
	// providers opens no task of the app at all.
	without.passkey = newPasskey(t, w.owner.passkey.origin)
	if status, _ := without.register(t, w.signIn, "Bearer "+without.token); status != http.StatusOK {
		t.Fatalf("adding a passkey is answered %d", status)
	}
	door := openDoor(t, ctx, w.hasAnAssistant(t, without).token)
	for record, tasks := range map[string][2]string{"audience": {"campaignCount.people", "audienceRosterSize"}, "journey": {"campaignCount.runs", "journeyEnrollmentCounts"}} {
		id := w.fills("{v1:campaigns:"+record+"}", someone)
		asks := call(t, "builtin appForMe", fm{"app": "campaigns", "recordType": record, "recordId": id})
		got, sees := w.asks(without, "appForMe", asks), w.asks(with, "appForMe", asks)
		saysNobody("what the app offers", got)
		if !strings.Contains(got.body, tasks[0]) || strings.Contains(got.body, tasks[1]) || !strings.Contains(sees.body, tasks[0]) || strings.Contains(sees.body, tasks[1]) {
			t.Errorf("of one %s they are offered %s %s", record, got.refused, got.body)
		}
		var app toldApp
		door.tell(t, ctx, "describe_app", fm{"app": "campaigns", "recordType": record, "record": id}, &app)
		if len(app.Reads)+len(app.Actions) > 0 {
			t.Errorf("their agent provider is offered %v and %v of one %s", app.Reads, app.Actions, record)
		}
		for _, task := range tasks {
			if code := door.ask(t, ctx, "read_data", fm{"app": "campaigns", "recordType": record, "record": id, "task": task}, nil); code != "not_offered" {
				t.Errorf("their agent provider asks for %s: %q", task, code)
			}
		}
	}
}

// tookMs is how long an answer says it took.
var tookMs = regexp.MustCompile(`"tookMs":"\d+"`)

// payloadsOf is what an answer says, without when it was.
func payloadsOf(t *testing.T, got answered) string {
	t.Helper()
	if got.body == "" {
		return got.refused
	}
	var is struct {
		Data []map[string]struct{ Payload any }
	}
	mustJSON(t, []byte(got.body), &is)
	var out []any
	for _, one := range is.Data {
		for _, node := range one {
			out = append(out, node.Payload)
		}
	}
	text, _ := json.Marshal(out)
	return string(text)
}
