package pipelines

import (
	"context"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// StaleAnalysis is built from fresh, authorized rows. The browser supplies
// only the review revision, never the operands for finishing the attempt.
type StaleAnalysis struct {
	PackageID, AccountID, DeploymentID string
	Revision, Upstream                 string
	AutomaticBuilds                    bool
	sourceAt, runAt                    time.Time
}

// ReviewStaleAnalysis needs a later source observation. A manual analysis
// can be newer than the last poll. The recorded upstream alone is never
// sufficient to cancel a run, so confirmation also checks the branch head.
func ReviewStaleAnalysis(source, run map[string]any) (StaleAnalysis, bool) {
	review := StaleAnalysis{
		PackageID: value(source, "id"), AccountID: value(source, "accountId"), DeploymentID: value(run, "id"),
		Revision: value(run, "sourceVersion"), Upstream: value(source, "latestKnownVersion"), AutomaticBuilds: source["autoDeploy"] == true,
		sourceAt: packageVersion(source).UTC(), runAt: packageVersion(run).UTC(),
	}
	if review.AccountID == "" || sourceID(accountConcept, review.AccountID) != review.AccountID ||
		review.DeploymentID == "" || sourceID(deploymentConcept, review.DeploymentID) != review.DeploymentID ||
		review.PackageID == "" || sourceID(packageConcept, review.PackageID) != review.PackageID ||
		value(run, "packageId") != review.PackageID || value(run, "accountId") != review.AccountID ||
		value(source, "status") != "active" || value(source, "sourceKind") != "repo" ||
		value(run, "status") != "awaiting_confirm" || review.runAt.IsZero() || !review.sourceAt.After(review.runAt) ||
		!commitSHA.MatchString(review.Upstream) || review.Revision == review.Upstream {
		return StaleAnalysis{}, false
	}
	key, err := snapshotKey(review.PackageID, review.Revision)
	report, _ := run["report"].(map[string]any)
	if err != nil || value(run, "snapshotArtifactId") != "blob://"+key || value(report, "sourceVersion") != review.Revision {
		return StaleAnalysis{}, false
	}
	return review, true
}

func (review StaleAnalysis) matches(source, run map[string]any, head string) bool {
	current, ok := ReviewStaleAnalysis(source, run)
	return ok && review == current && head == review.Upstream
}

// DiscardAnalysis shares the package gate with polling and confirmation.
// It performs one terminal write. It never calls a publisher, starts a new
// analysis or removes the saved report or snapshot.
func (s *Sources) DiscardAnalysis(ctx context.Context, review StaleAnalysis) error {
	if _, err := auth.RequirePersonSession(ctx); err != nil || review.PackageID == "" || !s.capable(ctx, review.AccountID, "execute", "app:pipelines/repositories") {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, review.PackageID)
	if err != nil {
		return err
	}
	defer unlock()
	row, err := s.packageRow(ctx, review.PackageID)
	if err != nil {
		return err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return err
	}
	run, err := s.one(ctx, "packageDeploymentById", map[string]any{"deploymentId": review.DeploymentID})
	if err != nil {
		return err
	}
	current, ok := ReviewStaleAnalysis(row, run)
	if !ok || current != review {
		return memql.ErrRowVersionChanged
	}
	// Use the registration and poll checks on the replacement revision.
	// A malformed or inaccessible project cannot authorize cancellation.
	upstream, err := s.inspectUpstream(ctx, row, false)
	if err != nil {
		return err
	}
	defer upstream.close()
	if !review.matches(row, run, upstream.version) {
		return memql.ErrRowVersionChanged
	}
	if !s.capable(ctx, review.AccountID, "execute", "app:pipelines/repositories") {
		return memql.ErrCapabilityNotHeld
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(ctx), row)
	if err != nil {
		return err
	}
	checked = memql.ContextWithRowVersionFence(checked, deploymentConcept, review.DeploymentID, review.runAt)
	return s.write(checked, "closePackageDeployment", map[string]any{"deploymentId": review.DeploymentID, "status": "cancelled", "finishedAt": now()})
}
