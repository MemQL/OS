package pipelines

import (
	"context"
	"fmt"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

type checkedRegistrationKey struct{}
type checkedRegistration struct {
	source registrationSource
	owner  string
}

// Carry an already checked source across the nested createPackage call. The
// guard compares every input so a check cannot authorize a different write.
func withCheckedRegistration(ctx context.Context, source registrationSource, owner string) context.Context {
	return context.WithValue(ctx, checkedRegistrationKey{}, checkedRegistration{source, owner})
}

func registrationWasChecked(ctx context.Context, source registrationSource, owner string) bool {
	proof, ok := ctx.Value(checkedRegistrationKey{}).(checkedRegistration)
	return ok && owner != "" && proof == (checkedRegistration{source, owner})
}

// CheckSourceWrite applies the Pipelines rule to the package row shared with
// Deployables. Named mutations and direct writes reach this same guard.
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
	// Enforce the old repository's grant before allowing a move away. Earlier
	// rows could have an unsupported URL; let their owner repair or archive them.
	if prior != nil && (!sourceChanged || value(prior, "repoUrl") != value(final, "repoUrl")) {
		if !sourceChanged && auth.OriginFromContext(ctx).IsInternal() {
			return nil // internal observations do not act on the repository
		}
		if old, err := githubRepository(value(prior, "repoUrl")); err == nil {
			if err := s.authorizePlatformRepository(ctx, old, value(prior, "ownerUserId"), value(prior, "credentialId")); err != nil {
				return err
			}
		}
	}
	if !sourceChanged {
		return nil
	}
	caller, ok := auth.AccessFromContext(ctx)
	if !ok || caller.UserId == "" || caller.Synthetic || value(final, "sourceKind") != "repo" {
		return fmt.Errorf("%w: source registration requires a signed-in caller and a repository", memql.ErrCapabilityNotHeld)
	}
	// The row ID is carried separately by the Engine write, also on insert().
	final["id"] = w.ID
	source, err := readRegistrationSource(final, "id")
	if err != nil {
		return err
	}
	if registrationWasChecked(ctx, source, caller.UserId) {
		return nil
	}
	if !same(caller.UserId, value(final, "ownerUserId")) && source.credentialID != "" {
		return fmt.Errorf("%w: a source credential must belong to the caller", memql.ErrCapabilityNotHeld)
	}
	return s.checkRegistration(ctx, source, caller.UserId)
}
