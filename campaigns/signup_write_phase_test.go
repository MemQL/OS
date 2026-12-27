package campaigns

// signup_write_phase_test.go -- a write under a sign-up's locks, once started,
// is waited for, and commits while the locks are held: past the phase, past
// the person leaving, and a sign-up cut short is finished by the next post,
// as long as its audience asks people to confirm, or not, as it did.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database"
	"github.com/MemQL/Engine/component/memql"
)

// signupInBackground runs one sign-up on its own goroutine, and answers its
// error on the channel.
func signupInBackground(w *Worker, ctx context.Context, args map[string]any) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := w.handleSubscribe(ctx, args, 0)
		done <- err
	}()
	return done
}

// signupEntered waits for a blocked statement to be held.
func signupEntered(t *testing.T, entered <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatalf("the sign-up never reached %s", what)
	}
}

func TestASignupWriteThatOutlastsItsPhaseCommitsUnderItsLocks(t *testing.T) {
	for _, tc := range []struct {
		name, write string
		taken       bool
		written     []string
	}{
		// The grant outlasts the phase: it commits, and nothing after it
		// starts.
		{"the grant", "mutation recordConsentGrant", false, []string{"recordConsentGrant"}},
		// The sign-up outlasts it: it commits, and the sign-up is taken.
		{"the sign-up", "mutation recordNewsletterSignup", true, []string{"recordConsentGrant", "addRecipient", "recordNewsletterSignup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shortenSignupPhase(t, 300*time.Millisecond)
			g := &fakeGate{}
			e := newSignupEngine(g)
			entered, release := e.block(tc.write)
			defer release()
			var heldAtCommit []string
			e.after(tc.write, func(context.Context, string) { heldAtCommit = g.held() })
			ctx, args := storefrontPost("long@example.test")
			done := signupInBackground(signupWorker(e, g), ctx, args)
			signupEntered(t, entered, tc.write)
			time.Sleep(400 * time.Millisecond)
			if held := g.held(); !slices.Equal(held, signupKeys) {
				t.Errorf("past the phase, while the write runs, the gate holds %v, want %v", held, signupKeys)
			}
			release()
			err := <-done
			if tc.taken && err != nil {
				t.Fatalf("the sign-up: %v", err)
			}
			if !tc.taken {
				refusedAs(t, err, "Too many signups at once. Try again in a moment.")
			}
			if !slices.Equal(heldAtCommit, signupKeys) {
				t.Errorf("the write committed while the gate held %v, want %v", heldAtCommit, signupKeys)
			}
			var written []string
			for _, s := range e.writes() {
				written = append(written, s.name)
			}
			if !slices.Equal(written, tc.written) {
				t.Errorf("the sign-up wrote %v, want %v", written, tc.written)
			}
			const released = "release campaign-newsletter:site:s1 campaign-newsletter:audience:aud-1"
			if events := g.events(); len(events) == 0 || events[len(events)-1] != released {
				t.Errorf("the gate's last event is not the sign-up's release: %v", events)
			}
		})
	}
}

func TestARecipientWriteThatOutlastsItsPhaseCanBeRetriedWithoutDuplicates(t *testing.T) {
	shortenSignupPhase(t, 300*time.Millisecond)
	g := &fakeGate{}
	e := newSignupEngine(g)
	entered, release := e.block("mutation addRecipient")
	defer release()
	// An audience with room for one: the person this sign-up adds fills it.
	first := signupWorker(e, g)
	first.maxAudience = 1
	ctx, args := storefrontPost("straddle@example.test")
	done := signupInBackground(first, ctx, args)
	signupEntered(t, entered, "its person")
	time.Sleep(400 * time.Millisecond)
	release()
	refusedAs(t, <-done, "Too many signups at once. Try again in a moment.")
	if e.signupRow("straddle@example.test") != nil {
		t.Fatal("the sign-up was written past its time")
	}

	// The person posts again, through another replica. The person is there,
	// so the audience's ceiling, which the person reached, is not counted.
	again := signupWorker(e, g)
	again.maxAudience = 1
	ctx, args = storefrontPost("straddle@example.test")
	if _, err := again.handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the sign-up again: %v", err)
	}
	adds := e.statements("mutation addRecipient")
	if len(adds) != 1 || len(e.roster()) != 1 {
		t.Fatalf("%d people were added and the audience holds %d, want one", len(adds), len(e.roster()))
	}
	if grants := e.statements("mutation recordConsentGrant"); len(grants) != 1 {
		t.Errorf("%d grants were written, want one", len(grants))
	}
	if row := e.signupRow("straddle@example.test"); row == nil || row["recipientId"] != str(adds[0].args, "recipientId") {
		t.Errorf("the sign-up is %v, want it to name %s", row, str(adds[0].args, "recipientId"))
	}
}

func TestASignupWhoseVisitorLeavesDuringAWriteKeepsItsLocksUntilItCommits(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	entered, release := e.block("mutation addRecipient")
	defer release()
	var heldAtCommit []string
	e.after("mutation addRecipient", func(context.Context, string) { heldAtCommit = g.held() })
	request, args := storefrontPost("leaving@example.test")
	ctx, leave := context.WithCancel(request)
	defer leave()
	done := signupInBackground(signupWorker(e, g), ctx, args)
	signupEntered(t, entered, "its person")
	leave()
	time.Sleep(50 * time.Millisecond)
	if held := g.held(); !slices.Equal(held, signupKeys) {
		t.Errorf("after the person left, while the write runs, the gate holds %v, want %v", held, signupKeys)
	}
	release()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the sign-up answered %v, want the person's leaving", err)
	}
	if !slices.Equal(heldAtCommit, signupKeys) {
		t.Errorf("the person's write committed while the gate held %v, want %v", heldAtCommit, signupKeys)
	}
	if len(e.roster()) != 1 {
		t.Errorf("the audience holds %d people, want the one whose write committed", len(e.roster()))
	}
	if e.signupRow("leaving@example.test") != nil {
		t.Error("the sign-up was written after the person left")
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the sign-up, the gate holds %v", held)
	}
}

func TestASignupInterruptedDuringEnrollmentResumesOnAnotherReplica(t *testing.T) {
	g := &fakeGate{}
	e := newSignupEngine(g)
	e.failOnce("mutation recordNewsletterSignup", errors.New("the node could not answer"))
	ctx, args := storefrontPost("resumed@example.test")
	_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
	if err == nil || errors.Is(err, memql.ErrInvalidArgument) || errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Fatalf("the interrupted sign-up answered %v, want the node's failure", err)
	}
	// The same post, through another replica, finishes it.
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the sign-up on another replica: %v", err)
	}
	if grants, adds := e.statements("mutation recordConsentGrant"), e.statements("mutation addRecipient"); len(grants) != 1 || len(adds) != 1 {
		t.Errorf("%d grants and %d people were written, want one of each", len(grants), len(adds))
	}
	if row := e.signupRow("resumed@example.test"); row == nil || row["submissionId"] != args["submissionId"] {
		t.Fatalf("the sign-up is %v, want the post's", row)
	}
	// And once more: nothing is left to write.
	writes := len(e.writes())
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
		t.Fatalf("the sign-up once more: %v", err)
	}
	if more := e.writes()[writes:]; len(more) != 0 {
		t.Errorf("the sign-up once more wrote %s", more[0].name)
	}
}

// signupCutShort posts address to aud-1, which asks people to confirm, and
// fails the sign-up's own write, as a node that cannot answer does: the post
// fails, and leaves its person behind it. It answers the post, to be made
// again.
func signupCutShort(t *testing.T, e *signupEngine, g *fakeGate, address string) (context.Context, map[string]any) {
	t.Helper()
	e.audiences["aud-1"]["confirmation"] = "required"
	e.failOnce("mutation recordNewsletterSignup", errors.New("the node could not answer"))
	ctx, args := storefrontPost(address)
	if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err == nil {
		t.Fatal("the sign-up whose own write failed answered no error")
	}
	return ctx, args
}

// leftWaiting fails the test unless what address's sign-up to aud-1 left is
// its person alone, by the sign-up's own id, waiting to confirm, with no
// grant and no sign-up.
func leftWaiting(t *testing.T, e *signupEngine, address string) {
	t.Helper()
	_, _, recipient := signupIDsOf(address)
	if roster := e.roster(); len(roster) != 1 || bare(str(roster[0], "id")) != recipient || roster[0]["subscriptionStatus"] != "pending" {
		t.Fatalf("the audience holds %v, want %s alone, waiting to confirm", roster, recipient)
	}
	if row := e.signupRow(address); row != nil {
		t.Fatalf("the sign-up was written: %v", row)
	}
	if e.consentRow(address) != nil {
		t.Fatal("a grant was written for an audience that asks people to confirm")
	}
}

// In an audience that asks people to confirm, a sign-up cut short after its
// person's write leaves that person waiting to confirm, and no sign-up. The
// same post again, through another replica, finishes it: it writes the
// sign-up alone, under its locks, naming that person, requested as of this
// post, for no grant was given. Once more, nothing is left to write.
func TestAWaitingSignupCutShortIsFinishedByTheSamePost(t *testing.T) {
	const address = "straddle@example.test"
	for _, tc := range []struct {
		name string
		cut  func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any)
	}{
		{"its time under the locks ran out during its person's write", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			shortenSignupPhase(t, 300*time.Millisecond)
			e.audiences["aud-1"]["confirmation"] = "required"
			entered, release := e.block("mutation addRecipient")
			defer release()
			// An audience with room for one: the person this sign-up adds
			// fills it.
			first := signupWorker(e, g)
			first.maxAudience = 1
			ctx, args := storefrontPost(address)
			done := signupInBackground(first, ctx, args)
			signupEntered(t, entered, "its person")
			time.Sleep(400 * time.Millisecond)
			release()
			refusedAs(t, <-done, "Too many signups at once. Try again in a moment.")
			return ctx, args
		}},
		{"its own write failed", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			return signupCutShort(t, e, g, address)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			ctx, args := tc.cut(t, e, g)
			leftWaiting(t, e, address)
			_, _, recipient := signupIDsOf(address)

			// The same post, through another replica, an hour on. The person
			// is there, so the audience's ceiling, which they reached, is not
			// counted.
			again := signupWorker(e, g)
			again.maxAudience = 1
			again.now = func() time.Time { return signupNow.Add(time.Hour) }
			before := len(e.writes())
			nodes, err := again.handleSubscribe(ctx, args, 0)
			if err != nil {
				t.Fatalf("the same post again: %v", err)
			}
			if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the same post again answered %v, want {accepted: true}", got)
			}
			var written []string
			for _, s := range e.writes()[before:] {
				written = append(written, s.name)
			}
			if !slices.Equal(written, []string{"recordNewsletterSignup"}) {
				t.Fatalf("the same post again wrote %v, want the sign-up alone", written)
			}
			wrote := e.writes()[before]
			if wrote.args["recipientId"] != recipient || wrote.args["requestedAt"] != "2026-12-15T11:00:00Z" || wrote.args["status"] != "none" ||
				wrote.args["submissionId"] != args["submissionId"] {
				t.Errorf("the sign-up is %v, want %s, requested at 2026-12-15T11:00:00Z with the status none, for the post's submission", wrote.args, recipient)
			}
			if !slices.Equal(wrote.held, signupKeys) {
				t.Errorf("the sign-up was written while the gate held %v, want %v", wrote.held, signupKeys)
			}

			// And once more: nothing is left to write.
			before = len(e.writes())
			if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
				t.Fatalf("the same post once more: %v", err)
			}
			if more := e.writes()[before:]; len(more) != 0 {
				t.Errorf("the same post once more wrote %s", more[0].name)
			}
		})
	}
}

// Only a sign-up's own person, alone in the mailbox, waiting to confirm, with
// no sign-up, is a sign-up cut short. Anything else the mailbox holds is
// thanked with nothing written, as before, without the locks. So is a sign-up
// cut short once the audience no longer asks people to confirm, once another
// row of the mailbox appears beside its person, or once a sign-up beside the
// post finished it while the post came to its locks: each learned under them.
func TestOnlyASignupsOwnWaitingPersonIsFinished(t *testing.T) {
	const address = "waiting@example.test"
	for _, tc := range []struct {
		name  string
		set   func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any)
		locks bool // whether the post is answered under the locks
	}{
		{"a person of another id waiting to confirm", func(_ *testing.T, e *signupEngine, _ *fakeGate) (context.Context, map[string]any) {
			e.audiences["aud-1"]["confirmation"] = "required"
			e.member("r-1", address, "pending")
			return storefrontPost(address)
		}, false},
		{"the sign-up's own person beside an unsubscribed row", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			ctx, args := signupCutShort(t, e, g, address)
			e.member("r-2", address, "unsubscribed")
			return ctx, args
		}, false},
		{"the sign-up's own person, the audience no longer asking to confirm", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			ctx, args := signupCutShort(t, e, g, address)
			e.audiences["aud-1"]["confirmation"] = "none"
			return ctx, args
		}, true},
		{"the sign-up's own person, an opted-out row added beside it meanwhile", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			ctx, args := signupCutShort(t, e, g, address)
			// Another path adds the address, unsubscribed, just after the
			// post's first look at the mailbox: the look under the locks
			// finds it.
			var once sync.Once
			e.after("query recipientInAudienceByDigest", func(context.Context, string) {
				once.Do(func() { e.member("r-3", address, "unsubscribed") })
			})
			return ctx, args
		}, true},
		{"the sign-up's own person, finished beside the post", func(t *testing.T, e *signupEngine, g *fakeGate) (context.Context, map[string]any) {
			ctx, args := signupCutShort(t, e, g, address)
			// A sign-up beside this post writes the sign-up just after the
			// post's first look at the mailbox.
			signup, _, recipient := signupIDsOf(address)
			var once sync.Once
			e.after("query recipientInAudienceByDigest", func(context.Context, string) {
				once.Do(func() {
					e.mu.Lock()
					defer e.mu.Unlock()
					e.signups[signup] = map[string]any{"id": "v1:campaigns:newsletterSignup:" + signup, "accountId": "v1:accounts:account:self", "recipientId": recipient, "submissionId": "beside"}
				})
			})
			return ctx, args
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			ctx, args := tc.set(t, e, g)
			events, before := len(g.events()), len(e.writes())
			nodes, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			if err != nil {
				t.Fatalf("the post: %v", err)
			}
			if got := signupAnswer(t, nodes); !reflect.DeepEqual(got, map[string]any{"accepted": true}) {
				t.Errorf("the post answered %v, want {accepted: true}", got)
			}
			if more := e.writes()[before:]; len(more) != 0 {
				t.Errorf("the post wrote %s, want nothing", more[0].name)
			}
			if took := len(g.events()) > events; took != tc.locks {
				t.Errorf("the post asked the gate %v, want it answered under the locks: %v", g.events()[events:], tc.locks)
			}
		})
	}
}

// A write under the locks that fails is answered as whatever a sign-up meets
// under them is (signupLocks.fail): past the sign-up's time there, while the
// person is still at the form, as too many signups; within it, or once the
// person has left, as the failure itself. Nothing is written after it.
func TestAFailedSignupWriteIsTooManySignupsOnlyPastItsPhase(t *testing.T) {
	failure := errors.New("the node could not answer")
	for _, tc := range []struct {
		name  string
		phase time.Duration // the sign-up's time under its locks; zero keeps it
		while func(leave context.CancelFunc)
		busy  bool
	}{
		{"within its time", 0, func(context.CancelFunc) {}, false},
		{"past its time, the person still there", 300 * time.Millisecond, func(context.CancelFunc) { time.Sleep(400 * time.Millisecond) }, true},
		{"after the person left", 0, func(leave context.CancelFunc) { leave(); time.Sleep(50 * time.Millisecond) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.phase > 0 {
				shortenSignupPhase(t, tc.phase)
			}
			g := &fakeGate{}
			e := newSignupEngine(g)
			// The first write, the grant, is held once started, and fails
			// when it is let go.
			entered, release := e.block("mutation recordConsentGrant")
			defer release()
			e.mu.Lock()
			e.answers["mutation recordConsentGrant"] = fakeAnswer{err: failure}
			e.mu.Unlock()
			request, args := storefrontPost("failing@example.test")
			ctx, leave := context.WithCancel(request)
			defer leave()
			done := signupInBackground(signupWorker(e, g), ctx, args)
			signupEntered(t, entered, "its grant")
			tc.while(leave)
			release()
			err := <-done
			if tc.busy {
				refusedAs(t, err, "Too many signups at once. Try again in a moment.")
			} else if !errors.Is(err, failure) {
				t.Errorf("the sign-up answered %v, want the failure itself", err)
			}
			var written []string
			for _, s := range e.writes() {
				written = append(written, s.name)
			}
			if !slices.Equal(written, []string{"recordConsentGrant"}) {
				t.Errorf("the sign-up wrote %v, want the failed grant and nothing after it", written)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after the sign-up, the gate holds %v", held)
			}
		})
	}
}

func TestALockedWriteOutlastsTheServersStatementTimeout(t *testing.T) {
	if lockedWriteLimit <= database.DefaultRequestStatementTimeout {
		t.Errorf("a write under the locks is waited for %s, no longer than the server's statement timeout, %s: "+
			"a slow statement would be abandoned before the server ends it", lockedWriteLimit, database.DefaultRequestStatementTimeout)
	}
	if (signupLockedPhase+lockedWriteLimit)*4 > database.DefaultGateIdleInTxTimeout {
		t.Errorf("a sign-up may hold its locks for %s, more than a quarter of the %s the server lets a gate's session sit idle",
			signupLockedPhase+lockedWriteLimit, database.DefaultGateIdleInTxTimeout)
	}
}
