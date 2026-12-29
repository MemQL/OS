package campaigns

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
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/email"
)

// journey_retry_test.go -- an automation run that failed is started again by
// the person who runs the automation: back to active, due now, with no attempt
// spent and no error, so the drain takes it up with every rule it applies. The
// source tested the retry with its drain; these tests check what the retry
// writes, on the savingEngine of template_test.go. What the drain does with a
// retried run is C4's to test.

// runFailed is why the run e1 of retryWorld failed, and what its automation
// says.
const runFailed = "connection reset by peer"

// retryWorld is a world with the active journey j1 of self, whose run e1 for
// the person r1 failed at its step hello after three attempts.
func retryWorld(t *testing.T) *saveWorld {
	t.Helper()
	sw := newSaveWorld(t)
	sw.journeyResourcesIn("self")
	sw.engine.setRow(storedJourneyRow("j1", "self", "active", map[string]any{"lastError": runFailed}))
	sw.engine.setRow(recipientRow("r1", "self"))
	sw.engine.setRow(enrollmentRow("e1", "self", "j1", "r1", "failed", map[string]any{"lastError": runFailed, "attempts": 3}))
	return sw
}

// retry runs campaignRetryEnrollments as the owner for the journey j1, for the
// enrollments named, or for every failed one when none is, and answers how many
// it started again.
func (sw *saveWorld) retry(ids ...any) (int, error) {
	sw.t.Helper()
	args := map[string]any{"journeyId": "j1"}
	if ids != nil {
		args["enrollmentIds"] = ids
	}
	nodes, err := sw.w.handleRetryEnrollments(ownerCall(), args, 0)
	if err != nil {
		return 0, err
	}
	if len(nodes) != 1 || nodes[0].ID != "campaignRetryEnrollments" {
		sw.t.Fatalf("expected one campaignRetryEnrollments node, got %+v", nodes)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(nodes[0].Payload, &out); err != nil {
		sw.t.Fatal(err)
	}
	var retried, unconfirmed int
	if err := errors.Join(json.Unmarshal(out["retried"], &retried), json.Unmarshal(out["unconfirmed"], &unconfirmed)); err != nil || len(out) != 2 {
		sw.t.Fatalf("the receipt is %s, want {retried, unconfirmed}", nodes[0].Payload)
	}
	return retried, nil
}

// retried is retry for a call that must succeed.
func (sw *saveWorld) retried(ids ...any) int {
	sw.t.Helper()
	n, err := sw.retry(ids...)
	if err != nil {
		sw.t.Fatalf("campaignRetryEnrollments: %v", err)
	}
	return n
}

// asTheInstance fails the test unless call ran as the instance's journeys
// work: system:campaigns:journeys, synthetic, with internal origin.
func asTheInstance(t *testing.T, call engineCall) {
	t.Helper()
	ac, _ := auth.AccessFromContext(call.ctx)
	if ac == nil || !ac.Synthetic || ac.UserId != "system:campaigns:journeys" || !auth.OriginFromContext(call.ctx).IsInternal() {
		t.Errorf("%.50s ran as %+v, internal %v; want the instance's system:campaigns:journeys with internal origin",
			call.statement, ac, auth.OriginFromContext(call.ctx).IsInternal())
	}
}

func TestRetryEnrollmentsRefusesAnotherOrganizationsJourney(t *testing.T) {
	discoverytest.BothWays(t, testRetryEnrollmentsRefusesAnotherOrganizationsJourney)
}

func testRetryEnrollmentsRefusesAnotherOrganizationsJourney(t *testing.T) {
	sw := newSaveWorld(t)
	sw.engine.setRow(storedJourneyRow("j1", "client-b", "active", map[string]any{"lastError": runFailed}))
	sw.engine.setRow(recipientRow("r1", "client-b"))
	sw.engine.setRow(enrollmentRow("e1", "client-b", "j1", "r1", "failed", map[string]any{"lastError": runFailed}))
	before := maps.Clone(sw.engine.row("journeyEnrollment", "e1"))
	// The caller may send in self, and not in the organization of the journey.
	sw.capable = func(account, verb, resource string) bool { return account == "self" }

	_, err := sw.retry()
	if !errors.Is(err, without(errNoSendAuthority, "see")) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("error = %v, want %q", err, without(errNoSendAuthority, "see"))
	}
	if after := sw.engine.row("journeyEnrollment", "e1"); !reflect.DeepEqual(after, before) {
		t.Errorf("the refused retry changed the run: %v", after)
	}
	noWritesSince(t, sw.engine, 0)
	if scans := sw.engine.statements("query failedEnrollmentsForJourney"); len(scans) != 0 {
		t.Errorf("the refused retry looked for failed runs: %v", scans)
	}
	if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
		t.Errorf("the refused retry took the locks %v", keys)
	}
}

func TestRetryResetsOnlyFailedEnrollments(t *testing.T) {
	sw := retryWorld(t)
	stored := templateStored.Format(time.RFC3339Nano)
	sw.engine.setRow(recipientRow("r2", "self"))
	sw.engine.setRow(enrollmentRow("e2", "self", "j1", "r2", "completed", map[string]any{"completedAt": stored, "exitReason": "completed"}))
	completed := maps.Clone(sw.engine.row("journeyEnrollment", "e2"))
	var lent []context.Context
	var holds [][]string
	hold := sw.w.hold
	sw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		lent, holds = append(lent, ctx), append(holds, keys)
		return hold(ctx, keys...)
	}

	// A run that is not failed is left alone: naming it starts nothing.
	for _, named := range [][]any{{"no-such-enrollment"}, {"e2"}} {
		if n := sw.retried(named...); n != 0 {
			t.Fatalf("naming %v retried %d", named, n)
		}
	}
	noWritesSince(t, sw.engine, 0)

	if n := sw.retried("v1:campaigns:journeyEnrollment:e1", "e2"); n != 1 {
		t.Fatalf("retried %d, want 1", n)
	}
	row := sw.engine.row("journeyEnrollment", "e1")
	for field, want := range map[string]any{"status": "active", "nextAt": templateNow.Format(time.RFC3339Nano), "lastError": "", "exitReason": "",
		"completedAt": "", "stepId": "hello"} {
		if row[field] != want {
			t.Errorf("the retried run's %s is %v, want %v", field, row[field], want)
		}
	}
	if integer(row, "attempts") != 0 || integer(row, "stepIndex") != 0 || !templateTime(row["createdAt"]).After(templateStored) {
		t.Errorf("the retried run is %v, want no attempt spent, the same step, and a newer version", row)
	}
	if after := sw.engine.row("journeyEnrollment", "e2"); !reflect.DeepEqual(after, completed) {
		t.Errorf("the completed run became %v", after)
	}

	writes := sw.engine.writes()
	_, name, args := parseRenderedCall(writes[0].statement)
	if name != "advanceJourneyEnrollment" || args["enrollmentId"] != "e1" {
		t.Fatalf("the first write is %s(%v)", name, args)
	}
	if p, _ := writes[0].ctx.Value(permitKey{}).(permit); p != (permit{mutation: "advanceJourneyEnrollment", id: "e1", account: "self"}) {
		t.Errorf("the reset carried the permit %+v", p)
	}
	asTheInstance(t, writes[0])
	for _, prefix := range []string{"query failedEnrollmentsForJourney", "query journeyEnrollmentById"} {
		reads := sw.engine.statements(prefix)
		if len(reads) == 0 {
			t.Errorf("%s was never read", prefix)
		}
		for _, read := range reads {
			asTheInstance(t, read)
			if !memql.FreshReadFromContext(read.ctx) {
				t.Errorf("%.50s did not read fresh", read.statement)
			}
		}
	}
	// The automation is read as the caller: one they cannot read is not theirs
	// to retry.
	if read := sw.engine.statements("query journeyById")[0]; callerUserID(read.ctx) != "owner-1" || auth.OriginFromContext(read.ctx).IsInternal() {
		t.Errorf("the automation was first read as %q, internal %v", callerUserID(read.ctx), auth.OriginFromContext(read.ctx).IsInternal())
	}
	// The run's locks are the drain's for it, in one hold, then the
	// automation's to clear its error; none outlives the call, and none ends
	// when its caller leaves.
	want := [][]string{{"campaign-journey:journey:j1", "campaign-journey:recipient:r1", "campaign-journey:enrollment:e1",
		singleSendLock(singleSendReceiptID("owner-1", journeyRequestID("e1", "hello")))}, {"campaign-journey:journey:j1"}}
	if len(holds) != len(want) || !slices.Equal(holds[0], want[0]) || !slices.Equal(holds[1], want[1]) {
		t.Errorf("holds taken %v, want %v", holds, want)
	}
	if _, held := sw.gate.snapshot(); held != 0 {
		t.Errorf("%d locks still held", held)
	}
	for _, ctx := range lent {
		if ctx.Done() != nil {
			t.Error("a lock was taken on a context the caller's leaving ends")
		}
	}

	// Nothing is failed any more.
	if n := sw.retried(); n != 0 {
		t.Fatalf("retried %d with nothing failed", n)
	}
}

// A run the drain moved on between the retry's scan and its lock is the
// drain's: the retry reads it again under the lock and leaves it.
func TestARetryLeavesARunThatMovedOnSinceItsScan(t *testing.T) {
	for name, moved := range map[string]map[string]any{
		"retried already":         {"status": "active"},
		"at another step":         {"stepId": "later"},
		"of another owner":        {"ownerUserId": "v1:identity:user:owner-2"},
		"of another automation":   {"journeyId": "v1:campaigns:journey:j2"},
		"of another organization": {"accountId": "v1:accounts:account:client-b"},
		"gone":                    nil,
	} {
		t.Run(name, func(t *testing.T) {
			sw := retryWorld(t)
			sw.gate.taking = func() {
				if moved == nil {
					sw.engine.mu.Lock()
					delete(sw.engine.rows, "v1:campaigns:journeyEnrollment:e1")
					sw.engine.mu.Unlock()
					return
				}
				row := sw.engine.row("journeyEnrollment", "e1")
				maps.Copy(row, moved)
				sw.engine.setRow(row)
			}
			if n := sw.retried(); n != 0 {
				t.Fatalf("retried %d", n)
			}
			noWritesSince(t, sw.engine, 0)
			if said := sw.engine.row("journey", "j1")["lastError"]; said != runFailed {
				t.Errorf("the automation says %q", said)
			}
		})
	}
}

// The automation's error says why its runs failed. A retry that leaves none of
// them failed clears it. Otherwise only the next email that goes out clears it,
// and a retried run that leaves without a send (the person unsubscribed) would
// keep a failure that is over on the automation's page.
func TestARetryThatLeavesNothingFailedClearsTheAutomationsError(t *testing.T) {
	sw := retryWorld(t)
	// Naming a run that is not failed restarts nothing, and the failure stands.
	if n := sw.retried("no-such-enrollment"); n != 0 {
		t.Fatalf("retried %d enrollments that were not named", n)
	}
	if said := sw.engine.row("journey", "j1")["lastError"]; said != runFailed {
		t.Fatalf("a retry that restarted nothing left the automation saying %q", said)
	}
	if n := sw.retried(); n != 1 {
		t.Fatalf("retried %d, want 1", n)
	}
	journey := sw.engine.row("journey", "j1")
	if journey["lastError"] != "" || journey["status"] != "active" {
		t.Fatalf("the automation is %v with nothing failed, want it active with no error", journey)
	}
	writes := sw.engine.writes()
	last := writes[len(writes)-1]
	_, name, args := parseRenderedCall(last.statement)
	if name != "recordJourneyDrain" || args["journeyId"] != "j1" || args["lastError"] != "" || !templateTime(args["versionTime"]).After(templateStored) {
		t.Errorf("the error was cleared by %s(%v)", name, args)
	}
	if p, _ := last.ctx.Value(permitKey{}).(permit); p != (permit{mutation: "recordJourneyDrain", id: "j1", account: "self"}) {
		t.Errorf("the clearing carried the permit %+v", p)
	}
	asTheInstance(t, last)

	t.Run("an error that is not a retried run's own stays", func(t *testing.T) {
		sw := retryWorld(t)
		const held = "The sender news@example.test is turned off."
		sw.engine.setRow(storedJourneyRow("j1", "self", "active", map[string]any{"lastError": held}))
		if n := sw.retried(); n != 1 {
			t.Fatalf("retried %d, want 1", n)
		}
		if said := sw.engine.row("journey", "j1")["lastError"]; said != held {
			t.Errorf("the automation says %q, want %q kept", said, held)
		}
		if writes := sw.engine.writes(); len(writes) != 1 {
			t.Errorf("writes = %v, want the reset alone", writes)
		}
	})

	t.Run("a failed run left keeps it", func(t *testing.T) {
		sw := retryWorld(t)
		sw.engine.setRow(recipientRow("r2", "self"))
		sw.engine.setRow(enrollmentRow("e2", "self", "j1", "r2", "failed", map[string]any{"lastError": runFailed}))
		if n := sw.retried("e1"); n != 1 {
			t.Fatalf("retried %d, want 1", n)
		}
		if said := sw.engine.row("journey", "j1")["lastError"]; said != runFailed {
			t.Errorf("the automation says %q while e2 is still failed", said)
		}
	})
}

// The runs are reset before the automation's error is looked at, under the
// automation's lock. A retry that finds that lock busy (a drain step holds it)
// has still started the runs again: it answers so, and logs the error it left,
// which the drain clears when the next email goes out. Told to try again, the
// caller would find nothing failed, and the error would stay.
func TestARetryWhoseClearingFindsTheLockBusyIsDone(t *testing.T) {
	sw := retryWorld(t)
	var logged bytes.Buffer
	sw.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	hold := sw.w.hold
	sw.w.hold = func(ctx context.Context, keys ...string) (gateHold, error) {
		if slices.Equal(keys, []string{"campaign-journey:journey:j1"}) {
			return nil, fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}
		return hold(ctx, keys...)
	}
	if n := sw.retried(); n != 1 {
		t.Fatalf("retried %d, want 1", n)
	}
	if row := sw.engine.row("journeyEnrollment", "e1"); row["status"] != "active" || row["lastError"] != "" {
		t.Errorf("the run is %v, want it started again", row)
	}
	if said := sw.engine.row("journey", "j1")["lastError"]; said != runFailed {
		t.Errorf("the automation says %q, want its error left", said)
	}
	if writes := sw.engine.writes(); len(writes) != 1 {
		t.Errorf("writes = %v, want the reset alone", writes)
	}
	if text := logged.String(); !strings.Contains(text, "level=WARN") || !strings.Contains(text, "could not clear the automation error") ||
		!strings.Contains(text, "journey=j1") {
		t.Errorf("logged %q, want a warning that names the automation whose error was left", text)
	}
	if _, held := sw.gate.snapshot(); held != 0 {
		t.Errorf("%d locks still held", held)
	}
}

// A retry's reset of a run is one step phase, as a drain step is: the run is
// read again, and its locks checked before the reset is written, on a context
// that ends stepPhaseCeiling after the locks were taken, so a retry stalled on
// the engine gives them back. The write itself is waited for lockedWriteLimit
// at most (detachedWrite), which ends within the phase.
func TestARetrysResetIsOneStepPhase(t *testing.T) {
	sw := retryWorld(t)
	var checked []context.Context
	sw.gate.verifying = func(ctx context.Context, keys []string) {
		if len(keys) == 4 {
			checked = append(checked, ctx)
		}
	}
	start := time.Now()
	if n := sw.retried(); n != 1 {
		t.Fatalf("retried %d, want 1", n)
	}
	end := time.Now()
	inPhase := func(what string, ctx context.Context) time.Time {
		t.Helper()
		deadline, ok := ctx.Deadline()
		if !ok || deadline.Before(start.Add(stepPhaseCeiling)) || deadline.After(end.Add(stepPhaseCeiling)) {
			t.Errorf("%s had the deadline %v (%v), want stepPhaseCeiling after the run's locks were taken", what, deadline, ok)
		}
		return deadline
	}
	reads := sw.engine.statements("query journeyEnrollmentById")
	if len(reads) != 1 || len(checked) != 1 {
		t.Fatalf("the run was read again %d times and its locks checked %d times, want once each", len(reads), len(checked))
	}
	phase := inPhase("the run's second read", reads[0].ctx)
	if deadline := inPhase("the check of the run's locks", checked[0]); !deadline.Equal(phase) {
		t.Errorf("the locks were checked in another phase than the read: %v, %v", deadline, phase)
	}
	writes := sw.engine.writes()
	_, name, _ := parseRenderedCall(writes[0].statement)
	deadline, ok := writes[0].ctx.Deadline()
	if name != "advanceJourneyEnrollment" || !ok || deadline.After(phase) ||
		deadline.Before(start.Add(lockedWriteLimit)) || deadline.After(end.Add(lockedWriteLimit)) {
		t.Errorf("%s was written with the deadline %v (%v), want lockedWriteLimit after it started, within the phase that ends %v", name, deadline, ok, phase)
	}
}

func TestRetryEnrollmentIDsMustBeText(t *testing.T) {
	for _, raw := range []any{[]any{"e1", 2}, []any{nil}, "e1", 7, map[string]any{"enrollmentId": "e1"}} {
		_, err := retryEnrollmentIDs(raw)
		refusedAs(t, err, "enrollmentIds must be a list of text")
	}
	for _, tc := range []struct {
		raw  any
		want []string
	}{
		{nil, nil},
		{[]any{}, nil},
		{[]string{"e1", "v1:campaigns:journeyEnrollment:e2"}, []string{"e1", "e2"}},
		{[]any{"e1", " ", ""}, []string{"e1"}},
	} {
		ids, err := retryEnrollmentIDs(tc.raw)
		if err != nil || !slices.Equal(slices.Sorted(maps.Keys(ids)), tc.want) {
			t.Errorf("%#v named %v (%v), want %v", tc.raw, ids, err, tc.want)
		}
	}

	// The refusal comes before anything is read or locked.
	sw := retryWorld(t)
	_, err := sw.retry("e1", 2)
	refusedAs(t, err, "enrollmentIds must be a list of text")
	if calls := sw.engine.statements(""); len(calls) != 0 {
		t.Errorf("a refused retry reached the engine: %v", calls)
	}
	if keys, _ := sw.gate.snapshot(); len(keys) != 0 {
		t.Errorf("a refused retry took the locks %v", keys)
	}
}

func TestRetryEnrollmentsRefusesWhatItCannotRetry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(*saveWorld)
		journey string
		want    string
		refusal bool
	}{
		{"an archived automation", func(sw *saveWorld) {
			sw.engine.setRow(storedJourneyRow("j1", "self", "archived", nil))
		}, "j1", journeyArchived, true},
		{"an automation the caller cannot read", nil, "j9", journeyUnreadable, true},
		{"an automation id with a space", nil, "my journey", selectJourney, true},
		{"a run someone else is changing", func(sw *saveWorld) {
			sw.gate.err = fmt.Errorf("%w: lock wait ended", memql.ErrWriteGateBusy)
		}, "j1", journeyLocked, true},
		{"no write coordination", func(sw *saveWorld) { sw.w.hold = nil }, "j1", selectJourney, false},
		{"a gate that fails for another reason", func(sw *saveWorld) { sw.gate.err = errors.New("gate unavailable") }, "j1", "gate unavailable", false},
		{"a lock lost before the reset", func(sw *saveWorld) { sw.gate.lost = true }, "j1", memql.ErrWriteGateLost.Error(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := retryWorld(t)
			if tc.setup != nil {
				tc.setup(sw)
			}
			_, err := sw.w.handleRetryEnrollments(ownerCall(), map[string]any{"journeyId": tc.journey}, 0)
			if tc.refusal {
				refusedAs(t, err, tc.want)
			} else if err == nil || err.Error() != tc.want || errors.Is(err, memql.ErrInvalidArgument) {
				t.Errorf("error = %v, want the node's own %q", err, tc.want)
			}
			noWritesSince(t, sw.engine, 0)
			if row := sw.engine.row("journeyEnrollment", "e1"); row["status"] != "failed" {
				t.Errorf("the run is %v", row)
			}
			if _, held := sw.gate.snapshot(); held != 0 {
				t.Errorf("%d locks still held", held)
			}
		})
	}
}

// The retry asks the step's receipt before it starts a run again, on the send
// world of send_fakes_test.go: a run whose email went is settled as sent, one
// the provider did not take goes again under the same receipt, and one whose
// email may have gone is left failed and counted, never sent again.

// sendRetryWorld is a send's world with the active journey j1 of self, whose
// run e1 for the person r1 failed at its step hello after three attempts, as
// retryWorld has it.
func sendRetryWorld(t *testing.T) *sendWorld {
	t.Helper()
	sw := newSendWorld(t)
	sw.e.setRow("journey", storedJourneyRow("j1", "self", "active", map[string]any{"lastError": runFailed}))
	sw.e.setRow("journeyEnrollment", enrollmentRow("e1", "self", "j1", "r1", "failed", map[string]any{"lastError": runFailed, "attempts": 3}))
	return sw
}

// retryJ1 runs campaignRetryEnrollments as the owner for every failed run of
// the journey j1, and answers how many it started again and how many it left
// because their email may have gone.
func (sw *sendWorld) retryJ1() (retried, unconfirmed int, err error) {
	sw.t.Helper()
	nodes, err := sw.w.handleRetryEnrollments(ownerCall(), map[string]any{"journeyId": "j1"}, 0)
	if err != nil {
		return 0, 0, err
	}
	var out map[string]int
	if len(nodes) != 1 || nodes[0].ID != "campaignRetryEnrollments" || json.Unmarshal(nodes[0].Payload, &out) != nil || len(out) != 2 {
		sw.t.Fatalf("the retry answered %+v, want {retried, unconfirmed}", nodes)
	}
	return out["retried"], out["unconfirmed"], nil
}

func TestRetrySettlesAnAttemptTheProviderAccepted(t *testing.T) {
	sw := sendRetryWorld(t)
	sw.m.answer(postLost)
	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a send whose answer was lost reported success")
	}
	if row := sw.stepDelivery(stepRequest); row == nil || row["status"] != "failed" {
		t.Fatalf("the lost send's delivery is %v, want failed", row)
	}
	accepted := signupNow.Add(-time.Minute)
	sw.m.settle(singleSendIntent(stepReceiptID(stepRequest)), email.OutcomeAccepted, accepted)
	posts := sw.m.postCount()

	retried, unconfirmed, err := sw.retryJ1()
	if err != nil || retried != 1 || unconfirmed != 0 {
		t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 1 and 0", retried, unconfirmed, err)
	}
	receipt := sw.stepReceipt(stepRequest)
	if result, _ := receipt["result"].(map[string]any); receipt["status"] != receiptComplete || result["sent"] != true || result["recipientId"] != "r1" {
		t.Errorf("the receipt is %v, want it complete with {sent: true}", receipt)
	}
	row := sw.stepDelivery(stepRequest)
	if row["status"] != "sent" || row["lastError"] != "" || !templateTime(row["sentAt"]).Equal(accepted) || integer(row, "attempts") != 1 {
		t.Errorf("the delivery is %v, want it settled sent at %v, the provider's time", row, accepted)
	}
	if run := sw.e.row("journeyEnrollment", "e1"); run["status"] != "active" || integer(run, "attempts") != 0 {
		t.Errorf("the run is %v, want it started again", run)
	}
	if sw.m.postCount() != posts {
		t.Error("the retry posted the email")
	}
	// The ledger is the instance's to settle, under the step's keys.
	receiptKey := singleSendLock(stepReceiptID(stepRequest))
	settled := sw.e.statements("mutation settleDeferredSingleSend")
	if len(settled) != 1 || !settled[0].synthetic || settled[0].user != "system:campaigns:deliveries" || !settled[0].internal ||
		!slices.Contains(settled[0].held, receiptKey) {
		t.Errorf("the delivery was settled by %+v, want once, as the instance's deliveries, under %s", settled, receiptKey)
	}
	for _, read := range sw.e.statements("query providerDeliveryById") {
		if !read.fresh || !read.synthetic {
			t.Errorf("%.60s was read as %q, fresh %v", read.statement, read.user, read.fresh)
		}
	}
}

func TestRetryNeverTouchesACompleteReceipt(t *testing.T) {
	sw := sendRetryWorld(t)
	if _, err := sw.step(stepRequest, singleSend{}); err != nil {
		t.Fatal(err)
	}
	before := sw.stepReceipt(stepRequest)
	if before["status"] != receiptComplete {
		t.Fatalf("the receipt is %v, want complete", before)
	}
	written, calls := len(sw.e.statements("mutation recordCampaignSingleSend")), len(sw.m.callsTo(""))

	retried, unconfirmed, err := sw.retryJ1()
	if err != nil || retried != 1 || unconfirmed != 0 {
		t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 1 and 0", retried, unconfirmed, err)
	}
	if after := sw.stepReceipt(stepRequest); !reflect.DeepEqual(after, before) {
		t.Errorf("the complete receipt became %v", after)
	}
	if n := len(sw.e.statements("mutation recordCampaignSingleSend")); n != written {
		t.Errorf("the retry wrote the receipt %d times", n-written)
	}
	if n := len(sw.m.callsTo("")); n != calls {
		t.Errorf("the retry asked the sender %d times about an email that went", n-calls)
	}
	if run := sw.e.row("journeyEnrollment", "e1"); run["status"] != "active" {
		t.Errorf("the run is %v, want it started again", run)
	}
}

// An attempt the provider's record says it did not take is marked failed
// under the same receipt, and its run goes again: the next attempt asks C1
// under the same intent.
func TestRetryMarksAnAttemptNotAcceptedFailed(t *testing.T) {
	sw := sendRetryWorld(t)
	sw.m.answer(postLost)
	if _, err := sw.step(stepRequest, singleSend{}); err == nil {
		t.Fatal("a send whose answer was lost reported success")
	}
	sw.m.settle(singleSendIntent(stepReceiptID(stepRequest)), email.OutcomeNotAccepted, time.Time{})
	sends, reserves := len(sw.m.callsTo("Send")), len(sw.m.callsTo("Reserve"))

	retried, unconfirmed, err := sw.retryJ1()
	if err != nil || retried != 1 || unconfirmed != 0 {
		t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 1 and 0", retried, unconfirmed, err)
	}
	if receipt := sw.stepReceipt(stepRequest); receipt == nil || receipt["status"] != receiptFailed {
		t.Errorf("the receipt is %v, want it failed", receipt)
	}
	sw.e.mu.Lock()
	receipts := len(sw.e.rows["singleSendReceipt"])
	sw.e.mu.Unlock()
	if receipts != 1 {
		t.Errorf("%d receipts, want the step's one", receipts)
	}
	if run := sw.e.row("journeyEnrollment", "e1"); run["status"] != "active" || integer(run, "attempts") != 0 {
		t.Errorf("the run is %v, want it started again", run)
	}
	if len(sw.m.callsTo("Send")) != sends || len(sw.m.callsTo("Reserve")) != reserves {
		t.Error("the retry handed the email over")
	}
}

// A failed receipt whose attempt the provider's record settles, either way,
// starts its run again with nothing written to it, and the step then sends
// under the same receipt and intent. Not accepted, the provider took nothing:
// one new POST goes under that intent. Accepted, the provider holds the email
// under that intent and takes nothing more: the step's message is sealed anew
// (its links carry fresh tokens), so the provider's side refuses it as another
// message, with no POST, and the step is in doubt until its next attempt reads
// the record and replays it as sent.
func TestRetryStartsAFailedAttemptAgainUnderItsReceipt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome email.Outcome
		posts   int // POSTs in all once the step has gone again
	}{
		{"not accepted", email.OutcomeNotAccepted, 2},
		{"accepted", email.OutcomeAccepted, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := sendRetryWorld(t)
			sw.m.answer(postRefused(503))
			if _, err := sw.step(stepRequest, singleSend{}); err == nil {
				t.Fatal("a refused send reported success")
			}
			intent, accepted := singleSendIntent(stepReceiptID(stepRequest)), signupNow.Add(-time.Minute)
			if tc.outcome == email.OutcomeAccepted {
				sw.m.settle(intent, email.OutcomeAccepted, accepted)
			}
			receipt := sw.stepReceipt(stepRequest)
			if receipt["status"] != receiptFailed {
				t.Fatalf("the receipt is %v, want failed", receipt)
			}
			written := len(sw.e.statements("mutation recordCampaignSingleSend"))

			retried, unconfirmed, err := sw.retryJ1()
			if err != nil || retried != 1 || unconfirmed != 0 {
				t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 1 and 0", retried, unconfirmed, err)
			}
			if n := len(sw.e.statements("mutation recordCampaignSingleSend")); n != written {
				t.Errorf("the retry wrote the receipt %d times", n-written)
			}
			if after := sw.stepReceipt(stepRequest); !reflect.DeepEqual(after, receipt) {
				t.Errorf("the receipt became %v", after)
			}
			if run := sw.e.row("journeyEnrollment", "e1"); run["status"] != "active" || integer(run, "attempts") != 0 {
				t.Errorf("the run is %v, want it started again", run)
			}

			got, err := sw.step(stepRequest, singleSend{})
			if tc.outcome == email.OutcomeAccepted {
				var doubt uncertainSend
				if !errors.As(err, &doubt) {
					t.Fatalf("the step answered %v %v, want it in doubt", got, err)
				}
				got, err = sw.step(stepRequest, singleSend{})
				if err != nil || got["sent"] != true || got["replayed"] != true {
					t.Fatalf("the next attempt answered %v %v, want it replayed as sent", got, err)
				}
				if row := sw.stepDelivery(stepRequest); row["status"] != "sent" || !templateTime(row["sentAt"]).Equal(accepted) {
					t.Errorf("the delivery is %v, want it sent at %v, the provider's time", row, accepted)
				}
			} else if err != nil || got["sent"] != true {
				t.Fatalf("the step answered %v %v, want it sent", got, err)
			}
			if n := sw.m.postCount(); n != tc.posts {
				t.Errorf("%d POSTs, want %d", n, tc.posts)
			}
			for _, call := range sw.m.callsTo("Send") {
				if call.message.IntentID != intent {
					t.Errorf("a send went under %q, want the step's intent %q", call.message.IntentID, intent)
				}
			}
			sw.e.mu.Lock()
			receipts := len(sw.e.rows["singleSendReceipt"])
			sw.e.mu.Unlock()
			if after := sw.stepReceipt(stepRequest); receipts != 1 || after["status"] != receiptComplete {
				t.Errorf("%d receipts, the step's %v; want the step's one, complete", receipts, after)
			}
		})
	}
}

// A run whose receipt reads unknown, behind an attempt in doubt or a
// failure held at a resource the connection left, may have had its email
// accepted. The retry leaves it failed, unsent and as it was, and counts it.
func TestRetryLeavesARunWhoseEmailMayHaveGone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(*sendWorld)
		status  string
	}{
		{"an attempt in doubt", func(sw *sendWorld) { sw.m.answer(postLost) }, receiptAttempting},
		{"a failure held where the connection left it", func(sw *sendWorld) { sw.m.answer(postRefused(503)) }, receiptFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := sendRetryWorld(t)
			tc.arrange(sw)
			if _, err := sw.step(stepRequest, singleSend{}); err == nil {
				t.Fatal("the step's send reported success")
			}
			sw.m.move("resource-b")
			if receipt := sw.stepReceipt(stepRequest); receipt["status"] != tc.status {
				t.Fatalf("the receipt is %v, want %s", receipt, tc.status)
			}
			run, receipt, journey := sw.e.row("journeyEnrollment", "e1"), sw.stepReceipt(stepRequest), sw.e.row("journey", "j1")
			writes, sends, reserves := len(sw.e.writes()), len(sw.m.callsTo("Send")), len(sw.m.callsTo("Reserve"))

			retried, unconfirmed, err := sw.retryJ1()
			if err != nil || retried != 0 || unconfirmed != 1 {
				t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 0 and 1", retried, unconfirmed, err)
			}
			if after := sw.e.row("journeyEnrollment", "e1"); !reflect.DeepEqual(after, run) {
				t.Errorf("the run became %v, want it left failed", after)
			}
			if after := sw.stepReceipt(stepRequest); !reflect.DeepEqual(after, receipt) {
				t.Errorf("the receipt became %v", after)
			}
			if after := sw.e.row("journey", "j1"); !reflect.DeepEqual(after, journey) {
				t.Errorf("the automation became %v, want its error kept", after)
			}
			if n := len(sw.e.writes()); n != writes {
				t.Errorf("the retry wrote %d rows", n-writes)
			}
			if len(sw.m.callsTo("Send")) != sends || len(sw.m.callsTo("Reserve")) != reserves {
				t.Error("the retry handed the email over")
			}
			if asked := sw.m.callsTo("DeliveryOutcome"); len(asked) == 0 || asked[len(asked)-1].message.IntentID != singleSendIntent(stepReceiptID(stepRequest)) {
				t.Errorf("the provider's record was asked %v, want it asked under the step's intent", asked)
			}
		})
	}
}

// A step's receipt is kept under its run's owner and its request. The retry finds the
// receipt of a step whose email may have gone, whichever way the run has come to spell its
// owner, and leaves the run failed: with no receipt found, it would start the run again.
func TestTheRetryReadsTheReceiptTheStepWrote(t *testing.T) {
	for _, spelled := range []string{stepOwner, "owner-1"} {
		t.Run(spelled, func(t *testing.T) {
			sw := sendRetryWorld(t)
			stored := str(sw.e.row("journeyEnrollment", "e1"), "ownerUserId")
			if stored != stepOwner {
				t.Fatalf("the run's owner is stored as %q, want %q", stored, stepOwner)
			}
			// The step's send for the stored owner, its answer lost: the
			// receipt says an attempt began.
			sw.m.answer(postLost)
			if _, err := sw.step(stepRequest, singleSend{}); err == nil {
				t.Fatal("a send whose answer was lost reported success")
			}
			written := sw.stepReceipt(stepRequest)
			if written["status"] != receiptAttempting || written["ownerUserId"] != stored {
				t.Fatalf("the receipt is %v, want it attempting, on the record of %s", written, stored)
			}
			sw.e.change("journeyEnrollment", "e1", func(row map[string]any) { row["ownerUserId"] = spelled })
			run, reads := sw.e.row("journeyEnrollment", "e1"), len(sw.e.statements("query campaignSingleSendById"))

			retried, unconfirmed, err := sw.retryJ1()
			if err != nil || retried != 0 || unconfirmed != 1 {
				t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want 0 and 1", retried, unconfirmed, err)
			}
			if asked := sw.e.statements("query campaignSingleSendById")[reads:]; len(asked) != 1 {
				t.Errorf("the retry read the receipt %d times, want once", len(asked))
			} else if asTheAppsOwn(t, asked[0], "journeys"); !asked[0].fresh || !asked[0].internal {
				t.Errorf("the retry read the receipt as %+v, want fresh, with internal origin", asked[0])
			}
			if after := sw.e.row("journeyEnrollment", "e1"); !reflect.DeepEqual(after, run) {
				t.Errorf("the run became %v, want it left failed", after)
			}
			if after := sw.stepReceipt(stepRequest); !reflect.DeepEqual(after, written) {
				t.Errorf("the receipt became %v", after)
			}
			if sw.m.postCount() != 1 {
				t.Errorf("%d POSTs, want the step's one", sw.m.postCount())
			}
		})
	}
}

// The retry takes the step's four keys, in one hold and in the step's order,
// the receipt's last. One of them busy leaves the run failed, and the warning
// names the automation and the run, not a person.
func TestTheRetryTakesTheStepsKeys(t *testing.T) {
	sw := sendRetryWorld(t)
	if retried, _, err := sw.retryJ1(); err != nil || retried != 1 {
		t.Fatalf("the retry answered %d (%v), want 1", retried, err)
	}
	keys := "campaign-journey:journey:j1 campaign-journey:recipient:r1 campaign-journey:enrollment:e1 " + singleSendLock(stepReceiptID(stepRequest))
	if events := sw.g.events(); !slices.Contains(events, "take "+keys) {
		t.Errorf("the gate saw %v, want the run's keys taken as %q", events, keys)
	}

	busy := sendRetryWorld(t)
	var logged bytes.Buffer
	busy.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	busy.g.wait = 50 * time.Millisecond
	other, err := busy.g.hold(context.Background(), singleSendLock(stepReceiptID(stepRequest)))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	run := busy.e.row("journeyEnrollment", "e1")
	_, _, err = busy.retryJ1()
	refusedAs(t, err, journeyLocked)
	if after := busy.e.row("journeyEnrollment", "e1"); !reflect.DeepEqual(after, run) {
		t.Errorf("the run became %v, want it left failed", after)
	}
	if writes := busy.e.writes(); len(writes) != 0 {
		t.Errorf("writes = %v, want none", writes)
	}
	if text := logged.String(); !strings.Contains(text, "level=WARN") || !strings.Contains(text, "journey=j1") ||
		!strings.Contains(text, "enrollment=e1") || strings.Contains(text, "recipient") {
		t.Errorf("logged %q, want a warning that names the automation and the run, and no person", text)
	}
}

// A failed run that names no owner is left as it is: the step's receipt is kept
// under a key the owner is part of.
func TestARetryLeavesARunWithNoOwner(t *testing.T) {
	sw := sendRetryWorld(t)
	var logged bytes.Buffer
	sw.w.logger = slog.New(slog.NewTextHandler(&logged, nil))
	sw.e.change("journeyEnrollment", "e1", func(row map[string]any) { row["ownerUserId"] = "" })
	run := sw.e.row("journeyEnrollment", "e1")

	retried, unconfirmed, err := sw.retryJ1()
	if err != nil || retried != 0 || unconfirmed != 0 {
		t.Fatalf("the retry answered %d retried, %d unconfirmed (%v), want neither", retried, unconfirmed, err)
	}
	if after := sw.e.row("journeyEnrollment", "e1"); !reflect.DeepEqual(after, run) {
		t.Errorf("the run became %v", after)
	}
	if writes := sw.e.writes(); len(writes) != 0 {
		t.Errorf("writes = %v, want none", writes)
	}
	if events := sw.g.events(); len(events) != 0 {
		t.Errorf("the gate saw %v, want no key asked", events)
	}
	if reads := sw.e.statements("query campaignSingleSendById"); len(reads) != 0 {
		t.Errorf("a receipt was read: %v", reads)
	}
	if text := logged.String(); !strings.Contains(text, "level=WARN") || !strings.Contains(text, "journey=j1") || !strings.Contains(text, "enrollment=e1") {
		t.Errorf("logged %q, want a warning that names the automation and the run", text)
	}
}

// What a step does with a retried run, on the step world of
// journey_step_test.go: a retried run sends what its step would have sent,
// once, and nothing to a person who has left. A run whose email the provider
// accepted replays it as sent; a changed message goes only where the provider
// took nothing.

// retry runs campaignRetryEnrollments as the owner on j1's failed runs, the
// ones named when any are, and answers how many it started again.
func (st *stepWorld) retry(ids ...any) int {
	st.t.Helper()
	args := map[string]any{"journeyId": "j1"}
	if ids != nil {
		args["enrollmentIds"] = ids
	}
	nodes, err := st.w.handleRetryEnrollments(ownerCall(), args, 0)
	if err != nil {
		st.t.Fatal(err)
	}
	var out map[string]int
	if len(nodes) != 1 || json.Unmarshal(nodes[0].Payload, &out) != nil {
		st.t.Fatalf("the retry answered %+v", nodes)
	}
	return out["retried"]
}

// refusedThrice has the provider refuse welcome's email with status at three
// steps an hour apart, which fails r1's run.
func (st *stepWorld) refusedThrice(status int) {
	st.t.Helper()
	st.m.answer(postRefused(status), postRefused(status), postRefused(status))
	for range 3 {
		st.stepped()
		st.clock.later(time.Hour)
	}
	if row := st.runRow(); str(row, "status") != "failed" || integer(row, "attempts") != 3 || st.m.postCount() != 3 {
		st.t.Fatalf("after %d refusals the run is %v, want it failed", st.m.postCount(), row)
	}
	if receipt := st.receipt("welcome"); str(receipt, "status") != receiptFailed {
		st.t.Fatalf("the refused step's receipt is %v, want failed", receipt)
	}
}

func TestRetryEnrollmentsResetsFailedOnesAndTheySend(t *testing.T) {
	st := newStepWorld(t)
	st.refusedThrice(503)
	if str(st.automation(), "lastError") == "" {
		t.Fatal("the failed run left the automation silent")
	}
	// A run that is not failed is left alone: naming it retries nothing.
	if got := st.retry("no-such-run"); got != 0 {
		t.Fatalf("retried %d runs that were not named", got)
	}
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	row := st.runRow()
	if str(row, "status") != "active" || integer(row, "attempts") != 0 || str(row, "lastError") != "" || !templateTime(row["nextAt"]).Equal(st.clock.read()) {
		t.Fatalf("the retried run is %v, want it active, due now, with no attempt or error", row)
	}
	st.stepped()
	st.sentAndMovedOn(4)
	if got := str(st.automation(), "lastError"); got != "" {
		t.Fatalf("the automation still says %q", got)
	}
	for _, call := range st.m.callsTo("Send") {
		if call.message.IntentID != st.intent("welcome") {
			t.Errorf("a send went under %q, want the step's one intent", call.message.IntentID)
		}
	}
	// Nothing is failed any more.
	if got := st.retry(); got != 0 {
		t.Fatalf("retried %d with nothing failed", got)
	}
	st.stepped()
	if st.m.postCount() != 4 {
		t.Fatal("a second retry sent again")
	}
}

// A complete receipt is an email that went. A retried run replays it, and the
// person is not mailed twice.
func TestRetryEnrollmentsNeverResetsACompleteReceipt(t *testing.T) {
	st := newStepWorld(t)
	st.stepped()
	st.sentAndMovedOn(1)
	receipt := st.receipt("welcome")
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
		row["status"], row["stepId"], row["stepIndex"], row["lastError"] = "failed", "welcome", 0, "forced"
	})
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	if after := st.receipt("welcome"); !reflect.DeepEqual(after, receipt) {
		t.Fatalf("the retry rewrote a complete receipt: %v, then %v", receipt, after)
	}
	st.stepped()
	st.sentAndMovedOn(1)
	if after := st.receipt("welcome"); !reflect.DeepEqual(after, receipt) {
		t.Fatalf("the replay rewrote a complete receipt: %v, then %v", receipt, after)
	}
}

func TestRetryEnrollmentsDoesNotSendToAnUnsubscribedPerson(t *testing.T) {
	st := newStepWorld(t)
	st.e.change("journeyEnrollment", st.run, func(row map[string]any) {
		row["status"], row["attempts"], row["lastError"] = "failed", 3, "the provider failed the request"
	})
	st.e.change("recipient", "r1", func(row map[string]any) { row["subscriptionStatus"] = "unsubscribed" })
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	st.stepped()
	if row := st.runRow(); str(row, "status") != "exited" || str(row, "exitReason") != "unsubscribed" {
		t.Fatalf("a person who left is %v, want them exited", row)
	}
	if calls := st.m.callsTo(""); len(calls) != 0 {
		t.Fatalf("the sender was called: %v", calls)
	}
}

// A send the provider accepted after its run gave up on it is not sent again
// by a retry: the provider's record completes the receipt, and the step
// replays it as sent.
func TestRetryEnrollmentsDoesNotResendWhatTheProviderAccepted(t *testing.T) {
	st := newStepWorld(t)
	st.m.answer(postLost)
	st.stepped()
	st.clock.later(journeyConfirmLimit)
	st.stepped()
	if row := st.runRow(); str(row, "status") != "failed" || str(row, "lastError") != unconfirmedSendReason {
		t.Fatalf("the unconfirmed send left %v, want it failed", row)
	}
	st.m.settle(st.intent("welcome"), email.OutcomeAccepted, time.Time{})
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	if got := str(st.receipt("welcome"), "status"); got != receiptComplete {
		t.Fatalf("the accepted attempt's receipt is %q, want complete", got)
	}
	// The ledger says what the provider says, as a reconciled send's does.
	if row := st.delivery("welcome"); str(row, "status") != "sent" || str(row, "lastError") != "" || !templateTime(row["sentAt"]).Equal(st.clock.read()) {
		t.Fatalf("the ledger says %v after the retry, want sent at %s", row, st.clock.read())
	}
	st.stepped()
	st.sentAndMovedOn(1)
}

// TestRetryAfterTheStepsSenderChangedSendsTheNewMessageOnce: the provider
// refused a step every time, so its run failed. The owner gives the step
// another sender and retries the run, as the automation page says to. Nothing
// was accepted under the refused attempts, so the changed message goes, once,
// from the new sender, under the same intent, marked revised.
func TestRetryAfterTheStepsSenderChangedSendsTheNewMessageOnce(t *testing.T) {
	st := newStepWorld(t)
	st.refusedThrice(400)
	refused := st.receipt("welcome")
	st.changeSender("other@shop.example.test")
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	st.stepped()
	st.sentAndMovedOn(4)
	sends := st.m.callsTo("Send")
	last := sends[len(sends)-1]
	if last.as.Address != "other@shop.example.test" || !last.message.Revised || last.message.IntentID != st.intent("welcome") {
		t.Fatalf("the retry sent from %q (revised: %v) under %q, want the new sender's changed message under the step's intent",
			last.as.Address, last.message.Revised, last.message.IntentID)
	}
	receipt := st.receipt("welcome")
	if str(receipt, "status") != receiptComplete || str(receipt, "fingerprint") == str(refused, "fingerprint") {
		t.Fatalf("the receipt is %v, want it complete for the changed message", receipt)
	}
	st.stepped()
	if st.m.postCount() != 4 {
		t.Fatal("the changed message was sent again")
	}
}

// TestASendThatMayHaveGoneKeepsRefusingAChangedMessage: a step whose answer
// was lost may have been accepted, so its receipt keeps saying an attempt
// began. A changed step is refused under that receipt, and nothing is handed
// over: only a definite refusal frees the request for another message.
func TestASendThatMayHaveGoneKeepsRefusingAChangedMessage(t *testing.T) {
	st := newStepWorld(t)
	st.m.answer(postLost)
	st.stepped()
	if got := str(st.receipt("welcome"), "status"); got != receiptAttempting {
		t.Fatalf("a lost answer left the receipt %q, want it attempting", got)
	}
	st.changeSender("other@shop.example.test")
	st.clock.later(6 * time.Minute)
	st.stepped()
	row := st.runRow()
	if st.m.postCount() != 1 || !strings.Contains(str(row, "lastError"), "already names a different message") {
		t.Fatalf("a changed step under an attempting receipt: %d POSTs, run %v; want it refused, nothing handed over", st.m.postCount(), row)
	}
	if sends := st.m.callsTo("Send"); len(sends) != 1 {
		t.Fatalf("the changed step was handed over: %v", sends)
	}
	if got := str(st.receipt("welcome"), "status"); got != receiptAttempting {
		t.Fatalf("the refusal changed the receipt to %q", got)
	}
}

// TestARevisedSendTakesNothingTwiceWhenTheProviderTookTheFirstAfterAll: a
// step's first send did not seem to go -- its answer was lost and the
// provider's record then said it did not accept it, or the provider answered
// with a server error -- so its receipt fails and the step is due again, and
// the owner gives it another sender. The changed message goes under the same
// intent, and the provider, which took the first send after all, holds the
// earlier submission: the person gets one email, the first. Until the
// provider's record says what became of it, the receipt keeps saying an
// attempt may have gone and the ledger keeps the first send's row, failed;
// then both say sent: of the first message, from the first sender, when it
// was taken.
func TestARevisedSendTakesNothingTwiceWhenTheProviderTookTheFirstAfterAll(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first mailAnswer
		// settle brings the first send to a failed receipt, the step due again.
		settle func(st *stepWorld)
	}{
		{"after the provider's record said it did not accept it", postLost, func(st *stepWorld) {
			st.m.settle(st.intent("welcome"), email.OutcomeNotAccepted, time.Time{})
			st.clock.later(6 * time.Minute)
			st.stepped()
		}},
		{"after a server error", postRefused(503), func(*stepWorld) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStepWorld(t)
			st.m.answer(tc.first, postHeldEarlier)
			first := st.clock.read()
			st.stepped()
			tc.settle(st)
			if row := st.runRow(); str(row, "status") != "active" || integer(row, "attempts") != 1 || str(st.receipt("welcome"), "status") != receiptFailed {
				t.Fatalf("the first send left the step %v, want it due again with its receipt failed", row)
			}
			st.changeSender("other@shop.example.test")
			st.clock.later(2 * time.Minute)
			st.stepped()
			if rec := st.m.record(st.intent("welcome")); st.m.postCount() != 2 || rec.outcome == email.OutcomeAccepted {
				t.Fatalf("%d POSTs, the provider's record %v; want the changed message POSTed once and held as an earlier submission's", st.m.postCount(), rec.outcome)
			}
			if got := str(st.receipt("welcome"), "status"); got != receiptAttempting {
				t.Fatalf("while the provider's outcome is unknown the receipt is %q, want it saying an attempt may have gone", got)
			}
			if row := st.delivery("welcome"); str(row, "status") != "failed" || str(row, "senderIdentityId") != "snd1" {
				t.Fatalf("while the provider's outcome is unknown the ledger says %v, want the first send's row, failed", row)
			}
			if row := st.runRow(); str(row, "status") != "active" || str(row, "lastError") != uncertainSendReason {
				t.Fatalf("while the provider's outcome is unknown the run is %v, want it held in doubt", row)
			}
			// The provider took the first send, and its record now says so.
			st.m.settle(st.intent("welcome"), email.OutcomeAccepted, first)
			st.clock.later(6 * time.Minute)
			st.stepped()
			sends := st.m.callsTo("Send")
			if st.m.postCount() != 2 || len(sends) != 2 || sends[0].as.Address != "news@shop.example.test" || sends[0].message.Revised {
				t.Fatalf("the provider was sent %+v, want the first send, then the changed one only", sends)
			}
			if row := st.runRow(); str(row, "stepId") != "rest" || str(st.receipt("welcome"), "status") != receiptComplete {
				t.Fatalf("after the provider's answer the run is %v, want it moved on with its receipt complete", row)
			}
			if row := st.delivery("welcome"); str(row, "status") != "sent" || str(row, "senderIdentityId") != "snd1" || !templateTime(row["sentAt"]).Equal(first) {
				t.Fatalf("the ledger says %v, want the first send, sent at %s", row, first)
			}
		})
	}
}

// TestARetriedRunWhoseEmailWentAfterAllIsPostedOnce: a step's POST was answered
// with a server error, which failed its run, and the provider took the email
// after all. The owner's retry resets the run and writes no receipt. The step's
// next send makes no second POST: its fresh render, with new link tokens, is
// another message, which the provider refuses for an intent it accepted. The
// step is in doubt for one pass, and then reconciles to sent: one POST in all.
func TestARetriedRunWhoseEmailWentAfterAllIsPostedOnce(t *testing.T) {
	st := newStepWorld(t)
	st.w.maxAttempts = 1
	st.m.answer(postRefused(503))
	first := st.clock.read()
	st.stepped()
	receipt := st.receipt("welcome")
	if row := st.runRow(); str(row, "status") != "failed" || str(receipt, "status") != receiptFailed {
		t.Fatalf("the refused send left the run %v and its receipt %v, want both failed", row, receipt)
	}
	st.m.settle(st.intent("welcome"), email.OutcomeAccepted, first)
	st.clock.later(time.Hour)
	if got := st.retry(); got != 1 {
		t.Fatalf("retried %d, want 1", got)
	}
	if after := st.receipt("welcome"); !reflect.DeepEqual(after, receipt) {
		t.Fatalf("the retry wrote the receipt: %v, then %v", receipt, after)
	}
	st.stepped()
	if row := st.runRow(); st.m.postCount() != 1 || str(row, "status") != "active" || str(row, "stepId") != "welcome" ||
		integer(row, "attempts") != 0 || str(row, "lastError") != uncertainSendReason {
		t.Fatalf("after the retry's send the run is %v after %d POSTs, want it in doubt, nothing POSTed again", row, st.m.postCount())
	}
	st.clock.later(journeyUncertainRetry)
	st.stepped()
	st.sentAndMovedOn(1)
	if row := st.delivery("welcome"); str(row, "status") != "sent" || !templateTime(row["sentAt"]).Equal(first) {
		t.Fatalf("the ledger says %v, want sent at %s, when the provider took it", row, first)
	}
}
