package campaigns

// email_link_write_phase_test.go -- a write the link pages start finishes
// under the keys it was started under, though the visitor leaves or the
// request's deadline passes while it runs: the keys are given back only once
// it is done, and a retry of the same link finishes the choice without
// writing it twice. And where a late confirmation moves a run that gave up
// waiting for it.

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// heldAtCommit notes the keys the gate held as each statement starting with
// prefix finished, in order.
type heldAtCommit struct {
	mu   sync.Mutex
	held [][]string
}

func (h *heldAtCommit) watch(e *sendEngine, g *fakeGate, prefix string) {
	e.after(prefix, func(context.Context, string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.held = append(h.held, g.held())
	})
}

// only is the keys held as the one statement watched finished; it fails the
// test unless exactly one did.
func (h *heldAtCommit) only(t *testing.T) []string {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.held) != 1 {
		t.Fatalf("%d watched writes finished, want one", len(h.held))
	}
	return h.held[0]
}

// settle gives the gate a moment to end a hold taken on the request's
// context, which the request's end would cut; a hold that outlives the
// request is never ended, and settle waits its whole moment for it.
func settle(g *fakeGate) {
	for range 20 {
		if slices.ContainsFunc(g.events(), func(event string) bool { return strings.HasPrefix(event, "end ") }) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// postWith POSTs to the confirm page on self's site, as a browser whose
// request ends with ctx.
func postWith(ctx context.Context, w *Worker, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://"+selfSite.Host+ConfirmPath+"?token="+url.QueryEscape(token), nil)
	rr := httptest.NewRecorder()
	limit := &fakeLimit{rw: rr}
	w.servePage(rr, r, selfSite, limit)
	return rr
}

func TestEmailLinkWritePhase(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "VisitorLeavesDuringConsent"
		if deadline {
			name = "ConsentOutlastsRequestDeadline"
		}
		t.Run(name, func(t *testing.T) {
			w, e, g, _ := pageWorker(t)
			var commits heldAtCommit
			commits.watch(e, g, "mutation recordConsentGrant")
			entered, release := e.block("mutation recordConsentGrant")
			defer release()
			ctx, leave := context.WithCancel(context.Background())
			if deadline {
				leave()
				ctx, leave = context.WithTimeout(context.Background(), 2*time.Second)
			}
			defer leave()

			token := confirmLink(t, "p1")
			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- postWith(ctx, w, token) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the confirmation never reached its grant")
			}
			if deadline {
				<-ctx.Done()
			} else {
				leave()
			}
			settle(g)
			release()
			rr := <-answered

			want := []string{mailboxDigestLock("self", pageDigest("p1")), recipientLock("p1")}
			slices.Sort(want)
			if held := commits.only(t); !slices.Equal(held, want) {
				t.Errorf("the grant finished under %v, want %v", held, want)
			}
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("the interrupted confirmation answered %d, want 503", rr.Code)
			}
			if held := g.held(); len(held) != 0 {
				t.Fatalf("the finished request kept the keys %v", held)
			}
			if status := str(e.row("recipient", "p1"), "subscriptionStatus"); status != "pending" {
				t.Fatalf("p1 is %s: the confirmation wrote after the request ended", status)
			}

			// The same link again finishes the choice; the grant the first
			// request finished is found, and not written again.
			if rr := askLink(t, w, http.MethodPost, ConfirmPath, token, ""); rr.Code != http.StatusOK {
				t.Fatalf("the retry answered %d %s", rr.Code, rr.Body)
			}
			if given(e, "mutation recordConsentGrant") != 1 || str(e.row("recipient", "p1"), "subscriptionStatus") != "subscribed" {
				t.Fatalf("the retry wrote %v, want p1 confirmed with the one grant", writeNames(e))
			}
		})
	}

	for _, status := range []string{"waiting", "exited"} {
		t.Run("VisitorLeavesDuringRecovery/"+status, func(t *testing.T) {
			w, e, g, _ := pageWorker(t)
			setPersonStatus(e, "p1", "subscribed")
			e.change("recipient", "p1", func(row map[string]any) { row["confirmedAt"] = pageJoined.Add(time.Minute).Format(time.RFC3339Nano) })
			prefix := "mutation nudgeJourneyEnrollment"
			if status == "exited" {
				prefix = "mutation advanceJourneyEnrollment"
				e.change("journeyEnrollment", pageRunID, func(row map[string]any) {
					row["status"], row["exitReason"], row["nextAt"] = "exited", "not confirmed", signupNow.Add(time.Hour).Format(time.RFC3339Nano)
				})
			}
			var commits heldAtCommit
			commits.watch(e, g, prefix)
			entered, release := e.block(prefix)
			defer release()
			ctx, leave := context.WithCancel(context.Background())
			defer leave()

			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- postWith(ctx, w, confirmLink(t, "p1")) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the recovery never reached its write")
			}
			leave()
			settle(g)
			release()
			rr := <-answered

			want := []string{journeyLock("j1"), recipientLock("p1"), "campaign-journey:enrollment:" + pageRunID}
			slices.Sort(want)
			if held := commits.only(t); !slices.Equal(held, want) {
				t.Errorf("the recovery finished under %v, want %v", held, want)
			}
			if rr.Code != http.StatusOK {
				t.Fatalf("the finished recovery answered %d %s", rr.Code, rr.Body)
			}
			if held := g.held(); len(held) != 0 {
				t.Fatalf("the recovery kept the keys %v after its write finished", held)
			}
			run := e.row("journeyEnrollment", pageRunID)
			if !templateTime(run["nextAt"]).Equal(signupNow) {
				t.Fatalf("the recovery did not finish: %v", run)
			}
			if status == "exited" && (str(run, "status") != "active" || str(run, "stepId") != "welcome" || integer(run, "stepIndex") != 1) {
				t.Fatalf("the late confirmation did not go on after its step: %v", run)
			}
			if status == "waiting" && str(run, "status") != "waiting" {
				t.Fatalf("the nudge changed the run's state: %v", run)
			}
		})
	}
}

// TestALateConfirmationGoesOnFromItsConfirmStep -- a run that gave up waiting
// for its person's confirmation goes on from the step after its confirm step
// once they confirm, due now: completed, and when, if the confirm step was
// its last; from the step now at its index if the confirm step was edited
// away. A run that gave up at a step that is not a confirm, or that moved on
// since the scan found it, is left as it is.
func TestALateConfirmationGoesOnFromItsConfirmStep(t *testing.T) {
	steps := func(ids ...string) []any {
		var list []any
		for _, id := range ids {
			kind := "send"
			if id == "confirm" {
				kind = "confirm"
			}
			list = append(list, map[string]any{"id": id, "kind": kind, "templateId": "t1", "senderIdentityId": "snd1"})
		}
		return list
	}
	now := signupNow.Format(time.RFC3339Nano)
	for name, c := range map[string]struct {
		steps []any
		run   map[string]any    // p1's run as stored, beside pageRunRow's fields
		stale bool              // the scan answers the run as it was, waiting
		want  map[string]string // the run's fields once p1 confirms; nil: left as it is
		index int               // and its step's index
	}{
		"the confirm step is the last": {
			steps: steps("confirm"),
			run:   map[string]any{"status": "exited", "exitReason": "not confirmed", "stepId": "confirm", "stepIndex": 0},
			want:  map[string]string{"status": "completed", "stepId": "", "completedAt": now, "nextAt": now, "exitReason": ""},
			index: 1,
		},
		"the confirm step was edited away": {
			steps: steps("intro", "welcome"),
			run:   map[string]any{"status": "exited", "exitReason": "not confirmed", "stepId": "confirm", "stepIndex": 1},
			want:  map[string]string{"status": "active", "stepId": "welcome", "completedAt": "", "nextAt": now, "exitReason": ""},
			index: 1,
		},
		"a step that is not a confirm": {
			steps: steps("confirm", "welcome"),
			run:   map[string]any{"status": "exited", "exitReason": "not confirmed", "stepId": "welcome", "stepIndex": 1},
		},
		"a run that moved on since the scan": {
			steps: steps("confirm", "welcome"),
			run:   map[string]any{"status": "exited", "exitReason": "suppressed", "stepId": "confirm", "stepIndex": 0},
			stale: true,
		},
	} {
		w, e, _, _ := pageWorker(t)
		e.change("journey", "j1", func(row map[string]any) { row["steps"] = c.steps })
		e.change("journeyEnrollment", pageRunID, func(row map[string]any) { maps.Copy(row, c.run) })
		if c.stale {
			scanned := e.row("journeyEnrollment", pageRunID)
			scanned["status"], scanned["exitReason"] = "waiting", ""
			e.answerPages(func(s sendStatement) bool { return s.name == "waitingEnrollmentsForRecipient" }, fakeAnswer{rows: []map[string]any{scanned}})
		}
		if rr := askLink(t, w, http.MethodPost, ConfirmPath, confirmLink(t, "p1"), ""); rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d %s", name, rr.Code, rr.Body)
		}
		if given(e, "query journeyEnrollmentById") != 1 {
			t.Fatalf("%s: precondition: the nudge did not read the run again", name)
		}
		advances, run := e.statements("mutation advanceJourneyEnrollment"), e.row("journeyEnrollment", pageRunID)
		if c.want == nil {
			if moved := len(advances) + given(e, "mutation nudgeJourneyEnrollment"); moved != 0 {
				t.Errorf("%s: the run was moved: %v", name, writeNames(e))
			}
			continue
		}
		if len(advances) != 1 {
			t.Fatalf("%s: writes %v, want the run advanced once", name, writeNames(e))
		}
		for field, want := range c.want {
			if got := str(run, field); got != want {
				t.Errorf("%s: the run's %s is %q, want %q", name, field, got, want)
			}
		}
		if got := integer(run, "stepIndex"); got != c.index {
			t.Errorf("%s: the run's step index is %d, want %d", name, got, c.index)
		}
	}
}
