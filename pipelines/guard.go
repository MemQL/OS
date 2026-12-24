package pipelines

import (
	"context"
	"fmt"
	"reflect"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

func guardCredential(ctx context.Context, w *memql.GuardedWrite) error {
	if auth.OriginFromContext(ctx).IsInternal() {
		return nil
	}
	// A client can take a credential back without the handler that asks this first.
	if err := auth.MayChangeAuthority(ctx); err != nil {
		return err
	}
	if w.Prior == nil {
		return fmt.Errorf("%w: source credentials are created by the server", memql.ErrCapabilityNotHeld)
	}
	final := w.Row()
	for _, key := range []string{"host", "label", "encryptedValue", "fingerprint", "lastUsedAt"} {
		if !reflect.DeepEqual(w.Prior[key], final[key]) {
			return fmt.Errorf("%w: source credential fields are server-written", memql.ErrCapabilityNotHeld)
		}
	}
	if !same(value(w.Prior, "ownerUserId"), value(final, "ownerUserId")) {
		return fmt.Errorf("%w: source credential owner is immutable", memql.ErrCapabilityNotHeld)
	}
	if w.Prior["status"] != final["status"] || w.Prior["revokedAt"] != final["revokedAt"] {
		if value(final, "status") != "revoked" {
			return fmt.Errorf("%w: a revoked credential cannot be reactivated", memql.ErrCapabilityNotHeld)
		}
	}
	return nil
}
