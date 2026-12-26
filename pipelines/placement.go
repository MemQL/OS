package pipelines

import (
	"context"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery"
)

type placementReviewKey struct{}
type placementReview struct {
	id string
	at time.Time
}

// ContextWithPlacementReview carries the fresh package version across the
// wait for the deployment lock. It cannot be supplied as a builtin argument.
func ContextWithPlacementReview(ctx context.Context, id string, at time.Time) context.Context {
	return context.WithValue(ctx, placementReviewKey{}, placementReview{id, at})
}

func placementCurrent(ctx context.Context, source map[string]any) bool {
	expected, ok := ctx.Value(placementReviewKey{}).(placementReview)
	if !ok {
		return true
	}
	user, err := auth.RequirePersonSession(ctx)
	return err == nil && (source["ownerUserId"] == user || discovery.InstanceOwnerIn(ctx, value(source, "accountId"), user)) && source["id"] == expected.id && !expected.at.IsZero() && packageVersion(source).Equal(expected.at) && source["autoDeploy"] == false && source["status"] == "active"
}
