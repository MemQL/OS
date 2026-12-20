package pipelines

import (
	"context"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
)

func TestPlacementFenceUnderPackageLock(t *testing.T) {
	const id = "v1:deployables:package:docs"
	const actor = "v1:identity:user:person"
	when := time.Now().UTC()
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": actor})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: actor, Role: auth.RoleOwner})
	row := map[string]any{"id": id, "createdAt": when, "ownerUserId": actor, "status": "active", "autoDeploy": false}
	checked := ContextWithPlacementReview(ctx, id, when)
	if !placementCurrent(checked, row) {
		t.Fatal("missing placement review")
	}
	for k, v := range map[string]any{"id": "other", "createdAt": when.Add(time.Second), "ownerUserId": "other", "status": "archived", "autoDeploy": true} {
		old := row[k]
		row[k] = v
		if placementCurrent(checked, row) {
			t.Fatal("stale review", k)
		}
		if !placementCurrent(ctx, row) {
			t.Fatal("unrelated deployment blocked")
		}
		row[k] = old
	}
}
