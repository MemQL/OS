package email

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
)

// memoryACSOperations keeps receipts in memory, for tests only: an instance keeps
// them as rows. Its gate stands in for the Engine's write gate as a sender meets
// it. A lock that is held answers memql.ErrWriteGateBusy at once, the gate's own
// answer when it does not wait. A hold ends with the context it was taken on, as
// the gate's transaction does, and from then on Verify says it is lost. A key in
// failRead cannot be read; listed counts the listings of what is due.
type memoryACSOperations struct {
	gate      sync.Mutex
	rows      map[string]acsOperation
	failWrite int
	failRead  map[string]bool
	writes    int
	locks     int
	listed    int
}

type memoryOperationGate struct {
	held    context.Context
	release func()
}

func (h memoryOperationGate) Release() { h.release() }
func (h memoryOperationGate) Verify(ctx context.Context) error {
	if h.held.Err() != nil {
		return memql.ErrWriteGateLost
	}
	return ctx.Err()
}
func (s *memoryACSOperations) lock(ctx context.Context, _ string) (acsOperationGate, error) {
	s.locks++
	if !s.gate.TryLock() {
		return nil, memql.ErrWriteGateBusy
	}
	var once sync.Once
	unlock := func() { once.Do(s.gate.Unlock) }
	ended := context.AfterFunc(ctx, unlock)
	return memoryOperationGate{held: ctx, release: func() { ended(); unlock() }}, nil
}
func (s *memoryACSOperations) read(_ context.Context, key string) (acsOperation, time.Time, bool, error) {
	if s.failRead[key] {
		return acsOperation{}, time.Time{}, false, fmt.Errorf("could not read Azure send receipts")
	}
	value, found := s.rows[key]
	return value, time.Time{}, found, nil
}

// pending lists the receipts emailPendingSendOperations would: those still to be
// settled and due by dueBefore, the oldest first, the first 50.
func (s *memoryACSOperations) pending(_ context.Context, dueBefore time.Time) ([]string, error) {
	s.listed++
	var keys []string
	for key, op := range s.rows {
		if operationPending(op.Status) && !op.NextPollAt.After(dueBefore) {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(s.rows[a].NextPollAt.Compare(s.rows[b].NextPollAt), strings.Compare(a, b))
	})
	return keys[:min(len(keys), 50)], nil
}
func (s *memoryACSOperations) write(_ context.Context, key string, op acsOperation, _ time.Time) (time.Time, error) {
	s.writes++
	if s.writes == s.failWrite {
		return time.Time{}, fmt.Errorf("lost write")
	}
	if s.rows == nil {
		s.rows = map[string]acsOperation{}
	}
	s.rows[key] = op
	return time.Now(), nil
}

func TestACSOperationReceiptPreventsDuplicateSubmissionAfterLostResponse(t *testing.T) {
	for _, failure := range []string{"response", "receipt"} {
		t.Run(failure, func(t *testing.T) {
			store := &memoryACSOperations{}
			if failure == "receipt" {
				store.failWrite = 2
			}
			var posts atomic.Int32
			s := acsFixture(t)
			s.operations = store
			s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				posts.Add(1)
				if !azureUUID.MatchString(r.Header.Get("Operation-Id")) {
					t.Error("missing client operation UUID")
				}
				if failure == "response" {
					return nil, fmt.Errorf("lost response")
				}
				return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})
			msg := Message{IntentID: "campaign:one:recipient:one", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			if err := s.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsPermanent(err) {
				t.Fatal(err)
			}
			// A fresh sender has no local memory of the original request.
			fresh := acsFixture(t)
			fresh.operations = store
			fresh.client = s.client
			if err := fresh.Send(context.Background(), msg, SendAs{AccountID: "client", Address: "news@client.test"}); !IsPermanent(err) {
				t.Fatal(err)
			}
			if posts.Load() != 1 {
				t.Fatal("ambiguous operation submitted twice")
			}
		})
	}
}

func TestACSOperationProcessingUsesSignedGETAndNeverFollowsProviderURLs(t *testing.T) {
	s := acsFixture(t)
	op := "12345678-1234-1234-1234-123456789012"
	for _, state := range []string{"NotStarted", "Running", "Succeeded", "Failed", "Canceled"} {
		s.client.Transport = acsRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" || r.URL.String() != s.cfg.Endpoint+"/emails/operations/"+op+"?api-version="+acsEmailAPIVersion || !strings.HasPrefix(r.Header.Get("Authorization"), "HMAC-SHA256 ") {
				t.Fatal("invalid status request")
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Operation-Location": []string{"https://evil.test/credential"}}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":%q,"status":%q,"error":{"message":"private content"}}`, op, state)))}, nil
		})
		status, _, err := s.getOperation(context.Background(), op)
		if err != nil || status == "delivered" || status == "" {
			t.Fatalf("status=%q err=%v", status, err)
		}
	}
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"another-operation","status":"Succeeded"}`))}, nil
	})
	if _, _, err := s.getOperation(context.Background(), op); err == nil {
		t.Fatal("accepted another operation's result")
	}
}

func TestACSDoesNotPostWithoutDurableReceipt(t *testing.T) {
	s := acsFixture(t)
	s.operations = &memoryACSOperations{failWrite: 1}
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("network preceded receipt"); return nil, nil })
	if err := s.Send(context.Background(), Message{To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, SendAs{AccountID: "client", Address: "news@client.test"}); err == nil {
		t.Fatal("missing write accepted")
	}
}

func TestACSDelayedPOSTDoesNotOverwriteAReconciledOperation(t *testing.T) {
	s := acsFixture(t)
	store := &memoryACSOperations{}
	s.operations = store
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.client.Transport = acsRoundTrip(func(*http.Request) (*http.Response, error) {
		// The submission context expires and the persisted operation turns out to be
		// reconciled before the original network call returns. The delivery holds the
		// receipt's lock across the POST, so no other worker can have done it while
		// the message was out; this is the receipt a lock lost under the sender
		// would show, and the outcome must not regress it.
		cancel()
		for key, op := range store.rows {
			op.Status = "succeeded"
			store.rows[key] = op
		}
		return nil, fmt.Errorf("late lost POST response")
	})
	if err := s.Send(ctx, Message{IntentID: "late-post", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}, SendAs{AccountID: "client", Address: "news@client.test"}); err != nil {
		t.Fatal(err)
	}
	for _, op := range store.rows {
		if op.Status != "succeeded" {
			t.Fatal("late POST regressed reconciled status")
		}
	}
}

// TestAnAcceptedOperationAzureNoLongerReportsIsNeverSubmittedAgain: a missing
// operation means Azure never took the request only while nothing confirmed that
// it did. An operation Azure accepted and no longer reports (its record expired)
// stays accepted: it is never made resubmittable, and Send does not POST it again.
func TestAnAcceptedOperationAzureNoLongerReportsIsNeverSubmittedAgain(t *testing.T) {
	now := fixtureNow()
	op := "12345678-1234-1234-1234-123456789012"
	body := []byte(`{"stored":"elsewhere"}`)
	for _, tc := range []struct {
		before, after string
		outcome       Outcome
	}{
		{"accepted", "accepted", OutcomeAccepted},
		{"running", "running", OutcomeAccepted},
		{"unknown", "notfound", OutcomeNotAccepted},
		{"submitting", "notfound", OutcomeNotAccepted},
	} {
		t.Run(tc.before, func(t *testing.T) {
			var requests []string
			ops := &memoryACSOperations{}
			s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.Method)
				if r.Method != http.MethodGet {
					return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"NotFound"}}`))}, nil
			}), fixtureNow)
			msg := Message{IntentID: "campaign-single:polled", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			key := operationKey("client", msg.IntentID)
			ops.rows = map[string]acsOperation{key: {ID: op, AccountID: "client", Endpoint: "https://client.communication.azure.com", Digest: fmt.Sprintf("%x", sha256.Sum256(body)), Intent: msg.IntentID, Status: tc.before, SubmittedAt: now.Add(-time.Minute), NextPollAt: now.Add(-time.Second)}}
			if err := s.pollOperation(context.Background(), ops, key); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(requests, []string{http.MethodGet}) {
				t.Fatalf("the poller made the requests %v, want one GET", requests)
			}
			if got := ops.rows[key].Status; got != tc.after {
				t.Fatalf("a %s operation Azure has no record of is %q, want %q", tc.before, got, tc.after)
			}
			if outcome, err := s.DeliveryOutcome(context.Background(), msg, asClient); err != nil || outcome != tc.outcome {
				t.Fatalf("its outcome is %v (%v), want %v", outcome, err, tc.outcome)
			}
			if tc.outcome != OutcomeAccepted {
				return
			}
			requests = nil
			_ = s.Send(context.Background(), msg, asClient)
			if len(requests) != 0 {
				t.Fatalf("an operation Azure accepted was submitted again: %v", requests)
			}
		})
	}
}

// TestA409LongAfterTheEarlierPOSTIsStillAskedAbout: an unchanged retry a day after
// the earlier POST draws a 409 (Azure holds that earlier submission). The poller's
// window starts at this POST, as for any submission, so its first pass asks Azure
// rather than giving up on a day-old clock; the earlier submission's time is kept
// apart, and is what the delivery's acceptance is dated by.
func TestA409LongAfterTheEarlierPOSTIsStillAskedAbout(t *testing.T) {
	op := "12345678-1234-1234-1234-123456789012"
	now := fixtureNow()
	clock := now
	gets := 0
	ops := &memoryACSOperations{}
	s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			return &http.Response{StatusCode: 409, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		gets++
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"` + op + `","status":"Succeeded"}`))}, nil
	}), func() time.Time { return clock })
	msg := Message{IntentID: "campaign-single:held-a-day", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
	key := operationKey("client", msg.IntentID)
	earlier := now.Add(-25 * time.Hour)
	ops.rows = map[string]acsOperation{key: {ID: op, AccountID: "client", Endpoint: "https://client.communication.azure.com", Digest: "the first message", Intent: msg.IntentID, Status: "rejected", Refusal: "server", SubmittedAt: earlier}}
	if err := s.Send(context.Background(), msg, asClient); !HeldEarlier(err) {
		t.Fatalf("the retry Azure answered 409: %v", err)
	}
	if got := ops.rows[key]; got.Status != "unknown" || !got.SubmittedAt.Equal(now) || !got.HeldSubmittedAt.Equal(earlier) {
		t.Fatalf("the receipt is %+v, want the window from this POST (%s) and the earlier submission's time (%s) kept apart", got, now, earlier)
	}
	clock = now.Add(time.Minute)
	if err := s.pollOperation(context.Background(), ops, key); err != nil {
		t.Fatal(err)
	}
	if got := ops.rows[key]; gets != 1 || got.Status != "succeeded" {
		t.Fatalf("the poller asked Azure %d times and left %q, want it asked, and the delivery succeeded", gets, got.Status)
	}
	if at, err := s.AcceptedAt(context.Background(), msg, asClient); err != nil || !at.Equal(earlier) {
		t.Fatalf("the delivery was taken at %s (%v), want when the earlier message was submitted (%s)", at, err, earlier)
	}
}
