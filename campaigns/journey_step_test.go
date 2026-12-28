package campaigns

// journey_step_test.go -- one run of an automation taken one step under its
// keys (advanceEnrollment), on the send world of send_fakes_test.go with a
// clock the test moves. The automation j1 of self, owned by owner-1 and on,
// sends welcome (t1 from snd1), waits three days (rest) and sends followup
// (t1 from snd1); r1's run of it is due at welcome. Each step is what a pass
// of the drain makes of one due row its scan found.

import (
	"bytes"
	"context"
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

// stepStart is when a step world's clock starts: after every row of the world
// was last written (templateStored).
var stepStart = time.Date(2028, 6, 2, 9, 0, 0, 0, time.UTC)

// stepJoined is when the memberships of a step world began: a run's id is
// derived from it.
var stepJoined = time.Date(2028, 6, 1, 8, 0, 0, 0, time.UTC)

// stepClock is a step world's clock: its workers, their limiters and the
// mailer read it, and the test moves it.
type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// later moves the clock on by d.
func (c *stepClock) later(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// to moves the clock on to at; a time already past leaves it.
func (c *stepClock) to(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at.After(c.now) {
		c.now = at
	}
}

// stepWorld is a send's world with the automation j1 and r1's run of it.
type stepWorld struct {
	*sendWorld
	clock *stepClock
	run   string // the bare id of r1's run of j1
}

func newStepWorld(t *testing.T) *stepWorld {
	t.Helper()
	st := &stepWorld{sendWorld: newSendWorld(t), clock: &stepClock{now: stepStart}}
	st.timed(st.w)
	st.m.now = st.clock.read
	st.e.setRow("journey", storedJourneyRow("j1", "self", "active", nil))
	st.setSteps(sendStep("welcome", "t1", "snd1"), waitStep(map[string]any{"days": 3}), sendStep("followup", "t1", "snd1"))
	st.run = st.enroll("r1", "person@example.test", "subscribed")
	return st
}

// timed puts w on the world's clock.
func (st *stepWorld) timed(w *Worker) {
	w.now = st.clock.read
	w.limiter, w.newsletterPace = newRateLimiter(30, st.clock.read), newHourlyLimiter(60, st.clock.read)
}

// second is another worker over the world's engine, gate and mailer: another
// node of the instance.
func (st *stepWorld) second() *Worker {
	w := sendWorker(st.t, st.e, st.g, st.m)
	st.timed(w)
	return w
}

// setSteps gives j1 the steps given, in order, as an owner's save leaves them.
func (st *stepWorld) setSteps(steps ...map[string]any) {
	list := make([]any, len(steps))
	for i, step := range steps {
		list[i] = step
	}
	st.e.change("journey", "j1", func(row map[string]any) { row["steps"] = list })
}

// setWelcome changes one field of j1's step welcome, its first, in a copy of
// the steps: the engine keeps the row it replaces.
func (st *stepWorld) setWelcome(field, value string) {
	st.e.change("journey", "j1", func(row map[string]any) {
		steps := slices.Clone(row["steps"].([]any))
		welcome := maps.Clone(steps[0].(map[string]any))
		welcome[field] = value
		steps[0] = welcome
		row["steps"] = steps
	})
}

// setStatus turns j1 on or pauses it.
func (st *stepWorld) setStatus(status string) {
	st.e.change("journey", "j1", func(row map[string]any) { row["status"] = status })
}

// enroll adds the person recipient of self at address, in the status given,
// and their run of j1 at its first step, due now, as an enrollment writes it:
// the ids bare, the address's digest kept. It answers the run's bare id.
func (st *stepWorld) enroll(recipient, address, status string) string {
	person := sendRecipientRow(recipient, "self", address, status)
	person["joinedAt"] = stepJoined.Format(time.RFC3339Nano)
	st.e.setRow("recipient", person)
	steps := st.automation()["steps"].([]any)
	id := journeyEnrollmentID("j1", recipient, stepJoined)
	st.e.setRow("journeyEnrollment", enrollmentRow(id, "self", "j1", recipient, "active", map[string]any{
		"journeyId": "j1", "recipientId": recipient, "emailDigest": EmailDigest(address),
		"stepId": steps[0].(map[string]any)["id"], "stepIndex": 0, "nextAt": st.clock.read().Format(time.RFC3339Nano),
	}))
	return id
}

// confirming makes j1 ask its people to confirm first: its steps are confirm
// (the template tc, whose text carries the confirm link, from snd1, waited for
// seven days), welcome, rest and followup; r1 is pending, and the run is due
// at confirm.
func (st *stepWorld) confirming() {
	tc := sendTemplateRow("tc", "self")
	tc["name"], tc["subject"], tc["textBody"] = "Confirm", "Confirm your subscription", "Confirm: {{confirmUrl}}\r\n\r\nLeave the list: {{unsubscribeUrl}}"
	st.e.setRow("template", tc)
	confirm := confirmStep("confirm", "tc", "snd1")
	confirm["timeoutDays"] = 7
	st.setSteps(confirm, sendStep("welcome", "t1", "snd1"), waitStep(map[string]any{"days": 3}), sendStep("followup", "t1", "snd1"))
	st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "pending" })
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row["stepId"] = "confirm" })
}

// changeSender does what the automation page tells an owner to do about a
// step the provider keeps refusing: it gives welcome another sender, snd2 at
// address.
func (st *stepWorld) changeSender(address string) {
	st.e.setRow("senderIdentity", sendSenderRow("snd2", "self", address, "Other News", "active"))
	st.setWelcome("senderIdentityId", "snd2")
}

// stepOn runs one step of the run on w, given the run as it is stored now, as
// a scan finds a due row.
func (st *stepWorld) stepOn(w *Worker, run string) error {
	return w.advanceEnrollment(context.Background(), "j1", st.e.row("journeyEnrollment", run))
}

// step runs one step of r1's run.
func (st *stepWorld) step() error { return st.stepOn(st.w, st.run) }

// stepped is step for a step that must succeed.
func (st *stepWorld) stepped() {
	st.t.Helper()
	if err := st.step(); err != nil {
		st.t.Fatalf("step: %v", err)
	}
}

// runRow is r1's run as stored.
func (st *stepWorld) runRow() map[string]any { return st.e.row("journeyEnrollment", st.run) }

// automation is j1 as stored.
func (st *stepWorld) automation() map[string]any { return st.e.row("journey", "j1") }

// request is the request r1's run sends its step's email under.
func (st *stepWorld) request(step string) string { return journeyRequestID(st.run, step) }

// intent is the intent the provider keeps r1's step's email under.
func (st *stepWorld) intent(step string) string {
	return singleSendIntent(singleSendReceiptID("owner-1", st.request(step)))
}

// receipt is the receipt of r1's step, nil when none was written.
func (st *stepWorld) receipt(step string) map[string]any {
	return st.e.row("singleSendReceipt", singleSendReceiptID("owner-1", st.request(step)))
}

// delivery is the delivery row of r1's step, nil when none was written.
func (st *stepWorld) delivery(step string) map[string]any {
	return st.e.row("delivery", singleDeliveryRowID(st.request(step), "r1"))
}

// untouched fails unless r1's run still waits at welcome with no attempt
// spent, and answers it.
func (st *stepWorld) untouched(when string) map[string]any {
	st.t.Helper()
	row := st.runRow()
	if str(row, "status") != "active" || str(row, "stepId") != "welcome" || integer(row, "stepIndex") != 0 || integer(row, "attempts") != 0 {
		st.t.Fatalf("%s: the run is %v, want it at welcome with no attempt spent", when, row)
	}
	return row
}

// sentAndMovedOn fails unless posts POSTs went in all, welcome's email was
// accepted and its receipt says so, and the run moved on to the wait with no
// attempt spent and no error.
func (st *stepWorld) sentAndMovedOn(posts int) {
	st.t.Helper()
	if n := st.m.postCount(); n != posts {
		st.t.Fatalf("%d POSTs, want %d", n, posts)
	}
	if rec := st.m.record(st.intent("welcome")); rec.outcome != email.OutcomeAccepted {
		st.t.Fatalf("welcome's email is %v at the provider, want it accepted", rec.outcome)
	}
	if receipt := st.receipt("welcome"); str(receipt, "status") != receiptComplete {
		st.t.Fatalf("welcome's receipt is %v, want it complete", receipt)
	}
	row := st.runRow()
	if str(row, "status") != "active" || str(row, "stepId") != "rest" || integer(row, "stepIndex") != 1 || integer(row, "attempts") != 0 || str(row, "lastError") != "" {
		st.t.Fatalf("the run is %v, want it moved on to the wait with no attempt or error", row)
	}
}

// heldFiveTimes steps a run held by its configuration five times, each when it
// is due again, and checks that it waited: nothing was POSTed, no attempt was
// spent, it is due again in 15 minutes, and the run and the automation say why.
func (st *stepWorld) heldFiveTimes(says string) {
	st.t.Helper()
	for pass := 1; pass <= 5; pass++ {
		st.stepped()
		row := st.untouched("a held step")
		if next, want := templateTime(row["nextAt"]), st.clock.read().Add(journeyHeldRetry); !next.Equal(want) {
			st.t.Fatalf("pass %d: the step is due again at %s, want %s", pass, next, want)
		}
		if !strings.Contains(str(row, "lastError"), says) {
			st.t.Fatalf("pass %d: the run says %q, want it to say %q", pass, str(row, "lastError"), says)
		}
		st.clock.later(16 * time.Minute)
	}
	if n := st.m.postCount(); n != 0 {
		st.t.Fatalf("a held step was POSTed %d times", n)
	}
	if got := str(st.automation(), "lastError"); !strings.Contains(got, says) {
		st.t.Fatalf("the automation says %q, want it to say %q", got, says)
	}
}

// noResendPromised fails if anything written on a run or an automation says
// the next attempt sends its email again.
func (st *stepWorld) noResendPromised() {
	st.t.Helper()
	for _, write := range st.e.writes() {
		if strings.Contains(str(write.args, "lastError"), "the next attempt sends it again") {
			st.t.Errorf("%s wrote %q", write.name, str(write.args, "lastError"))
		}
	}
}

// hookedMailer is the fake mailer with hooks: before each Reserve, before
// each Send and after each Send.
type hookedMailer struct {
	*fakeMailer
	beforeReserve, beforeSend, afterSend func()
}

func (h hookedMailer) Reserve(ctx context.Context, msg email.Message, as email.SendAs) (context.Context, func(), error) {
	if h.beforeReserve != nil {
		h.beforeReserve()
	}
	return h.fakeMailer.Reserve(ctx, msg, as)
}

func (h hookedMailer) Send(ctx context.Context, msg email.Message, as email.SendAs) error {
	if h.beforeSend != nil {
		h.beforeSend()
	}
	err := h.fakeMailer.Send(ctx, msg, as)
	if h.afterSend != nil {
		h.afterSend()
	}
	return err
}

// unrecordedMailer is the fake mailer as a sender that keeps no record of
// what it submitted: what became of a send it cannot tell can never be asked.
type unrecordedMailer struct{ *fakeMailer }

func (u unrecordedMailer) DeliveryOutcome(ctx context.Context, msg email.Message, as email.SendAs) (email.Outcome, error) {
	_, _ = u.fakeMailer.DeliveryOutcome(ctx, msg, as)
	return email.OutcomeUnrecorded, nil
}

// An email of an automation is never dropped and never spent on something an
// owner can fix. A step whose template is unpublished, whose sender is turned
// off or whose organization is not active waits without counting an attempt; a
// step the provider refused is sent again; a step whose outcome the provider
// has not said waits for the provider's own record of it, and is never handed
// over a second time while it may have been accepted.

func TestAJourneySendToADraftTemplateWaitsInsteadOfFailing(t *testing.T) {
	st := newStepWorld(t)
	// Editing a published template the automation uses makes it a draft again.
	st.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
	st.heldFiveTimes("Publish")
	st.e.change("template", "t1", func(row map[string]any) { row["status"] = "ready" })
	st.stepped()
	st.sentAndMovedOn(1)
}

func TestAJourneySendWithADisabledSenderWaits(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("senderIdentity", "snd1", func(row map[string]any) { row["status"] = "disabled" })
	st.heldFiveTimes("news@shop.example.test is turned off")
	st.e.change("senderIdentity", "snd1", func(row map[string]any) { row["status"] = "active" })
	st.stepped()
	st.sentAndMovedOn(1)
}

// TestAJourneyOfAnInactiveOrganizationWaits: nobody is mailed while the
// organization is not active. The runs wait where they are, untouched; the
// drain says why on the automation.
func TestAJourneyOfAnInactiveOrganizationWaits(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("account", "self", func(row map[string]any) { row["status"] = "archived" })
	before := st.runRow()
	for range 3 {
		st.stepped()
		st.clock.later(time.Hour)
	}
	if calls := st.m.callsTo(""); len(calls) != 0 {
		t.Fatalf("an inactive organization's automation asked the sender: %v", calls)
	}
	if writes := st.e.writes(); len(writes) != 0 {
		t.Fatalf("writes = %v, want none", writes)
	}
	if after := st.runRow(); !reflect.DeepEqual(after, before) {
		t.Fatalf("an inactive organization changed its run: %v, then %v", before, after)
	}
	st.e.change("account", "self", func(row map[string]any) { row["status"] = "active" })
	st.stepped()
	st.sentAndMovedOn(1)
}

// TestAProviderRefusalIsRetriedNotSkipped: a throttle spends no attempt and is
// sent again, no sooner than the provider asked. Newsletters wait as long: the
// provider counts every email of the instance. A retry that still lands inside
// the provider's wait is refused at the reservation, before anything is
// attempted: it spends nothing, leaves the receipt as it was, and waits out
// what is left.
func TestAProviderRefusalIsRetriedNotSkipped(t *testing.T) {
	t.Run("after the wait the throttle names", func(t *testing.T) {
		st := newStepWorld(t)
		st.m.answer(postThrottled(10 * time.Minute))
		st.stepped()
		if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != 0 || templateTime(row["nextAt"]).Before(st.clock.read().Add(10*time.Minute)) {
			t.Fatalf("after a throttle that names 10 minutes the run is %v, want no attempt spent and no retry before then", row)
		}
		st.clock.later(9 * time.Minute)
		if st.w.newsletterPace.Allow() {
			t.Error("a newsletter goes on inside the wait an automation's email was asked for")
		}
		st.stepped()
		if reserves := st.m.callsTo("Reserve"); len(reserves) != 1 {
			t.Fatalf("the step was tried %d times inside the provider's wait", len(reserves)-1)
		}
		st.clock.later(2 * time.Minute)
		if !st.w.newsletterPace.Allow() {
			t.Error("a newsletter still waits after the wait")
		}
		st.stepped()
		st.sentAndMovedOn(2)
	})
	t.Run("however often the provider asks", func(t *testing.T) {
		st := newStepWorld(t)
		for range 5 {
			st.m.answer(postThrottled(time.Minute))
			st.stepped()
			st.untouched("after a throttle")
			st.clock.later(time.Minute)
		}
		st.stepped()
		st.sentAndMovedOn(6)
	})
	t.Run("after the wait the provider keeps", func(t *testing.T) {
		st := newStepWorld(t)
		st.m.answer(postThrottled(0))
		st.stepped()
		receipt := st.receipt("welcome")
		if str(receipt, "status") != receiptFailed {
			t.Fatalf("the throttled send's receipt is %v, want failed", receipt)
		}
		// Past the step's backoff, the provider still asks this delivery to
		// wait a minute.
		st.m.refuseReserve(&email.SendError{Throttled: true, NotAccepted: true, RetryAfter: time.Minute, Detail: "the provider asked this delivery to wait"})
		st.clock.later(2 * time.Minute)
		st.stepped()
		row := st.runRow()
		if st.m.postCount() != 1 || integer(row, "attempts") != 0 || str(row, "lastError") != throttledSendReason {
			t.Fatalf("a retry inside the provider's wait: %d POSTs, run %v; want it refused with no attempt spent", st.m.postCount(), row)
		}
		if next, want := templateTime(row["nextAt"]), st.clock.read().Add(time.Minute); !next.Equal(want) {
			t.Fatalf("the step is due again at %s, want the end of the provider's wait, %s", next, want)
		}
		if again := st.receipt("welcome"); !reflect.DeepEqual(again, receipt) {
			t.Fatalf("a retry refused before it was attempted rewrote the receipt: %v, then %v", receipt, again)
		}
		st.clock.later(time.Minute)
		st.stepped()
		st.sentAndMovedOn(2)
	})
}

func TestAServerErrorIsRetriedNotSkipped(t *testing.T) {
	st := newStepWorld(t)
	st.m.answer(postRefused(503))
	st.stepped()
	if row := st.runRow(); str(row, "status") != "active" || integer(row, "stepIndex") != 0 || integer(row, "attempts") != 1 {
		t.Fatalf("the refused step is %v, want it waiting for its retry with one attempt spent", row)
	}
	st.clock.later(2 * time.Minute)
	st.stepped()
	st.sentAndMovedOn(2)
	for _, call := range st.m.callsTo("Send") {
		if call.message.IntentID != st.intent("welcome") {
			t.Errorf("a send went under %q, want the step's intent %q", call.message.IntentID, st.intent("welcome"))
		}
	}
}

// TestAConfirmationStepRefusedByTheProviderIsResent: the person who asked to
// join must get the confirmation email. Waiting for a confirmation nobody sent
// would leave them waiting a week for a link that never came.
func TestAConfirmationStepRefusedByTheProviderIsResent(t *testing.T) {
	st := newStepWorld(t)
	st.confirming()
	st.m.answer(postRefused(500))
	st.stepped()
	if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != 1 {
		t.Fatalf("after a refused confirmation the run is %v, want it active with one attempt spent", row)
	}
	st.clock.later(2 * time.Minute)
	st.stepped()
	rec := st.m.record(st.intent("confirm"))
	if st.m.postCount() != 2 || rec.outcome != email.OutcomeAccepted {
		t.Fatalf("%d POSTs, the confirmation %v at the provider; want 2, accepted", st.m.postCount(), rec.outcome)
	}
	if !strings.Contains(rec.message.TextBody, ConfirmPath+"?token=") {
		t.Fatalf("the email sent is not the confirmation: %q", rec.message.TextBody)
	}
	if row := st.runRow(); str(row, "status") != "waiting" || str(row, "stepId") != "confirm" || !templateTime(row["nextAt"]).Equal(st.clock.read().Add(7*24*time.Hour)) {
		t.Fatalf("after the confirmation went the run is %v, want it waiting a week for the confirmation", row)
	}
}

// TestAnUncertainSendWaitsForTheOperationResult: a POST whose answer was lost
// may have been accepted. The step waits for the provider's record of it, and
// is never handed over again while that record says nothing.
func TestAnUncertainSendWaitsForTheOperationResult(t *testing.T) {
	lost := func(t *testing.T) *stepWorld {
		t.Helper()
		st := newStepWorld(t)
		st.m.answer(postLost)
		st.stepped()
		row := st.untouched("after a lost answer")
		if next, want := templateTime(row["nextAt"]), st.clock.read().Add(journeyUncertainRetry); !next.Equal(want) || str(row, "lastError") != uncertainSendReason {
			t.Fatalf("after a lost answer the run is %v, want it due again at %s saying %q", row, want, uncertainSendReason)
		}
		// The provider's record says nothing yet: the step waits, and nothing
		// goes.
		st.clock.later(6 * time.Minute)
		st.stepped()
		st.untouched("while the provider's record says nothing")
		if st.m.postCount() != 1 {
			t.Fatal("a send that may have been accepted was POSTed again")
		}
		return st
	}
	t.Run("accepted", func(t *testing.T) {
		st := lost(t)
		st.m.settle(st.intent("welcome"), email.OutcomeAccepted, time.Time{})
		st.clock.later(6 * time.Minute)
		st.stepped()
		st.sentAndMovedOn(1)
	})
	t.Run("not accepted", func(t *testing.T) {
		st := lost(t)
		st.m.settle(st.intent("welcome"), email.OutcomeNotAccepted, time.Time{})
		st.clock.later(6 * time.Minute)
		st.stepped()
		if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != 1 || st.m.postCount() != 1 {
			t.Fatalf("a send the provider did not accept is %v after %d POSTs, want it waiting for its retry with one attempt spent", row, st.m.postCount())
		}
		st.clock.later(2 * time.Minute)
		st.stepped()
		st.sentAndMovedOn(2)
	})
	t.Run("never resolved", func(t *testing.T) {
		st := lost(t)
		st.clock.later(24 * time.Hour)
		st.stepped()
		row := st.runRow()
		if str(row, "status") != "failed" || str(row, "lastError") != unconfirmedSendReason || integer(row, "attempts") != 0 || st.m.postCount() != 1 {
			t.Fatalf("a send unconfirmed for a day is %v after %d POSTs, want it failed, saying it could not be confirmed", row, st.m.postCount())
		}
		if got := str(st.automation(), "lastError"); got != unconfirmedSendReason {
			t.Fatalf("the automation says %q, want %q", got, unconfirmedSendReason)
		}
		st.noResendPromised()
	})
}

// TestTheLedgerSaysSentOnceTheProviderSaysItAccepted: a send whose answer was
// lost is ledgered failed. Once the provider's own record says it accepted the
// email, the ledger says sent, dated when the provider took it if its record
// says, else when its record was read.
func TestTheLedgerSaysSentOnceTheProviderSaysItAccepted(t *testing.T) {
	for _, providerSays := range []bool{true, false} {
		name := "dated when the record was read"
		if providerSays {
			name = "dated when the provider took it"
		}
		t.Run(name, func(t *testing.T) {
			st := newStepWorld(t)
			st.m.answer(postLost)
			st.stepped()
			if row := st.delivery("welcome"); str(row, "status") != "failed" || str(row, "lastError") == "" {
				t.Fatalf("a send whose answer was lost is ledgered %v, want failed", row)
			}
			submitted, took := st.clock.read(), time.Time{}
			if providerSays {
				took = submitted
			}
			st.m.settle(st.intent("welcome"), email.OutcomeAccepted, took)
			st.clock.later(6 * time.Minute)
			st.stepped()
			st.sentAndMovedOn(1)
			want := st.clock.read()
			if providerSays {
				want = submitted
			}
			if row := st.delivery("welcome"); str(row, "status") != "sent" || str(row, "lastError") != "" || !templateTime(row["sentAt"]).Equal(want) {
				t.Fatalf("the ledger says %v, want sent at %s with no error", row, want)
			}
		})
	}
}

// TestAnUncertainSendWithoutAProviderRecordFailsAtOnce: a sender that keeps no
// record of what it submitted can never be asked what became of a send whose
// answer said nothing. The step is never sent again: it fails at once, saying
// the send could not be confirmed and to check before retrying.
func TestAnUncertainSendWithoutAProviderRecordFailsAtOnce(t *testing.T) {
	for name, answer := range map[string]mailAnswer{
		"a server error": {before: &email.SendError{StatusCode: 503, Detail: "the provider failed the request"}},
		"no answer":      postLost,
	} {
		t.Run(name, func(t *testing.T) {
			st := newStepWorld(t)
			st.w.mail = unrecordedMailer{st.m}
			st.m.answer(answer)
			st.stepped()
			row := st.runRow()
			if str(row, "status") != "failed" || str(row, "lastError") != unrecordedSendReason ||
				!strings.Contains(str(row, "lastError"), "could not be confirmed") || !strings.Contains(str(row, "lastError"), "before retrying") {
				t.Fatalf("an unconfirmable send left the run %v, want it failed, saying it could not be confirmed and to check before retrying", row)
			}
			if got := str(st.automation(), "lastError"); got != unrecordedSendReason {
				t.Fatalf("the automation says %q, want %q", got, unrecordedSendReason)
			}
			st.clock.later(time.Hour)
			st.stepped()
			if sends := st.m.callsTo("Send"); len(sends) != 1 {
				t.Fatalf("an unconfirmable send was handed over %d times", len(sends))
			}
		})
	}
}

func TestJourneyLastErrorClearsAfterASuccessfulSend(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
	st.stepped()
	if str(st.automation(), "lastError") == "" {
		t.Fatal("a held step left the automation silent")
	}
	st.e.change("template", "t1", func(row map[string]any) { row["status"] = "ready" })
	st.clock.later(16 * time.Minute)
	st.stepped()
	st.sentAndMovedOn(1)
	journey := st.automation()
	if got := str(journey, "lastError"); got != "" {
		t.Fatalf("the automation still says %q after its email went", got)
	}
	// With nothing to clear, a send writes nothing on the automation: its
	// revision is what a person's next change is checked against.
	second := st.enroll("r2", "second@example.test", "subscribed")
	if err := st.stepOn(st.w, second); err != nil {
		t.Fatal(err)
	}
	if row := st.e.row("journeyEnrollment", second); str(row, "stepId") != "rest" || st.m.postCount() != 2 {
		t.Fatalf("the second run is %v after %d POSTs, want it moved on after one more", row, st.m.postCount())
	}
	if after := st.automation(); !reflect.DeepEqual(after, journey) {
		t.Fatalf("a send rewrote an automation that had nothing to clear: %v, then %v", journey, after)
	}
}

// TestPausingHoldsASendThatIsDue: a pause that lands after the drain chose a
// step and before its email was handed over holds it. Nothing is sent and
// nothing is spent, and the step is sent once the automation is on again.
func TestPausingHoldsASendThatIsDue(t *testing.T) {
	for _, tc := range []struct {
		name string
		// pause pauses j1 where the case lands, and answers the run as the
		// drain's scan found it.
		pause func(st *stepWorld) map[string]any
	}{
		{"after the step was chosen", func(st *stepWorld) map[string]any {
			scanned := st.runRow()
			st.setStatus("paused")
			return scanned
		}},
		// Read again inside the step's hold, right before the email is handed
		// over: whatever changed the automation since the step began, a paused
		// one sends nothing.
		{"while its email is prepared", func(st *stepWorld) map[string]any {
			var once sync.Once
			st.e.after("query campaignSingleSendById", func(context.Context, string) { once.Do(func() { st.setStatus("paused") }) })
			return st.runRow()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStepWorld(t)
			if err := st.w.advanceEnrollment(context.Background(), "j1", tc.pause(st)); err != nil {
				t.Fatal(err)
			}
			if sends := st.m.callsTo("Send"); len(sends) != 0 {
				t.Fatalf("a paused automation handed its email over: %v", sends)
			}
			if got := str(st.automation(), "status"); got != "paused" {
				t.Fatalf("the automation is %q, want paused", got)
			}
			st.untouched("while paused")
			if receipt := st.receipt("welcome"); receipt != nil {
				t.Fatalf("a paused step wrote a receipt: %v", receipt)
			}
			st.setStatus("active")
			st.stepped()
			st.sentAndMovedOn(1)
		})
	}
}

// TestOnlyConfigurationRefusalsHoldASend: the refusals an owner fixes where
// they stand -- an unpublished or archived template, a sender that is turned
// off or gone, no link key, no email connection -- hold a send, saying what to
// fix. Every other refusal keeps its own handling. A held send is also an
// invalid argument to errors.Is, so the step asks whether it is held first: a
// held step waits 15 minutes and spends no attempt.
func TestOnlyConfigurationRefusalsHoldASend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(*stepWorld)
		args    map[string]string // the send's arguments that differ, which a step's welcome names
		says    string            // what the held send says; "" for a refusal on its merits
		step    bool              // whether a step reaches the send at all
	}{
		{"a draft template", func(st *stepWorld) {
			st.e.change("template", "t1", func(row map[string]any) { row["status"] = "draft" })
		}, nil, "Publish", true},
		{"an archived template", func(st *stepWorld) {
			st.e.change("template", "t1", func(row map[string]any) { row["status"] = "archived" })
		}, nil, "archived", true},
		{"a sender turned off", func(st *stepWorld) {
			st.e.change("senderIdentity", "snd1", func(row map[string]any) { row["status"] = "disabled" })
		}, nil, "news@shop.example.test is turned off", true},
		{"a sender that is gone", func(*stepWorld) {}, map[string]string{"senderIdentityId": "gone"}, "no longer exists", true},
		{"a draft with no name or subject", func(st *stepWorld) {
			st.e.change("template", "t1", func(row map[string]any) { row["status"], row["name"], row["subject"] = "draft", "", "" })
		}, nil, "Publish this template", true},
		{"no link key", func(st *stepWorld) {
			st.w.secret = func(context.Context, string) (string, error) { return "", memql.ErrVariableNotFound }
		}, nil, string(errNoLinkKey), true},
		{"no email connection", func(st *stepWorld) { st.m.refuseReserve(noConnection()) }, nil, noConnectionReason, true},
		{"an unreadable template", func(*stepWorld) {}, map[string]string{"templateId": "gone"}, "", true},
		{"an unreadable recipient", func(*stepWorld) {}, map[string]string{"recipientId": "gone"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The send, as a step makes it.
			st := newStepWorld(t)
			tc.arrange(st)
			args := stepArgs(stepRequest)
			for key, value := range tc.args {
				args[key] = value
			}
			_, err := st.stepWith(args, singleSend{})
			var held sendHeld
			switch {
			case err == nil || st.m.postCount() != 0:
				t.Fatalf("the send went: %v", err)
			case tc.says == "" && errors.As(err, &held):
				t.Fatalf("a refusal on its merits holds the send: %v", err)
			case tc.says != "" && (!errors.As(err, &held) || !strings.Contains(err.Error(), tc.says)):
				t.Fatalf("the refusal is %v, want it to hold the send saying %q", err, tc.says)
			case tc.says != "" && !errors.Is(err, memql.ErrInvalidArgument):
				t.Fatalf("a held send is not an invalid argument to errors.Is: %v", err)
			}
			if !tc.step {
				return
			}

			// The step.
			st = newStepWorld(t)
			tc.arrange(st)
			for key, value := range tc.args {
				st.setWelcome(key, value)
			}
			st.stepped()
			row := st.runRow()
			if st.m.postCount() != 0 {
				t.Fatalf("the step POSTed %d times", st.m.postCount())
			}
			if tc.says == "" {
				if str(row, "status") != "active" || integer(row, "attempts") != 1 || str(row, "lastError") == "" {
					t.Fatalf("a refusal on its merits left the run %v, want one attempt spent", row)
				}
				return
			}
			if str(row, "status") != "active" || integer(row, "attempts") != 0 || !strings.Contains(str(row, "lastError"), tc.says) ||
				!templateTime(row["nextAt"]).Equal(st.clock.read().Add(journeyHeldRetry)) {
				t.Fatalf("the held step is %v, want it due again in %s with no attempt spent, saying %q", row, journeyHeldRetry, tc.says)
			}
			if got := str(st.automation(), "lastError"); !strings.Contains(got, tc.says) {
				t.Fatalf("the automation says %q, want it to say %q", got, tc.says)
			}
		})
	}
}

// TestAStepHeldForItsLinkHostSendsOnceTheHostIsChosen: until its organization
// chooses where its email links open, a step waits as for any configuration
// an owner fixes where it stands, however long that takes: nothing is POSTed,
// no attempt is spent, it is due again in 15 minutes, and the run and the
// automation say to choose the link host. Once the host is chosen and the hold
// has passed, the step sends: one POST, ledgered as one attempt, and the run
// moves on.
func TestAStepHeldForItsLinkHostSendsOnceTheHostIsChosen(t *testing.T) {
	st := newStepWorld(t)
	st.e.removeRow("emailLinks", "self")
	st.heldFiveTimes(chooseLinkHost)
	if run, automation := str(st.runRow(), "lastError"), str(st.automation(), "lastError"); run != chooseLinkHost || automation != chooseLinkHost {
		t.Fatalf("the run says %q and the automation %q, want both to say %q", run, automation, chooseLinkHost)
	}
	st.e.setRow("emailLinks", emailLinksRow("self", "s1", "shop.example.test"))
	st.stepped()
	st.sentAndMovedOn(1)
	if row := st.delivery("welcome"); str(row, "status") != "sent" || integer(row, "attempts") != 1 {
		t.Fatalf("welcome's delivery is %v, want it sent and counted as one attempt", row)
	}
}

// TestJourneyPreflightFailuresStopWithoutSubmittingMail: a template can become
// unsendable after its automation was turned on, and each step checks it again
// before it is handed over. Unlike an unpublished template or a sender turned
// off, which hold the step, waiting changes nothing here: the step fails after
// its attempts, and nothing is ever handed over.
func TestJourneyPreflightFailuresStopWithoutSubmittingMail(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("template", "t1", func(row map[string]any) { row["htmlBody"] = "<p>Hello</p><!--" })
	for attempt := 1; attempt <= st.w.maxAttempts; attempt++ {
		st.stepped()
		row := st.runRow()
		if integer(row, "attempts") != attempt || str(row, "lastError") == "" {
			t.Fatalf("attempt %d: the run is %v", attempt, row)
		}
		if calls := st.m.callsTo(""); len(calls) != 0 {
			t.Fatalf("an unsendable template reached the sender: %v", calls)
		}
		if attempt < st.w.maxAttempts {
			if str(row, "status") != "active" || !templateTime(row["nextAt"]).After(st.clock.read()) {
				t.Fatalf("attempt %d: the retry is not delayed: %v", attempt, row)
			}
		} else if str(row, "status") != "failed" {
			t.Fatalf("not failed after its attempts: %v", row)
		}
		st.clock.later(24 * time.Hour)
	}
	if str(st.automation(), "lastError") == "" {
		t.Fatal("the failed run left the automation silent")
	}
	st.stepped()
	if calls := st.m.callsTo(""); len(calls) != 0 {
		t.Fatal("a failed run went on by itself")
	}
}

// TestAJourneyRunsItsStepsInOrder: a run asks its person to confirm, waits,
// sends welcome once they are subscribed and it is due, waits three days,
// sends followup and completes, with one POST for each email.
func TestAJourneyRunsItsStepsInOrder(t *testing.T) {
	st := newStepWorld(t)
	st.confirming()
	st.stepped()
	if row := st.runRow(); str(row, "status") != "waiting" || str(row, "stepId") != "confirm" || st.m.postCount() != 1 {
		t.Fatalf("after the confirmation the run is %v after %d POSTs, want it waiting at confirm after one", row, st.m.postCount())
	}
	// The person confirms, which makes their run due.
	st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "subscribed" })
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row["nextAt"] = st.clock.read().Format(time.RFC3339Nano) })
	st.stepped()
	if row := st.runRow(); str(row, "status") != "active" || str(row, "stepId") != "welcome" || st.m.postCount() != 1 {
		t.Fatalf("after the confirmation the run is %v after %d POSTs, want it at welcome", row, st.m.postCount())
	}
	st.stepped()
	if row := st.runRow(); str(row, "stepId") != "rest" || st.m.postCount() != 2 {
		t.Fatalf("after welcome the run is %v after %d POSTs, want it at the wait after two", row, st.m.postCount())
	}
	st.stepped()
	if row := st.runRow(); str(row, "stepId") != "followup" || !templateTime(row["nextAt"]).Equal(st.clock.read().Add(72*time.Hour)) {
		t.Fatalf("after the wait the run is %v, want followup due in three days", row)
	}
	st.stepped()
	if st.m.postCount() != 2 {
		t.Fatal("followup went before it was due")
	}
	st.clock.later(72 * time.Hour)
	st.stepped()
	row := st.runRow()
	if str(row, "status") != "completed" || !templateTime(row["completedAt"]).Equal(st.clock.read()) || st.m.postCount() != 3 {
		t.Fatalf("after followup the run is %v after %d POSTs, want it completed after three", row, st.m.postCount())
	}
	for _, step := range []string{"confirm", "welcome", "followup"} {
		if rec := st.m.record(st.intent(step)); rec.posts != 1 || rec.outcome != email.OutcomeAccepted {
			t.Errorf("%s was POSTed %d times, %v; want once, accepted", step, rec.posts, rec.outcome)
		}
	}
	st.clock.later(time.Hour)
	st.stepped()
	if st.m.postCount() != 3 {
		t.Fatal("a completed run sent again")
	}
}

// TestALateMemberExitsNotConfirmed: a run whose person never confirms waits
// out its confirmation's days and leaves, with nothing more sent.
func TestALateMemberExitsNotConfirmed(t *testing.T) {
	st := newStepWorld(t)
	st.confirming()
	st.stepped()
	st.clock.later(6 * 24 * time.Hour)
	st.stepped()
	if row := st.runRow(); str(row, "status") != "waiting" {
		t.Fatalf("before its days are out the run is %v, want it waiting", row)
	}
	st.clock.later(2 * 24 * time.Hour)
	st.stepped()
	row := st.runRow()
	if str(row, "status") != "exited" || str(row, "exitReason") != "not confirmed" || st.m.postCount() != 1 {
		t.Fatalf("a run past its confirmation's days is %v after %d POSTs, want it exited not confirmed after the one", row, st.m.postCount())
	}
}

// TestAMovedWaitingRunIsNeverSentItsConfirmationAgain: a run moved here from
// another instance as it was, waiting at its confirm step with its
// confirmation sent there and its deadline as its nextAt, has no receipt here.
// It is never sent the confirmation again: once its person is subscribed and
// it is due, it moves on to its next step and sends that; still pending past
// its deadline, it exits not confirmed.
func TestAMovedWaitingRunIsNeverSentItsConfirmationAgain(t *testing.T) {
	moved := func(t *testing.T, deadline time.Duration) *stepWorld {
		t.Helper()
		st := newStepWorld(t)
		st.confirming()
		st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
			row["status"], row["nextAt"] = "waiting", st.clock.read().Add(deadline).Format(time.RFC3339Nano)
		})
		return st
	}
	neverConfirmedAgain := func(st *stepWorld) {
		st.t.Helper()
		if st.receipt("confirm") != nil || st.delivery("confirm") != nil {
			st.t.Errorf("the confirmation was sent here: receipt %v, delivery %v", st.receipt("confirm"), st.delivery("confirm"))
		}
		for _, call := range st.m.callsTo("") {
			if call.message.IntentID == st.intent("confirm") {
				st.t.Errorf("the sender was asked about the confirmation: %+v", call)
			}
		}
	}
	t.Run("confirmed, and due", func(t *testing.T) {
		// The person confirmed there, and the run came due: the nudge of a
		// confirmation moves only its nextAt.
		st := moved(t, -time.Minute)
		st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "subscribed" })
		st.stepped()
		if row := st.runRow(); str(row, "status") != "active" || str(row, "stepId") != "welcome" || st.m.postCount() != 0 {
			t.Fatalf("the moved run is %v after %d POSTs, want it at welcome with nothing sent", row, st.m.postCount())
		}
		st.stepped()
		if row := st.runRow(); str(row, "stepId") != "rest" || st.m.record(st.intent("welcome")).posts != 1 || st.m.postCount() != 1 {
			t.Fatalf("the moved run is %v after %d POSTs, want welcome sent once", row, st.m.postCount())
		}
		neverConfirmedAgain(st)
	})
	t.Run("still pending past its deadline", func(t *testing.T) {
		st := moved(t, 7*24*time.Hour)
		st.stepped()
		if row := st.runRow(); str(row, "status") != "waiting" {
			t.Fatalf("before its deadline the moved run is %v, want it waiting", row)
		}
		st.clock.later(7*24*time.Hour + time.Minute)
		st.stepped()
		if row := st.runRow(); str(row, "status") != "exited" || str(row, "exitReason") != "not confirmed" {
			t.Fatalf("past its deadline the moved run is %v, want it exited not confirmed", row)
		}
		if calls := st.m.callsTo(""); len(calls) != 0 {
			t.Fatalf("the sender was called: %v", calls)
		}
		neverConfirmedAgain(st)
	})
}

// TestALeaverBetweenEnrollmentAndStepIsNeverMailed: a person who left after
// their run began, or whose address or membership is no longer the one the run
// was for, leaves the run at its next step with that reason, and nothing is
// reserved or POSTed. A suppression written after the step's own check is
// found by the send's, which skips the send and says so on the ledger.
func TestALeaverBetweenEnrollmentAndStepIsNeverMailed(t *testing.T) {
	digest := EmailDigest("person@example.test")
	person := func(field string, value any) func(*stepWorld) {
		return func(st *stepWorld) { st.e.change("recipient", "r1", func(row map[string]any) { row[field] = value }) }
	}
	for _, tc := range []struct {
		name, reason string
		leave        func(*stepWorld)
	}{
		{"unsubscribed", "unsubscribed", person("subscriptionStatus", "unsubscribed")},
		{"bounced", "bounced", person("subscriptionStatus", "bounced")},
		{"complained", "complained", person("subscriptionStatus", "complained")},
		{"on the list every organization shares", "suppressed", func(st *stepWorld) { st.e.setShared(digest, "hard_bounce") }},
		{"opted out of the organization", "suppressed", func(st *stepWorld) {
			st.e.setRow("suppression", map[string]any{"id": "v1:campaigns:suppression:" + organizationSuppressionID("self", digest),
				"accountId": "v1:accounts:account:self", "reason": "unsubscribed", "suppressedAt": templateStored.Format(time.RFC3339Nano), "liftedAt": ""})
		}},
		{"no longer there", "removed", func(st *stepWorld) {
			st.e.answerPages(func(s sendStatement) bool { return s.name == "recipientById" }, fakeAnswer{})
		}},
		{"a member again", "membership renewed", person("joinedAt", stepJoined.Add(24*time.Hour).Format(time.RFC3339Nano))},
		{"at another address", "address changed", func(st *stepWorld) {
			person("email", "moved@example.test")(st)
			person("emailDigest", EmailDigest("moved@example.test"))(st)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStepWorld(t)
			tc.leave(st)
			st.stepped()
			row := st.runRow()
			if str(row, "status") != "exited" || str(row, "exitReason") != tc.reason || !templateTime(row["completedAt"]).Equal(st.clock.read()) {
				t.Fatalf("the run is %v, want it exited for %q", row, tc.reason)
			}
			if calls := st.m.callsTo(""); len(calls) != 0 {
				t.Fatalf("the sender was called: %v", calls)
			}
			if st.receipt("welcome") != nil || st.delivery("welcome") != nil {
				t.Fatalf("the step wrote a receipt %v or a delivery %v", st.receipt("welcome"), st.delivery("welcome"))
			}
		})
	}
	t.Run("suppressed after the step's own check", func(t *testing.T) {
		st := newStepWorld(t)
		// The step reads both lists before it chooses; the send reads them
		// again. The address is put on the shared list in between.
		var once sync.Once
		st.e.after("query suppressionForOrganization", func(context.Context, string) {
			once.Do(func() { st.e.setShared(digest, "complaint") })
		})
		st.stepped()
		if row := st.runRow(); str(row, "status") != "exited" || str(row, "exitReason") != "suppressed" {
			t.Fatalf("the run is %v, want it exited suppressed", row)
		}
		if row := st.delivery("welcome"); str(row, "status") != "skipped" || str(row, "skipReason") != "complaint" {
			t.Fatalf("the skip is ledgered %v, want skipped for the complaint", row)
		}
		if len(st.m.callsTo("Reserve")) != 0 || len(st.m.callsTo("Send")) != 0 {
			t.Fatalf("the email was reserved or handed over: %v", st.m.callsTo(""))
		}
		if receipt := st.receipt("welcome"); receipt != nil {
			t.Fatalf("a skip wrote a receipt: %v", receipt)
		}
	})
}

// TestAPersonAnotherOfTheOrganizationAddedIsMailed: the automation is the
// organization's, and so are the people on its list, whoever put them there.
func TestAPersonAnotherOfTheOrganizationAddedIsMailed(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("recipient", "r1", func(row map[string]any) { row["ownerUserId"] = "v1:identity:user:owner-2" })
	st.stepped()
	st.sentAndMovedOn(1)
}

// TestAStepThatCouldNotReadEverythingIsMadeAgain: when the engine could not read
// something it shows no row for, it says so of the call alone. The step decides nothing
// from that: the person has not left, the receipt is not missing, the organization is not
// closed and no attempt is spent. The next pass sends the email, once.
func TestAStepThatCouldNotReadEverythingIsMadeAgain(t *testing.T) {
	unread := errors.New("the permissions could not be read")
	hidden := func(query string, times int) func(*stepWorld) {
		return func(st *stepWorld) {
			asked := 0
			st.e.answerPages(func(s sendStatement) bool {
				if s.name != query {
					return false
				}
				if asked++; asked != times {
					return false
				}
				auth.NoteReadFailure(s.ctx, unread)
				return true
			}, fakeAnswer{})
		}
	}
	for name, lose := range map[string]func(*stepWorld){
		"the person, as the step begins":         hidden("recipientById", 1),
		"the person, as the email is made":       hidden("recipientById", 2),
		"the template":                           hidden("templateById", 1),
		"the sender":                             hidden("senderIdentityById", 1),
		"the receipt":                            hidden("campaignSingleSendById", 1),
		"the organization, as the step begins":   hidden("clientAccountById", 1),
		"the organization, as the email is made": hidden("clientAccountById", 2),
	} {
		t.Run(name, func(t *testing.T) {
			st := newStepWorld(t)
			lose(st)
			if err := st.step(); err == nil {
				t.Error("the step says nothing of the read that failed")
			}
			st.untouched("after a read that failed")
			if posts := st.m.postCount(); posts != 0 {
				t.Fatalf("%d emails went out", posts)
			}
			st.stepped()
			st.sentAndMovedOn(1)
		})
	}
}

// TestAPauseThatLandsMidStepSendsNothing: a pause that lands before the POST
// leaves the step as it was, with no attempt and no receipt, and its email
// goes once after the automation is on again. A pause that lands after the
// POST leaves the email sent, as it is, and holds the steps after it.
func TestAPauseThatLandsMidStepSendsNothing(t *testing.T) {
	t.Run("before the POST", func(t *testing.T) {
		st := newStepWorld(t)
		var once sync.Once
		st.w.mail = hookedMailer{fakeMailer: st.m, beforeReserve: func() { once.Do(func() { st.setStatus("paused") }) }}
		before := st.runRow()
		st.stepped()
		if sends := st.m.callsTo("Send"); len(sends) != 0 {
			t.Fatalf("a paused automation handed its email over: %v", sends)
		}
		if receipt := st.receipt("welcome"); receipt != nil {
			t.Fatalf("a paused step wrote a receipt: %v", receipt)
		}
		if after := st.runRow(); !reflect.DeepEqual(after, before) {
			t.Fatalf("a paused step changed its run: %v, then %v", before, after)
		}
		if writes := st.e.writes(); len(writes) != 0 {
			t.Fatalf("writes = %v, want none", writes)
		}
		st.setStatus("active")
		st.stepped()
		st.sentAndMovedOn(1)
	})
	t.Run("after the POST", func(t *testing.T) {
		st := newStepWorld(t)
		var once sync.Once
		st.w.mail = hookedMailer{fakeMailer: st.m, afterSend: func() { once.Do(func() { st.setStatus("paused") }) }}
		st.stepped()
		st.sentAndMovedOn(1)
		if row := st.delivery("welcome"); str(row, "status") != "sent" {
			t.Fatalf("the email that went is ledgered %v, want sent", row)
		}
		// The wait, and the followup when it would be due, are held while
		// the automation is paused.
		waiting := st.runRow()
		for _, d := range []time.Duration{0, 72 * time.Hour, 24 * time.Hour} {
			st.clock.later(d)
			st.stepped()
		}
		if after := st.runRow(); !reflect.DeepEqual(after, waiting) || st.m.postCount() != 1 {
			t.Fatalf("a paused automation moved its run to %v after %d POSTs, want it held at %v", after, st.m.postCount(), waiting)
		}
		st.setStatus("active")
		st.stepped()
		st.clock.later(72 * time.Hour)
		st.stepped()
		if rec := st.m.record(st.intent("followup")); rec.posts != 1 || st.m.postCount() != 2 {
			t.Fatalf("followup was POSTed %d times, %d in all; want once more after the automation was on again", rec.posts, st.m.postCount())
		}
	})
}

// TestASendInDoubtWhenTheLeaseMovesIsNeverPostedAgain: worker A's POST gets no
// answer, and worker B takes the schedule over. While A still waits in the
// POST, B finds the step's keys busy and writes nothing. Once A gives them
// back, B asks the provider's record every 5 minutes and POSTs nothing: it
// finishes the step once the record says accepted, and fails it 24 hours after
// A's attempt if the record never says.
func TestASendInDoubtWhenTheLeaseMovesIsNeverPostedAgain(t *testing.T) {
	inDoubt := func(t *testing.T) (*stepWorld, *Worker, time.Time) {
		t.Helper()
		st := newStepWorld(t)
		st.g.wait = 50 * time.Millisecond
		b := st.second()
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		st.w.mail = hookedMailer{fakeMailer: st.m, beforeSend: func() { once.Do(func() { close(entered); <-release }) }}
		st.m.answer(postLost)
		attempted := st.clock.read()
		done := make(chan error, 1)
		go func() { done <- st.step() }()
		<-entered
		writes := len(st.e.writes())
		if err := st.stepOn(b, st.run); !errors.Is(err, memql.ErrWriteGateBusy) {
			t.Errorf("B stepped a run A holds: %v, want its keys busy", err)
		}
		if n := len(st.e.writes()); n != writes {
			t.Errorf("B wrote %d rows while A held the run's keys", n-writes)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("A's step: %v", err)
		}
		row := st.runRow()
		if str(row, "status") != "active" || integer(row, "attempts") != 0 || str(row, "lastError") != uncertainSendReason ||
			!templateTime(row["nextAt"]).Equal(attempted.Add(journeyUncertainRetry)) {
			t.Fatalf("after A's lost answer the run is %v, want it due in 5 minutes, in doubt", row)
		}
		if receipt := st.receipt("welcome"); str(receipt, "status") != receiptAttempting {
			t.Fatalf("after A's lost answer the receipt is %v, want it attempting", receipt)
		}
		// Five minutes on, the provider's record says nothing yet.
		st.clock.later(journeyUncertainRetry)
		if err := st.stepOn(b, st.run); err != nil {
			t.Fatal(err)
		}
		if row := st.runRow(); integer(row, "attempts") != 0 || str(row, "lastError") != uncertainSendReason ||
			!templateTime(row["nextAt"]).Equal(st.clock.read().Add(journeyUncertainRetry)) || st.m.postCount() != 1 {
			t.Fatalf("B left the run %v after %d POSTs, want it held again with nothing sent", row, st.m.postCount())
		}
		return st, b, attempted
	}
	t.Run("the record says accepted", func(t *testing.T) {
		st, b, attempted := inDoubt(t)
		st.m.settle(st.intent("welcome"), email.OutcomeAccepted, attempted)
		st.clock.later(journeyUncertainRetry)
		if err := st.stepOn(b, st.run); err != nil {
			t.Fatal(err)
		}
		st.sentAndMovedOn(1)
		if row := st.delivery("welcome"); str(row, "status") != "sent" || !templateTime(row["sentAt"]).Equal(attempted) {
			t.Fatalf("the ledger says %v, want sent at %s, when the provider took it", row, attempted)
		}
	})
	t.Run("the record never says", func(t *testing.T) {
		st, b, attempted := inDoubt(t)
		// The last pass held is due again exactly 24 hours after A's attempt.
		for _, at := range []time.Duration{time.Hour, 12 * time.Hour, journeyConfirmLimit - journeyUncertainRetry} {
			st.clock.to(attempted.Add(at))
			if err := st.stepOn(b, st.run); err != nil {
				t.Fatal(err)
			}
			if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != 0 || str(row, "lastError") != uncertainSendReason {
				t.Fatalf("%s after A's attempt the run is %v, want it held in doubt", at, row)
			}
		}
		st.clock.to(attempted.Add(journeyConfirmLimit))
		if err := st.stepOn(b, st.run); err != nil {
			t.Fatal(err)
		}
		if row := st.runRow(); str(row, "status") != "failed" || str(row, "lastError") != unconfirmedSendReason || integer(row, "attempts") != 0 {
			t.Fatalf("24 hours after A's attempt the run is %v, want it failed, unconfirmed", row)
		}
		if st.m.postCount() != 1 {
			t.Fatalf("%d POSTs, want A's one", st.m.postCount())
		}
		st.noResendPromised()
	})
}

// TestTheConnectionMovingBetweenStepsSendsNothingTwice: the instance's email
// connection moves from the resource one to the resource two between steps. A
// step one accepted is never sent again, and the next goes once through two. A
// step in doubt at one, its answer lost or its POST refused there, is never
// POSTed to two and keeps its intent: it waits, spending no attempt, and fails
// 24 hours after its attempt, saying nothing of sending it again.
func TestTheConnectionMovingBetweenStepsSendsNothingTwice(t *testing.T) {
	t.Run("accepted at one", func(t *testing.T) {
		st := newStepWorld(t)
		st.m.move("one")
		st.stepped()
		st.stepped()
		st.m.move("two")
		st.clock.later(72 * time.Hour)
		st.stepped()
		if row := st.runRow(); str(row, "status") != "completed" {
			t.Fatalf("the run is %v, want it completed", row)
		}
		if rec := st.m.record(st.intent("welcome")); rec.posts != 1 || rec.resource != "one" || rec.outcome != email.OutcomeAccepted {
			t.Errorf("welcome is %+v at the provider, want it POSTed once to one, accepted", rec)
		}
		if rec := st.m.record(st.intent("followup")); rec.posts != 1 || rec.resource != "two" || rec.outcome != email.OutcomeAccepted {
			t.Errorf("followup is %+v at the provider, want it POSTed once to two, accepted", rec)
		}
		// A run put back at welcome replays it, and sends nothing through two.
		st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
			row["status"], row["stepId"], row["stepIndex"], row["completedAt"] = "active", "welcome", 0, ""
			row["nextAt"] = st.clock.read().Format(time.RFC3339Nano)
		})
		st.stepped()
		if row := st.runRow(); str(row, "stepId") != "rest" || st.m.postCount() != 2 {
			t.Errorf("the run put back is %v after %d POSTs, want welcome replayed with nothing sent", row, st.m.postCount())
		}
	})
	for _, tc := range []struct {
		name   string
		answer mailAnswer
		// attempts is what the first attempt spent: a lost answer is in doubt
		// at once; a refusal is a failed attempt, and in doubt once the
		// reservation finds the intent held at one.
		attempts int
	}{
		{"its answer lost at one", postLost, 0},
		{"its POST refused at one", postRefused(503), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStepWorld(t)
			st.m.move("one")
			st.m.answer(tc.answer)
			attempted := st.clock.read()
			st.stepped()
			st.m.move("two")
			for _, at := range []time.Duration{5 * time.Minute, time.Hour} {
				st.clock.to(attempted.Add(at))
				st.stepped()
				if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != tc.attempts || str(row, "lastError") != uncertainSendReason ||
					!templateTime(row["nextAt"]).Equal(st.clock.read().Add(journeyUncertainRetry)) {
					t.Fatalf("%s after the attempt the run is %v, want it held 5 minutes in doubt with %d attempts", at, row, tc.attempts)
				}
			}
			// The receipt of a refused POST says failed, at the instant after
			// its attempt: 24 hours after the attempt are counted from then.
			for _, at := range []time.Duration{24*time.Hour + time.Second, 48 * time.Hour} {
				st.clock.to(attempted.Add(at))
				st.stepped()
				if row := st.runRow(); str(row, "status") != "failed" || str(row, "lastError") != unconfirmedSendReason || integer(row, "attempts") != tc.attempts {
					t.Fatalf("%s after the attempt the run is %v, want it failed, unconfirmed", at, row)
				}
			}
			if got := str(st.automation(), "lastError"); got != unconfirmedSendReason {
				t.Errorf("the automation says %q, want %q", got, unconfirmedSendReason)
			}
			if rec := st.m.record(st.intent("welcome")); rec.posts != 1 || rec.resource != "one" || st.m.postCount() != 1 {
				t.Errorf("welcome is %+v at the provider after %d POSTs, want one POST, to one", rec, st.m.postCount())
			}
			for _, call := range st.m.callsTo("") {
				if call.message.IntentID != st.intent("welcome") {
					t.Errorf("a %s went under %q, want welcome's intent", call.op, call.message.IntentID)
				}
			}
			st.noResendPromised()
		})
	}
}

// TestTheStepReadsEveryReceiptAndRowFresh: another node's cache can answer
// with a row as it was before its last write, and a step that acted on one
// could undo another's. Every read a step decides by is fresh, and none reads
// the email app's receipts itself.
func TestTheStepReadsEveryReceiptAndRowFresh(t *testing.T) {
	st := newStepWorld(t)
	// A step that sends, its answer lost, and one that replays it once the
	// provider's record says it was accepted.
	st.m.answer(postLost)
	st.stepped()
	st.m.settle(st.intent("welcome"), email.OutcomeAccepted, time.Time{})
	st.clock.later(journeyUncertainRetry)
	st.stepped()
	st.sentAndMovedOn(1)
	for _, name := range []string{"campaignSingleSendById", "providerDeliveryById", "journeyEnrollmentById", "journeyById", "recipientById",
		"suppressionByDigest", "suppressionForOrganization"} {
		reads := st.e.statements("query " + name)
		if len(reads) == 0 {
			t.Errorf("no step read %s", name)
		}
		for _, read := range reads {
			if !read.fresh {
				t.Errorf("%.80s was not read fresh", read.statement)
			}
		}
	}
	for _, s := range st.e.statements("") {
		if strings.Contains(s.statement, "emailSendOperationById") {
			t.Errorf("a step read the email app's receipt itself: %.80s", s.statement)
		}
	}

	// A one-step automation, its run completed by one worker; another, handed
	// the row its scan found before, steps it right after. A read that was not
	// fresh would show it the run and the receipt as they were.
	one := newStepWorld(t)
	one.setSteps(sendStep("welcome", "t1", "snd1"))
	scanned := one.runRow()
	one.stepped()
	if row := one.runRow(); str(row, "status") != "completed" {
		t.Fatalf("the one-step run is %v, want it completed", row)
	}
	writes, posts := len(one.e.writes()), one.m.postCount()
	if err := one.second().advanceEnrollment(context.Background(), "j1", scanned); err != nil {
		t.Fatal(err)
	}
	if n := len(one.e.writes()); n != writes {
		t.Errorf("the second worker wrote %d rows over a completed step", n-writes)
	}
	if n := one.m.postCount(); n != posts {
		t.Errorf("the second worker POSTed %d times", n-posts)
	}
}

// TestARunWriteThatFailsAfterAnAcceptedSendIsReplayedNotResent: the provider
// accepted a step's email, and the write that moves the run on failed. The step
// answers that error and the run stays where it was, due; the receipt is as an
// accepted send leaves it, complete. So the next pass replays the send from the
// receipt, asking the sender nothing, and moves the run on.
func TestARunWriteThatFailsAfterAnAcceptedSendIsReplayedNotResent(t *testing.T) {
	st := newStepWorld(t)
	before := st.runRow()
	writeFailed := errors.New("the write failed")
	st.e.failOnce("mutation advanceJourneyEnrollment", writeFailed)
	if err := st.step(); !errors.Is(err, writeFailed) {
		t.Fatalf("step = %v, want the run's failed write", err)
	}
	if st.m.postCount() != 1 || st.m.record(st.intent("welcome")).outcome != email.OutcomeAccepted {
		t.Fatalf("%d POSTs, welcome %v at the provider; want one, accepted", st.m.postCount(), st.m.record(st.intent("welcome")).outcome)
	}
	if after := st.runRow(); !reflect.DeepEqual(after, before) {
		t.Fatalf("the run is %v, then %v; want it as it was", before, after)
	}
	receipt := st.receipt("welcome")
	if result, _ := receipt["result"].(map[string]any); str(receipt, "status") != receiptComplete || !reflect.DeepEqual(result, map[string]any{
		"sent": true, "skipped": false, "recipientId": "r1", "sentAs": "news@shop.example.test",
	}) {
		t.Fatalf("the receipt is %v, want it complete with the accepted send's result", receipt)
	}
	if row := st.delivery("welcome"); str(row, "status") != "sent" {
		t.Fatalf("the ledger says %v, want sent", row)
	}
	calls := len(st.m.callsTo(""))
	st.stepped()
	if n := len(st.m.callsTo("")); n != calls {
		t.Fatalf("the next pass asked the sender %d more times, want none: it replays the receipt", n-calls)
	}
	st.sentAndMovedOn(1)
	if again := st.receipt("welcome"); !reflect.DeepEqual(again, receipt) {
		t.Fatalf("the replay rewrote the receipt: %v, then %v", receipt, again)
	}
}

// TestAStepsReceiptIsTheKeyItLocks: whichever way the run spells its owner, the
// receipt a step writes is the one whose key it holds, and every call to the
// sender carries that receipt's intent. The receipt keeps the owner as the run
// spells it.
func TestAStepsReceiptIsTheKeyItLocks(t *testing.T) {
	for _, owner := range []string{"v1:identity:user:owner-1", "owner-1"} {
		t.Run(owner, func(t *testing.T) {
			st := newStepWorld(t)
			st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row["ownerUserId"] = owner })
			st.stepped()
			id := singleSendReceiptID("owner-1", journeyRequestID(st.run, "welcome"))
			receipt := st.e.row("singleSendReceipt", id)
			if str(receipt, "status") != receiptComplete || str(receipt, "ownerUserId") != owner {
				t.Fatalf("the receipt %s is %v, want it complete and kept by %s", id, receipt, owner)
			}
			st.e.mu.Lock()
			receipts := len(st.e.rows["singleSendReceipt"])
			st.e.mu.Unlock()
			if receipts != 1 {
				t.Errorf("%d receipts, want the step's one", receipts)
			}
			keys := strings.Join([]string{"campaign-journey:journey:j1", "campaign-journey:recipient:r1",
				"campaign-journey:enrollment:" + st.run, "campaign-single-send:" + id}, " ")
			if events := st.g.events(); !slices.Contains(events, "take "+keys) {
				t.Errorf("the gate saw %v, want the step's keys taken as %q", events, keys)
			}
			calls := st.m.callsTo("")
			if len(calls) == 0 {
				t.Fatal("the sender was never called")
			}
			for _, call := range calls {
				if call.message.IntentID != "campaign-single:"+id {
					t.Errorf("a %s went under %q, want campaign-single:%s", call.op, call.message.IntentID, id)
				}
			}
		})
	}
}

// A run that names no owner is left as it is, and the node says so: its step's
// receipt is kept under a key the owner is part of.
func TestAStepLeavesARunWithNoOwner(t *testing.T) {
	st := newStepWorld(t)
	var logged bytes.Buffer
	st.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row["ownerUserId"] = "" })
	before := st.runRow()
	st.stepped()
	if after := st.runRow(); !reflect.DeepEqual(after, before) {
		t.Errorf("the run became %v", after)
	}
	if events := st.g.events(); len(events) != 0 {
		t.Errorf("the gate saw %v, want no key asked", events)
	}
	if writes := st.e.writes(); len(writes) != 0 {
		t.Errorf("writes = %v, want none", writes)
	}
	if calls := st.m.callsTo(""); len(calls) != 0 {
		t.Errorf("the sender was called: %v", calls)
	}
	if text := logged.String(); !strings.Contains(text, "level=WARN") || !strings.Contains(text, "journey=j1") ||
		!strings.Contains(text, "enrollment="+st.run) || strings.Contains(text, "recipient") {
		t.Errorf("logged %q, want a warning that names the automation and the run, and no person", text)
	}
}

// A run another automation, owner or organization holds since the scan is not
// the step's, nor is one its scan named for another owner, whose receipt key
// the step would hold: it is refused, and nothing is written or sent.
func TestAStepRefusesARunOutsideItsAutomation(t *testing.T) {
	for _, tc := range []struct {
		name, field, value string
		scanned            bool // only the scan says so; the run is as it was
	}{
		{"another automation", "journeyId", "j2", false},
		{"another owner", "ownerUserId", "v1:identity:user:owner-2", false},
		{"another organization", "accountId", "v1:accounts:account:client-b", false},
		{"a scan that named another owner", "ownerUserId", "v1:identity:user:owner-2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStepWorld(t)
			scanned := st.runRow()
			scanned[tc.field] = tc.value
			if !tc.scanned {
				st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row[tc.field] = tc.value })
			}
			err := st.w.advanceEnrollment(context.Background(), "j1", scanned)
			if err == nil || !strings.Contains(err.Error(), "automation enrollment scope changed") {
				t.Fatalf("err = %v, want the scope refused", err)
			}
			if writes := st.e.writes(); len(writes) != 0 {
				t.Errorf("writes = %v, want none", writes)
			}
			if calls := st.m.callsTo(""); len(calls) != 0 {
				t.Errorf("the sender was called: %v", calls)
			}
		})
	}
}

// A step holds the receipt key of the step its scan found. A run whose step is
// another by the time it is read again -- an edit removed its step, or another
// pass moved it on -- is written back at its own step, or at the step now at
// its index, due at once, and nothing is sent under a key the step did not
// take: the next pass takes that step's.
func TestAStepWhoseRunMovedOnSendsNothingUnderTheOldKey(t *testing.T) {
	t.Run("an edit removed its step", func(t *testing.T) {
		st := newStepWorld(t)
		st.setSteps(sendStep("followup", "t1", "snd1"))
		st.stepped()
		row := st.runRow()
		if str(row, "status") != "active" || str(row, "stepId") != "followup" || integer(row, "stepIndex") != 0 || integer(row, "attempts") != 0 ||
			!templateTime(row["nextAt"]).Equal(st.clock.read()) {
			t.Fatalf("the run is %v, want it at followup, due now", row)
		}
		if calls := st.m.callsTo(""); len(calls) != 0 {
			t.Fatalf("the sender was called under the removed step's key: %v", calls)
		}
		st.stepped()
		if rec := st.m.record(st.intent("followup")); rec.posts != 1 || str(st.runRow(), "status") != "completed" {
			t.Fatalf("followup is %+v at the provider and the run %v, want it sent once and the run completed", rec, st.runRow())
		}
	})
	// A scan that named another step than the run's -- one read before
	// another pass stepped it, say -- has the run written back at its own step
	// as it is: the attempts it spent there, its error, and its wait for a
	// confirmation are kept.
	t.Run("a scan that named another step, the run's tries spent", func(t *testing.T) {
		st := newStepWorld(t)
		scanned := st.runRow()
		st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
			row["stepId"], row["stepIndex"], row["attempts"], row["lastError"] = "followup", 2, 2, "the provider failed the request"
		})
		if err := st.w.advanceEnrollment(context.Background(), "j1", scanned); err != nil {
			t.Fatal(err)
		}
		row := st.runRow()
		if str(row, "status") != "active" || str(row, "stepId") != "followup" || integer(row, "stepIndex") != 2 || integer(row, "attempts") != 2 ||
			str(row, "lastError") != "the provider failed the request" || !templateTime(row["nextAt"]).Equal(st.clock.read()) {
			t.Fatalf("the run is %v, want it at followup as it was, due now", row)
		}
		if calls := st.m.callsTo(""); len(calls) != 0 {
			t.Fatalf("the sender was called under welcome's key: %v", calls)
		}
		// Its last attempt fails it.
		st.m.answer(postRefused(503))
		st.stepped()
		if row := st.runRow(); str(row, "status") != "failed" || integer(row, "attempts") != 3 {
			t.Fatalf("after one more refusal the run is %v, want it failed after its third attempt", row)
		}
	})
	t.Run("a scan that named another step, the run waiting for a confirmation", func(t *testing.T) {
		st := newStepWorld(t)
		scanned := st.runRow()
		st.confirming()
		st.e.change("journeyEnrollment", st.run, func(row map[string]any) { row["status"] = "waiting" })
		if err := st.w.advanceEnrollment(context.Background(), "j1", scanned); err != nil {
			t.Fatal(err)
		}
		if row := st.runRow(); str(row, "status") != "waiting" || str(row, "stepId") != "confirm" || !templateTime(row["nextAt"]).Equal(st.clock.read()) {
			t.Fatalf("the run is %v, want it waiting at confirm as it was, due now", row)
		}
		// Its wait is over, its person never confirmed: it leaves, and nothing
		// is sent again.
		st.stepped()
		if row := st.runRow(); str(row, "status") != "exited" || str(row, "exitReason") != "not confirmed" {
			t.Fatalf("the run is %v, want it exited not confirmed", row)
		}
		if calls := st.m.callsTo(""); len(calls) != 0 {
			t.Fatalf("the sender was called: %v", calls)
		}
	})
	t.Run("another pass moved it on", func(t *testing.T) {
		st := newStepWorld(t)
		scanned := st.runRow()
		if err := st.stepOn(st.second(), st.run); err != nil {
			t.Fatal(err)
		}
		calls := len(st.m.callsTo(""))
		if err := st.w.advanceEnrollment(context.Background(), "j1", scanned); err != nil {
			t.Fatal(err)
		}
		row := st.runRow()
		if str(row, "status") != "active" || str(row, "stepId") != "rest" || integer(row, "stepIndex") != 1 || !templateTime(row["nextAt"]).Equal(st.clock.read()) {
			t.Fatalf("the run is %v, want it at the wait, due now", row)
		}
		if n := len(st.m.callsTo("")); n != calls {
			t.Fatalf("the sender was called %d times under welcome's key", n-calls)
		}
		st.stepped()
		if row := st.runRow(); str(row, "stepId") != "followup" || st.m.postCount() != 1 {
			t.Fatalf("the run is %v after %d POSTs, want followup due after welcome's one", row, st.m.postCount())
		}
	})
}

// The node's pace is the node's: a step it refuses is left as it is, for the
// next pass, and the refusal goes back to the drain.
func TestARateLimitedStepIsLeftForTheNextPass(t *testing.T) {
	st := newStepWorld(t)
	st.w.limiter = newRateLimiter(1, func() time.Time { return stepStart })
	st.w.limiter.Allow()
	before := st.runRow()
	if err := st.step(); !errors.Is(err, errCampaignRateLimited) {
		t.Fatalf("err = %v, want the rate refused", err)
	}
	if after := st.runRow(); !reflect.DeepEqual(after, before) {
		t.Errorf("the run became %v", after)
	}
	if writes := st.e.writes(); len(writes) != 0 {
		t.Errorf("writes = %v, want none", writes)
	}
	if calls := st.m.callsTo(""); len(calls) != 0 {
		t.Errorf("the sender was called: %v", calls)
	}
}

// A step's log names the automation, the run, the template and the account,
// never the person: a person's id may be a hash of their address.
func TestAStepLogsNoPerson(t *testing.T) {
	st := newStepWorld(t)
	var logged bytes.Buffer
	st.w.logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	st.e.change("journey", "j1", func(row map[string]any) { row["lastError"] = "an earlier send was held" })
	// An answer lost; a pass in doubt; the provider's record says accepted,
	// and the automation's error cannot be cleared; then the wait; then a send
	// refused, and the person leaves.
	st.m.answer(postLost)
	st.stepped()
	st.clock.later(journeyUncertainRetry)
	st.stepped()
	st.m.settle(st.intent("welcome"), email.OutcomeAccepted, time.Time{})
	st.e.failOnce("mutation recordJourneyDrain", errors.New("the write failed"))
	st.clock.later(journeyUncertainRetry)
	st.stepped()
	st.stepped()
	st.clock.later(72 * time.Hour)
	st.m.answer(postRefused(503))
	st.stepped()
	st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
	st.clock.later(time.Hour)
	st.stepped()
	if row := st.runRow(); str(row, "status") != "exited" {
		t.Fatalf("the run is %v, want it exited", row)
	}
	text := logged.String()
	if !strings.Contains(text, "level=WARN") || !strings.Contains(text, "journey=j1") {
		t.Errorf("logged %q, want the error that could not be cleared, naming the automation", text)
	}
	for _, person := range []string{"r1", "person@example.test", EmailDigest("person@example.test"), "recipient"} {
		if strings.Contains(text, person) {
			t.Errorf("the log names the person (%q): %s", person, text)
		}
	}
}
