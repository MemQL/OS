package campaigns

// signup_phase_test.go -- a sign-up's time under its locks: bounded, and
// nothing written once its locks are gone or its time is up.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database"
)

// shortenSignupPhase sets signupLockedPhase to d for one test.
func shortenSignupPhase(t *testing.T, d time.Duration) {
	t.Helper()
	prior := signupLockedPhase
	signupLockedPhase = d
	t.Cleanup(func() { signupLockedPhase = prior })
}

func TestASignupWhoseLocksWereEndedWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, after string
		written     []string
	}{
		// The server ends the gate's session as the sign-up reads the consent
		// it is about to write.
		{"before its first write", "query newsletterConsentById", nil},
		// And as its first write commits: nothing after it is written.
		{"after its first write", "mutation recordConsentGrant", []string{"recordConsentGrant"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			e.after(tc.after, func(context.Context, string) { g.end("campaign-newsletter:site:s1") })
			ctx, args := storefrontPost("ended@example.test")
			_, err := signupWorker(e, g).handleSubscribe(ctx, args, 0)
			refusedAs(t, err, "Too many signups at once. Try again in a moment.")
			var written []string
			for _, s := range e.writes() {
				written = append(written, s.name)
			}
			if !slices.Equal(written, tc.written) {
				t.Errorf("the sign-up wrote %v, want %v", written, tc.written)
			}
		})
	}
}

func TestASignupThatRunsPastItsTimeUnderTheLocksWritesNothing(t *testing.T) {
	shortenSignupPhase(t, 50*time.Millisecond)
	g := &fakeGate{}
	e := newSignupEngine(g)
	// A read under the locks that outlasts the phase: the phase's end ends it.
	_, release := e.block("query newsletterConsentById")
	defer release()
	ctx, args := storefrontPost("slow@example.test")
	var err error
	select {
	case err = <-signupInBackground(signupWorker(e, g), ctx, args):
	case <-time.After(5 * time.Second):
		t.Fatal("the sign-up was still under its locks 5s into a 50ms phase")
	}
	refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	if writes := e.writes(); len(writes) != 0 {
		t.Errorf("the sign-up wrote %s past its time", writes[0].name)
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the sign-up, the gate holds %v", held)
	}
}

func TestABurstOfSignupsLosesNoLockAndWritesNothingPastItsTime(t *testing.T) {
	shortenSignupPhase(t, 300*time.Millisecond)
	// Twenty sign-ups on one site at once, one after the other under its
	// locks. Every other one is slow there: its consent read lasts its whole
	// phase, or ten seconds if the phase never ends.
	g := &fakeGate{wait: 30 * time.Second}
	e := newSignupEngine(g)
	slow, slowAddress := map[string]bool{}, map[string]bool{}
	digests := map[string]string{}
	var calls []signupCall
	for i := range 20 {
		address := fmt.Sprintf("burst-%02d@example.test", i)
		_, consent, _ := signupIDsOf(address)
		slow[consent], slowAddress[address] = i%2 == 1, i%2 == 1
		digests[EmailDigest(address)] = address
		ctx, args := storefrontPost(address)
		calls = append(calls, signupCall{signupWorker(e, g), ctx, args})
	}
	e.after("query newsletterConsentById", func(ctx context.Context, statement string) {
		if _, _, args := parseRenderedCall(statement); slow[str(args, "eventId")] {
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
		}
	})
	errs := signupsTogether(calls...)

	accepted, busy := map[string]bool{}, 0
	for i, err := range errs {
		address := str(calls[i].args, "email")
		if err == nil {
			accepted[address] = true
			continue
		}
		busy++
		refusedAs(t, err, "Too many signups at once. Try again in a moment.")
	}
	if len(accepted) == 0 || busy == 0 {
		t.Fatalf("%d sign-ups were taken and %d told to try again, want both outcomes", len(accepted), busy)
	}
	// Every write was made by a sign-up that was taken, while both its keys
	// were held, and one sign-up's writes are never split by another's.
	var order []string
	for _, s := range e.writes() {
		digest := str(s.args, "emailDigest")
		if s.name == "addRecipient" {
			digest = EmailDigest(str(s.args, "email"))
		}
		address := digests[digest]
		if !accepted[address] {
			t.Errorf("%s was written for %s, which was told to try again", s.name, address)
		}
		if slowAddress[address] {
			t.Errorf("%s was written for %s, which ran out of its time under the locks", s.name, address)
		}
		if !slices.Equal(s.held, signupKeys) {
			t.Errorf("%s for %s ran while the gate held %v, want %v", s.name, address, s.held, signupKeys)
		}
		if n := len(order); n == 0 || order[n-1] != address {
			if slices.Contains(order, address) {
				t.Errorf("the writes of %s were split by another sign-up's", address)
			}
			order = append(order, address)
		}
	}
	for address := range accepted {
		if e.signupRow(address) == nil {
			t.Errorf("%s was taken, and no sign-up was written for it", address)
		}
	}
	if rows := len(e.statements("mutation recordNewsletterSignup")); rows != len(accepted) {
		t.Errorf("%d sign-ups were written for %d taken", rows, len(accepted))
	}
	if held := g.held(); len(held) != 0 {
		t.Errorf("after the burst, the gate holds %v", held)
	}
}

func TestASignupCountsTheAudienceOncePerDecision(t *testing.T) {
	t.Run("a new mailbox", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		ctx, args := storefrontPost("new@example.test")
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		counts := e.statements("query audienceRosterSize")
		if len(counts) != 2 || len(counts[0].held) != 0 || !slices.Equal(counts[1].held, signupKeys) {
			var held [][]string
			for _, s := range counts {
				held = append(held, s.held)
			}
			t.Errorf("the audience was counted with the gate holding %v, want once before the locks and once under them", held)
		}
	})
	t.Run("a member", func(t *testing.T) {
		g := &fakeGate{}
		e := newSignupEngine(g)
		e.member("r-1", "member@example.test", "subscribed")
		ctx, args := storefrontPost("member@example.test")
		if _, err := signupWorker(e, g).handleSubscribe(ctx, args, 0); err != nil {
			t.Fatalf("the sign-up: %v", err)
		}
		if counts := e.statements("query audienceRosterSize"); len(counts) != 0 {
			t.Errorf("the audience was counted %d times for a member, want never", len(counts))
		}
	})
}

// TestASignupWhoseAudienceCouldNotBeCountedIsNotTaken: a count that lost a read says that
// nobody is there, and one more person would pass the audience's ceiling. The sign-up fails,
// before the locks and under them, writes nothing, and is taken when it is made again.
func TestASignupWhoseAudienceCouldNotBeCountedIsNotTaken(t *testing.T) {
	for lost, when := range []string{"before the locks", "under the locks"} {
		t.Run(when, func(t *testing.T) {
			g := &fakeGate{}
			e := newSignupEngine(g)
			counted := 0
			e.after("query audienceRosterSize", func(ctx context.Context, _ string) {
				if counted++; counted == lost+1 {
					auth.NoteReadFailure(ctx, errors.New("the permissions could not be read"))
				}
			})
			w := signupWorker(e, g)
			ctx, args := storefrontPost("new@example.test")
			if _, err := w.handleSubscribe(ctx, args, 0); err == nil || errors.Is(err, errSignupFull) {
				t.Errorf("the sign-up answers %v, want that the count failed", err)
			}
			if writes := e.writes(); len(writes) != 0 {
				t.Errorf("the sign-up wrote %s", writes[0].name)
			}
			if held := g.held(); len(held) != 0 {
				t.Errorf("after the sign-up, the gate holds %v", held)
			}
			if _, err := w.handleSubscribe(ctx, args, 0); err != nil || e.signupRow("new@example.test") == nil {
				t.Errorf("made again, the sign-up is not taken: %v", err)
			}
		})
	}
}

func TestEveryLockedPhaseIsFarInsideTheGateSessionsIdleLimit(t *testing.T) {
	if signupLockedPhase*4 > database.DefaultGateIdleInTxTimeout {
		t.Errorf("a sign-up may spend %s under its locks, more than a quarter of the %s the server lets a gate's session sit idle",
			signupLockedPhase, database.DefaultGateIdleInTxTimeout)
	}
}
