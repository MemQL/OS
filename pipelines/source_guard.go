package pipelines

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

type checkedRegistrationKey struct{}

// checkedRegistration is a source that was checked for a write: for whom, and with whose connection.
type checkedRegistration struct {
	source       registrationSource
	caller, with string
}

// Carry an already checked source across the nested createPackage call. The
// guard compares every input so a check cannot authorize a different write.
func withCheckedRegistration(ctx context.Context, source registrationSource, caller, with string) context.Context {
	return context.WithValue(ctx, checkedRegistrationKey{}, checkedRegistration{source, caller, with})
}

// writesFor is who makes a write that changes a source: whoever calls, or whoever it was checked
// for when the instance writes in their stead (by_place.go). It is nobody when the instance acts by
// itself.
func writesFor(ctx context.Context) string {
	caller, ok := auth.AccessFromContext(ctx)
	if !ok {
		return ""
	}
	if !caller.Synthetic {
		return caller.UserId
	}
	if proof, ok := ctx.Value(checkedRegistrationKey{}).(checkedRegistration); ok && byPlace() && auth.OriginFromContext(ctx).IsInternal() {
		return proof.caller
	}
	return ""
}

// registrationWasChecked is whether this very source was checked for the caller, and whose
// connection it was read with.
func registrationWasChecked(ctx context.Context, source registrationSource, caller string) (with string, ok bool) {
	proof, ok := ctx.Value(checkedRegistrationKey{}).(checkedRegistration)
	if !ok || caller == "" || proof.source != source || proof.caller != caller {
		return "", false
	}
	return proof.with, true
}

// CheckSourceWrite applies the Pipelines rule to the package row shared with
// Deployables. Named mutations and direct writes reach this same guard. A source
// that is set up, or changed, is read with a connection of whoever does that, and
// the row says so.
func CheckSourceWrite(ctx context.Context, w *memql.GuardedWrite, final map[string]any) error {
	prior := w.Prior
	sourceChanged := prior == nil || value(prior, "status") != "active" && value(final, "status") == "active"
	for _, field := range []string{"repoUrl", "repoRef", "credentialId", "accountId", "ownerUserId", "sourceKind"} {
		if value(prior, field) != value(final, field) {
			sourceChanged = true
			break
		}
	}
	s := Sources{engine: w.Engine, client: sourceClient()}
	caller, ok := auth.AccessFromContext(ctx)
	// Enforce the old repository's grant before allowing a move away. Whoever
	// owns the instance moves a source on without it. Earlier rows could have an
	// unsupported URL; let their owner repair or archive them.
	if prior != nil && (!sourceChanged || value(prior, "repoUrl") != value(final, "repoUrl")) {
		if !sourceChanged && auth.OriginFromContext(ctx).IsInternal() {
			return nil // internal observations do not act on the repository
		}
		if old, err := githubRepository(value(prior, "repoUrl")); err == nil && !(sourceChanged && ok && caller.IsClusterOwner()) {
			if err := s.authorizePlatformRepository(ctx, old, ReadBy(prior), value(prior, "credentialId")); err != nil {
				return err
			}
		}
	}
	if !sourceChanged {
		return nil
	}
	person := writesFor(ctx)
	if person == "" || value(final, "sourceKind") != "repo" {
		return fmt.Errorf("%w: source registration requires a signed-in caller and a repository", memql.ErrCapabilityNotHeld)
	}
	// The row ID is carried separately by the Engine write, also on insert().
	final["id"] = w.ID
	source, err := readRegistrationSource(final, "id")
	if err != nil {
		return err
	}
	with, checked := registrationWasChecked(ctx, source, person)
	if !checked {
		if caller.Synthetic { // the instance writes only what was checked
			return fmt.Errorf("%w: this source was not checked", memql.ErrCapabilityNotHeld)
		}
		// One that the source has already is told apart without a read. Any other is
		// not found unless it is the caller's.
		if source.credentialID != "" && same(source.credentialID, value(prior, "credentialId")) && !same(person, ReadBy(prior)) {
			return fmt.Errorf("%w: a source credential must belong to the caller", memql.ErrCapabilityNotHeld)
		}
		if err := s.checkRegistration(ctx, source, person); err != nil {
			return err
		}
		with = person
	}
	return connectedWith(w, final, with)
}

// connectedWith writes on a source whose connection it was just read with, and that this works.
// Whoever added it is not named a second time.
func connectedWith(w *memql.GuardedWrite, final map[string]any, person string) error {
	if value(final, "credentialId") == "" || same(person, value(final, "ownerUserId")) {
		person = ""
	}
	for _, field := range []struct{ name, value string }{
		{"connectedBy", canonical(userConcept, person)}, {"connectionEnded", ""}, {"connectionEndedAt", ""}, {"connectionToldAt", ""},
	} {
		if value(final, field.name) == field.value {
			continue
		}
		if err := w.Set(field.name, field.value); err != nil {
			return err
		}
	}
	return nil
}
