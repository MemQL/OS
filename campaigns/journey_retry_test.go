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
	var retried int
	if err := json.Unmarshal(out["retried"], &retried); err != nil || len(out) != 1 {
		sw.t.Fatalf("the receipt is %s, want {retried}", nodes[0].Payload)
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
	sw := newSaveWorld(t)
	sw.engine.setRow(storedJourneyRow("j1", "client-b", "active", map[string]any{"lastError": runFailed}))
	sw.engine.setRow(recipientRow("r1", "client-b"))
	sw.engine.setRow(enrollmentRow("e1", "client-b", "j1", "r1", "failed", map[string]any{"lastError": runFailed}))
	before := maps.Clone(sw.engine.row("journeyEnrollment", "e1"))
	// The caller may send in self, and not in the organization of the journey.
	sw.capable = func(account, verb, resource string) bool { return account == "self" }

	_, err := sw.retry()
	if !errors.Is(err, errNoSendAuthority) || !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("error = %v, want %q", err, errNoSendAuthority)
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
	want := [][]string{{"campaign-journey:journey:j1", "campaign-journey:recipient:r1", "campaign-journey:enrollment:e1"}, {"campaign-journey:journey:j1"}}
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
		if len(keys) == 3 {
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
