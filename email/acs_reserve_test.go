package email

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// The send receipt's lock.
//
// An ACS delivery takes one lock, keyed by its intent, around the receipt: read
// it, write "submitting", POST, write the outcome. A lock that is busy is a
// refusal made BEFORE anything is attempted -- never after: a message whose
// receipt says "submitting" is never submitted again, so a busy answer that
// arrived between the POST and the outcome would turn an accepted message into a
// delivery that can neither be sent again nor be known to have been sent.
//
// The lock is the Engine's write gate, which the Engine tests. These tests hold
// the gate of memoryACSOperations in its place, and pin what the sender owns:
// when it takes the lock, on which context, and for how long.

// asClient is the identity the fixture sends as.
var asClient = SendAs{AccountID: "client", Address: "news@client.test"}

func accepted() *http.Response {
	return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"status":"Running"}`))}
}

// holdLock holds the receipts' lock from outside the sender, as another node's
// delivery would.
func holdLock(t *testing.T, ops *memoryACSOperations) (release func()) {
	t.Helper()
	ops.gate.Lock()
	released := false
	release = func() {
		if !released {
			released = true
			ops.gate.Unlock()
		}
	}
	t.Cleanup(release)
	return release
}

// lockHeldBy reports whether anyone holds the receipts' lock: taking it fails.
func lockHeldBy(ops *memoryACSOperations) bool {
	if ops.gate.TryLock() {
		ops.gate.Unlock()
		return false
	}
	return true
}

// TestADeliveryHoldsItsLockAcrossThePostAndTakesItOnce: nothing between the
// receipt that says "submitting" and the receipt that says what happened can
// refuse for being busy, because nothing between them asks for the lock: it is held
// from before the first receipt to after the last.
func TestADeliveryHoldsItsLockAcrossThePostAndTakesItOnce(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	msg := Message{IntentID: "campaign:held:recipient:one", To: "x@example.test", Subject: "Hello", TextBody: "Body"}
	var heldDuringPost atomic.Bool
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		heldDuringPost.Store(lockHeldBy(ops))
		return accepted(), nil
	})

	if err := s.Send(context.Background(), msg, asClient); err != nil {
		t.Fatal(err)
	}

	if !heldDuringPost.Load() {
		t.Error("the receipt's lock was not held while the message was being submitted: the receipt that says what happened is written without it")
	}
	if got := ops.locks; got != 1 {
		t.Errorf("the lock was taken %d times for one delivery, want 1: a second acquisition after the POST can be refused for being busy", got)
	}
	if lockHeldBy(ops) {
		t.Error("the lock is still held after the delivery")
	}
	if op := ops.rows[operationKey("client", msg.IntentID)]; op.Status != "accepted" {
		t.Errorf("the receipt says %q after an accepted send, want accepted", op.Status)
	}
}

// TestAReservationTakesTheLockBeforeAnAttemptIsRecordedAndSendUsesIt: a caller that
// records "an attempt has begun" before it hands the message over reserves first.
// The reservation holds the lock; the send that follows does not ask for it again
// (its own reservation would refuse it as busy); the caller gives it back when the
// delivery is over.
func TestAReservationTakesTheLockBeforeAnAttemptIsRecordedAndSendUsesIt(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	msg := Message{IntentID: "campaign-single:reserved", To: "x@example.test", Subject: "Hello", TextBody: "Body"}
	var posts atomic.Int32
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		posts.Add(1)
		return accepted(), nil
	})

	ctx, release, err := s.Reserve(context.Background(), msg, asClient)
	if err != nil {
		t.Fatal(err)
	}
	if !lockHeldBy(ops) {
		t.Fatal("a reservation holds no lock")
	}
	if ops.writes != 0 || posts.Load() != 0 {
		t.Fatalf("a reservation attempted something: %d writes, %d posts", ops.writes, posts.Load())
	}

	if err := s.Send(ctx, msg, asClient); err != nil {
		t.Fatalf("a send on a reserved delivery: %v", err)
	}
	if got := ops.locks; got != 1 {
		t.Errorf("the lock was taken %d times, want once (by the reservation)", got)
	}
	if !lockHeldBy(ops) {
		t.Error("the send released the reservation's lock; only the caller gives it back")
	}
	release()
	if lockHeldBy(ops) {
		t.Error("the lock is still held after the reservation was given back")
	}
	if posts.Load() != 1 {
		t.Errorf("%d submissions, want 1", posts.Load())
	}
}

// TestAReservationRefusedForABusyLockAttemptedNothing: the lock is held elsewhere.
// The refusal is the gate's busy answer, as a throttle (so everything that already
// knows how to wait for a provider waits), and nothing was written or submitted.
func TestAReservationRefusedForABusyLockAttemptedNothing(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	msg := Message{IntentID: "campaign-single:busy", To: "x@example.test", Subject: "Hello", TextBody: "Body"}
	holdLock(t, ops)
	var posts atomic.Int32
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		posts.Add(1)
		return accepted(), nil
	})

	_, release, err := s.Reserve(context.Background(), msg, asClient)
	if err == nil {
		release()
		t.Fatal("a reservation was granted for a lock held elsewhere")
	}
	if !memql.IsWriteGateBusy(err) || !errors.Is(err, memql.ErrWriteGateBusy) {
		t.Errorf("the refusal is %v, want the gate's busy answer", err)
	}
	if _, throttled := IsThrottled(err); !throttled || IsPermanent(err) {
		t.Errorf("the refusal is not a throttle: %v", err)
	}
	if ops.writes != 0 || posts.Load() != 0 {
		t.Errorf("a refused reservation attempted something: %d writes, %d posts", ops.writes, posts.Load())
	}
}

// TestASendForABusyLockIsAThrottleAndSubmitsNothing: the same refusal without a
// reservation. The caller's existing provider-throttle handling retries it later,
// and it costs no attempt.
func TestASendForABusyLockIsAThrottleAndSubmitsNothing(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	msg := Message{IntentID: "campaign:busy:recipient:two", To: "x@example.test", Subject: "Hello", TextBody: "Body"}
	holdLock(t, ops)
	var posts atomic.Int32
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		posts.Add(1)
		return accepted(), nil
	})

	err := s.Send(context.Background(), msg, asClient)

	if err == nil {
		t.Fatal("a delivery went out while its receipt's lock was held elsewhere")
	}
	if wait, throttled := IsThrottled(err); !throttled || wait <= 0 || IsPermanent(err) {
		t.Errorf("the refusal is %v (throttled %v, wait %s, permanent %v), want a throttle with a wait", err, throttled, wait, IsPermanent(err))
	}
	if !memql.IsWriteGateBusy(err) {
		t.Errorf("the refusal does not say why: %v", err)
	}
	if ops.writes != 0 || posts.Load() != 0 {
		t.Errorf("a refused delivery attempted something: %d writes, %d posts", ops.writes, posts.Load())
	}
}

// TestACallerWhoStopsWaitingDuringThePostDoesNotLoseTheLock: the lock is held on a
// context the caller's cancellation does not end. A request that gives up while the
// POST is out still has its outcome recorded under the lock, not after the lock
// went with the caller's context.
func TestACallerWhoStopsWaitingDuringThePostDoesNotLoseTheLock(t *testing.T) {
	s := acsFixture(t)
	ops := s.operations.(*memoryACSOperations)
	msg := Message{IntentID: "campaign:cancelled:recipient:three", To: "x@example.test", Subject: "Hello", TextBody: "Body"}
	ctx, cancel := context.WithCancel(context.Background())
	var heldAfterCancel atomic.Bool
	s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		time.Sleep(100 * time.Millisecond) // a hold taken on the caller's context ends within moments
		heldAfterCancel.Store(lockHeldBy(ops))
		return nil, errors.New("response lost after the caller stopped waiting")
	})

	_ = s.Send(ctx, msg, asClient)

	if !heldAfterCancel.Load() {
		t.Error("the lock went with the caller's cancelled context while the message was out; the outcome is written without it")
	}
	if op := ops.rows[operationKey("client", msg.IntentID)]; op.Status != "unknown" {
		t.Errorf("the receipt says %q for a response that was lost, want unknown", op.Status)
	}
}
