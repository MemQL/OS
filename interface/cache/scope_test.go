package cache_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/OS/interface/access"
	"github.com/MemQL/OS/interface/cache"
)

func TestRetiredScopeDiscardsPendingAndRetainedReads(t *testing.T) {
	for _, transition := range []string{"sign out", "permissions change"} {
		t.Run(transition, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := access.NewSession("first")
				s := newSource()
				defer close(s.stop)
				scoped := cache.NewScoped(session.Scope(), s.fetch)
				defer scoped.Close()
				defer scoped.Poll("records", time.Minute)()
				s.take(t, "records").reply <- answer{value: 4}
				s.quiet(t)
				held := scoped.Snapshot("records")
				if !held.HasValue || held.Value != 4 {
					t.Fatalf("first value: %+v", held)
				}
				scoped.Invalidate("records")
				old := s.take(t, "records")
				if access.FromContext(old.ctx) != session.Scope() {
					t.Fatal("fetch did not receive its cache's scope")
				}
				wait := scoped.Snapshot("records").Changed
				session.SetPermissions("first")
				if old.ctx.Err() != nil {
					t.Fatal("unchanged permissions canceled a current read")
				}
				switch transition {
				case "sign out":
					session.SignOut()
					session = access.NewSession("first")
				case "permissions change":
					session.SetPermissions("second")
					session.SetPermissions("first")
				}
				defer session.SignOut()

				checkRetired := func() {
					t.Helper()
					got := scoped.Snapshot("records")
					if got.HasValue || got.Loading || got.Value != 0 || got.Changed != nil {
						t.Fatalf("retired cache still has data or active work: %+v", got)
					}
					for _, snapshot := range []cache.Snapshot[int]{held, got} {
						if _, err := json.Marshal(snapshot); err == nil {
							t.Fatal("a retired snapshot was available for publication")
						}
					}
				}
				checkRetired()
				synctest.Wait()
				if old.ctx.Err() != context.Canceled {
					t.Fatal("active fetch missed retirement")
				}
				select {
				case <-wait:
				default:
					t.Error("retiring cache did not wake its existing observer")
				}

				fresh := cache.NewScoped(session.Scope(), s.fetch)
				defer fresh.Close()
				defer fresh.Retain("records")()
				s.take(t, "records").reply <- answer{value: 7}
				s.quiet(t)
				old.reply <- answer{value: 99}
				scoped.Invalidate("records")
				scoped.Retain("records")()
				time.Sleep(3 * time.Minute)
				s.quiet(t)
				checkRetired()
				if got := fresh.Snapshot("records"); !got.HasValue || got.Value != 7 || got.Err != nil {
					t.Fatalf("current cache after late old reply: %+v", got)
				}
			})
		})
	}
}

func TestScopedCacheRequiresCurrentScope(t *testing.T) {
	session := access.NewSession("first")
	session.SignOut()
	for _, scope := range []*access.Scope{nil, {}, session.Scope()} {
		c := cache.NewScoped(scope, func(context.Context, string) (int, error) {
			t.Error("invalid scope started a read")
			return 0, nil
		})
		c.Retain("records")()
		if _, err := json.Marshal(c.Snapshot("records")); err == nil {
			t.Fatal("invalid scope allowed a public snapshot")
		}
		c.Close()
	}
}

type encodingValue func() ([]byte, error)

func (v encodingValue) MarshalJSON() ([]byte, error) { return v() }

func TestCacheSnapshotRetiredWhileEncoding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := access.NewSession("initial")
		started, finish := make(chan struct{}), make(chan struct{})
		c := cache.NewScoped(session.Scope(), func(context.Context, string) (encodingValue, error) {
			return func() ([]byte, error) {
				close(started)
				<-finish
				return []byte("4"), nil
			}, nil
		})
		defer c.Close()
		defer c.Retain("records")()
		synctest.Wait()
		snapshot := c.Snapshot("records")
		if !snapshot.HasValue {
			t.Fatal("missing initial value")
		}
		result := make(chan error, 1)
		go func() {
			_, err := json.Marshal(snapshot)
			result <- err
		}()
		<-started
		session.SignOut()
		close(finish)
		if err := <-result; err == nil {
			t.Fatal("snapshot encoded after sign-out")
		}
	})
}
