// Package access owns the lifetime of operations made under one authenticated
// session. The trusted session owner reports changes in effective permissions.
// The revision identifies the permissions already resolved by the server.
package access

import (
	"context"
	"sync"
)

// Session belongs to a single sign-in. A zero or signed-out Session is closed.
type Session struct {
	mu       sync.Mutex
	revision string
	current  *Scope
	cancel   context.CancelFunc

	checksStarted uint64
	checksThrough uint64 // Replies through this check have been superseded or applied.
}

// Scope identifies one uninterrupted period of effective access. Captured
// scopes never become valid again. A nil or zero Scope is already retired.
type Scope struct {
	life context.Context
}

type scopeKey struct{}

var retired = func() *Scope {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return &Scope{life: ctx}
}()

// NewSession opens a fresh lifetime, even for a returning user.
func NewSession(revision string) *Session {
	s := &Session{}
	s.open(revision)
	return s
}

func (s *Session) open(revision string) {
	ctx, cancel := context.WithCancel(context.Background())
	s.revision, s.current, s.cancel = revision, &Scope{life: ctx}, cancel
}

// Scope captures the authority under which an operation or retained source starts.
func (s *Session) Scope() *Scope {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return retired
	}
	return s.current
}

// SetPermissions applies a direct, already-ordered update from the trusted
// session owner. It supersedes pending checks even when the revision is
// unchanged. Use CheckStanding for asynchronous authority reads.
func (s *Session) SetPermissions(revision string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checksThrough = s.checksStarted
	s.setPermissionsLocked(revision)
}

func (s *Session) setPermissionsLocked(revision string) {
	if s.cancel == nil || revision == s.revision {
		return
	}
	s.cancel()
	s.open(revision)
}

// SignOut permanently closes this session and retires its scope.
func (s *Session) SignOut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// Valid reports whether this scope can still dispatch work or publish a result.
func (s *Scope) Valid() bool { return s != nil && s.life != nil && s.life.Err() == nil }

// Context carries the scope and shares its lifetime.
func (s *Scope) Context() context.Context {
	if s == nil || s.life == nil {
		s = retired
	}
	return context.WithValue(s.life, scopeKey{}, s)
}

// Bind keeps the request's values and deadline and cancels it when its scope
// retires. Release the binding after the request. A different existing scope
// cannot be replaced by rebinding.
func (s *Scope) Bind(parent context.Context) (context.Context, context.CancelFunc) {
	existing := FromContext(parent)
	if !s.Valid() || (existing != nil && existing != s) {
		s = retired
	}
	ctx, cancel := context.WithCancel(context.WithValue(parent, scopeKey{}, s))
	if !s.Valid() {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(s.life, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// FromContext returns the scope attached to a request, or nil for an unscoped call.
func FromContext(ctx context.Context) *Scope {
	s, _ := ctx.Value(scopeKey{}).(*Scope)
	return s
}
