package access_test

import (
	"context"
	"testing"

	"github.com/MemQL/OS/interface/access"
)

func TestSessionRetiresTheOldScopeOnlyOnChangeOrSignOut(t *testing.T) {
	s := access.NewSession("full")
	first := s.Scope()
	s.SetPermissions("full")
	if first != s.Scope() || !first.Valid() {
		t.Fatal("an unchanged permissions read retired the scope")
	}
	s.SetPermissions("limited")
	if first.Valid() || first.Context().Err() == nil || !s.Scope().Valid() {
		t.Fatal("the old scope did not retire before the new one opened")
	}
	limited := s.Scope()
	s.SetPermissions("full")
	if limited.Valid() || s.Scope() == first || !s.Scope().Valid() {
		t.Fatal("return to the earlier permissions revived an old scope")
	}
	last := s.Scope()
	s.SignOut()
	s.SignOut()
	s.SetPermissions("changed after sign-out")
	if last.Valid() || s.Scope().Valid() {
		t.Fatal("a signed-out session still has access")
	}
	if other := access.NewSession("full"); !other.Scope().Valid() || other.Scope() == last {
		t.Fatal("separate sign-in did not create a fresh scope")
	}
}

func TestBindingKeepsTheRequestAndTheAccessLifetimeIndependent(t *testing.T) {
	type key struct{}
	parent, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "request"))
	defer cancel()
	s := access.NewSession("current")
	ctx, release := s.Scope().Bind(parent)
	defer release()
	if ctx.Value(key{}) != "request" || access.FromContext(ctx) != s.Scope() || access.FromContext(parent) != nil {
		t.Fatal("lost request context or replaced its caller's scope")
	}
	cancel()
	<-ctx.Done()
	if !s.Scope().Valid() {
		t.Fatal("one canceled request retired its session")
	}
	ctx, release2 := s.Scope().Bind(t.Context())
	defer release2()
	s.SignOut()
	<-ctx.Done()
	for _, retired := range []*access.Scope{nil, new(access.Scope), s.Scope(), new(access.Session).Scope()} {
		ctx, stop := retired.Bind(t.Context())
		if retired.Valid() || ctx.Err() == nil || access.FromContext(ctx) == nil || retired.Context().Err() == nil {
			t.Error("missing or retired scope did not produce a marked, canceled context")
		}
		stop()
	}
}

func TestBindingCannotReplaceADifferentRequestScope(t *testing.T) {
	outer, inner := access.NewSession("one"), access.NewSession("two")
	defer outer.SignOut()
	defer inner.SignOut()
	ctx, stop := inner.Scope().Bind(outer.Scope().Context())
	defer stop()
	if ctx.Err() == nil || access.FromContext(ctx) == nil || access.FromContext(ctx).Valid() {
		t.Fatal("request was rebound to a different authority")
	}
}
