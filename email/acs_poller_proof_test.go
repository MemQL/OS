package email

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestThePollerClearsTheProofThatNothingWasTaken: a first POST whose outcome
// write is lost leaves a "submitting" receipt that still carries the proof that
// nothing was taken under its id (it was minted with the id). The poller then
// hears notfound, which proves nothing for a POST Azure may still register; the
// unchanged retry is throttled under the same id; and a revised message follows.
// The poller's clearing of the proof is the only thing that keeps the revised
// message on the same Operation-Id here, so a POST Azure took late is
// deduplicated instead of delivered twice.
func TestThePollerClearsTheProofThatNothingWasTaken(t *testing.T) {
	for _, firstAnswer := range []string{"202", "lost"} {
		t.Run(firstAnswer, func(t *testing.T) {
			ops := &memoryACSOperations{failWrite: 2} // the first POST's outcome write is lost
			var posted []string
			step := 0
			clock := fixtureNow()
			s := serviceFixture(t, ops, acsRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method == http.MethodGet {
					return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				posted = append(posted, r.Header.Get("Operation-Id"))
				step++
				switch step {
				case 1:
					if firstAnswer == "lost" {
						return nil, errors.New("connection reset")
					}
					return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				case 2:
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{"15"}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				return &http.Response{StatusCode: 202, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}), func() time.Time { return clock })
			msg := Message{IntentID: "campaign-single:poller-proof", To: "reader@example.test", Subject: "Hello", TextBody: "Hello"}
			_ = s.Send(context.Background(), msg, asClient)
			key := operationKey("client", msg.IntentID)
			if got := ops.rows[key]; got.Status != "submitting" || !got.Untaken {
				t.Fatalf("setup: the receipt is %+v, want submitting with the proof", got)
			}
			clock = clock.Add(time.Minute)
			if err := s.pollOperation(context.Background(), ops, key); err != nil {
				t.Fatal(err)
			}
			if got := ops.rows[key]; got.Status != "notfound" || got.Untaken {
				t.Fatalf("after the poller: %+v, want notfound without the proof", got)
			}
			clock = clock.Add(time.Hour)
			if err := s.Send(context.Background(), msg, asClient); !IsNotAccepted(err) {
				t.Fatalf("the unchanged retry: %v", err)
			}
			clock = clock.Add(time.Hour)
			msg.Subject, msg.TextBody, msg.Revised = "Welcome", "Welcome aboard", true
			if err := s.Send(context.Background(), msg, asClient); err != nil {
				t.Fatalf("the revised message: %v", err)
			}
			if len(posted) != 3 || posted[2] != posted[0] {
				t.Errorf("Operation-Ids %q: the revised message went under a fresh id after notfound then 429", posted)
			}
		})
	}
}
