package cache

import (
	"context"

	"github.com/MemQL/OS/interface/access"
)

// NewScoped shares reads only for the captured scope. Retirement closes the
// cache, cancels pending reads and polling, and withholds its snapshots.
// Start a fresh cache for a new scope, even if that caller uses the same keys.
func NewScoped[K comparable, T any](scope *access.Scope, fetch func(context.Context, K) (T, error)) *Cache[K, T] {
	if scope == nil {
		scope = &access.Scope{}
	}
	c := New(fetch)
	c.scope = scope
	c.mu.Lock()
	c.stopRetirement = context.AfterFunc(scope.Context(), c.Close)
	c.mu.Unlock()
	return c
}

func (c *Cache[K, T]) retired() bool {
	return c.scope != nil && !c.scope.Valid()
}
