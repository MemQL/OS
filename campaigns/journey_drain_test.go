package campaigns

// journey_drain_test.go -- a pass of the drain (drainJourneys), on the step
// world of journey_step_test.go: the automation j1 of self, owned by owner-1,
// now starting when somebody joins the audience a1, turned on at
// drainActivated. A pass retires the archived automations, enrolls the people
// who joined each automation that is on, and takes each due run one step, as
// the schedule's sweep runs it (handleJourneySweep).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/MemQL/OS/email"
)

// drainActivated is when the drain world's j1 was turned on: before any of
// its people joined.
var drainActivated = stepJoined.Add(-time.Hour)

// newDrainWorld is a step world whose j1 starts when somebody joins a1, and
// was turned on at drainActivated. r1's run is due at welcome, as in every
// step world.
func newDrainWorld(t *testing.T) *stepWorld {
	t.Helper()
	st := newStepWorld(t)
	st.e.change("journey", "j1", func(row map[string]any) {
		row["trigger"] = map[string]any{"kind": "joined", "audienceId": "a1"}
		row["activatedAt"] = drainActivated.Format(time.RFC3339Nano)
	})
	return st
}

// joined adds the person recipient of self at address to a1, in the status
// given, their membership begun at when; nobody has enrolled them.
func (st *stepWorld) joined(recipient, address, status string, when time.Time) {
	person := sendRecipientRow(recipient, "self", address, status)
	person["audienceId"], person["joinedAt"] = "a1", when.Format(time.RFC3339Nano)
	st.e.setRow("recipient", person)
}

// scheduled is the context the schedule runs the sweep on: the schedule's
// system actor, with internal origin.
func scheduled() context.Context {
	return auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(context.Background(), "email-journeys-schedule"))
}

// pass runs one pass of the drain on w, as the sweep runs it: as the
// instance.
func (st *stepWorld) pass(w *Worker) (sweepCounts, error) {
	st.t.Helper()
	instance, err := asInstance(scheduled(), "journeys")
	if err != nil {
		st.t.Fatal(err)
	}
	return w.drainJourneys(instance)
}

// passed is a pass on the world's first worker that must succeed.
func (st *stepWorld) passed() sweepCounts {
	st.t.Helper()
	counts, err := st.pass(st.w)
	if err != nil {
		st.t.Fatalf("a pass of the drain: %v", err)
	}
	return counts
}

// scanOf accepts the statements of the query name about the automation
// journey.
func scanOf(name, journey string) func(sendStatement) bool {
	return func(s sendStatement) bool { return s.name == name && bare(str(s.args, "journeyId")) == journey }
}

// sweepAnswer is a sweep's answer.
func sweepAnswer(t *testing.T, ctx context.Context, w *Worker) map[string]any {
	t.Helper()
	nodes, err := w.handleJourneySweep(ctx, nil, 0)
	if err != nil {
		t.Fatalf("the sweep: %v", err)
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignJourneySweep" {
		t.Fatalf("the sweep answered %+v, want one campaignJourneySweep node", nodes)
	}
	var out map[string]any
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The sweep is the schedule's alone: anybody else is refused before anything
// is read, the instance's owner and a synthetic actor without internal origin
// too.
func TestJourneySweepRefusesCallers(t *testing.T) {
	st := newDrainWorld(t)
	owner := auth.ContextWithInternalOrigin(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: stepOwner, Role: auth.RoleOwner}))
	for name, ctx := range map[string]context.Context{
		"no access":                                 context.Background(),
		"the owner, with internal origin":           owner,
		"a synthetic actor without internal origin": auth.ContextWithSystemActor(context.Background(), "email-journeys-schedule"),
	} {
		_, err := st.w.handleJourneySweep(ctx, nil, 0)
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "running email journeys requires the schedule") {
			t.Errorf("%s: the sweep answered %v, want it refused as the schedule's", name, err)
		}
	}
	if ran := st.e.statements(""); len(ran) != 0 {
		t.Fatalf("a refused sweep read or wrote: %v", ran)
	}
	if got := sweepAnswer(t, scheduled(), st.w); !maps.Equal(got, map[string]any{"retiring": float64(0), "active": float64(1), "failed": float64(0)}) {
		t.Errorf("the schedule's sweep answered %v, want {retiring: 0, active: 1, failed: 0}", got)
	}
}

// Nobody who joined while an automation was off is enrolled, even when a scan
// names them; one who joined after it was turned on is enrolled once, as the
// automation's owner and with its key held, and the next pass looks back from
// that newest enrollment's trigger less 2 minutes.
func TestNobodyWhoJoinedWhileAJourneyWasOffIsEnrolled(t *testing.T) {
	st := newDrainWorld(t)
	activated := stepStart.Add(-30 * time.Minute)
	st.e.change("journey", "j1", func(row map[string]any) { row["activatedAt"] = activated.Format(time.RFC3339Nano) })
	// late joined long enough after j1 was turned on that the next pass's look
	// back, never before that, is late's trigger less journeyEnrollLag.
	early, late := activated.Add(-time.Minute), activated.Add(5*time.Minute)
	st.joined("early", "early@example.test", "subscribed", early)
	st.joined("late", "late@example.test", "pending", late)
	// The first pass's scan names both.
	st.e.answerPages(func(s sendStatement) bool { return s.name == "audienceJoinersSince" }, fakeAnswer{rows: []map[string]any{
		st.e.row("recipient", "early"), st.e.row("recipient", "late"),
	}})
	st.passed()
	enrolled := st.e.statements("mutation enrollJourneyRecipient")
	if len(enrolled) != 1 {
		t.Fatalf("%d enrollments, want late's alone: %v", len(enrolled), enrolled)
	}
	got := enrolled[0]
	want := map[string]any{
		"enrollmentId": journeyEnrollmentID("j1", "late", late), "journeyId": "j1", "recipientId": "late", "accountId": "v1:accounts:account:self",
		"emailDigest": EmailDigest("late@example.test"), "stepId": "welcome", "enrolledAt": stepStart.Format(time.RFC3339Nano), "triggeredAt": late.Format(time.RFC3339Nano),
	}
	if !maps.Equal(got.args, want) {
		t.Errorf("late was enrolled with %v, want %v", got.args, want)
	}
	if got.user != stepOwner || got.synthetic || !slices.Contains(got.held, journeyLock("j1")) {
		t.Errorf("late was enrolled as %q (synthetic %v) holding %v, want as %s with j1's key held", got.user, got.synthetic, got.held, stepOwner)
	}
	if row := st.e.row("journeyEnrollment", journeyEnrollmentID("j1", "late", late)); str(row, "ownerUserId") != stepOwner {
		t.Errorf("late's run is %v, want it owner-1's", row)
	}
	if run := st.e.row("journeyEnrollment", journeyEnrollmentID("j1", "early", early)); run != nil {
		t.Errorf("early, who joined while j1 was off, has the run %v", run)
	}
	// The next pass enrolls nobody again, and looks back from late's trigger
	// less 2 minutes.
	scans := len(st.e.statements("query audienceJoinersSince"))
	st.passed()
	if again := st.e.statements("mutation enrollJourneyRecipient"); len(again) != 1 {
		t.Errorf("the next pass enrolled again: %v", again[1:])
	}
	next := st.e.statements("query audienceJoinersSince")[scans]
	if since := templateTime(next.args["since"]); !since.Equal(late.Add(-journeyEnrollLag)) {
		t.Errorf("the next pass looked back to %s, want %s", since, late.Add(-journeyEnrollLag))
	}
}

// An automation that names no owner enrolls nobody and steps nobody: an
// enrollment borrows the owner, and borrowing nobody would write as the
// instance.
func TestAJourneyWithNoOwnerEnrollsNobody(t *testing.T) {
	st := newDrainWorld(t)
	st.e.change("journey", "j1", func(row map[string]any) { row["ownerUserId"] = "" })
	st.joined("late", "late@example.test", "subscribed", stepStart.Add(-time.Minute))
	if counts := st.passed(); counts != (sweepCounts{Active: 1}) {
		t.Errorf("the pass counted %+v, want j1 taken and nothing failed", counts)
	}
	if writes := st.e.writes(); len(writes) != 0 {
		t.Errorf("the pass wrote %v", writes)
	}
	if n := st.m.postCount(); n != 0 {
		t.Errorf("%d POSTs, want none", n)
	}
}

// Each scan of a pass is bounded: with pages of 2, of twelve due runs a pass
// takes ten and the next the other two. The people who joined are read to the
// end, whatever their pages. A scan that repeats a cursor stops its
// automation with the sentence, and the next automation still runs.
func TestEachScanIsBoundedAPass(t *testing.T) {
	t.Run("due runs", func(t *testing.T) {
		st := newDrainWorld(t)
		var runs []map[string]any
		for i := range 12 {
			id := string(rune('a'+i)) + "-person"
			runs = append(runs, st.e.row("journeyEnrollment", st.enroll(id, id+"@example.test", "subscribed")))
		}
		var pages []fakeAnswer
		for i := 0; i < 10; i += 2 {
			pages = append(pages, fakeAnswer{rows: runs[i : i+2], hasMore: true, cursor: "page-" + string(rune('1'+i/2))})
		}
		pages = append(pages, fakeAnswer{rows: runs[10:]})
		st.e.answerPages(scanOf("dueEnrollmentsForJourney", "j1"), pages...)
		st.passed()
		if n, scans := st.m.postCount(), len(st.e.statements("query dueEnrollmentsForJourney")); n != 10 || scans != 5 {
			t.Fatalf("the first pass made %d POSTs over %d pages, want 10 over 5", n, scans)
		}
		st.passed()
		if n, scans := st.m.postCount(), len(st.e.statements("query dueEnrollmentsForJourney")); n != 12 || scans != 6 {
			t.Fatalf("after the next pass, %d POSTs over %d pages, want 12 over 6", n, scans)
		}
	})
	t.Run("the people who joined", func(t *testing.T) {
		st := newDrainWorld(t)
		var pages []fakeAnswer
		for i := range 7 {
			id := string(rune('a'+i)) + "-joiner"
			st.joined(id, id+"@example.test", "subscribed", stepStart.Add(-time.Minute))
			pages = append(pages, fakeAnswer{rows: []map[string]any{st.e.row("recipient", id)}, hasMore: i < 6, cursor: "page-" + string(rune('1'+i))})
		}
		pages[6].cursor = ""
		st.e.answerPages(func(s sendStatement) bool { return s.name == "audienceJoinersSince" }, pages...)
		st.passed()
		if n := len(st.e.statements("mutation enrollJourneyRecipient")); n != 7 {
			t.Fatalf("%d of the 7 people who joined, over 7 pages, were enrolled in one pass, want all", n)
		}
	})
	t.Run("a repeated cursor", func(t *testing.T) {
		st := newDrainWorld(t)
		var logged bytes.Buffer
		st.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
		// j2, after j1 in the scan, sends welcome; r2's run of it is due.
		st.e.setRow("journey", storedJourneyRow("j2", "self", "active", map[string]any{
			"trigger": map[string]any{"kind": "joined", "audienceId": "a2"}, "activatedAt": drainActivated.Format(time.RFC3339Nano),
			"steps": []any{sendStep("welcome", "t1", "snd1")},
		}))
		r2 := sendRecipientRow("r2", "self", "r2@example.test", "subscribed")
		r2["joinedAt"] = stepJoined.Format(time.RFC3339Nano)
		st.e.setRow("recipient", r2)
		j2run := journeyEnrollmentID("j2", "r2", stepJoined)
		st.e.setRow("journeyEnrollment", enrollmentRow(j2run, "self", "j2", "r2", "active", map[string]any{
			"journeyId": "j2", "recipientId": "r2", "emailDigest": EmailDigest("r2@example.test"), "stepId": "welcome",
			"nextAt": stepStart.Format(time.RFC3339Nano),
		}))
		// j1's due scan names r1's run, then says the same cursor again.
		st.e.answerPages(scanOf("dueEnrollmentsForJourney", "j1"),
			fakeAnswer{rows: []map[string]any{st.runRow()}, hasMore: true, cursor: "again"},
			fakeAnswer{hasMore: true, cursor: "again"})
		if counts := st.passed(); counts != (sweepCounts{Active: 2, Failed: 1}) {
			t.Errorf("the pass counted %+v, want both automations taken and j1 failed", counts)
		}
		if !strings.Contains(logged.String(), `msg="campaigns: an automation's pass failed" journey=j1 error=failed`) {
			t.Errorf("the node logged %q, want j1's failure, by its class", logged.String())
		}
		// The class says only that j1 failed; its scan says why: it stopped
		// at the page that named the cursor again.
		j1Scans := 0
		for _, s := range st.e.statements("query dueEnrollmentsForJourney") {
			if scanOf("dueEnrollmentsForJourney", "j1")(s) {
				j1Scans++
			}
		}
		if j1Scans != 2 {
			t.Errorf("j1's due runs were scanned %d times, want twice: the scan stops at the cursor it was given before", j1Scans)
		}
		if rec := st.m.record(singleSendIntent(singleSendReceiptID("owner-1", journeyRequestID(j2run, "welcome")))); rec.posts != 1 {
			t.Errorf("j2's run was POSTed %d times, want once: the next automation still runs", rec.posts)
		}
	})
}

// An archived automation's open runs leave it, exited automation retired, and
// the automation is marked retired; its closed runs stay as they are, even
// one a stale page names as open, and a second pass writes nothing.
func TestArchivingRetiresOpenEnrollments(t *testing.T) {
	st := newDrainWorld(t)
	waiting := st.enroll("r2", "r2@example.test", "pending")
	done := st.enroll("r3", "r3@example.test", "subscribed")
	failed := st.enroll("r4", "r4@example.test", "subscribed")
	st.e.change("journeyEnrollment", waiting, func(row map[string]any) { row["status"], row["lastError"] = "waiting", "an earlier error" })
	st.e.change("journeyEnrollment", done, func(row map[string]any) { row["status"] = "completed" })
	st.e.change("journeyEnrollment", failed, func(row map[string]any) { row["status"], row["attempts"] = "failed", 3 })
	closed := map[string]map[string]any{done: st.e.row("journeyEnrollment", done), failed: st.e.row("journeyEnrollment", failed)}
	st.setStatus("archived")
	// The first page of open runs is stale: it names the completed run as it
	// was while open. Each run is read again under the key, and it is left.
	stale := st.e.row("journeyEnrollment", done)
	stale["status"] = "active"
	st.e.answerPages(scanOf("openEnrollmentsForJourney", "j1"), fakeAnswer{rows: []map[string]any{st.runRow(), st.e.row("journeyEnrollment", waiting), stale}})
	if counts := st.passed(); counts != (sweepCounts{Retiring: 1}) {
		t.Errorf("the pass counted %+v, want j1 read to retire", counts)
	}
	for _, id := range []string{st.run, waiting} {
		row := st.e.row("journeyEnrollment", id)
		if str(row, "status") != "exited" || str(row, "exitReason") != "automation retired" || !templateTime(row["completedAt"]).Equal(stepStart) {
			t.Errorf("the open run %s is %v, want it exited automation retired now", id, row)
		}
	}
	if row := st.e.row("journeyEnrollment", waiting); str(row, "lastError") != "an earlier error" {
		t.Errorf("the retired run says %q, want its error kept", str(row, "lastError"))
	}
	for id, was := range closed {
		if row := st.e.row("journeyEnrollment", id); !maps.Equal(row, was) {
			t.Errorf("the closed run %s became %v", id, row)
		}
	}
	if retired := templateTime(st.automation()["retiredAt"]); !retired.Equal(stepStart) {
		t.Errorf("j1 was retired at %s, want now", retired)
	}
	writes := len(st.e.writes())
	if counts := st.passed(); counts != (sweepCounts{}) {
		t.Errorf("the second pass counted %+v, want nothing", counts)
	}
	if again := st.e.writes()[writes:]; len(again) != 0 {
		t.Errorf("the second pass wrote %v", again)
	}
	if n := st.m.postCount(); n != 0 {
		t.Errorf("%d POSTs, want none", n)
	}
}

// While its organization is not active, an automation enrolls nobody and
// mails nobody, and says why, once.
func TestAJourneyOfAnInactiveOrganizationEnrollsNobody(t *testing.T) {
	st := newDrainWorld(t)
	st.joined("late", "late@example.test", "subscribed", stepStart.Add(-time.Minute))
	st.e.change("account", "self", func(row map[string]any) { row["status"] = "archived" })
	before := st.runRow()
	const says = "The organization is not active. Make it active again to send this email."
	if counts := st.passed(); counts != (sweepCounts{Active: 1}) {
		t.Errorf("the pass counted %+v, want j1 taken and nothing failed", counts)
	}
	if got := str(st.automation(), "lastError"); got != says {
		t.Errorf("j1 says %q, want %q", got, says)
	}
	writes := len(st.e.writes())
	st.passed()
	if again := st.e.writes()[writes:]; len(again) != 0 {
		t.Errorf("the second pass wrote %v: the sentence is written once", again)
	}
	if enrolled := st.e.statements("mutation enrollJourneyRecipient"); len(enrolled) != 0 {
		t.Errorf("enrolled %v", enrolled)
	}
	if n := st.m.postCount(); n != 0 {
		t.Errorf("%d POSTs, want none", n)
	}
	if after := st.runRow(); !maps.Equal(after, before) {
		t.Errorf("r1's run became %v", after)
	}
}

// A person whose confirmation could not be sent signs up again: the new
// membership is enrolled under a new run, which asks again, and the old run
// stays failed.
func TestSigningUpAgainAfterAFailedEnrollmentEnrollsAgain(t *testing.T) {
	st := newDrainWorld(t)
	st.confirming()
	st.w.maxAttempts = 1
	st.m.answer(postRefused(503))
	st.passed()
	if row := st.runRow(); str(row, "status") != "failed" {
		t.Fatalf("the refused confirmation left the run %v, want it failed", row)
	}
	// The sign-up again, as the renewal leaves the person: pending, in a1, a
	// membership begun now.
	renewed := st.clock.read()
	st.e.change("recipient", "r1", func(row map[string]any) { row["audienceId"], row["joinedAt"] = "a1", renewed.Format(time.RFC3339Nano) })
	st.clock.later(time.Minute)
	st.passed()
	fresh := st.e.row("journeyEnrollment", journeyEnrollmentID("j1", "r1", renewed))
	if str(fresh, "status") != "waiting" || str(fresh, "stepId") != "confirm" {
		t.Fatalf("the new run is %v, want it waiting for the confirmation", fresh)
	}
	if row := st.runRow(); str(row, "status") != "failed" {
		t.Errorf("the old run is %v, want it still failed", row)
	}
	if n := st.m.postCount(); n != 2 {
		t.Errorf("%d POSTs, want the refused confirmation and the new one", n)
	}
}

// A person who confirms after their run gave up, while the automation is
// paused, is sent the next email once it is on again, and not before.
func TestALateConfirmationWhilePausedIsSentAfterResume(t *testing.T) {
	st := newDrainWorld(t)
	st.confirming()
	st.passed()
	if row := st.runRow(); str(row, "status") != "waiting" || st.m.postCount() != 1 {
		t.Fatalf("the confirmation left the run %v after %d POSTs, want it waiting after one", row, st.m.postCount())
	}
	st.clock.later(8 * 24 * time.Hour)
	st.passed()
	if row := st.runRow(); str(row, "status") != "exited" || str(row, "exitReason") != "not confirmed" {
		t.Fatalf("the unconfirmed run is %v, want it exited not confirmed", row)
	}
	st.setStatus("paused")
	// The late confirmation, as the confirm page leaves it: the person
	// subscribed, and the run reopened at its next step, due now.
	st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "subscribed" })
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
		row["status"], row["exitReason"], row["completedAt"], row["stepId"], row["stepIndex"] = "active", "", "", "welcome", 1
		row["nextAt"] = st.clock.read().Format(time.RFC3339Nano)
	})
	if counts := st.passed(); counts != (sweepCounts{}) || st.m.postCount() != 1 {
		t.Fatalf("while paused, the pass counted %+v and %d POSTs went, want nothing taken and still one", counts, st.m.postCount())
	}
	st.setStatus("active")
	st.clock.later(time.Minute)
	st.passed()
	if n := st.m.postCount(); n != 2 {
		t.Fatalf("after the automation is on again, %d POSTs, want the confirmation and the welcome", n)
	}
	if rec := st.m.record(st.intent("welcome")); rec.posts != 1 || rec.outcome != email.OutcomeAccepted {
		t.Errorf("welcome is %+v at the provider, want it accepted, once", rec)
	}
}

// drainNode is one node of a race: its worker, the statements its worker
// made through the engine, and the runs a step of it found busy.
type drainNode struct {
	w      *Worker
	engine Engine
	mu     sync.Mutex
	ran    []string
	busy   map[string]bool // by the run's bare id
}

func (n *drainNode) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	n.mu.Lock()
	n.ran = append(n.ran, statement)
	n.mu.Unlock()
	return n.engine.Execute(ctx, statement)
}

// raceNode makes w a node of a race over the engine e.
func raceNode(w *Worker, e Engine) *drainNode {
	n := &drainNode{w: w, engine: e, busy: map[string]bool{}}
	w.store = NewStore(n)
	hold := w.hold
	w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		h, err := hold(ctx, keys...)
		// A step's hold names the run third.
		if run, isStep := strings.CutPrefix(keys[min(2, len(keys)-1)], "campaign-journey:enrollment:"); isStep && errors.Is(err, memql.ErrWriteGateBusy) {
			n.mu.Lock()
			n.busy[run] = true
			n.mu.Unlock()
		}
		return h, err
	}
	return n
}

// TestTwoNodesDrainingAtOnceSendEachStepOnce: two nodes drain at once, four
// people due at welcome and one at followup. Over three rounds of passes made
// at once, each step's email is POSTed once, every receipt is complete, each
// request has one row, no run's step goes back, and each run ends where one
// node alone would leave it. And while one node holds a step's keys, the
// other's pass finds every due run busy and writes nothing about any of them.
func TestTwoNodesDrainingAtOnceSendEachStepOnce(t *testing.T) {
	people := []string{"r1", "r2", "r3", "r4", "r5"}
	run := func(id string) string { return journeyEnrollmentID("j1", id, stepJoined) }
	mailed := func(id string) string {
		if id == "r5" {
			return "followup"
		}
		return "welcome"
	}
	world := func(t *testing.T) *stepWorld {
		st := newDrainWorld(t)
		for _, id := range people[1:] {
			st.enroll(id, id+"@example.test", "subscribed")
		}
		st.e.change("journeyEnrollment", run("r5"), func(row map[string]any) { row["stepId"], row["stepIndex"] = "followup", 2 })
		return st
	}
	// sentOnce fails unless each person's due email was POSTed once, its
	// receipt is complete and its request has one sent row.
	sentOnce := func(t *testing.T, st *stepWorld) {
		t.Helper()
		if n := st.m.postCount(); n != len(people) {
			t.Errorf("%d POSTs, want one for each of the five steps", n)
		}
		for _, id := range people {
			request := journeyRequestID(run(id), mailed(id))
			receipt := singleSendReceiptID("owner-1", request)
			if rec := st.m.record(singleSendIntent(receipt)); rec.posts != 1 {
				t.Errorf("%s's %s was POSTed %d times, want once", id, mailed(id), rec.posts)
			}
			if row := st.e.row("singleSendReceipt", receipt); str(row, "status") != receiptComplete {
				t.Errorf("%s's %s receipt is %v, want it complete", id, mailed(id), row)
			}
			if row := st.e.row("delivery", singleDeliveryRowID(request, id)); str(row, "status") != "sent" {
				t.Errorf("%s's %s row is %v, want it sent", id, mailed(id), row)
			}
		}
		st.e.mu.Lock()
		deliveries := len(st.e.rows["delivery"])
		st.e.mu.Unlock()
		if deliveries != len(people) {
			t.Errorf("%d delivery rows, want one for each request", deliveries)
		}
	}
	// racing makes w's and another worker's passes nodes of a race.
	racing := func(st *stepWorld) (*drainNode, *drainNode) {
		return raceNode(st.w, st.e), raceNode(st.second(), st.e)
	}

	t.Run("three rounds at once", func(t *testing.T) {
		alone := world(t)
		for range 3 {
			alone.passed()
		}
		ends := func(st *stepWorld) map[string]map[string]any {
			out := map[string]map[string]any{}
			for _, id := range people {
				row := st.e.row("journeyEnrollment", run(id))
				out[id] = map[string]any{}
				for _, field := range []string{"status", "stepId", "stepIndex", "nextAt", "attempts", "exitReason", "lastError"} {
					out[id][field] = row[field]
				}
			}
			return out
		}
		st := world(t)
		a, b := racing(st)
		// No run's step ever goes back.
		var mu sync.Mutex
		last := map[string]int{}
		for _, id := range people {
			last[run(id)] = integer(st.e.row("journeyEnrollment", run(id)), "stepIndex")
		}
		st.e.after("mutation advanceJourneyEnrollment", func(_ context.Context, statement string) {
			_, _, args := parseRenderedCall(statement)
			id, index := bare(str(args, "enrollmentId")), integer(args, "stepIndex")
			mu.Lock()
			defer mu.Unlock()
			if index < last[id] {
				t.Errorf("the run %s went back from step %d to %d", id, last[id], index)
			}
			last[id] = index
		})
		for round := 1; round <= 3; round++ {
			var wg sync.WaitGroup
			for _, n := range []*drainNode{a, b} {
				wg.Go(func() {
					if _, err := st.pass(n.w); err != nil {
						t.Errorf("round %d: %v", round, err)
					}
				})
			}
			wg.Wait()
		}
		sentOnce(t, st)
		if got, want := ends(st), ends(alone); !maps.EqualFunc(got, want, func(x, y map[string]any) bool { return maps.Equal(x, y) }) {
			t.Errorf("the runs drained by two nodes at once are %v, want where one node alone leaves them: %v", got, want)
		}
	})

	// a enrolls and asks for its due page; then b enrolls and holds its first
	// step's keys while it writes the run; then a reads its page, every run
	// still due, and takes each: each is busy, and a writes nothing about any.
	t.Run("a busy key", func(t *testing.T) {
		st := world(t)
		a, b := racing(st)
		st.g.wait = 50 * time.Millisecond
		asked, answer := st.e.block("query dueEnrollmentsForJourney")
		writing, write := st.e.block("mutation advanceJourneyEnrollment")
		aDone, bDone := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := st.pass(a.w)
			aDone <- err
		}()
		<-asked
		go func() {
			_, err := st.pass(b.w)
			bDone <- err
		}()
		<-writing
		answer()
		if err := <-aDone; err != nil {
			t.Errorf("a's pass while b held a step's keys: %v", err)
		}
		write()
		if err := <-bDone; err != nil {
			t.Errorf("b's pass: %v", err)
		}
		if len(a.busy) != len(people) {
			t.Errorf("while b held a step's keys, a found the runs %v busy, want all five", a.busy)
		}
		for _, statement := range a.ran {
			if strings.HasPrefix(statement, "mutation ") {
				t.Errorf("while b held a step's keys, a wrote %s", statement)
			}
		}
		sentOnce(t, st)
	})
}

// A due page that names a run as it was before the other node stepped it
// decides nothing: the run is read again, fresh, under its keys. Completed
// since, or moved to a step not yet due, it is left alone; at the wait and due
// now, the one write is its re-entry there, and nothing is sent under
// welcome's receipt.
func TestTheDrainDecidesNothingFromAScan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []map[string]any
		ahead int // how many steps the other node takes the run on
		write map[string]any
	}{
		{name: "completed since", steps: []map[string]any{sendStep("welcome", "t1", "snd1")}, ahead: 1},
		{name: "moved to a step not yet due", ahead: 2},
		{name: "at the wait, due now", ahead: 1, write: map[string]any{"stepId": "rest", "status": "active", "attempts": float64(0), "nextAt": stepStart.Format(time.RFC3339Nano)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newDrainWorld(t)
			if tc.steps != nil {
				st.setSteps(tc.steps...)
			}
			scanned := st.runRow()
			other := st.second()
			for range tc.ahead {
				if err := st.stepOn(other, st.run); err != nil {
					t.Fatal(err)
				}
			}
			writes, calls := len(st.e.writes()), len(st.m.callsTo(""))
			receipt := st.receipt("welcome")
			st.e.answerPages(scanOf("dueEnrollmentsForJourney", "j1"), fakeAnswer{rows: []map[string]any{scanned}})
			st.passed()
			if n := len(st.m.callsTo("")); n != calls {
				t.Errorf("the pass called the sender %d times", n-calls)
			}
			if after := st.receipt("welcome"); !reflect.DeepEqual(after, receipt) {
				t.Errorf("welcome's receipt became %v", after)
			}
			made := st.e.writes()[writes:]
			if tc.write == nil {
				if len(made) != 0 {
					t.Errorf("the pass wrote %v", made)
				}
				return
			}
			if len(made) != 1 || made[0].name != "advanceJourneyEnrollment" {
				t.Fatalf("the pass wrote %v, want the run's re-entry at the wait alone", made)
			}
			for field, want := range tc.write {
				if got := made[0].args[field]; got != want {
					t.Errorf("the re-entry wrote %s %v, want %v", field, got, want)
				}
			}
		})
	}
}

// The node's send rate is the node's, so a pass stops taking an automation's
// due runs at the first the rate refuses, and says so once: a bucket of one
// and three due runs make one POST and one log line, naming the automation
// and no person.
func TestARateLimitedPassStopsAtTheFirstRefusal(t *testing.T) {
	st := newDrainWorld(t)
	// At Info and above: the Engine logs how it loads a template at Debug.
	var logged bytes.Buffer
	st.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	st.w.limiter = newRateLimiter(1, st.clock.read)
	st.enroll("r2", "r2@example.test", "subscribed")
	st.enroll("r3", "r3@example.test", "subscribed")
	if counts := st.passed(); counts != (sweepCounts{Active: 1}) {
		t.Errorf("the pass counted %+v, want j1 taken and nothing failed", counts)
	}
	if n := st.m.postCount(); n != 1 {
		t.Errorf("%d POSTs, want one", n)
	}
	stepped := 0
	for _, id := range []string{"r1", "r2", "r3"} {
		if str(st.e.row("journeyEnrollment", journeyEnrollmentID("j1", id, stepJoined)), "stepId") != "welcome" {
			stepped++
		}
	}
	if stepped != 1 {
		t.Errorf("%d runs moved on, want one", stepped)
	}
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "send rate") || !strings.Contains(lines[0], "journey=j1") {
		t.Errorf("the node logged %q, want one line about the send rate, naming j1", logged.String())
	}
	for _, person := range []string{"r1", "r2", "r3", "example.test", EmailDigest("r2@example.test")} {
		if strings.Contains(logged.String(), person) {
			t.Errorf("the log names a person (%q): %s", person, logged.String())
		}
	}
}

// heldMailer is the fake mailer whose Send waits for hold first, and is then
// cut before its POST, as C1's is, when the context it was handed has ended.
type heldMailer struct {
	*fakeMailer
	hold func()
}

func (h heldMailer) Send(ctx context.Context, msg email.Message, as email.SendAs) error {
	h.hold()
	if err := ctx.Err(); err != nil {
		return err
	}
	return h.fakeMailer.Send(ctx, msg, as)
}

// holdTheFirstSendPastThePass makes the world's first Send wait until the pass
// of the drain that made it has run out of time: until the context of that
// pass's scan of due runs ends.
func (st *stepWorld) holdTheFirstSendPastThePass() {
	var once sync.Once
	st.w.mail = heldMailer{fakeMailer: st.m, hold: func() {
		once.Do(func() {
			scans := st.e.statements("query dueEnrollmentsForJourney")
			select {
			case <-scans[len(scans)-1].ctx.Done():
			case <-time.After(5 * time.Second):
				st.t.Error("the pass's time never ran out")
			}
		})
	}}
}

// A pass of the drain runs for its time limit at most (journeyPassLimit, a
// second here). A scan that never answers ends with the pass, whichever scan
// it is, and the pass answers the error of its time limit and writes nothing.
// A step that started before the time ran out is not cut: its email goes, its
// receipt is completed and its run moves on. No step starts after it: the
// other due run is left as it was, its keys never asked for, and the node says
// so once, naming the automation and no person; the next pass steps it.
func TestAPassOfTheDrainEndsAtItsTimeLimit(t *testing.T) {
	const limit = time.Second

	t.Run("a scan that never answers", func(t *testing.T) {
		for _, tc := range []struct {
			name, scan string
			archived   bool
		}{
			{name: "the automations that are on", scan: "query activeJourneys"},
			{name: "the runs to retire", scan: "query openEnrollmentsForJourney", archived: true},
			{name: "the people who joined", scan: "query audienceJoinersSince"},
			{name: "the due runs", scan: "query dueEnrollmentsForJourney"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := newDrainWorld(t)
				st.w.passLimit = limit
				if tc.archived {
					st.setStatus("archived")
				}
				asked, release := st.e.block(tc.scan)
				defer release()
				done := make(chan error, 1)
				go func() {
					_, err := st.pass(st.w)
					done <- err
				}()
				select {
				case <-asked:
				case err := <-done:
					t.Fatalf("the pass ended (%v) before it read %s", err, tc.scan)
				}
				select {
				case err := <-done:
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("the pass answered %v, want the error of its time limit", err)
					}
				case <-time.After(limit + 5*time.Second):
					release()
					<-done
					t.Fatalf("the pass still waited for %s 5 s after its time ran out", tc.scan)
				}
				if writes := st.e.writes(); len(writes) != 0 {
					t.Errorf("the pass wrote %v", writes)
				}
				if n := st.m.postCount(); n != 0 {
					t.Errorf("%d POSTs, want none", n)
				}
			})
		}
	})

	t.Run("a step that started runs on", func(t *testing.T) {
		st := newDrainWorld(t)
		st.w.passLimit = limit
		st.holdTheFirstSendPastThePass()
		if _, err := st.pass(st.w); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the pass answered %v, want the error of its time limit", err)
		}
		st.sentAndMovedOn(1)
	})

	t.Run("no step starts after it", func(t *testing.T) {
		st := newDrainWorld(t)
		// At Info and above: the Engine logs how it loads a template at Debug.
		var logged bytes.Buffer
		st.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
		st.w.passLimit = limit
		runs := []string{st.run, st.enroll("r2", "r2@example.test", "subscribed")}
		before := map[string]map[string]any{}
		for _, run := range runs {
			before[run] = st.e.row("journeyEnrollment", run)
		}
		st.holdTheFirstSendPastThePass()
		if _, err := st.pass(st.w); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the pass answered %v, want the error of its time limit", err)
		}
		if n := st.m.postCount(); n != 1 {
			t.Fatalf("%d POSTs in the pass, want the one of the step that started before its time ran out", n)
		}
		var left []string
		for _, run := range runs {
			if maps.Equal(st.e.row("journeyEnrollment", run), before[run]) {
				left = append(left, run)
			}
		}
		if len(left) != 1 {
			t.Fatalf("the pass left %d of the two due runs as they were, want one", len(left))
		}
		for _, event := range st.g.events() {
			if strings.Contains(event, "campaign-journey:enrollment:"+left[0]) {
				t.Errorf("the pass asked for the keys of the run it left: %s", event)
			}
		}
		lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "time is up") || !strings.Contains(lines[0], "journey=j1") {
			t.Errorf("the node logged %q, want one line about the pass's time, naming j1", logged.String())
		}
		for _, person := range append([]string{"r1", "r2", "example.test", EmailDigest("person@example.test"), EmailDigest("r2@example.test")}, runs...) {
			if strings.Contains(logged.String(), person) {
				t.Errorf("the log names a person (%q): %s", person, logged.String())
			}
		}
		st.w.passLimit = 0
		st.passed()
		if n := st.m.postCount(); n != 2 {
			t.Errorf("after the next pass, %d POSTs, want one for each run", n)
		}
		if rec := st.m.record(singleSendIntent(singleSendReceiptID("owner-1", journeyRequestID(left[0], "welcome")))); rec.posts != 1 || rec.outcome != email.OutcomeAccepted {
			t.Errorf("the next pass left the welcome of the run the first one left %+v at the provider, want it accepted, once", rec)
		}
		if row := st.e.row("journeyEnrollment", left[0]); str(row, "stepId") != "rest" {
			t.Errorf("after the next pass, the run the first one left is %v, want it moved on to the wait", row)
		}
	})
}
