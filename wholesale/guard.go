package wholesale

// guard.go -- only the app's builtins write its rows, and only whoever may
// reveal a sealed field changes the fields a store declares.

import (
	"context"
	"fmt"
	"reflect"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/fields"
	"github.com/MemQL/OS/wholesale/program"
)

// revealPart is the part that reveals a sealed field. The fields a store
// declares say which of them are sealed, so a change of them asks it too.
const revealPart = "app:wholesale/reveal"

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
// row stays with the account it is tied to and changes the fields its store
// declares only for a writer who holds the reveal part in that account.
func guardWrite(ctx context.Context, w *memql.GuardedWrite) error {
	p, ok := ctx.Value(permitKey{}).(permit)
	if !ok || !auth.OriginFromContext(ctx).IsInternal() || p.mutation != w.Mutation || p.concept != w.Concept ||
		bareID(p.id) == "" || bareID(p.id) != bareID(w.ID) {
		return denied
	}
	switch w.Concept {
	case applicationConcept, decisions.Concept, program.Concept, linkConcept:
		if w.Prior != nil {
			return errWrittenOnce
		}
	case settingsConcept:
		if held := bareID(trimmed(w.Prior["accountId"])); held != "" && held != bareID(trimmed(w.Supplied["accountId"])) {
			return errAccountKept
		}
		return checkDeclaredFields(w.Prior, w.Row(), holdsFor(ctx, w))
	}
	return nil
}

// holdsFor answers whether the writer holds a part in an account, by
// Deployables' rule (deployables/guard_site.go): only the instance acting with
// no person behind it, a synthetic access context such as a seed's, holds
// every part. A writer the engine marks as system is not enough, since an
// automation run for a person is one too and keeps that person's parts, and a
// write with no access context is asked like any other.
func holdsFor(ctx context.Context, w *memql.GuardedWrite) func(account, resource string) bool {
	if synthetic(ctx) {
		return func(string, string) bool { return true }
	}
	return func(account, resource string) bool {
		return w.OrganizationCapable(account, auth.VerbExecute, resource)
	}
}

// synthetic reports whether ctx is the instance acting with no person behind
// it.
func synthetic(ctx context.Context) bool {
	ac, ok := auth.AccessFromContext(ctx)
	return ok && ac != nil && ac.Synthetic
}

// checkDeclaredFields refuses a settings write whose row, as it will be
// stored, declares other fields than the stored row did, unless the writer
// holds the reveal part in the row's account: whoever changes the declaration
// can unseal a field for every later post. A store's first row that declares
// fields changes them; a write that keeps them, as opening or closing a store
// does, asks for nothing.
func checkDeclaredFields(prior, row map[string]any, holds func(account, resource string) bool) error {
	if sameFields(prior["applicationFields"], row["applicationFields"]) {
		return nil
	}
	account := trimmed(prior["accountId"])
	if account == "" {
		account = trimmed(row["accountId"])
	}
	if account == "" || !holds(account, revealPart) {
		return fmt.Errorf("%w: wholesale: a change of a store's declared fields requires execute on %s in account %q",
			memql.ErrCapabilityNotHeld, revealPart, account)
	}
	return nil
}

// sameFields reports whether two declarations say the same, compared in the
// form they are stored in: a number decoded from JSON and one the DSL's parser
// read are the same, as are a false flag and an absent one, and no list and an
// empty one both declare nothing. The order of the fields counts. A list that
// does not read as a declaration is the same as itself alone.
func sameFields(stored, written any) bool {
	if reflect.DeepEqual(stored, written) {
		return true
	}
	before, err := fields.Parse(stored)
	if err != nil {
		return false
	}
	after, err := fields.Parse(written)
	return err == nil && reflect.DeepEqual(fields.Values(before), fields.Values(after))
}
