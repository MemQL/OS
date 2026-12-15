package email

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
)

// The sweep: the schedule's pass over the send receipts. Each receipt whose
// outcome is in doubt is asked about at the resource its POST went to, under
// its lock, until Azure's record settles it or the window for asking closes.

// schedule is the context the schedule's pass runs under: a synthetic actor,
// at internal origin.
func schedule() context.Context {
	return auth.ContextWithInternalOrigin(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:automation", Synthetic: true}))
}

// sweepResult is what a pass answered: its one node's counts.
func sweepResult(t *testing.T, nodes []memorynodes.MemoryNode) map[string]int {
	t.Helper()
	if len(nodes) != 1 || nodes[0].Concept != "integration:email:result" {
		t.Fatalf("the pass answered %+v, want one node of integration:email:result", nodes)
	}
	var counts map[string]int
	if err := json.Unmarshal(nodes[0].Payload, &counts); err != nil {
		t.Fatalf("the pass answered %s: %v", nodes[0].Payload, err)
	}
	return counts
}

// running is Azure's answer to a GET for an operation it is processing.
func running(r *http.Request) *http.Response {
	operation := strings.TrimPrefix(r.URL.Path, "/emails/operations/")
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"` + operation + `","status":"Running"}`))}
}

// TestOperationSweepRefusesCallers: only the schedule sweeps. The owner, with
// internal origin or without, and a synthetic actor from outside are refused
// before anything is read; the schedule's pass runs.
func TestOperationSweepRefusesCallers(t *testing.T) {
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("a pass with nothing due reached the network")
		return nil, errors.New("unreachable")
	}), fixtureNow)
	owner := auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "owner", Role: auth.RoleOwner})
	for name, ctx := range map[string]context.Context{
		"the owner":                      owner,
		"the owner with internal origin": auth.ContextWithInternalOrigin(owner),
		"a synthetic actor from outside": auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "system:outside", Synthetic: true}),
	} {
		if nodes, err := s.operationSweep(ctx, nil, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) || nodes != nil {
			t.Errorf("%s: the sweep answered %v (%v), want a refusal", name, nodes, err)
		}
	}
	if ops.listed != 0 {
		t.Fatalf("refused passes listed the receipts %d times, want never", ops.listed)
	}
	nodes, err := s.operationSweep(schedule(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 0, "failed": 0}) {
		t.Errorf("the schedule's pass answered %v, want nothing checked and nothing failed", got)
	}
	if ops.listed != 1 {
		t.Errorf("the schedule's pass listed the receipts %d times, want once", ops.listed)
	}
}

// TestTheSweepListsTheDueReceiptsByTheirKeys: the receipts due are listed
// through emailPendingSendOperations, as the instance at internal origin, and
// named by their keys: the keys their locks and reads are taken under, whatever
// form of id the rows carry.
func TestTheSweepListsTheDueReceiptsByTheirKeys(t *testing.T) {
	due := fixtureNow()
	first, second := operationKey("client", "campaign-single:one"), operationKey("self", "campaign-single:two")
	var asked map[string]any
	ops := &storedACSOperations{call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
		ac, ok := auth.AccessFromContext(ctx)
		if !ok || ac.UserId != "system:email:receipts" || !ac.IsClusterOwner() || !auth.OriginFromContext(ctx).IsInternal() {
			t.Errorf("%s ran as %+v at origin %v, want the instance (system:email:receipts, a cluster owner) at internal origin", op, ac, auth.OriginFromContext(ctx))
		}
		if op != "query emailPendingSendOperations" {
			t.Errorf("the receipts due were listed with %s, want query emailPendingSendOperations", op)
		}
		asked = args
		return []map[string]any{{"id": "v1:email:sendOperation:" + first}, {"id": second}}, nil
	}}
	keys, err := ops.pending(context.Background(), due)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"dueBefore": due.Format(time.RFC3339Nano)}; !maps.Equal(asked, want) {
		t.Errorf("the listing asked with %v, want %v", asked, want)
	}
	if want := []string{first, second}; !slices.Equal(keys, want) {
		t.Errorf("the receipts due are %v, want their keys %v", keys, want)
	}
}

// TestTheSweepAsksOnlyTheReceiptsEndpoint: an Operation-Id names an operation
// at the resource it was posted to, and nowhere else. A receipt in doubt at
// another resource than the one connected now is not asked about: the pass
// makes no request, says what would let it ask, and takes the receipt up again
// five minutes on; nor is the message sent through the connection. With no
// connection, the same. The same resource, spelled in another case, is asked
// about.
func TestTheSweepAsksOnlyTheReceiptsEndpoint(t *testing.T) {
	const operation = "12345678-1234-1234-1234-123456789012"
	for _, tc := range []struct {
		name      string
		endpoint  string // the receipt's
		connected bool
		asked     bool
	}{
		{"a receipt at another resource", "https://old.communication.azure.com", true, false},
		{"a receipt at the same resource, in upper case", "https://CLIENT.communication.azure.com", true, true},
		{"no connection", "https://client.communication.azure.com", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			ops := &memoryACSOperations{}
			s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.Method+" "+r.URL.Host+r.URL.Path)
				return running(r), nil
			}), fixtureNow)
			if !tc.connected {
				s.secret = func(_ context.Context, name string) (string, error) {
					return "", fmt.Errorf("secret %q: %w", name, memql.ErrVariableNotFound)
				}
			}
			now := fixtureNow()
			msg := Message{IntentID: "campaign-single:in-doubt", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			key := operationKey("client", msg.IntentID)
			ops.rows = map[string]acsOperation{key: {ID: operation, AccountID: "client", Endpoint: tc.endpoint, Digest: "the message", Intent: msg.IntentID, Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)}}

			nodes, err := s.operationSweep(schedule(), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 1, "failed": 0}) {
				t.Errorf("the pass answered %v, want one receipt checked and none failed", got)
			}
			op := ops.rows[key]
			if tc.asked {
				if want := []string{"GET client.communication.azure.com/emails/operations/" + operation}; !slices.Equal(requests, want) {
					t.Fatalf("the pass made the requests %v, want %v", requests, want)
				}
				if op.Status != "running" || !op.NextPollAt.Equal(now.Add(15*time.Second)) {
					t.Fatalf("the receipt is %+v, want running and due again in 15 seconds", op)
				}
				return
			}
			if len(requests) != 0 {
				t.Fatalf("the pass made the requests %v, want none", requests)
			}
			if op.Status != "unknown" || op.Detail != "Connect the resource this send went to, to check it" || !op.NextPollAt.Equal(now.Add(5*time.Minute)) {
				t.Fatalf("the receipt is %+v, want it in doubt, saying what would let it be checked, and due again in five minutes", op)
			}
			if !tc.connected {
				return
			}
			if err := s.Send(context.Background(), msg, asClient); !IsPermanent(err) || IsNotAccepted(err) {
				t.Fatalf("the message, sent through the connection: %v, want it held, permanently, and not as unaccepted", err)
			}
			if len(requests) != 0 {
				t.Fatalf("the message held in doubt made the requests %v", requests)
			}
		})
	}
}

// TestAReceiptPast24HoursIsNeverAskedAboutAgain: Azure is asked about a send
// for 24 hours after its POST. A receipt still pending then -- in doubt, or
// accepted and not yet processed -- is unconfirmed, with no request; no later
// pass asks about it, and the message is never sent again.
func TestAReceiptPast24HoursIsNeverAskedAboutAgain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func() (*http.Response, error) // Azure's answer to the POST
		status string                         // the receipt it leaves
	}{
		{"in doubt", func() (*http.Response, error) { return nil, errors.New("the answer was lost") }, "unknown"},
		{"accepted", func() (*http.Response, error) { return accepted(), nil }, "accepted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			ops := &memoryACSOperations{}
			clock := fixtureNow()
			s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.Method)
				if r.Method == http.MethodPost {
					return tc.answer()
				}
				return nil, errors.New("the answer was lost")
			}), func() time.Time { return clock })
			msg := Message{IntentID: "campaign-single:a-day-pending", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			key := operationKey("client", msg.IntentID)
			_ = s.Send(context.Background(), msg, asClient)
			if got := ops.rows[key].Status; got != tc.status {
				t.Fatalf("setup: the send left a receipt that says %q, want %q", got, tc.status)
			}
			clock = clock.Add(24 * time.Hour)
			requests = nil

			nodes, err := s.operationSweep(schedule(), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 1, "failed": 0}) {
				t.Errorf("the pass answered %v, want one receipt checked and none failed", got)
			}
			if op := ops.rows[key]; op.Status != "unconfirmed" || len(requests) != 0 {
				t.Fatalf("24 hours after its POST, the receipt is %+v after the requests %v, want it unconfirmed with none", op, requests)
			}
			settled, writes := ops.rows[key], ops.writes
			nodes, err = s.operationSweep(schedule(), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 0, "failed": 0}) {
				t.Errorf("the next pass answered %v, want nothing checked", got)
			}
			if len(requests) != 0 || ops.writes != writes || !reflect.DeepEqual(ops.rows[key], settled) {
				t.Fatalf("the next pass made the requests %v and %d writes, want it to leave the receipt alone", requests, ops.writes-writes)
			}
			if err := s.Send(context.Background(), msg, asClient); !IsPermanent(err) || IsNotAccepted(err) {
				t.Fatalf("an unconfirmed message, sent again: %v, want a permanent refusal that does not say it was not accepted", err)
			}
			if len(requests) != 0 {
				t.Fatalf("an unconfirmed message made the requests %v", requests)
			}
		})
	}
}

// TestOneReceiptsFailureNeverStopsTheOthers: a receipt the pass cannot settle
// is logged under its key and counted, and the pass goes on to the next one.
func TestOneReceiptsFailureNeverStopsTheOthers(t *testing.T) {
	var requests []string
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		return running(r), nil
	}), fixtureNow)
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logs, nil))
	now := fixtureNow()
	first, second := operationKey("client", "campaign-single:unreadable"), operationKey("client", "campaign-single:readable")
	ops.rows = map[string]acsOperation{
		first:  {ID: "11111111-1111-1111-1111-111111111111", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-2 * time.Second)},
		second: {ID: "22222222-2222-2222-2222-222222222222", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)},
	}
	ops.failRead = map[string]bool{first: true}

	nodes, err := s.operationSweep(schedule(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 2, "failed": 1}) {
		t.Errorf("the pass answered %v, want two receipts checked and one failed", got)
	}
	if want := []string{"GET /emails/operations/22222222-2222-2222-2222-222222222222"}; !slices.Equal(requests, want) {
		t.Fatalf("the pass made the requests %v, want %v", requests, want)
	}
	if op := ops.rows[second]; op.Status != "running" {
		t.Errorf("the receipt after the one that failed is %+v, want it settled as running", op)
	}
	if !strings.Contains(logs.String(), first) || strings.Contains(logs.String(), second) {
		t.Errorf("the log does not name the receipt that failed, alone:\n%s", logs.String())
	}
}

// TestACancelledPassStopsBeforeItsNextReceipt: a pass whose own context ends
// stops before its next receipt, with the counts so far and the context's
// error. The receipts left are not locked or asked about: each would fail on
// the ended context as if it could not be read.
func TestACancelledPassStopsBeforeItsNextReceipt(t *testing.T) {
	var requests []string
	pass, cancel := context.WithCancel(schedule())
	defer cancel()
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		cancel()
		return running(r), nil
	}), fixtureNow)
	now := fixtureNow()
	first, second := operationKey("client", "campaign-single:first"), operationKey("client", "campaign-single:second")
	ops.rows = map[string]acsOperation{
		first:  {ID: "11111111-1111-1111-1111-111111111111", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-2 * time.Second)},
		second: {ID: "22222222-2222-2222-2222-222222222222", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)},
	}

	checked, failed, err := s.pollOperations(pass)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("a pass whose context ended answered %v, want its end", err)
	}
	if want := []string{"GET /emails/operations/11111111-1111-1111-1111-111111111111"}; !slices.Equal(requests, want) || ops.locks != 1 {
		t.Fatalf("a pass whose context ended at its first receipt made the requests %v and took %d locks, want %v and one", requests, ops.locks, want)
	}
	if checked != 1 || failed != 1 {
		t.Errorf("the pass answered %d checked and %d failed, want the counts so far: the one receipt it took up, which it could not settle", checked, failed)
	}
}

// passRecorder is a store that remembers the context of the pass that last
// listed the receipts due.
type passRecorder struct {
	*memoryACSOperations
	pass context.Context
}

func (r *passRecorder) pending(ctx context.Context, dueBefore time.Time) ([]string, error) {
	r.pass = ctx
	return r.memoryACSOperations.pending(ctx, dueBefore)
}

// TestAPassStopsAtItsDeadline: a scheduled run has no deadline of its own, so
// the sweep gives each pass one, sweepPassLimit after it starts. A pass that
// outruns it ends the request it is waiting on and stops before its next
// receipt, as a cancelled pass does, and answers the deadline's error: the
// receipt it was on is not written, and the next is not locked or asked about.
func TestAPassStopsAtItsDeadline(t *testing.T) {
	t.Run("its deadline", func(t *testing.T) {
		ops := &memoryACSOperations{}
		s := serviceFixture(t, ops, acsRoundTrip(func(*http.Request) (*http.Response, error) {
			t.Error("a pass with nothing due reached the network")
			return nil, errors.New("unreachable")
		}), fixtureNow)
		recorder := &passRecorder{memoryACSOperations: ops}
		s.receipts = recorder
		start := time.Now()
		if _, err := s.operationSweep(schedule(), nil, 0); err != nil {
			t.Fatal(err)
		}
		if recorder.pass == nil {
			t.Fatal("the pass listed no receipts")
		}
		if deadline, bounded := recorder.pass.Deadline(); !bounded || deadline.Before(start.Add(sweepPassLimit)) || deadline.After(time.Now().Add(sweepPassLimit)) {
			t.Errorf("the pass ran until %v (bounded: %v), want %s after it started", deadline, bounded, sweepPassLimit)
		}
	})
	t.Run("a pass that outruns it", func(t *testing.T) {
		var requests []string
		ops := &memoryACSOperations{}
		s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			requests = append(requests, r.Method+" "+r.URL.Path)
			select {
			case <-r.Context().Done(): // ACS has not answered by the pass's deadline
				return nil, r.Context().Err()
			case <-time.After(10 * time.Second):
				t.Error("the pass's deadline did not end its request")
				return nil, errors.New("unanswered")
			}
		}), fixtureNow)
		s.passLimit = 250 * time.Millisecond
		now := fixtureNow()
		first, second := operationKey("client", "campaign-single:first"), operationKey("client", "campaign-single:second")
		ops.rows = map[string]acsOperation{
			first:  {ID: "11111111-1111-1111-1111-111111111111", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-2 * time.Second)},
			second: {ID: "22222222-2222-2222-2222-222222222222", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)},
		}
		before := maps.Clone(ops.rows)

		nodes, err := s.operationSweep(schedule(), nil, 0)
		if !errors.Is(err, context.DeadlineExceeded) || nodes != nil {
			t.Errorf("a pass that outran its deadline answered %v (%v), want the deadline's error", nodes, err)
		}
		if want := []string{"GET /emails/operations/11111111-1111-1111-1111-111111111111"}; !slices.Equal(requests, want) || ops.locks != 1 {
			t.Fatalf("a pass that outran its deadline at its first receipt made the requests %v and took %d locks, want %v and one", requests, ops.locks, want)
		}
		if ops.writes != 0 || !reflect.DeepEqual(ops.rows, before) {
			t.Errorf("a pass that outran its deadline made %d writes, want none: the receipts are\n%+v\nwant\n%+v", ops.writes, ops.rows, before)
		}
	})
}

// TestThePollerSkipsAnOperationThatIsBeingSent: a delivery holds its receipt's
// lock from before its first receipt to after its outcome, so a pass that finds
// the lock busy has found a send in flight right now. That is no failure: the
// pass makes no request and leaves the receipt as it is, and a later pass takes
// it.
func TestThePollerSkipsAnOperationThatIsBeingSent(t *testing.T) {
	var requests []string
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.Method)
		return running(r), nil
	}), fixtureNow)
	now := fixtureNow()
	key := operationKey("client", "campaign-single:being-sent")
	ops.rows = map[string]acsOperation{key: {ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "submitting", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)}}
	before := ops.rows[key]
	holdLock(t, ops)

	nodes, err := s.operationSweep(schedule(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := sweepResult(t, nodes); !maps.Equal(got, map[string]int{"checked": 1, "failed": 0}) {
		t.Errorf("the pass answered %v, want the receipt checked and nothing failed", got)
	}
	if len(requests) != 0 || ops.writes != 0 || !reflect.DeepEqual(ops.rows[key], before) {
		t.Fatalf("a pass over a receipt being sent made the requests %v and %d writes, and left %+v, want it as it was: %+v", requests, ops.writes, ops.rows[key], before)
	}
}

// lockRecorder is a store that remembers the context a receipt's lock was last
// taken on, and runs atWrite, when set, as a receipt is written.
type lockRecorder struct {
	*memoryACSOperations
	held    context.Context
	atWrite func(write context.Context)
}

func (r *lockRecorder) lock(ctx context.Context, key string) (acsOperationGate, error) {
	r.held = ctx
	return r.memoryACSOperations.lock(ctx, key)
}

func (r *lockRecorder) write(ctx context.Context, key string, op acsOperation, prior time.Time) (time.Time, error) {
	if r.atWrite != nil {
		r.atWrite(ctx)
	}
	return r.memoryACSOperations.write(ctx, key, op, prior)
}

// TestThePollersLockEndsWithItsReceiptNotItsPass: the poller holds a receipt's
// lock on a context that does not end when the pass does, so what the pass
// learned is written under the lock or not at all: a pass that ends while ACS
// is asked writes nothing, and one that ends as the receipt is written still
// holds the lock until the write is done, a write that does not end with it.
// The hold is bounded as a delivery's is, and ends once its receipt is done: it
// never outlives the pass.
func TestThePollersLockEndsWithItsReceiptNotItsPass(t *testing.T) {
	for _, tc := range []struct {
		name    string
		written bool // whether what the pass learned is written
	}{
		{"the pass ends while ACS is asked", false},
		{"the pass ends as the receipt is written", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := &memoryACSOperations{}
			store := &lockRecorder{memoryACSOperations: ops}
			pass, cancel := context.WithCancel(context.Background())
			defer cancel()
			var ended []string // what ended with the pass
			end := func(what string, ctx context.Context) {
				cancel()
				if ctx.Err() != nil {
					ended = append(ended, what)
				}
			}
			asked := false
			s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				asked = true
				if !tc.written {
					end("the lock, while ACS was asked", store.held)
				}
				return running(r), nil
			}), fixtureNow)
			store.atWrite = func(write context.Context) {
				end("the lock, at the write", store.held)
				end("the write", write)
			}
			now := fixtureNow()
			key := operationKey("client", "campaign-single:held")
			ops.rows = map[string]acsOperation{key: {ID: "12345678-1234-1234-1234-123456789012", AccountID: "client", Endpoint: "https://client.communication.azure.com", Status: "unknown", SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)}}

			err := s.pollOperation(pass, store, key)
			if !asked {
				t.Fatal("ACS was not asked about a receipt that was due")
			}
			if len(ended) != 0 {
				t.Errorf("%v ended with the pass", ended)
			}
			if status := ops.rows[key].Status; tc.written && (err != nil || status != "running") {
				t.Errorf("a pass that ended as the receipt was written answered %v and left it %q, want it written: running", err, status)
			}
			if !tc.written && (!errors.Is(err, context.Canceled) || ops.writes != 0) {
				t.Errorf("a pass that ended while ACS was asked answered %v after %d writes, want its end and nothing written", err, ops.writes)
			}
			if deadline, bounded := store.held.Deadline(); !bounded || deadline.After(time.Now().Add(acsHoldLimit)) {
				t.Errorf("the receipt's lock was held on a context bounded at %v (bounded: %v), want within %s", deadline, bounded, acsHoldLimit)
			}
			if store.held.Err() == nil {
				t.Error("the receipt's lock is still held after its receipt was done")
			}
		})
	}
}
