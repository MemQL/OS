package access_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/MemQL/OS/interface/access"
)

// The authority has sampled its answer. Hold delivery until the test has
// applied the newer answer, even if the old check's context gets canceled.
func holdStanding(t *testing.T, session *access.Session, answer access.Standing) func() error {
	t.Helper()
	sampled, deliver := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(deliver) })
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() {
		done <- session.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
			close(sampled)
			<-deliver
			return answer, nil
		})
	}()
	select {
	case <-sampled:
	case err := <-done:
		t.Fatalf("check returned before sampling: %v", err)
	}
	return func() error {
		release()
		return <-done
	}
}

func checkRevision(t *testing.T, session *access.Session, revision string) {
	t.Helper()
	if err := session.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
		return access.Standing{Revision: revision}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOlderStandingReplyCannotUndoNewerPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, older, newer string
	}{
		{"changed", "initial", "reduced"},
		{"unchanged", "stale", "initial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := access.NewSession("initial")
			defer session.SignOut()
			initial := session.Scope()
			finishOld := holdStanding(t, session, access.Standing{Revision: tc.older})
			checkRevision(t, session, tc.newer)
			current := session.Scope()
			if (current == initial) != (tc.newer == "initial") {
				t.Fatal("newer check did not apply the authority's answer")
			}
			protectedRead := current.Context()
			if err := finishOld(); err != nil {
				t.Fatal(err)
			}
			if session.Scope() != current || protectedRead.Err() != nil {
				t.Fatal("older reply invalidated work under the newer permissions")
			}
			checkRevision(t, session, tc.older)
			if current.Valid() {
				t.Fatal("a fresh check could not legitimately return to an earlier revision")
			}
		})
	}
}

func TestDirectPermissionUpdateSupersedesPendingChecks(t *testing.T) {
	for _, revision := range []string{"initial", "reduced"} {
		t.Run(revision, func(t *testing.T) {
			s := access.NewSession("initial")
			defer s.SignOut()
			finishOld := holdStanding(t, s, access.Standing{Revision: "older"})
			s.SetPermissions(revision)
			current := s.Scope()
			if err := finishOld(); err != nil || s.Scope() != current {
				t.Fatalf("older reply displaced a direct update: %v", err)
			}
		})
	}
}

func TestAcceptedReplyLeavesNewerPendingCheckEligible(t *testing.T) {
	s := access.NewSession("initial")
	defer s.SignOut()
	initial := s.Scope()
	middle := holdStanding(t, s, access.Standing{Revision: "reduced"})
	latest := holdStanding(t, s, access.Standing{Revision: "current"})
	if err := middle(); err != nil || initial.Valid() {
		t.Fatalf("pending check hid a confirmed change: %v", err)
	}
	reduced := s.Scope()
	if err := latest(); err != nil || reduced.Valid() || !s.Scope().Valid() {
		t.Fatalf("previous reply displaced a newer check: %v", err)
	}
}

func TestFailedStandingCheckPreservesLastConfirmedAnswer(t *testing.T) {
	s := access.NewSession("initial")
	defer s.SignOut()
	initial := s.Scope()
	finishOld := holdStanding(t, s, access.Standing{Revision: "reduced"})
	unavailable := errors.New("authority unavailable")
	err := s.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
		return access.Standing{SignedOut: true}, unavailable
	})
	if err != unavailable || s.Scope() != initial {
		t.Fatal("failed check changed the session or hid the error")
	}
	if err := finishOld(); err != nil || initial.Valid() || !s.Scope().Valid() {
		t.Fatalf("failed check discarded a confirmed permission change: %v", err)
	}
}

func TestCanceledStandingReadCannotApplyAnActiveRevision(t *testing.T) {
	s := access.NewSession("initial")
	defer s.SignOut()
	current := s.Scope()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := s.CheckStanding(ctx, func(context.Context) (access.Standing, error) {
		cancel()
		return access.Standing{Revision: "discarded"}, nil
	})
	if err != context.Canceled || s.Scope() != current {
		t.Fatalf("canceled check applied a revision or hid cancellation: %v", err)
	}
	err = s.CheckStanding(ctx, func(context.Context) (access.Standing, error) {
		t.Error("already canceled check contacted the authority")
		return access.Standing{}, nil
	})
	if err != context.Canceled {
		t.Fatalf("already canceled check: %v", err)
	}
}

func TestConfirmedSignOutWinsOverOverlappingActiveReplies(t *testing.T) {
	old := access.NewSession("initial")
	defer old.SignOut()
	finishSignOut := holdStanding(t, old, access.Standing{SignedOut: true})
	finishActive := holdStanding(t, old, access.Standing{Revision: "initial"})
	checkRevision(t, old, "current")
	fresh := access.NewSession("current")
	defer fresh.SignOut()
	current, replacement := old.Scope(), fresh.Scope()
	if err := finishSignOut(); err != nil || current.Valid() {
		t.Fatalf("confirmed sign-out did not retire its sign-in: %v", err)
	}
	if err := finishActive(); err != context.Canceled || old.Scope().Valid() || !replacement.Valid() {
		t.Fatalf("late answer after sign-out: %v", err)
	}
	err := old.CheckStanding(t.Context(), func(context.Context) (access.Standing, error) {
		t.Error("signed-out session started a check")
		return access.Standing{}, nil
	})
	if err != context.Canceled {
		t.Fatalf("check after sign-out: %v", err)
	}
}
