package signin_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/signin"
)

// The test authority represents one instance. Its lock stands in for an
// isolated issuance transaction shared by all sign-in handlers.
type testAuthority struct {
	mu          sync.Mutex
	rows        map[signin.Subject]map[string]time.Time
	sequence    int
	countErr    error
	createErr   error
	commitErr   error
	standingErr error
}

func newTestAuthority() *testAuthority {
	return &testAuthority{rows: make(map[signin.Subject]map[string]time.Time)}
}

type testTransaction struct {
	store   *testAuthority
	subject signin.Subject
}

func (s *testAuthority) WithIssuance(_ context.Context, subject signin.Subject, issue func(signin.Transaction) (string, error)) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx := &testTransaction{store: s, subject: subject}
	id, err := issue(tx)
	if err != nil {
		return "", err
	}
	if s.commitErr != nil {
		return id, s.commitErr
	}
	if s.rows[subject] == nil {
		s.rows[subject] = make(map[string]time.Time)
	}
	s.rows[subject][id] = time.Now().Add(time.Hour)
	return id, nil
}

func (tx *testTransaction) CountActive() (int, error) {
	n := 0
	for _, expiry := range tx.store.rows[tx.subject] {
		if time.Now().Before(expiry) {
			n++
		}
	}
	return n, tx.store.countErr
}

func (tx *testTransaction) Create() (string, error) {
	tx.store.sequence++
	return fmt.Sprint(tx.store.sequence), tx.store.createErr
}

func (s *testAuthority) IsActive(_ context.Context, subject signin.Subject, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.rows[subject][id]), s.standingErr
}

func (s *testAuthority) end(subject signin.Subject, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows[subject], id)
}

func TestFinalSlotIsSharedByConcurrentIssuers(t *testing.T) {
	store := newTestAuthority()
	p := signin.Policy{Application: "web", MaxSessions: 2}
	ctx := t.Context()
	first, err := p.Issue(ctx, store, "account")
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		id  string
		err error
	}
	const callers = 32
	results := make(chan result, callers)
	start := make(chan struct{})
	for range callers {
		go func(policy signin.Policy) {
			<-start
			id, err := policy.Issue(ctx, store, "account")
			results <- result{id, err}
		}(p)
	}
	close(start)
	var winner string
	for range callers {
		r := <-results
		switch {
		case r.err == nil && r.id != "" && r.id != first && winner == "":
			winner = r.id
		case errors.Is(r.err, signin.ErrLimitReached) && r.id == "":
		default:
			t.Fatalf("unexpected result %+v after winner %q", r, winner)
		}
	}
	if winner == "" {
		t.Fatal("no one acquired the final slot")
	}
	// A lower cap applies at the next issuance. Both incumbents can resume.
	p.MaxSessions = 1
	for _, id := range []string{first, winner} {
		if err := p.Resume(ctx, store, "account", id); err != nil {
			t.Fatalf("existing sign-in was displaced: %v", err)
		}
	}
	if id, err := p.Issue(ctx, store, "account"); id != "" || !errors.Is(err, signin.ErrLimitReached) {
		t.Fatalf("lowered cap: id=%q err=%v", id, err)
	}
}

func TestCapacityIsScopedToApplicationAndAccount(t *testing.T) {
	store := newTestAuthority()
	ctx := t.Context()
	p := signin.Policy{Application: "first", MaxSessions: 1}
	id, err := p.Issue(ctx, store, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Issue(ctx, store, "two"); err != nil {
		t.Fatal("another account lost its slot", err)
	}
	other := signin.Policy{Application: "second", MaxSessions: 1}
	if _, err := other.Issue(ctx, store, "one"); err != nil {
		t.Fatal("another application lost its slot", err)
	}
	if err := p.Resume(ctx, store, "two", id); !errors.Is(err, signin.ErrInactive) {
		t.Error("resumed another account's sign-in", err)
	}
	if err := other.Resume(ctx, store, "one", id); !errors.Is(err, signin.ErrInactive) {
		t.Error("resumed another application's sign-in", err)
	}
}

func TestExpiredSignInFreesCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, store := t.Context(), newTestAuthority()
		p := signin.Policy{Application: "web", MaxSessions: 1}
		old, err := p.Issue(ctx, store, "one")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		fresh, err := p.Issue(ctx, store, "one")
		if err != nil || fresh == old {
			t.Fatalf("expiry did not free a slot: %q %v", fresh, err)
		}
		if err := p.Resume(ctx, store, "one", old); !errors.Is(err, signin.ErrInactive) {
			t.Error("expired sign-in resumed", err)
		}
		store.end(signin.Subject{Application: "web", Account: "one"}, old)
		if err := p.Resume(ctx, store, "one", fresh); err != nil {
			t.Error("late logout of an expired sign-in affected its replacement", err)
		}
	})
}

func TestUnlimitedPolicyAndFailedIssuance(t *testing.T) {
	ctx, store := t.Context(), newTestAuthority()
	p := signin.Policy{Application: "web"}
	failure := errors.New("store unavailable")
	store.countErr = failure
	for range 24 {
		if id, err := p.Issue(ctx, store, "account"); id == "" || err != nil {
			t.Fatalf("unlimited sign-in: %q %v", id, err)
		}
	}
	p.MaxSessions = 1
	for _, stage := range []string{"count", "create", "commit"} {
		store = newTestAuthority()
		switch stage {
		case "count":
			store.countErr = failure
		case "create":
			store.createErr = failure
		case "commit":
			store.commitErr = failure
		}
		if id, err := p.Issue(ctx, store, "one"); id != "" || !errors.Is(err, failure) {
			t.Fatalf("failed %s returned %q, %v", stage, id, err)
		}
		store.countErr, store.createErr, store.commitErr = nil, nil, nil
		if _, err := p.Issue(ctx, store, "one"); err != nil {
			t.Fatalf("failed %s consumed a slot: %v", stage, err)
		}
	}
}

func TestInvalidIssuanceInputsAreRejected(t *testing.T) {
	store := newTestAuthority()
	for _, tc := range []struct {
		policy  signin.Policy
		account string
	}{
		{signin.Policy{Application: "", MaxSessions: 1}, "account"},
		{signin.Policy{Application: "web", MaxSessions: -1}, "account"},
		{signin.Policy{Application: "web", MaxSessions: 1}, ""},
	} {
		if id, err := tc.policy.Issue(t.Context(), store, tc.account); id != "" || err == nil || store.sequence != 0 {
			t.Fatal("invalid configuration or account admitted a sign-in")
		}
	}
}

func TestResumeRequiresAnAuthoritativeAnswer(t *testing.T) {
	store := newTestAuthority()
	p := signin.Policy{Application: "web", MaxSessions: 1}
	id, err := p.Issue(t.Context(), store, "account")
	if err != nil {
		t.Fatal(err)
	}
	store.standingErr = errors.New("standing unavailable")
	if err := p.Resume(t.Context(), store, "account", id); !errors.Is(err, store.standingErr) {
		t.Errorf("could not verify current standing, got %v", err)
	}
	store.standingErr = nil
	if err := p.Resume(t.Context(), store, "account", id); err != nil || store.sequence != 1 {
		t.Fatalf("temporary outage replaced or retired an existing sign-in: %v", err)
	}
}

// The authority has already verified this retry of the same sign-in exchange.
// It owns the decision to return the original committed row or reject replay.
type committedExchange struct {
	*testAuthority
	id string
}

func (s committedExchange) WithIssuance(ctx context.Context, subject signin.Subject, _ func(signin.Transaction) (string, error)) (string, error) {
	active, err := s.IsActive(ctx, subject, s.id)
	if err != nil {
		return "", err
	}
	if !active {
		return "", signin.ErrInactive
	}
	return s.id, nil
}

func TestIssuerCanRecoverItsOwnCommittedExchangeAtCapacity(t *testing.T) {
	ctx, store := t.Context(), newTestAuthority()
	p := signin.Policy{Application: "web", MaxSessions: 1}
	id, err := p.Issue(ctx, store, "account")
	if err != nil {
		t.Fatal(err)
	}
	retry := committedExchange{store, id}
	if recovered, err := p.Issue(ctx, retry, "account"); err != nil || recovered != id || store.sequence != 1 {
		t.Fatalf("committed exchange allocated another slot or lost its session: %q, %v", recovered, err)
	}
	store.end(signin.Subject{Application: "web", Account: "account"}, id)
	if recovered, err := p.Issue(ctx, retry, "account"); recovered != "" || !errors.Is(err, signin.ErrInactive) {
		t.Fatalf("retired exchange returned %q, %v", recovered, err)
	}
}
