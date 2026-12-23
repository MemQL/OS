package campaigns

// move_test.go -- campaignMovePerson (move.go): one person of another
// instance's newsletter moved into a site's newsletter as that instance held
// them, on C4's send world (send_fakes_test.go) with a clock the test moves.
//
// The site s1 of self, owned by owner-1, is bound to the audience a1, which
// asks people to confirm. The binding names its owner owner-1 bare and the
// automations name theirs v1:identity:user:owner-1, so each write shows whose
// it was. The automations, both on since moveActivated, are welcome (when
// somebody joins a1: confirm, then hello) and later (when somebody confirms:
// rest-1, later-1, rest-2, later-2, each rest a day). The clock starts at
// signupNow. The caller is owner-1 as a signed-in instance owner (ownerCall).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// moveActivated is when the move world's automations were turned on, an hour
// before its clock starts; moveLongAgo is when people long on the other
// instance joined it.
var (
	moveActivated = signupNow.Add(-time.Hour)
	moveLongAgo   = signupNow.Add(-40 * 24 * time.Hour)
)

// The sentence and revision a moved sign-up agreed to there: not the binding's
// here, so a test tells the two apart.
const (
	movedSentence = "Yes, email me news."
	movedRevision = "2026-11-01T09:30:00.123456Z"
)

// moveWorld is a send's world with the newsletter of s1, its two automations
// and a clock, whose worker logs JSON into logs.
type moveWorld struct {
	*sendWorld
	clock *stepClock
	logs  *bytes.Buffer
}

func newMoveWorld(t *testing.T) *moveWorld {
	t.Helper()
	mw := &moveWorld{sendWorld: newSendWorld(t), clock: &stepClock{now: signupNow}, logs: &bytes.Buffer{}}
	mw.w.now, mw.w.limiter, mw.m.now = mw.clock.read, newRateLimiter(30, mw.clock.read), mw.clock.read
	mw.w.logger = slog.New(slog.NewJSONHandler(mw.logs, nil))
	mw.e.change("site", "s1", func(row map[string]any) {
		row["shopperForms"], row["binding"] = true, map[string]any{"storeId": "store-1"}
	})
	mw.e.setRow("newsletterBinding", newsletterBindingRow(map[string]any{"ownerUserId": "owner-1", "audienceId": "v1:campaigns:audience:a1"}))
	mw.e.setRow("audience", audienceRow("a1", "self", map[string]any{"confirmation": "required"}))
	tc := sendTemplateRow("tc", "self")
	tc["name"], tc["subject"], tc["textBody"] = "Confirm", "Confirm your subscription", "Confirm: {{confirmUrl}}\r\n\r\nLeave the list: {{unsubscribeUrl}}"
	mw.e.setRow("template", tc)
	confirm := confirmStep("confirm", "tc", "snd1")
	confirm["timeoutDays"] = 7
	rest := func(id string) map[string]any { return map[string]any{"id": id, "kind": "wait", "days": 1} }
	for id, journey := range map[string]map[string]any{
		"welcome": {"trigger": map[string]any{"kind": "joined", "audienceId": "a1"}, "steps": []any{confirm, sendStep("hello", "t1", "snd1")}},
		"later": {"trigger": map[string]any{"kind": "confirmed", "audienceId": "a1"}, "steps": []any{
			rest("rest-1"), sendStep("later-1", "t1", "snd1"), rest("rest-2"), sendStep("later-2", "t1", "snd1"),
		}},
	} {
		journey["activatedAt"] = moveStamp(moveActivated)
		mw.e.setRow("journey", storedJourneyRow(id, "self", "active", journey))
	}
	return mw
}

// moveStamp is a time as the export writes one.
func moveStamp(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }

// movedRecord is a person as the export writes one: subscribed at address,
// joined at joined and confirmed a minute later, with no sign-up, consent,
// opt-out or run. change makes it what a test needs.
func movedRecord(address string, joined time.Time, change func(map[string]any)) map[string]any {
	record := map[string]any{
		"email": address, "status": "subscribed", "joinedAt": moveStamp(joined), "confirmedAt": moveStamp(joined.Add(time.Minute)),
		"unsubscribedAt": "", "signup": nil, "consent": []any{}, "suppression": nil, "runs": []any{},
	}
	if change != nil {
		change(record)
	}
	return record
}

// movedSignupRecord is a record's sign-up, made at requested to movedSentence
// at movedRevision, in status.
func movedSignupRecord(requested time.Time, status string) map[string]any {
	return map[string]any{"consentText": movedSentence, "consentRevision": movedRevision, "requestedAt": moveStamp(requested), "status": status}
}

// movedRunRecord is a record's run of journey at step and index, in status,
// enrolled and triggered at at. more replaces fields.
func movedRunRecord(journey, step string, index int, status string, at time.Time, more map[string]any) map[string]any {
	run := map[string]any{
		"journeyId": journey, "stepId": step, "stepIndex": index, "status": status, "nextAt": "", "exitReason": "",
		"enrolledAt": moveStamp(at), "triggeredAt": moveStamp(at), "completedAt": "", "attempts": 0, "inDoubt": false,
	}
	maps.Copy(run, more)
	return run
}

// partwayRecord is a person well into the newsletter there: subscribed since
// moveLongAgo and confirmed a minute later, with their sign-up and their
// grant, welcome completed, and later active at its second send, due in a
// day.
func partwayRecord(address string) map[string]any {
	confirmed := moveLongAgo.Add(time.Minute)
	return movedRecord(address, moveLongAgo, func(r map[string]any) {
		r["signup"] = movedSignupRecord(moveLongAgo, "none")
		r["consent"] = []any{map[string]any{"kind": "grant", "occurredAt": moveStamp(confirmed)}}
		r["runs"] = []any{
			movedRunRecord("welcome", "", 2, "completed", moveLongAgo, map[string]any{"completedAt": moveStamp(confirmed)}),
			movedRunRecord("later", "later-2", 3, "active", confirmed, map[string]any{"nextAt": moveStamp(signupNow.Add(24 * time.Hour))}),
		}
	})
}

// lateConfirmerRecord is a person pending there when its automations were
// paused for the move, who confirmed there at confirmed: subscribed, joined
// ten days before the clock starts, with their pending sign-up, their grant at
// confirmed, and their welcome run waiting at its confirmation, made due by
// it. They hold no run of later.
func lateConfirmerRecord(address string, confirmed time.Time) map[string]any {
	joined := signupNow.Add(-10 * 24 * time.Hour)
	return movedRecord(address, joined, func(r map[string]any) {
		r["confirmedAt"] = moveStamp(confirmed)
		r["signup"] = movedSignupRecord(joined, "pending")
		r["consent"] = []any{map[string]any{"kind": "grant", "occurredAt": moveStamp(confirmed)}}
		r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined, map[string]any{"nextAt": moveStamp(confirmed)})}
	})
}

// moveIDs are the ids an address takes in a1: its sign-up's and its
// person's, as the form computes them.
func moveIDs(address string) (signup, recipient string) {
	signup = newsletterSignupID("a1", address)
	return signup, newsletterRecipientID(signup)
}

// move runs campaignMovePerson as the owner for record, into s1, and answers
// its answer, or its error.
func (mw *moveWorld) move(record map[string]any, dryRun bool) (map[string]any, error) {
	mw.t.Helper()
	nodes, err := mw.w.handleMovePerson(ownerCall(), map[string]any{"siteId": "s1", "person": record, "dryRun": dryRun}, 0)
	if err != nil {
		return nil, err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignMovePerson" {
		mw.t.Fatalf("the move answered %+v, want one campaignMovePerson node", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		mw.t.Fatal(err)
	}
	return out, nil
}

// moved is a move that must succeed, and writes.
func (mw *moveWorld) moved(record map[string]any) map[string]any {
	mw.t.Helper()
	got, err := mw.move(record, false)
	if err != nil {
		mw.t.Fatalf("the move: %v", err)
	}
	return got
}

// answered fails unless got is the answer of outcome with the counts c.
func answered(t *testing.T, got map[string]any, outcome string, c moveCounts) {
	t.Helper()
	want := map[string]any{
		"outcome": outcome, "recipients": float64(c.Recipients), "signups": float64(c.Signups), "consents": float64(c.Consents),
		"suppressions": float64(c.Suppressions), "runs": float64(c.Runs), "open": float64(c.Open), "inDoubt": float64(c.InDoubt),
		"optOuts": float64(c.OptOuts), "differs": float64(c.Differs),
	}
	if !maps.Equal(got, want) {
		t.Fatalf("the move answered %v, want %v", got, want)
	}
}

// here places address in a1 under id, as owner-1 put it there from source,
// in status, its membership begun at joined.
func (mw *moveWorld) here(id, address, source, status string, joined time.Time) {
	row := sendRecipientRow(id, "self", address, status)
	row["audienceId"], row["source"], row["joinedAt"] = "v1:campaigns:audience:a1", source, moveStamp(joined)
	mw.e.setRow("recipient", row)
}

// formConfirmed places a person who joins through the form here as the clock
// stands and confirms at at, each followed by a pass, which enrolls them in
// later, triggered at at: later's scan then looks back from at less
// journeyEnrollLag. It answers their id.
func (mw *moveWorld) formConfirmed(address string, at time.Time) string {
	mw.t.Helper()
	_, id := moveIDs(address)
	joined := mw.clock.read()
	mw.here(id, address, "signup", "pending", joined)
	mw.pass()
	mw.clock.to(at)
	if err := mw.w.store.ConfirmRecipient(ownerActorContext(context.Background(), "owner-1", "self"), id, at); err != nil {
		mw.t.Fatalf("%s's confirmation: %v", address, err)
	}
	mw.pass()
	if run := mw.e.row("journeyEnrollment", journeyEnrollmentID("later", id, joined)); !templateTime(run["triggeredAt"]).Equal(at) {
		mw.t.Fatalf("%s is in later triggered at %q, want %s", address, str(run, "triggeredAt"), moveStamp(at))
	}
	return id
}

// pass runs one pass of the drain, as the schedule's sweep runs it.
func (mw *moveWorld) pass() {
	mw.t.Helper()
	instance, err := asInstance(scheduled(), "journeys")
	if err != nil {
		mw.t.Fatal(err)
	}
	if _, err := mw.w.drainJourneys(instance); err != nil {
		mw.t.Fatalf("a pass of the drain: %v", err)
	}
}

// posts is how many times the provider was handed the email of the run's
// step.
func (mw *moveWorld) posts(run, step string) int {
	return mw.m.record(singleSendIntent(singleSendReceiptID("owner-1", journeyRequestID(run, step)))).posts
}

// writesSince are the names of the writes given since the first n.
func (mw *moveWorld) writesSince(n int) []string {
	var names []string
	for _, s := range mw.e.writes()[n:] {
		names = append(names, s.name)
	}
	return names
}

// enrollmentsOf names the automation of each enrollJourneyRecipient given for
// the person recipient, in order.
func (mw *moveWorld) enrollmentsOf(recipient string) []string {
	var journeys []string
	for _, s := range mw.e.writes() {
		if s.name == "enrollJourneyRecipient" && bare(str(s.args, "recipientId")) == recipient {
			journeys = append(journeys, str(s.args, "journeyId"))
		}
	}
	return journeys
}

// nothingTaken fails if a key was asked for or a statement run since the
// first events and statements.
func (mw *moveWorld) nothingTaken(t *testing.T, events, statements int) {
	t.Helper()
	if asked := mw.g.events()[events:]; len(asked) != 0 {
		t.Errorf("the gate was asked %v, want no key", asked)
	}
	if ran := mw.e.statements("")[statements:]; len(ran) != 0 {
		t.Errorf("%d statements ran, want none: first %s", len(ran), ran[0].statement)
	}
}

// allRows is every stored row of concept, by bare id, copied.
func (e *sendEngine) allRows(concept string) map[string]map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]map[string]any{}
	for id, row := range e.rows[concept] {
		out[id] = maps.Clone(row)
	}
	return out
}

// Only a signed-in instance owner moves anybody: nobody, a developer who
// holds the manage part, an owner with no user, a synthetic owner and the
// instance itself are refused before anything is read.
func TestMovingNeedsASignedInInstanceOwner(t *testing.T) {
	instance, err := memql.ContextAsInstance(context.Background(), "system:campaigns:move")
	if err != nil {
		t.Fatal(err)
	}
	as := func(ac *auth.AccessContext) context.Context { return auth.ContextWithAccess(context.Background(), ac) }
	for name, ctx := range map[string]context.Context{
		"no access":                             context.Background(),
		"a developer who holds the manage part": as(&auth.AccessContext{UserId: "developer-1", Role: auth.RoleDeveloper}),
		"an owner with no user":                 as(&auth.AccessContext{Role: auth.RoleOwner}),
		"a synthetic owner":                     as(&auth.AccessContext{UserId: "owner-1", Role: auth.RoleOwner, Synthetic: true}),
		"the instance":                          instance,
	} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			_, err := mw.w.handleMovePerson(ctx, map[string]any{"siteId": "s1", "person": partwayRecord("someone@example.test")}, 0)
			if !errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) || err.Error() != "moving people needs a signed-in instance owner" {
				t.Errorf("the move answered %v, want the refusal of a capability not held", err)
			}
			mw.nothingTaken(t, 0, 0)
		})
	}
}

// A record that does not read is refused by the path of what failed alone,
// never by what it holds, before anything is read or any key taken.
func TestARecordThatDoesNotReadIsRefusedByItsFieldAlone(t *testing.T) {
	const address = "hidden@example.test"
	set := func(key string, value any) func(map[string]any) {
		return func(r map[string]any) { r[key] = value }
	}
	within := func(key string, field string, value any) func(map[string]any) {
		return func(r map[string]any) { r[key].(map[string]any)[field] = value }
	}
	first := func(key string, field string, value any) func(map[string]any) {
		return func(r map[string]any) { r[key].([]any)[0].(map[string]any)[field] = value }
	}
	full := func() map[string]any {
		r := partwayRecord(address)
		r["suppression"] = map[string]any{"reason": "manual", "at": moveStamp(moveLongAgo.Add(time.Hour))}
		r["runs"] = r["runs"].([]any)[1:]
		return r
	}
	for _, tc := range []struct {
		path   string
		change func(map[string]any)
	}{
		{"person", set("nickname", address)},
		{"person.email", set("email", "not an address")},
		{"person.email", set("email", 7)},
		{"person.status", set("status", "lost")},
		{"person.joinedAt", set("joinedAt", "yesterday")},
		{"person.joinedAt", set("joinedAt", moveStamp(time.Now().Add(time.Hour)))},
		{"person.confirmedAt", set("confirmedAt", "soon")},
		{"person.unsubscribedAt", set("status", "unsubscribed")},
		{"person.unsubscribedAt", set("unsubscribedAt", "later")},
		{"person.signup", set("signup", address)},
		{"person.signup", within("signup", "email", address)},
		{"person.signup.consentText", within("signup", "consentText", " ")},
		{"person.signup.consentRevision", within("signup", "consentRevision", "first")},
		{"person.signup.requestedAt", within("signup", "requestedAt", "")},
		{"person.signup.status", within("signup", "status", "confirmed")},
		{"person.consent", set("consent", address)},
		{"person.consent[0]", first("consent", "email", address)},
		{"person.consent[0].kind", first("consent", "kind", "bounce")},
		{"person.consent[0].occurredAt", first("consent", "occurredAt", "")},
		{"person.suppression.reason", within("suppression", "reason", "spam")},
		{"person.suppression.at", within("suppression", "at", "")},
		{"person.runs[0]", first("runs", "email", address)},
		{"person.runs[0].journeyId", first("runs", "journeyId", "no such id")},
		{"person.runs[0].status", first("runs", "status", "paused")},
		{"person.runs[0].stepIndex", first("runs", "stepIndex", -1)},
		{"person.runs[0].stepIndex", first("runs", "stepIndex", "one")},
		{"person.runs[0].attempts", first("runs", "attempts", -1)},
		{"person.runs[0].nextAt", first("runs", "nextAt", "")},
		{"person.runs[0].enrolledAt", first("runs", "enrolledAt", "")},
		{"person.runs[0].triggeredAt", first("runs", "triggeredAt", "then")},
		{"person.runs[0].completedAt", first("runs", "completedAt", "then")},
		{"person.runs[0].inDoubt", first("runs", "inDoubt", "yes")},
		{"person.runs[1].journeyId", func(r map[string]any) {
			r["runs"] = append(r["runs"].([]any), movedRunRecord("later", "", 4, "completed", moveLongAgo, nil))
		}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			mw := newMoveWorld(t)
			record := full()
			tc.change(record)
			_, err := mw.move(record, false)
			refusedAs(t, err, tc.path+" does not read")
			for _, secret := range []string{address, EmailDigest(address)} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the refusal %q names the address", err)
				}
			}
			mw.nothingTaken(t, 0, 0)
		})
	}
	t.Run("a person that is not a record", func(t *testing.T) {
		mw := newMoveWorld(t)
		_, err := mw.w.handleMovePerson(ownerCall(), map[string]any{"siteId": "s1", "person": address}, 0)
		refusedAs(t, err, "person does not read")
		mw.nothingTaken(t, 0, 0)
	})
}

// Each run must be of an automation of the newsletter that takes runs, and an
// open run at the step its index names there: anything else is refused before
// any key is taken.
func TestARunMustNameAnAutomationOfTheNewsletterAtItsStep(t *testing.T) {
	const address = "runner@example.test"
	unknown := "person.runs[0].journeyId names no automation of this newsletter that takes runs"
	for _, tc := range []struct {
		name  string
		setup func(*moveWorld)
		run   map[string]any
		want  string
	}{
		{"an archived automation", func(mw *moveWorld) {
			mw.e.change("journey", "welcome", func(row map[string]any) { row["status"] = "archived" })
		}, movedRunRecord("welcome", "", 2, "completed", moveLongAgo, nil), unknown},
		{"an automation of another organization", func(mw *moveWorld) {
			mw.e.setRow("journey", storedJourneyRow("theirs", "client-b", "active", map[string]any{"trigger": map[string]any{"kind": "joined", "audienceId": "a1"}}))
		}, movedRunRecord("theirs", "", 1, "completed", moveLongAgo, nil), unknown},
		{"an automation of another audience", func(mw *moveWorld) {
			mw.e.setRow("journey", storedJourneyRow("elsewhere", "self", "active", map[string]any{"trigger": map[string]any{"kind": "joined", "audienceId": "a2"}}))
		}, movedRunRecord("elsewhere", "", 1, "completed", moveLongAgo, nil), unknown},
		{"a newsletter", func(mw *moveWorld) {
			mw.e.change("journey", "welcome", func(row map[string]any) {
				row["trigger"] = map[string]any{"kind": newsletterKind, "audienceId": "a1"}
			})
		}, movedRunRecord("welcome", "", 2, "completed", moveLongAgo, nil), unknown},
		{"an automation that is not there", nil, movedRunRecord("gone", "", 1, "completed", moveLongAgo, nil), unknown},
		{"an open run at another step", nil, movedRunRecord("later", "later-2", 1, "active", moveLongAgo, map[string]any{"nextAt": moveStamp(signupNow)}),
			"person.runs[0].stepId is not that automation's step at stepIndex"},
		{"an open run past the last step", nil, movedRunRecord("later", "later-2", 4, "waiting", moveLongAgo, map[string]any{"nextAt": moveStamp(signupNow)}),
			"person.runs[0].stepId is not that automation's step at stepIndex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mw := newMoveWorld(t)
			if tc.setup != nil {
				tc.setup(mw)
			}
			_, err := mw.move(movedRecord(address, moveLongAgo, func(r map[string]any) { r["runs"] = []any{tc.run} }), false)
			refusedAs(t, err, tc.want)
			if asked := mw.g.events(); len(asked) != 0 {
				t.Errorf("the gate was asked %v, want no key", asked)
			}
			if writes := mw.e.writes(); len(writes) != 0 {
				t.Errorf("the move wrote %v", writes)
			}
		})
	}
}

// trailedHold notes each Verify of a hold before it asks the hold.
type trailedHold struct {
	gateHold
	note func(string)
}

func (h trailedHold) Verify(ctx context.Context) error {
	h.note("verify")
	return h.gateHold.Verify(ctx)
}

// A person moves as the other instance held them: the membership with its
// times as the newsletter's owner, the sign-up with the sentence, revision and
// time they agreed to there and the submission moved, their grant from import
// at its time, and their runs as the automations' owner under the ids the scan
// computes. Every write is made with the keys held, each automation's, then
// the site's, the audience's, the person's and the mailbox's, and only once the
// hold says they are still held.
func TestAPersonMovesAsTheOtherInstanceHeldThem(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "partway@example.test"
	signupID, own := moveIDs(address)
	digest := EmailDigest(address)
	var mu sync.Mutex
	var trail []string
	note := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		trail = append(trail, s)
	}
	mw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		h, err := mw.g.hold(ctx, keys...)
		if err != nil {
			return nil, err
		}
		return trailedHold{gateHold: h, note: note}, nil
	}
	mw.e.after("mutation ", func(_ context.Context, statement string) {
		_, name, _ := parseRenderedCall(statement)
		note(name)
	})

	got := mw.moved(partwayRecord(address))
	answered(t, got, "moved", moveCounts{Recipients: 1, Signups: 1, Consents: 1, Runs: 2, Open: 1})

	keys := []string{journeyLock("later"), journeyLock("welcome"), newsletterLock("site", "s1"), newsletterLock("audience", "a1"),
		recipientLock(own), mailboxLock("self", address)}
	if events := mw.g.events(); len(events) == 0 || events[0] != "ask "+strings.Join(keys, " ") {
		t.Errorf("the gate was asked %v, want the keys %v in that order", events, keys)
	}
	if want := []string{"verify", "moveRecipient", "verify", "recordNewsletterSignup", "verify", "recordConsentGrant",
		"verify", "moveJourneyEnrollment", "verify", "moveJourneyEnrollment"}; !slices.Equal(trail, want) {
		t.Errorf("the writes went %v, want %v", trail, want)
	}
	confirmed := moveLongAgo.Add(time.Minute)
	writes := mw.e.writes()
	if len(writes) != 5 {
		t.Fatalf("%d writes, want 5", len(writes))
	}
	for i, tc := range []struct {
		user string
		args map[string]any
	}{
		{"owner-1", map[string]any{
			"recipientId": own, "audienceId": "a1", "accountId": "v1:accounts:account:self", "email": address,
			"subscriptionStatus": "subscribed", "joinedAt": moveStamp(moveLongAgo), "confirmedAt": moveStamp(confirmed),
		}},
		{"owner-1", map[string]any{
			"status": "none", "signupId": signupID, "newsletterId": newsletterID("s1"), "siteId": "s1", "storeId": "store-1",
			"accountId": "v1:accounts:account:self", "audienceId": "a1", "recipientId": own, "emailDigest": digest, "email": address,
			"submissionId": "moved", "consentText": movedSentence, "consentRevision": movedRevision, "requestedAt": moveStamp(moveLongAgo),
		}},
		{"owner-1", map[string]any{
			"eventId": movedConsentID(own, "grant", confirmed), "emailDigest": digest, "source": "import", "recipientId": own,
			"occurredAt": confirmed.Format(time.RFC3339), "accountId": "v1:accounts:account:self",
		}},
		{stepOwner, map[string]any{
			"enrollmentId": journeyEnrollmentID("welcome", own, moveLongAgo), "accountId": "v1:accounts:account:self", "journeyId": "welcome",
			"recipientId": own, "emailDigest": digest, "stepIndex": float64(2), "status": "completed", "attempts": float64(0),
			"enrolledAt": moveStamp(moveLongAgo), "triggeredAt": moveStamp(moveLongAgo), "completedAt": moveStamp(confirmed),
		}},
		{stepOwner, map[string]any{
			"enrollmentId": journeyEnrollmentID("later", own, moveLongAgo), "accountId": "v1:accounts:account:self", "journeyId": "later",
			"recipientId": own, "emailDigest": digest, "stepId": "later-2", "stepIndex": float64(3), "nextAt": moveStamp(signupNow.Add(24 * time.Hour)),
			"status": "active", "attempts": float64(0), "enrolledAt": moveStamp(confirmed), "triggeredAt": moveStamp(confirmed),
		}},
	} {
		w := writes[i]
		if !maps.Equal(w.args, tc.args) {
			t.Errorf("write %d, %s, was given %v, want %v", i, w.name, w.args, tc.args)
		}
		if w.user != tc.user || w.account != "self" || w.synthetic {
			t.Errorf("%s was written as %q in %q (synthetic %v), want as %q in self", w.name, w.user, w.account, w.synthetic, tc.user)
		}
		if held := slices.Sorted(slices.Values(keys)); !slices.Equal(w.held, held) {
			t.Errorf("%s was written holding %v, want %v", w.name, w.held, held)
		}
	}
	// The grant's id is a stored format: a second move finds it by it.
	if id := sha256Hex("moved-consent\x00" + own + "\x00grant\x00" + confirmed.UTC().Format(time.RFC3339Nano)); str(writes[2].args, "eventId") != id {
		t.Errorf("the grant's id is %v, want %s", writes[2].args["eventId"], id)
	}
	if person := mw.e.row("recipient", own); str(person, "source") != "import" || str(person, "emailDigest") != digest {
		t.Errorf("the person is %v, want them from import, with their address's digest", person)
	}
	if held := mw.g.held(); len(held) != 0 {
		t.Errorf("the keys %v are still held", held)
	}
}

// The run is under the id of the join time the instance stored, read back
// after the person's write, which is the id the scan computes from the
// person's row: here the engine keeps the join time to the microsecond.
func TestTheRunIsUnderTheScansIDForTheStoredJoinTime(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "precise@example.test"
	_, own := moveIDs(address)
	joined := moveActivated.Add(1234567891 * time.Nanosecond)
	stored := joined.Truncate(time.Microsecond)
	mw.e.after("mutation moveRecipient", func(context.Context, string) {
		mw.e.change("recipient", own, func(row map[string]any) { row["joinedAt"] = moveStamp(stored) })
	})
	mw.moved(movedRecord(address, joined, func(r map[string]any) {
		r["confirmedAt"] = ""
		r["runs"] = []any{movedRunRecord("welcome", "", 2, "completed", joined, map[string]any{"completedAt": moveStamp(joined.Add(time.Minute))})}
	}))
	scanned := journeyEnrollmentID("welcome", own, templateTime(mw.e.row("recipient", own)["joinedAt"]))
	if run := mw.e.row("journeyEnrollment", scanned); run == nil {
		t.Fatalf("no run under the id the scan computes; the runs are %v", mw.e.allRows("journeyEnrollment"))
	}
	if run := mw.e.row("journeyEnrollment", journeyEnrollmentID("welcome", own, joined)); run != nil {
		t.Errorf("a run is under the record's join time: %v", run)
	}
	// The person joined after welcome was turned on, so the scan reads them,
	// and finds their run where it looks.
	mw.pass()
	if enrolled := mw.e.statements("mutation enrollJourneyRecipient"); len(enrolled) != 0 {
		t.Errorf("the scan enrolled the moved person again: %v", enrolled)
	}
}

// Nobody moved is enrolled again: one who joined and confirmed after the
// automations were turned on is read by both scans, which find the moved runs
// under the ids they compute, and one who joined before is not read. A pass
// adds no run, changes none and sends nothing.
func TestTheScanNeverEnrollsAMovedPersonAgain(t *testing.T) {
	mw := newMoveWorld(t)
	joined := moveActivated.Add(time.Second)
	confirmed := joined.Add(time.Second)
	mw.moved(movedRecord("after@example.test", joined, func(r map[string]any) {
		r["confirmedAt"] = moveStamp(confirmed)
		r["runs"] = []any{
			movedRunRecord("welcome", "", 2, "completed", joined, map[string]any{"completedAt": moveStamp(confirmed)}),
			movedRunRecord("later", "later-2", 3, "active", confirmed, map[string]any{"nextAt": moveStamp(signupNow.Add(90 * time.Minute))}),
		}
	}))
	mw.moved(partwayRecord("before@example.test"))
	runs := mw.e.allRows("journeyEnrollment")
	if len(runs) != 4 {
		t.Fatalf("%d runs moved, want 4", len(runs))
	}
	mw.pass()
	if enrolled := mw.e.statements("mutation enrollJourneyRecipient"); len(enrolled) != 0 {
		t.Errorf("the scan enrolled a moved person again: %v", enrolled)
	}
	if after := mw.e.allRows("journeyEnrollment"); !reflect.DeepEqual(after, runs) {
		t.Errorf("a pass changed the moved runs to %v, want %v", after, runs)
	}
	if n := mw.m.postCount(); n != 0 {
		t.Errorf("%d POSTs, want none", n)
	}
}

// A moved run goes when it is due, once: one due an hour ago at the first
// pass, one due in a minute at the first pass after it, and never again, and
// neither leaves its automation.
func TestAMovedRunIsSentOnceWhenDue(t *testing.T) {
	mw := newMoveWorld(t)
	runs := map[string]string{}
	for address, due := range map[string]time.Time{"late@example.test": signupNow.Add(-time.Hour), "soon@example.test": signupNow.Add(time.Minute)} {
		mw.moved(movedRecord(address, moveLongAgo, func(r map[string]any) {
			r["runs"] = []any{movedRunRecord("later", "later-1", 1, "active", moveLongAgo.Add(time.Minute), map[string]any{"nextAt": moveStamp(due)})}
		}))
		_, own := moveIDs(address)
		runs[address] = journeyEnrollmentID("later", own, moveLongAgo)
	}
	late, soon := runs["late@example.test"], runs["soon@example.test"]
	mw.pass()
	if mw.posts(late, "later-1") != 1 || mw.posts(soon, "later-1") != 0 || mw.m.postCount() != 1 {
		t.Fatalf("after the first pass: late %d, soon %d, %d in all; want late's alone", mw.posts(late, "later-1"), mw.posts(soon, "later-1"), mw.m.postCount())
	}
	mw.clock.later(2 * time.Minute)
	mw.pass()
	if mw.posts(soon, "later-1") != 1 || mw.m.postCount() != 2 {
		t.Fatalf("after soon came due: soon %d, %d in all; want soon's once more", mw.posts(soon, "later-1"), mw.m.postCount())
	}
	mw.pass()
	if n := mw.m.postCount(); n != 2 {
		t.Errorf("another pass made %d POSTs in all, want 2", n)
	}
	for address, run := range runs {
		if row := mw.e.row("journeyEnrollment", run); str(row, "exitReason") != "" || str(row, "status") != "active" {
			t.Errorf("%s's run is %v, want it going on, with no exit", address, row)
		}
	}
}

// A person who opted out there is suppressed here before anything else is
// written, so nothing here ever holds them unprotected: the opt-out of the
// organization, as the instance, with the reason their status or their
// suppression gives; then the person at that status, and the withdrawal of
// their consent when they opted out. Their run goes as it was, and nothing is
// sent to them.
func TestAnOptedOutPersonIsSuppressedFirstAndNeverRuns(t *testing.T) {
	const address = "left@example.test"
	for _, tc := range []struct {
		status, reason string
		suppressed     bool
	}{
		{"unsubscribed", "unsubscribed", false},
		{"bounced", "hard_bounce", false},
		{"complained", "complaint", false},
		{"subscribed", "manual", true},
	} {
		t.Run(tc.status+" "+tc.reason, func(t *testing.T) {
			mw := newMoveWorld(t)
			_, own := moveIDs(address)
			digest := EmailDigest(address)
			left := moveLongAgo.Add(48 * time.Hour)
			got := mw.moved(movedRecord(address, moveLongAgo, func(r map[string]any) {
				r["status"] = tc.status
				if tc.suppressed {
					r["suppression"] = map[string]any{"reason": "manual", "at": moveStamp(left)}
				} else {
					r["unsubscribedAt"] = moveStamp(left)
				}
				r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "exited", moveLongAgo, map[string]any{"exitReason": "unsubscribed", "completedAt": moveStamp(left)})}
			}))
			answered(t, got, "moved", moveCounts{Recipients: 1, Consents: 1, Suppressions: 1, Runs: 1})
			writes := mw.e.writes()
			if names := mw.writesSince(0); !slices.Equal(names, []string{"recordOrganizationSuppression", "moveRecipient", "recordConsentWithdraw", "moveJourneyEnrollment"}) {
				t.Fatalf("the writes were %v", names)
			}
			suppression := writes[0]
			if want := map[string]any{
				"suppressionId": organizationSuppressionID("self", digest), "accountId": "v1:accounts:account:self", "emailDigest": digest,
				"reason": tc.reason, "domain": "example.test", "note": "moved",
			}; !maps.Equal(suppression.args, want) || suppression.user != "system:campaigns:suppression" || !suppression.synthetic {
				t.Errorf("the opt-out was %v as %q, want %v as the instance", suppression.args, suppression.user, want)
			}
			if person := writes[1].args; str(person, "subscriptionStatus") != tc.status || (str(person, "unsubscribedAt") != "") == tc.suppressed {
				t.Errorf("the person was written %v, want them %s", person, tc.status)
			}
			if want := map[string]any{
				"eventId": movedConsentID(own, "withdraw", left), "emailDigest": digest, "source": "import", "recipientId": own,
				"occurredAt": left.Format(time.RFC3339), "accountId": "v1:accounts:account:self",
			}; !maps.Equal(writes[2].args, want) {
				t.Errorf("the withdrawal was %v, want %v", writes[2].args, want)
			}
			if run := mw.e.row("journeyEnrollment", journeyEnrollmentID("welcome", own, moveLongAgo)); str(run, "status") != "exited" || str(run, "exitReason") != "unsubscribed" {
				t.Errorf("the run is %v, want it exited unsubscribed", run)
			}
			mw.pass()
			if n := mw.m.postCount(); n != 0 {
				t.Errorf("%d POSTs, want none", n)
			}
		})
	}
}

// A mailbox the newsletter already holds keeps its rows, whoever made them:
// the form under the person's id, an owner under another, or a sign-up whose
// person is not there. Nothing is written.
func TestAMailboxAlreadyHereKeepsItsRows(t *testing.T) {
	const address = "here@example.test"
	signupID, own := moveIDs(address)
	for name, setup := range map[string]func(*moveWorld){
		"a member under the person's id, from the form": func(mw *moveWorld) {
			mw.here(own, address, "signup", "subscribed", moveActivated.Add(10*time.Minute))
		},
		"a member an owner added under another id": func(mw *moveWorld) {
			mw.here("hand-1", address, "manual", "subscribed", moveLongAgo)
		},
		"a sign-up with no member": func(mw *moveWorld) {
			mw.e.setRow("newsletterSignup", map[string]any{
				"id": "v1:campaigns:newsletterSignup:" + signupID, "ownerUserId": "v1:identity:user:owner-1", "accountId": "v1:accounts:account:self",
				"audienceId": "a1", "recipientId": own, "submissionId": "s-1", "status": "pending",
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			setup(mw)
			answered(t, mw.moved(partwayRecord(address)), "present", moveCounts{})
			if writes := mw.writesSince(0); len(writes) != 0 {
				t.Errorf("the move wrote %v", writes)
			}
		})
	}
}

// Moving again writes only what is missing: a run that is not there, and then
// nothing. A confirmation there, which does not move, is counted; what the
// person did here is newer than the record: a membership started again here
// gets no run of the one before, and an unsubscribe here is not counted.
func TestMovingAgainWritesOnlyWhatIsMissing(t *testing.T) {
	const address = "again@example.test"
	_, own := moveIDs(address)
	pending := func() map[string]any {
		return movedRecord(address, moveLongAgo, func(r map[string]any) {
			r["status"], r["confirmedAt"] = "pending", ""
			r["signup"] = movedSignupRecord(moveLongAgo, "pending")
			r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "exited", moveLongAgo, map[string]any{
				"exitReason": "not confirmed", "completedAt": moveStamp(moveLongAgo.Add(7 * 24 * time.Hour)),
			})}
		})
	}
	t.Run("a run missing, then nothing", func(t *testing.T) {
		mw := newMoveWorld(t)
		record := partwayRecord(address)
		mw.moved(record)
		later := journeyEnrollmentID("later", own, moveLongAgo)
		mw.e.removeRow("journeyEnrollment", later)
		n := len(mw.e.writes())
		answered(t, mw.moved(record), "completed", moveCounts{Runs: 1, Open: 1})
		if writes := mw.e.writes()[n:]; len(writes) != 1 || writes[0].name != "moveJourneyEnrollment" || str(writes[0].args, "enrollmentId") != later {
			t.Fatalf("the second move wrote %v, want later's run alone", writes)
		}
		n = len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{})
		if writes := mw.writesSince(n); len(writes) != 0 {
			t.Errorf("the third move wrote %v", writes)
		}
	})
	t.Run("a confirmation there", func(t *testing.T) {
		mw := newMoveWorld(t)
		record := pending()
		mw.moved(record)
		record["status"], record["confirmedAt"] = "subscribed", moveStamp(signupNow.Add(-time.Hour))
		n := len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{Differs: 1})
		if writes := mw.writesSince(n); len(writes) != 0 {
			t.Errorf("the move wrote %v", writes)
		}
	})
	t.Run("a membership started again here", func(t *testing.T) {
		mw := newMoveWorld(t)
		record := pending()
		mw.moved(record)
		mw.e.change("recipient", own, func(row map[string]any) { row["joinedAt"] = moveStamp(signupNow) })
		n := len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{})
		if writes := mw.writesSince(n); len(writes) != 0 {
			t.Errorf("the move wrote %v", writes)
		}
		if run := mw.e.row("journeyEnrollment", journeyEnrollmentID("welcome", own, signupNow)); run != nil {
			t.Errorf("the membership started here has the run of the one before: %v", run)
		}
	})
	t.Run("an unsubscribe here", func(t *testing.T) {
		mw := newMoveWorld(t)
		record := partwayRecord(address)
		mw.moved(record)
		mw.e.change("recipient", own, func(row map[string]any) {
			row["subscriptionStatus"], row["unsubscribedAt"] = "unsubscribed", moveStamp(signupNow.Add(-time.Minute))
		})
		n := len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{})
		if writes := mw.writesSince(n); len(writes) != 0 {
			t.Errorf("the move wrote %v", writes)
		}
	})
}

// An opt-out made there after a row's membership here began moves onto that
// row, as the row's owner: the organization's opt-out once, a withdrawal at
// its time for each row, and each row unsubscribed at that time. A row that
// joined here after it keeps its state, and so does a row the opt-out has
// already reached.
func TestALaterOptOutThereMovesOntoTheRowsHere(t *testing.T) {
	const address = "leaving@example.test"
	_, own := moveIDs(address)
	digest := EmailDigest(address)
	left := signupNow.Add(-time.Hour)
	t.Run("rows that joined before it", func(t *testing.T) {
		mw := newMoveWorld(t)
		record := partwayRecord(address)
		mw.moved(record)
		mw.here("hand-1", address, "manual", "subscribed", moveLongAgo.Add(time.Hour))
		record["status"], record["unsubscribedAt"] = "unsubscribed", moveStamp(left)
		n := len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{OptOuts: 1})
		writes := mw.e.writes()[n:]
		if len(writes) != 5 || writes[0].name != "recordOrganizationSuppression" {
			t.Fatalf("the opt-out wrote %v, want the organization's opt-out first, then two withdrawals and two changes", mw.writesSince(n))
		}
		if str(writes[0].args, "reason") != "unsubscribed" || str(writes[0].args, "note") != "moved" || str(writes[0].args, "emailDigest") != digest {
			t.Errorf("the organization's opt-out was %v", writes[0].args)
		}
		for id, owner := range map[string]string{own: "owner-1", "hand-1": stepOwner} {
			withdrawn, unsubscribed := 0, 0
			for _, w := range writes[1:] {
				switch {
				case w.name == "recordConsentWithdraw" && str(w.args, "recipientId") == id:
					withdrawn++
					if str(w.args, "eventId") != movedConsentID(id, "withdraw", left) || str(w.args, "occurredAt") != left.Format(time.RFC3339) ||
						str(w.args, "source") != "import" || w.user != owner || w.account != "self" {
						t.Errorf("%s's withdrawal was %v as %q in %q", id, w.args, w.user, w.account)
					}
				case w.name == "setRecipientSubscription" && str(w.args, "recipientId") == id:
					unsubscribed++
					if str(w.args, "subscriptionStatus") != "unsubscribed" || str(w.args, "unsubscribedAt") != left.Format(time.RFC3339) || w.user != owner || w.account != "self" {
						t.Errorf("%s was changed %v as %q in %q", id, w.args, w.user, w.account)
					}
				}
			}
			if withdrawn != 1 || unsubscribed != 1 {
				t.Errorf("%s got %d withdrawals and %d changes, want one of each", id, withdrawn, unsubscribed)
			}
		}
		n = len(mw.e.writes())
		answered(t, mw.moved(record), "unchanged", moveCounts{})
		if writes := mw.writesSince(n); len(writes) != 0 {
			t.Errorf("moving again wrote %v", writes)
		}
	})
	t.Run("a row that joined after it", func(t *testing.T) {
		mw := newMoveWorld(t)
		mw.here("hand-2", address, "manual", "subscribed", signupNow.Add(-time.Minute))
		record := partwayRecord(address)
		record["status"], record["unsubscribedAt"] = "unsubscribed", moveStamp(left)
		answered(t, mw.moved(record), "present", moveCounts{})
		if writes := mw.writesSince(0); len(writes) != 0 {
			t.Errorf("the move wrote %v", writes)
		}
	})
}

// A run whose step's send was in doubt there moves failed, with why, at its
// due time and attempts, and nothing here sends it.
func TestARunInDoubtMovesFailedAndIsNeverSent(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "doubt@example.test"
	_, own := moveIDs(address)
	due := signupNow.Add(-time.Hour)
	answered(t, mw.moved(movedRecord(address, moveLongAgo, func(r map[string]any) {
		r["runs"] = []any{movedRunRecord("later", "later-1", 1, "active", moveLongAgo.Add(time.Minute), map[string]any{
			"nextAt": moveStamp(due), "attempts": 1, "inDoubt": true,
		})}
	})), "moved", moveCounts{Recipients: 1, Runs: 1, InDoubt: 1})
	run := journeyEnrollmentID("later", own, moveLongAgo)
	row := mw.e.row("journeyEnrollment", run)
	if str(row, "status") != "failed" || str(row, "lastError") != movedInDoubtReason || str(row, "exitReason") != "" ||
		!templateTime(row["nextAt"]).Equal(due) || integer(row, "attempts") != 1 || str(row, "stepId") != "later-1" {
		t.Fatalf("the run in doubt moved as %v", row)
	}
	mw.pass()
	if n := mw.m.postCount(); n != 0 {
		t.Errorf("%d POSTs, want none", n)
	}
	if after := mw.e.row("journeyEnrollment", run); !reflect.DeepEqual(after, row) {
		t.Errorf("a pass changed the run to %v", after)
	}
}

// A dry run answers what the move then answers, and takes no key and writes
// nothing: for a person moved, one whose move is finished, one whose mailbox is
// here already, and an opt-out made there.
func TestADryRunAnswersTheSameAndWritesNothing(t *testing.T) {
	const address = "dry@example.test"
	_, own := moveIDs(address)
	for _, tc := range []struct {
		name, outcome string
		setup         func(*moveWorld) map[string]any
	}{
		{"moved", "moved", func(*moveWorld) map[string]any { return partwayRecord(address) }},
		{"completed", "completed", func(mw *moveWorld) map[string]any {
			record := partwayRecord(address)
			mw.moved(record)
			mw.e.removeRow("journeyEnrollment", journeyEnrollmentID("later", own, moveLongAgo))
			return record
		}},
		{"present", "present", func(mw *moveWorld) map[string]any {
			mw.here("hand-1", address, "manual", "subscribed", moveLongAgo)
			return partwayRecord(address)
		}},
		{"an opt-out", "unchanged", func(mw *moveWorld) map[string]any {
			record := partwayRecord(address)
			mw.moved(record)
			record["status"], record["unsubscribedAt"] = "unsubscribed", moveStamp(signupNow.Add(-time.Hour))
			return record
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mw := newMoveWorld(t)
			record := tc.setup(mw)
			events, statements, writes := len(mw.g.events()), len(mw.e.statements("")), len(mw.e.writes())
			dry, err := mw.move(record, true)
			if err != nil {
				t.Fatalf("the dry run: %v", err)
			}
			if asked := mw.g.events()[events:]; len(asked) != 0 {
				t.Errorf("the dry run asked for %v", asked)
			}
			if wrote := mw.writesSince(writes); len(wrote) != 0 {
				t.Errorf("the dry run wrote %v", wrote)
			}
			if len(mw.e.statements("")) == statements {
				t.Error("the dry run read nothing")
			}
			if moved := mw.moved(record); !maps.Equal(dry, moved) || dry["outcome"] != tc.outcome {
				t.Errorf("the dry run answered %v, the move %v; want both %s", dry, moved, tc.outcome)
			}
		})
	}
}

// A key someone else holds past the gate's wait is a sentence: nothing is
// written, and no line of the node's log names the address, its digest, the
// person's id or a key.
func TestABusyKeyWritesNothingAndLogsNoKey(t *testing.T) {
	mw := newMoveWorld(t)
	mw.g.wait = 100 * time.Millisecond
	const address = "busy@example.test"
	_, own := moveIDs(address)
	mailbox := mailboxLock("self", address)
	other, err := mw.g.hold(context.Background(), mailbox)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	_, err = mw.move(partwayRecord(address), false)
	refusedAs(t, err, "Someone else is changing this newsletter. Try again in a moment.")
	if writes := mw.writesSince(0); len(writes) != 0 {
		t.Errorf("a busy move wrote %v", writes)
	}
	logged := mw.logs.String()
	for _, secret := range []string{address, EmailDigest(address), own, mailbox, recipientLock(own), organizationSuppressionID("self", EmailDigest(address))} {
		if strings.Contains(logged, secret) {
			t.Errorf("the log names %q: %s", secret, logged)
		}
	}
	if logged != "" {
		t.Errorf("a busy move logged %s", logged)
	}
}

// A write that fails stops the move there, and neither its answer nor the
// node's log carries the failure's text, which can hold the address: the
// answer names the row it stopped at, the log that row and the failure's class,
// and both say nothing is written, the person's being the move's first write.
func TestAFailedWriteNamesNoAddress(t *testing.T) {
	const address = "failing@example.test"
	_, own := moveIDs(address)
	for name, failure := range map[string]error{
		"the engine's structured error": &memql.StructuredError{
			ErrorType: "validation", Code: memql.ErrorCodeValidationFailed, Message: "the recipient " + address + " was refused",
			Context: `moveRecipient(email: "` + address + `")`,
		},
		"a plain error": errors.New("writing " + address + " failed"),
	} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			mw.e.failOnce("mutation moveRecipient", failure)
			_, err := mw.move(partwayRecord(address), false)
			if err == nil || err.Error() != "campaigns: moving a person stopped at its recipient; nothing is written" {
				t.Fatalf("the move answered %v", err)
			}
			var structured *memql.StructuredError
			if errors.As(err, &structured) || errors.Is(err, failure) {
				t.Errorf("the answer carries the failure: %#v", err)
			}
			if writes := mw.writesSince(0); !slices.Equal(writes, []string{"moveRecipient"}) {
				t.Errorf("the writes were %v, want the failed one alone", writes)
			}
			logged := mw.logs.String()
			if !strings.Contains(logged, `"msg":"campaigns: moving a person stopped","row":"recipient","error":"failed","wrote":false}`) {
				t.Errorf("the log says %s, want the stop by its row and class, with nothing written", logged)
			}
			for _, secret := range []string{address, EmailDigest(address), own} {
				if strings.Contains(err.Error(), secret) || strings.Contains(logged, secret) {
					t.Errorf("%q is in the answer %q or the log %s", secret, err, logged)
				}
			}
		})
	}
}

// The move's time under its keys bounds its writes: past it, the hold is not
// asked and nothing more is written, so no hold lives long enough for the
// engine to log its keys.
func TestNoWriteIsMadeAfterTheMovesPhase(t *testing.T) {
	prior := movePhase
	movePhase = 200 * time.Millisecond
	t.Cleanup(func() { movePhase = prior })
	mw := newMoveWorld(t)
	// The person's write is read back, and the phase ends meanwhile.
	mw.e.after("query recipientById", func(ctx context.Context, _ string) {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	})
	_, err := mw.move(partwayRecord("slow@example.test"), false)
	if err == nil || err.Error() != "campaigns: moving a person stopped at its sign-up; what came before it is written, nothing after it" {
		t.Fatalf("the move answered %v", err)
	}
	if writes := mw.writesSince(0); !slices.Equal(writes, []string{"moveRecipient"}) {
		t.Errorf("the writes were %v, want the person's alone", writes)
	}
	if logged := mw.logs.String(); !strings.Contains(logged, `"row":"sign-up","error":"ended","wrote":true}`) {
		t.Errorf("the log says %s, want the stop at the sign-up as ended, after a write", logged)
	}
}

// A stop says whether the move wrote anything before it, and so does the
// node's log, beside the row and the failure's class. A read that fails,
// before the keys or under them, and any failure of a dry run come before any
// write: nothing is written. A write that fails after one of this move keeps
// what came before it, and nothing after it, whichever write that was: the
// opt-out of a person who opted out there, the person, a run a confirmation
// starts after the person's write, or, in a move run again after a stop, the
// sign-up, a consent event, a run after a run a confirmation starts, a run, or
// one row's opt-out.
func TestAStopSaysWhetherAnythingIsWritten(t *testing.T) {
	const address = "stopping@example.test"
	// statement matches the first statement that starts with prefix, run with
	// the move's keys held or not.
	statement := func(prefix string, held bool) func(sendStatement) bool {
		return func(s sendStatement) bool { return strings.HasPrefix(s.statement, prefix) && (len(s.held) > 0) == held }
	}
	// writeOf matches the first write of name whose argument key is value.
	writeOf := func(name, key, value string) func(sendStatement) bool {
		return func(s sendStatement) bool { return s.name == name && str(s.args, key) == value }
	}
	// stopped moves record once, stopped at the first statement at matches,
	// and answers it, to be moved again.
	stopped := func(mw *moveWorld, record map[string]any, at func(sendStatement) bool) map[string]any {
		mw.e.failWhen(at, errors.New("storage unavailable"))
		if _, err := mw.move(record, false); err == nil {
			mw.t.Fatal("the move before did not stop")
		}
		return record
	}
	// again is partway's move run again after it stopped at at.
	again := func(at func(sendStatement) bool) func(*moveWorld) map[string]any {
		return func(mw *moveWorld) map[string]any { return stopped(mw, partwayRecord(address), at) }
	}
	const written = "what came before it is written, nothing after it"
	for _, tc := range []struct {
		name         string
		setup        func(*moveWorld) map[string]any // what came before, and the record moved; partway's alone when nil
		fails        func(sendStatement) bool
		dryRun, keys bool // keys: whether the keys were taken before the stop
		row, says    string
		wrote        bool
		writes       []string
	}{
		{"a read before the keys", nil, statement("query newsletterSignupById", false), false, false, "sign-up", "nothing is written", false, nil},
		{"a read under the keys", nil, statement("query newsletterSignupById", true), false, true, "sign-up", "nothing is written", false, nil},
		{"a read of a dry run", nil, statement("query recipientInAudienceByDigest", false), true, false, "mailbox", "nothing is written", false, nil},
		{"a write after the person's", nil, statement("mutation recordNewsletterSignup", true), false, true, "sign-up", written, true,
			[]string{"moveRecipient", "recordNewsletterSignup"}},
		{"the person's write after their opt-out", func(*moveWorld) map[string]any {
			return movedRecord(address, moveLongAgo, func(r map[string]any) {
				r["status"], r["unsubscribedAt"] = "unsubscribed", moveStamp(moveLongAgo.Add(48*time.Hour))
			})
		}, statement("mutation moveRecipient", true), false, true, "recipient", written, true, []string{"recordOrganizationSuppression", "moveRecipient"}},
		{"a write after the sign-up, run again", again(statement("mutation recordNewsletterSignup", true)),
			statement("mutation recordConsentGrant", true), false, true, "consent", written, true, []string{"recordNewsletterSignup", "recordConsentGrant"}},
		{"a run after a consent event, run again", again(statement("mutation recordConsentGrant", true)),
			statement("mutation moveJourneyEnrollment", true), false, true, "run", written, true, []string{"recordConsentGrant", "moveJourneyEnrollment"}},
		{"a run after a run, run again", again(statement("mutation moveJourneyEnrollment", true)),
			writeOf("moveJourneyEnrollment", "journeyId", "later"), false, true, "run", written, true, []string{"moveJourneyEnrollment", "moveJourneyEnrollment"}},
		{"a row's opt-out after another's, run again", func(mw *moveWorld) map[string]any {
			record := partwayRecord(address)
			mw.moved(record)
			mw.here("hand-1", address, "manual", "subscribed", moveLongAgo.Add(time.Hour))
			record["status"], record["unsubscribedAt"] = "unsubscribed", moveStamp(signupNow.Add(-time.Hour))
			return stopped(mw, record, statement("mutation setRecipientSubscription", true))
		}, writeOf("setRecipientSubscription", "recipientId", "hand-1"), false, true, "opt-out", written, true,
			[]string{"setRecipientSubscription", "setRecipientSubscription"}},
		{"a run a confirmation starts, after the person's write", func(mw *moveWorld) map[string]any {
			mw.formConfirmed("formed@example.test", signupNow)
			return lateConfirmerRecord(address, signupNow.Add(-5*time.Minute))
		}, statement("mutation enrollJourneyRecipient", true), false, true, "run", written, true,
			[]string{"moveRecipient", "recordNewsletterSignup", "recordConsentGrant", "enrollJourneyRecipient"}},
		{"a run after a run a confirmation starts, run again", func(mw *moveWorld) map[string]any {
			mw.formConfirmed("formed@example.test", signupNow)
			return stopped(mw, lateConfirmerRecord(address, signupNow.Add(-5*time.Minute)), statement("mutation enrollJourneyRecipient", true))
		}, statement("mutation moveJourneyEnrollment", true), false, true, "run", written, true,
			[]string{"enrollJourneyRecipient", "moveJourneyEnrollment"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mw := newMoveWorld(t)
			record := partwayRecord(address)
			if tc.setup != nil {
				record = tc.setup(mw)
			}
			events, writes, logs := len(mw.g.events()), len(mw.e.writes()), mw.logs.Len()
			mw.e.failWhen(tc.fails, errors.New("storage unavailable"))
			_, err := mw.move(record, tc.dryRun)
			if want := "campaigns: moving a person stopped at its " + tc.row + "; " + tc.says; err == nil || err.Error() != want {
				t.Fatalf("the move answered %v, want %q", err, want)
			}
			if taken := slices.ContainsFunc(mw.g.events()[events:], func(e string) bool { return strings.HasPrefix(e, "take ") }); taken != tc.keys {
				t.Errorf("the keys were taken: %t, want %t", taken, tc.keys)
			}
			if wrote := mw.writesSince(writes); !slices.Equal(wrote, tc.writes) {
				t.Errorf("the writes were %v, want %v", wrote, tc.writes)
			}
			want := fmt.Sprintf(`"msg":"campaigns: moving a person stopped","row":%q,"error":"failed","wrote":%t}`, tc.row, tc.wrote)
			if logged := mw.logs.String()[logs:]; !strings.Contains(logged, want) {
				t.Errorf("the log says %s, want %s", logged, want)
			}
		})
	}
}

// A move cut short between the person and their sign-up is finished by the
// person's own post of the form, which keeps its own sign-up: the next move
// writes what else is missing, and leaves the post's submission, sentence and
// revision as they are.
func TestACutShortMoveFinishedByAPostKeepsThePost(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "cut@example.test"
	signupID, own := moveIDs(address)
	joined := signupNow.Add(-48 * time.Hour)
	record := movedRecord(address, joined, func(r map[string]any) {
		r["status"], r["confirmedAt"] = "pending", ""
		r["signup"] = movedSignupRecord(joined, "pending")
		r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined, map[string]any{"nextAt": moveStamp(joined.Add(7 * 24 * time.Hour))})}
	})
	mw.e.failOnce("mutation recordNewsletterSignup", errors.New("the connection was lost"))
	if _, err := mw.move(record, false); err == nil || !strings.Contains(err.Error(), "stopped at its sign-up") {
		t.Fatalf("the cut short move answered %v", err)
	}
	ctx, args := storefrontPost(address)
	if _, err := mw.w.handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the person's post: %v", err)
	}
	posted := mw.e.row("newsletterSignup", signupID)
	if str(posted, "submissionId") != args["submissionId"] || str(posted, "consentText") != newsletterConsent ||
		!templateTime(posted["consentRevision"]).Equal(templateStored) || str(posted, "recipientId") != own {
		t.Fatalf("the post wrote the sign-up %v", posted)
	}
	n := len(mw.e.writes())
	answered(t, mw.moved(record), "completed", moveCounts{Runs: 1, Open: 1})
	if writes := mw.writesSince(n); !slices.Equal(writes, []string{"moveJourneyEnrollment"}) {
		t.Errorf("the move again wrote %v, want the run alone", writes)
	}
	if after := mw.e.row("newsletterSignup", signupID); !reflect.DeepEqual(after, posted) {
		t.Errorf("the sign-up is %v, want the post's %v", after, posted)
	}
}

// A moved person who never confirmed there, past their window, and posts the
// form here starts again: their moved welcome run says the membership ran out,
// the post renews it, and the next pass enrolls the new membership.
func TestAMovedPendingPersonWhoPostsTheFormIsRenewed(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "renewing@example.test"
	signupID, own := moveIDs(address)
	mw.moved(movedRecord(address, moveLongAgo, func(r map[string]any) {
		r["status"], r["confirmedAt"] = "pending", ""
		r["signup"] = movedSignupRecord(moveLongAgo, "pending")
		r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "exited", moveLongAgo, map[string]any{
			"exitReason": "not confirmed", "completedAt": moveStamp(moveLongAgo.Add(7 * 24 * time.Hour)),
		})}
	}))
	movedRun := journeyEnrollmentID("welcome", own, moveLongAgo)
	before := mw.e.row("journeyEnrollment", movedRun)
	ctx, args := storefrontPost(address)
	if _, err := mw.w.handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the post: %v", err)
	}
	person := mw.e.row("recipient", own)
	renewed := templateTime(person["joinedAt"])
	if str(person, "subscriptionStatus") != "pending" || !renewed.After(moveLongAgo) {
		t.Fatalf("after the post the person is %v, want them pending in a new membership", person)
	}
	if signup := mw.e.row("newsletterSignup", signupID); str(signup, "submissionId") != movedSubmission {
		t.Errorf("the post changed the moved sign-up to %v", signup)
	}
	mw.pass()
	newRun := journeyEnrollmentID("welcome", own, renewed)
	if run := mw.e.row("journeyEnrollment", newRun); run == nil || str(run, "ownerUserId") != stepOwner {
		t.Fatalf("the new membership's run is %v, want it enrolled as the automation's owner", run)
	}
	if after := mw.e.row("journeyEnrollment", movedRun); !reflect.DeepEqual(after, before) {
		t.Errorf("the moved run changed to %v", after)
	}
	if mw.posts(newRun, "confirm") != 1 || mw.m.postCount() != 1 {
		t.Errorf("the new membership's confirmation went %d times, %d POSTs in all; want once", mw.posts(newRun, "confirm"), mw.m.postCount())
	}
}

// A moved run that waits on a confirmation goes on without it on C4's step: a
// person who confirmed there moves on to the next step and is sent it, one who
// did not exits past the deadline, and the confirmation is never sent here.
func TestAMovedWaitingRunGoesOnWithoutItsConfirmation(t *testing.T) {
	joined := signupNow.Add(-10 * 24 * time.Hour)
	waiting := func(address, status string, change func(map[string]any)) map[string]any {
		return movedRecord(address, joined, func(r map[string]any) {
			r["status"] = status
			r["signup"] = movedSignupRecord(joined, "pending")
			r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined, map[string]any{"nextAt": moveStamp(signupNow.Add(-time.Minute))})}
			change(r)
		})
	}
	neverConfirmed := func(t *testing.T, mw *moveWorld, run string) {
		t.Helper()
		intent := singleSendIntent(singleSendReceiptID("owner-1", journeyRequestID(run, "confirm")))
		for _, call := range mw.m.callsTo("") {
			if call.message.IntentID == intent {
				t.Errorf("the sender was asked about the confirmation: %+v", call)
			}
		}
		if receipt := mw.e.row("singleSendReceipt", singleSendReceiptID("owner-1", journeyRequestID(run, "confirm"))); receipt != nil {
			t.Errorf("the confirmation has a receipt here: %v", receipt)
		}
	}
	t.Run("confirmed there", func(t *testing.T) {
		mw := newMoveWorld(t)
		const address = "confirmed@example.test"
		mw.moved(waiting(address, "subscribed", func(r map[string]any) { r["confirmedAt"] = moveStamp(moveActivated.Add(-time.Hour)) }))
		_, own := moveIDs(address)
		run := journeyEnrollmentID("welcome", own, joined)
		mw.pass()
		if row := mw.e.row("journeyEnrollment", run); str(row, "status") != "active" || str(row, "stepId") != "hello" || mw.m.postCount() != 0 {
			t.Fatalf("the moved run is %v after %d POSTs, want it at hello with nothing sent", row, mw.m.postCount())
		}
		mw.pass()
		if mw.posts(run, "hello") != 1 || mw.m.postCount() != 1 {
			t.Fatalf("hello went %d times, %d POSTs in all; want once", mw.posts(run, "hello"), mw.m.postCount())
		}
		neverConfirmed(t, mw, run)
	})
	t.Run("pending past the deadline", func(t *testing.T) {
		mw := newMoveWorld(t)
		const address = "unconfirmed@example.test"
		mw.moved(waiting(address, "pending", func(r map[string]any) { r["confirmedAt"] = "" }))
		_, own := moveIDs(address)
		run := journeyEnrollmentID("welcome", own, joined)
		mw.pass()
		if row := mw.e.row("journeyEnrollment", run); str(row, "status") != "exited" || str(row, "exitReason") != "not confirmed" {
			t.Fatalf("the moved run is %v, want it exited not confirmed", row)
		}
		if calls := mw.m.callsTo(""); len(calls) != 0 {
			t.Errorf("the sender was called: %v", calls)
		}
		neverConfirmed(t, mw, run)
	})
}

// A record's sign-up and suppression may each be null or absent alike: the
// person moves without them.
func TestASignupOrSuppressionMayBeNullOrAbsent(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"a null sign-up and no suppression": func(r map[string]any) { r["signup"] = nil; delete(r, "suppression") },
		"no sign-up and a null suppression": func(r map[string]any) { delete(r, "signup"); r["suppression"] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			answered(t, mw.moved(movedRecord("bare@example.test", moveLongAgo, change)), "moved", moveCounts{Recipients: 1})
		})
	}
}

// A newsletter saved again between the decision and the keys stops the move,
// and nothing is written: another audience, another owner, or the same one at
// a new revision, which can name another store.
func TestANewsletterChangedMeanwhileStopsTheMove(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"another revision": func(row map[string]any) {
			row["storeId"], row["createdAt"] = "v1:deployables:store:store-2", moveStamp(templateStored.Add(time.Second))
		},
		"another audience": func(row map[string]any) { row["audienceId"] = "v1:campaigns:audience:a2" },
		"another owner":    func(row map[string]any) { row["ownerUserId"] = "v1:identity:user:owner-2" },
	} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			reads := 0
			mw.e.after("query newsletterForSite", func(context.Context, string) {
				if reads++; reads == 1 {
					mw.e.change("newsletterBinding", newsletterID("s1"), change)
				}
			})
			_, err := mw.move(partwayRecord("meanwhile@example.test"), false)
			refusedAs(t, err, "This newsletter changed while the person was moved; run the move again.")
			if writes := mw.writesSince(0); len(writes) != 0 {
				t.Errorf("the move wrote %v", writes)
			}
		})
	}
}

// A person who confirmed there once later was on here, and is moved after
// someone confirmed on this instance's own form more than journeyEnrollLag
// after them, is enrolled in later by the move: the scan looks back from that
// confirmation less the lag, and never reaches them (ruling C9-F-6). The run is
// the one C4's enrollment writes, under the id the scan computes, as later's
// owner, with the move's keys held: at the first step, due now, triggered at
// their confirmation as stored. It is counted in runs and open; a dry run
// counts it and writes nothing, and moving again writes nothing more. Each of
// its steps then goes once, and their welcome once, whether the automations
// were on during the move or paused around it (ruling C9-F-1).
func TestAMovedLateConfirmerStartsWhatTheirConfirmationStarts(t *testing.T) {
	for name, paused := range map[string]bool{"automations on": false, "automations paused around the move": true} {
		t.Run(name, func(t *testing.T) {
			mw := newMoveWorld(t)
			const address = "late@example.test"
			_, own := moveIDs(address)
			confirmedHere := signupNow.Add(10 * time.Minute)
			mw.formConfirmed("formed@example.test", confirmedHere)
			moveAt := confirmedHere.Add(10 * time.Minute)
			mw.clock.to(moveAt)
			state := func(status string) {
				for _, id := range []string{"welcome", "later"} {
					mw.e.change("journey", id, func(row map[string]any) { row["status"] = status })
				}
			}
			if paused {
				state("paused")
			}
			confirmed := confirmedHere.Add(-5 * time.Minute)
			record := lateConfirmerRecord(address, confirmed)
			want := moveCounts{Recipients: 1, Signups: 1, Consents: 1, Runs: 2, Open: 2}
			n := len(mw.e.writes())
			dry, err := mw.move(record, true)
			if err != nil {
				t.Fatalf("the dry run: %v", err)
			}
			answered(t, dry, "moved", want)
			if wrote := mw.writesSince(n); len(wrote) != 0 {
				t.Fatalf("the dry run wrote %v", wrote)
			}
			answered(t, mw.moved(record), "moved", want)

			joined := templateTime(mw.e.row("recipient", own)["joinedAt"])
			run := journeyEnrollmentID("later", own, joined)
			var enrolled []sendStatement
			for _, s := range mw.e.writes()[n:] {
				if s.name == "enrollJourneyRecipient" {
					enrolled = append(enrolled, s)
				}
			}
			if len(enrolled) != 1 {
				t.Fatalf("the move enrolled %d times, want once in later", len(enrolled))
			}
			if want := map[string]any{
				"enrollmentId": run, "accountId": "v1:accounts:account:self", "journeyId": "later", "recipientId": own,
				"emailDigest": EmailDigest(address), "stepId": "rest-1", "enrolledAt": moveStamp(moveAt), "triggeredAt": moveStamp(confirmed),
			}; !maps.Equal(enrolled[0].args, want) {
				t.Errorf("the move enrolled with %v, want %v", enrolled[0].args, want)
			}
			keys := slices.Sorted(slices.Values([]string{journeyLock("later"), journeyLock("welcome"), newsletterLock("site", "s1"),
				newsletterLock("audience", "a1"), recipientLock(own), mailboxLock("self", address)}))
			if e := enrolled[0]; e.user != stepOwner || e.account != "self" || e.synthetic || !slices.Equal(e.held, keys) {
				t.Errorf("the enrollment was written as %q in %q (synthetic %v) holding %v, want as %q in self holding %v", e.user, e.account, e.synthetic, e.held, stepOwner, keys)
			}
			if row := mw.e.row("journeyEnrollment", run); integer(row, "stepIndex") != 0 || str(row, "status") != "active" || !templateTime(row["nextAt"]).Equal(moveAt) {
				t.Errorf("later's run is %v, want it at its first step, due now", row)
			}
			n = len(mw.e.writes())
			answered(t, mw.moved(record), "unchanged", moveCounts{})
			if wrote := mw.writesSince(n); len(wrote) != 0 {
				t.Errorf("moving again wrote %v", wrote)
			}

			if paused {
				posts := mw.m.postCount()
				mw.pass()
				if got := mw.m.postCount(); got != posts {
					t.Errorf("a pass while the automations are paused made %d POSTs", got-posts)
				}
				state("active")
			}
			for range 3 {
				mw.clock.later(time.Minute)
				mw.pass()
			}
			for range 3 {
				mw.clock.later(25 * time.Hour)
				mw.pass()
			}
			welcome := journeyEnrollmentID("welcome", own, joined)
			if one, two, hello, ask := mw.posts(run, "later-1"), mw.posts(run, "later-2"), mw.posts(welcome, "hello"), mw.posts(welcome, "confirm"); one != 1 || two != 1 || hello != 1 || ask != 0 {
				t.Errorf("later-1 went %d times, later-2 %d, hello %d and the confirmation %d; want each step once and no confirmation", one, two, hello, ask)
			}
			runs := 0
			for _, row := range mw.e.allRows("journeyEnrollment") {
				if bare(str(row, "recipientId")) == own {
					runs++
				}
			}
			if runs != 2 {
				t.Errorf("the moved person holds %d runs, want their welcome and later alone", runs)
			}
		})
	}
}

// The move enrolls nobody C4's scan would not, though each confirmed there
// before later's scan looks back from, past someone who confirmed here: a
// person whose record holds a run of later, completed or waiting; one who
// confirmed there before later was turned on here; one pending and one
// unsubscribed; and nobody in later archived, in later with no time it was
// turned on or with no owner, which the scan never runs, in later started by
// another audience's confirmation, or in welcome, which a join starts. Each
// moves with the record's runs alone.
func TestTheMoveEnrollsNobodyTheScanWouldNot(t *testing.T) {
	const address = "not-enrolled@example.test"
	after := signupNow.Add(-5 * time.Minute) // later looks back from signupNow less journeyEnrollLag
	later := func(change func(map[string]any)) func(*moveWorld) {
		return func(mw *moveWorld) { mw.e.change("journey", "later", change) }
	}
	for _, tc := range []struct {
		name      string
		confirmed time.Time
		change    func(map[string]any) // the record
		world     func(*moveWorld)
	}{
		{"a run of later, completed", after, func(r map[string]any) {
			r["runs"] = append(r["runs"].([]any), movedRunRecord("later", "", 4, "completed", after, map[string]any{"completedAt": moveStamp(signupNow.Add(-time.Minute))}))
		}, nil},
		{"a run of later, waiting", after, func(r map[string]any) {
			r["runs"] = append(r["runs"].([]any), movedRunRecord("later", "rest-1", 0, "waiting", after, map[string]any{"nextAt": moveStamp(signupNow.Add(time.Hour))}))
		}, nil},
		{"confirmed before later was turned on", moveActivated.Add(-time.Minute), nil, nil},
		{"pending", after, func(r map[string]any) { r["status"] = "pending" }, nil},
		{"unsubscribed", after, func(r map[string]any) {
			r["status"], r["unsubscribedAt"] = "unsubscribed", moveStamp(after.Add(time.Minute))
		}, nil},
		{"later archived", after, nil, later(func(row map[string]any) { row["status"] = "archived" })},
		{"later with no time it was turned on", after, nil, later(func(row map[string]any) { delete(row, "activatedAt") })},
		{"later with no owner", after, nil, later(func(row map[string]any) { row["ownerUserId"] = "" })},
		{"later started in another audience", after, nil, later(func(row map[string]any) {
			row["trigger"] = map[string]any{"kind": "confirmed", "audienceId": "a2"}
		})},
		{"no run of welcome, which a join starts", after, func(r map[string]any) { r["runs"] = []any{} },
			later(func(row map[string]any) { row["status"] = "archived" })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mw := newMoveWorld(t)
			mw.formConfirmed("formed@example.test", signupNow)
			if tc.world != nil {
				tc.world(mw)
			}
			record := lateConfirmerRecord(address, tc.confirmed)
			if tc.change != nil {
				tc.change(record)
			}
			got := mw.moved(record)
			if runs := len(record["runs"].([]any)); got["runs"] != float64(runs) {
				t.Errorf("the move counted %v runs, want the record's %d", got["runs"], runs)
			}
			_, own := moveIDs(address)
			if enrolled := mw.enrollmentsOf(own); len(enrolled) != 0 {
				t.Errorf("the person was enrolled in %v, want nothing", enrolled)
			}
		})
	}
}

// A page of the organization's automations that comes back full can hide one
// a confirmation starts: the move stops at its automation before any key, and
// nothing is written.
func TestAFullPageOfAutomationsStopsTheMove(t *testing.T) {
	mw := newMoveWorld(t)
	for i := range journeysPage {
		mw.e.setRow("journey", storedJourneyRow(fmt.Sprintf("auto-%02d", i), "self", "active", map[string]any{"activatedAt": moveStamp(moveActivated)}))
	}
	_, err := mw.move(partwayRecord("full@example.test"), false)
	if err == nil || err.Error() != "campaigns: moving a person stopped at its automation; nothing is written" {
		t.Fatalf("the move answered %v", err)
	}
	if asked := mw.g.events(); len(asked) != 0 {
		t.Errorf("the gate was asked %v, want no key", asked)
	}
	if writes := mw.writesSince(0); len(writes) != 0 {
		t.Errorf("the move wrote %v", writes)
	}
	if logged := mw.logs.String(); !strings.Contains(logged, `"msg":"campaigns: moving a person stopped","row":"automation","error":"failed","wrote":false}`) {
		t.Errorf("the log says %s, want the stop at the automation, with nothing written", logged)
	}
}

// An automation a confirmation starts, turned on between the decision and the
// keys, stops the move, and nothing is written: the move holds no key of it.
func TestAnAutomationTurnedOnMeanwhileStopsTheMove(t *testing.T) {
	mw := newMoveWorld(t)
	reads := 0
	mw.e.after("query journeys", func(context.Context, string) {
		if reads++; reads == 1 {
			mw.e.setRow("journey", storedJourneyRow("again", "self", "active", map[string]any{
				"trigger": map[string]any{"kind": "confirmed", "audienceId": "a1"}, "steps": []any{sendStep("again-1", "t1", "snd1")},
				"activatedAt": moveStamp(signupNow),
			}))
		}
	})
	_, err := mw.move(partwayRecord("meanwhile@example.test"), false)
	refusedAs(t, err, "This newsletter changed while the person was moved; run the move again.")
	if writes := mw.writesSince(0); len(writes) != 0 {
		t.Errorf("the move wrote %v", writes)
	}
}

// Someone who confirmed on this instance's own form while the automations were
// paused for a move, and waits for a pass, is enrolled in later once they are
// on again, though the move carried a late confirmer who confirmed there after
// them: the scan still reaches that confirmer, so the move leaves them to it
// and writes no run whose trigger would carry the scan's look-back past the one
// waiting (ruling C9-F-6a). The next passes enroll both, each once.
func TestAPausedOwnFormConfirmationIsEnrolledAfterAMove(t *testing.T) {
	mw := newMoveWorld(t)
	mw.formConfirmed("first@example.test", signupNow.Add(2*time.Minute))
	const waitedAddress, address = "waited@example.test", "late@example.test"
	_, waited := moveIDs(waitedAddress)
	_, own := moveIDs(address)
	// waited joins here and is sent the confirmation before the pause, and
	// confirms during it.
	mw.clock.to(signupNow.Add(3 * time.Minute))
	mw.here(waited, waitedAddress, "signup", "pending", signupNow.Add(3*time.Minute))
	mw.pass()
	state := func(status string) {
		for _, id := range []string{"welcome", "later"} {
			mw.e.change("journey", id, func(row map[string]any) { row["status"] = status })
		}
	}
	state("paused")
	mw.clock.to(signupNow.Add(6 * time.Minute))
	if err := mw.w.store.ConfirmRecipient(ownerActorContext(context.Background(), "owner-1", "self"), waited, signupNow.Add(6*time.Minute)); err != nil {
		t.Fatalf("waited's confirmation: %v", err)
	}
	// The late confirmer, who confirmed there four minutes after waited, moves
	// while the automations are paused.
	mw.clock.to(signupNow.Add(20 * time.Minute))
	answered(t, mw.moved(lateConfirmerRecord(address, signupNow.Add(10*time.Minute))), "moved", moveCounts{Recipients: 1, Signups: 1, Consents: 1, Runs: 1, Open: 1})
	state("active")
	for range 3 {
		mw.clock.later(time.Minute)
		mw.pass()
	}
	for _, tc := range []struct {
		name, id string
		want     []string
	}{
		{"waited", waited, []string{"welcome", "later"}},
		{"the late confirmer", own, []string{"later"}},
	} {
		if got := mw.enrollmentsOf(tc.id); !slices.Equal(got, tc.want) {
			t.Errorf("%s was enrolled in %v, want %v, each once", tc.name, got, tc.want)
		}
	}
}

// A late confirmer the scan still reaches, who confirmed there exactly where
// later's scan looks back from, gets no run of later from the move, and the
// next pass enrolls them, once, triggered at their confirmation.
func TestALateConfirmerTheScanStillReachesIsLeftToIt(t *testing.T) {
	mw := newMoveWorld(t)
	confirmedHere := signupNow.Add(10 * time.Minute)
	mw.formConfirmed("formed@example.test", confirmedHere)
	mw.clock.to(confirmedHere.Add(10 * time.Minute))
	const address = "inside@example.test"
	_, own := moveIDs(address)
	confirmed := confirmedHere.Add(-journeyEnrollLag)
	answered(t, mw.moved(lateConfirmerRecord(address, confirmed)), "moved", moveCounts{Recipients: 1, Signups: 1, Consents: 1, Runs: 1, Open: 1})
	if enrolled := mw.enrollmentsOf(own); len(enrolled) != 0 {
		t.Fatalf("the move enrolled the person in %v, want nothing", enrolled)
	}
	mw.clock.later(time.Minute)
	mw.pass()
	joined := templateTime(mw.e.row("recipient", own)["joinedAt"])
	run := mw.e.row("journeyEnrollment", journeyEnrollmentID("later", own, joined))
	if enrolled := mw.enrollmentsOf(own); !slices.Equal(enrolled, []string{"later"}) || !templateTime(run["triggeredAt"]).Equal(confirmed) {
		t.Errorf("after a pass the person was enrolled in %v, later's run triggered at %q; want later once, at %s",
			enrolled, str(run, "triggeredAt"), moveStamp(confirmed))
	}
}

// A person the move opts out enters nothing a confirmation starts: their row
// here, subscribed and confirmed where later's scan no longer looks, takes the
// opt-out the record made there since, and no run of later is written.
func TestAPersonTheMoveOptsOutStartsNothing(t *testing.T) {
	mw := newMoveWorld(t)
	mw.formConfirmed("formed@example.test", signupNow)
	const address = "opting-out@example.test"
	_, own := moveIDs(address)
	record := movedRecord(address, moveLongAgo, func(r map[string]any) { r["status"], r["confirmedAt"] = "pending", "" })
	mw.moved(record)
	if err := mw.w.store.ConfirmRecipient(ownerActorContext(context.Background(), "owner-1", "self"), own, signupNow.Add(-5*time.Minute)); err != nil {
		t.Fatalf("the confirmation here: %v", err)
	}
	record["status"], record["unsubscribedAt"] = "unsubscribed", moveStamp(signupNow.Add(-time.Minute))
	answered(t, mw.moved(record), "unchanged", moveCounts{OptOuts: 1})
	if enrolled := mw.enrollmentsOf(own); len(enrolled) != 0 {
		t.Errorf("the person was enrolled in %v, want nothing", enrolled)
	}
}

// A pass of the drain while the move holds its keys takes no automation's key,
// so it enrolls nobody between the person's write and their runs': each of the
// person's runs, both of which the scans would reach, is written once, by the
// move, and a pass after the move adds none.
func TestAPassWhileTheMoveHoldsItsKeysEnrollsNobody(t *testing.T) {
	mw := newMoveWorld(t)
	mw.g.wait = 50 * time.Millisecond
	const address = "between@example.test"
	_, own := moveIDs(address)
	joined := moveActivated.Add(time.Second)
	confirmed := joined.Add(time.Second)
	record := movedRecord(address, joined, func(r map[string]any) {
		r["confirmedAt"] = moveStamp(confirmed)
		r["runs"] = []any{
			movedRunRecord("welcome", "", 2, "completed", joined, map[string]any{"completedAt": moveStamp(confirmed)}),
			movedRunRecord("later", "later-2", 3, "active", confirmed, map[string]any{"nextAt": moveStamp(signupNow.Add(time.Hour))}),
		}
	})
	ran := false
	var during error
	mw.e.after("mutation moveRecipient", func(context.Context, string) {
		if ran {
			return
		}
		ran = true
		instance, err := asInstance(scheduled(), "journeys")
		if err == nil {
			_, err = mw.w.drainJourneys(instance)
		}
		during = err
	})
	events := len(mw.g.events())
	mw.moved(record)
	if !ran || during != nil {
		t.Fatalf("a pass during the move ran %v: %v", ran, during)
	}
	busy := 0
	for _, e := range mw.g.events()[events:] {
		if strings.HasPrefix(e, "busy ") {
			busy++
		}
	}
	if busy != 2 {
		t.Errorf("the pass during the move was kept from %d automations, want both", busy)
	}
	mw.pass()
	for _, journey := range []string{"welcome", "later"} {
		id := journeyEnrollmentID(journey, own, joined)
		var writers []string
		for _, s := range mw.e.writes() {
			if bare(str(s.args, "enrollmentId")) == id {
				writers = append(writers, s.name)
			}
		}
		if !slices.Equal(writers, []string{"moveJourneyEnrollment"}) {
			t.Errorf("%s's run was written by %v, want the move alone", journey, writers)
		}
	}
}

// Without the original sign-up and a grant, a status alone cannot
// confirm an existing pending row or start an automation.
func TestAConfirmationThereStartsNothingForARowHereStillPending(t *testing.T) {
	mw := newMoveWorld(t)
	mw.formConfirmed("formed@example.test", signupNow)
	const address = "still-pending@example.test"
	_, own := moveIDs(address)
	record := movedRecord(address, moveLongAgo, func(r map[string]any) { r["status"], r["confirmedAt"] = "pending", "" })
	mw.moved(record)
	record["status"], record["confirmedAt"] = "subscribed", moveStamp(signupNow.Add(-5*time.Minute))
	answered(t, mw.moved(record), "unchanged", moveCounts{Differs: 1})
	if enrolled := mw.enrollmentsOf(own); len(enrolled) != 0 {
		t.Errorf("the person was enrolled in %v, want nothing", enrolled)
	}
}

// An unexpired confirmation can be carried as a waiting run. A repeat form
// post while it waits is a duplicate. If the person then confirms at the
// source, replaying the export must recognize that confirmation exactly once.
func TestMovingAWaitingMembershipBeforeALateSourceConfirmation(t *testing.T) {
	mw := newMoveWorld(t)
	const address = "waiting@example.test"
	joined := signupNow.Add(-3 * 24 * time.Hour)
	_, own := moveIDs(address)
	run := journeyEnrollmentID("welcome", own, joined)
	record := movedRecord(address, joined, func(r map[string]any) {
		r["status"], r["confirmedAt"] = "pending", ""
		r["signup"] = movedSignupRecord(joined, "pending")
		r["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined,
			map[string]any{"nextAt": moveStamp(joined.Add(7 * 24 * time.Hour))})}
	})
	answered(t, mw.moved(record), "moved", moveCounts{Recipients: 1, Signups: 1, Runs: 1, Open: 1})
	answered(t, mw.moved(record), "unchanged", moveCounts{})
	checkWaiting := func() {
		t.Helper()
		mw.pass()
		person := mw.e.row("recipient", own)
		if str(person, "subscriptionStatus") != "pending" || !templateTime(person["joinedAt"]).Equal(joined) {
			t.Fatal("expected the original pending membership")
		}
		if str(mw.e.row("journeyEnrollment", run), "status") != "waiting" || mw.m.postCount() != 0 {
			t.Fatal("expected the original waiting step and no delivery")
		}
	}
	checkWaiting()
	ctx, args := storefrontPost(address)
	if _, err := mw.w.handleSubscribe(ctx, args, 0); err != nil {
		t.Fatal(err)
	}
	checkWaiting()
	confirmed := signupNow.Add(-time.Minute)
	record["status"], record["confirmedAt"] = "subscribed", moveStamp(confirmed)
	record["consent"] = []any{map[string]any{"kind": "grant", "occurredAt": moveStamp(confirmed)}}
	record["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined,
		map[string]any{"nextAt": moveStamp(confirmed)})}
	answered(t, mw.moved(record), "completed", moveCounts{Consents: 1})
	answered(t, mw.moved(record), "unchanged", moveCounts{})
	person := mw.e.row("recipient", own)
	if str(person, "subscriptionStatus") != "subscribed" || !templateTime(person["confirmedAt"]).Equal(confirmed) {
		t.Fatal("missing source confirmation or wrong time")
	}
	if next := mw.e.row("journeyEnrollment", run); str(next, "status") != "waiting" || !templateTime(next["nextAt"]).Equal(confirmed) || mw.m.postCount() != 0 {
		t.Fatal("the existing wait should be due without any send")
	}
}

// A wait lasts seven days. The link can still be used after that wait, and
// the next transfer can arrive even later.
func TestReplayOfAnImportedConfirmation(t *testing.T) {
	const address = "replay@example.test"
	_, recipient := moveIDs(address)
	for _, tc := range []string{"expired wait", "interrupted wait", "interrupted status", "no grant", "withdrawn", "suppressed", "renewed", "wrong terms", "expired link", "future", "local unsubscribe"} {
		t.Run(tc, func(t *testing.T) {
			mw := newMoveWorld(t)
			joined := signupNow.Add(-40 * 24 * time.Hour)
			confirmed := joined.Add(10 * 24 * time.Hour)
			if tc == "future" {
				joined = signupNow.Add(-10 * 24 * time.Hour)
				confirmed = signupNow.Add(time.Minute)
			}
			run := journeyEnrollmentID("welcome", recipient, joined)
			r := movedRecord(address, joined, func(p map[string]any) {
				p["status"], p["confirmedAt"] = "pending", ""
				p["signup"] = movedSignupRecord(joined.Add(-time.Second), "none")
				p["runs"] = []any{movedRunRecord("welcome", "confirm", 0, "waiting", joined, map[string]any{"nextAt": moveStamp(joined.Add(7 * 24 * time.Hour))})}
			})
			mw.moved(r)
			mw.pass()
			if str(mw.e.row("journeyEnrollment", run), "exitReason") != "not confirmed" {
				t.Fatal("wait should have elapsed")
			}
			if tc == "expired link" {
				confirmed = joined.Add(confirmLinkLifetime)
			}
			r["status"], r["confirmedAt"] = "subscribed", moveStamp(confirmed)
			grant := map[string]any{"kind": "grant", "occurredAt": moveStamp(confirmed.Add(-time.Second))}
			r["consent"] = []any{grant}
			want := "pending"
			switch tc {
			case "no grant":
				r["consent"] = []any{}
			case "withdrawn":
				r["consent"] = []any{grant, map[string]any{"kind": "withdraw", "occurredAt": moveStamp(confirmed.Add(time.Second))}}
			case "suppressed":
				mw.e.setOrganizationOptOut("self", address, "manual")
			case "wrong terms":
				r["signup"].(map[string]any)["consentText"] = "A different pledge."
			case "renewed", "local unsubscribe":
				row := mw.e.row("recipient", recipient)
				if tc == "renewed" {
					row["joinedAt"] = moveStamp(signupNow.Add(-time.Hour))
				} else {
					want = "unsubscribed"
					row["subscriptionStatus"] = want
					row["unsubscribedAt"] = moveStamp(signupNow.Add(-time.Hour))
				}
				mw.e.setRow("recipient", row)
			case "expired wait", "interrupted wait", "interrupted status":
				want = "subscribed"
				dry, err := mw.move(r, true)
				if err != nil || dry["outcome"] != "completed" || str(mw.e.row("recipient", recipient), "subscriptionStatus") != "pending" {
					t.Fatal("dry run must plan without confirming")
				}
				if tc != "expired wait" {
					mutation := "advanceJourneyEnrollment"
					if tc == "interrupted status" {
						mutation = "confirmRecipientSubscription"
					}
					mw.e.failOnce("mutation "+mutation, errors.New("interrupted"))
					if _, err := mw.move(r, false); err == nil {
						t.Fatal("expected interruption")
					}
				}
			}
			mw.moved(r)
			if got := str(mw.e.row("recipient", recipient), "subscriptionStatus"); got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
			row := mw.e.row("journeyEnrollment", run)
			if want == "subscribed" {
				if str(row, "status") != "active" || str(row, "stepId") != "hello" {
					t.Fatal("must continue after confirmation")
				}
			} else if str(row, "status") != "exited" {
				t.Fatal("must leave wait alone")
			}
			before := len(mw.e.writes())
			mw.moved(r)
			if len(mw.e.writes()) != before || mw.m.postCount() != 0 {
				t.Fatal("repeat wrote again or move attempted delivery")
			}
		})
	}
}
