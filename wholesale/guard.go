package wholesale

// guard.go -- only the app's builtins write its rows.

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// permitKey carries a permit on the context of the one write a builtin
// decided on.
type permitKey struct{}

// permit names that write: its mutation, and the concept and id of its row.
type permit struct{ mutation, concept, id string }

var (
	// denied refuses a write no builtin of the app decided on.
	denied = fmt.Errorf("%w: wholesale rows are written by the wholesale builtins alone", memql.ErrCapabilityNotHeld)
	// errWrittenOnce refuses a second write at an application's id.
	errWrittenOnce = fmt.Errorf("%w: wholesale: an application is written once", memql.ErrInvalidArgument)
	// errAccountKept refuses a settings row moved to another account.
	errAccountKept = fmt.Errorf("%w: wholesale: a store's settings stay with the account they are tied to", memql.ErrCapabilityNotHeld)
)

// guardWrite admits a write of the app's rows only at internal origin, under
// the permit of a builtin that decided on exactly that write: the same
// mutation, concept and row. An application is written once, and a settings
// row stays with the account it is tied to.
func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	p, ok := ctx.Value(permitKey{}).(permit)
	if !ok || !auth.OriginFromContext(ctx).IsInternal() || p.mutation != w.Mutation || p.concept != w.Concept ||
		bareID(p.id) == "" || bareID(p.id) != bareID(w.ID) {
		return denied
	}
	switch w.Concept {
	case applicationConcept:
		if w.Prior != nil {
			return errWrittenOnce
		}
	case settingsConcept:
		if held := bareID(trimmed(w.Prior["accountId"])); held != "" && held != bareID(trimmed(w.Supplied["accountId"])) {
			return errAccountKept
		}
	}
	return nil
}
