package pipelines

import (
	"context"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// AnalysisReview is built from fresh, authorized rows. The browser supplies
// only the review revision, never the operands for finishing the attempt.
type AnalysisReview struct {
	PackageID, AccountID, DeploymentID string
	Revision, Upstream                 string
	AutomaticBuilds                    bool
	sourceAt, runAt                    time.Time
	requester                          string
	tracking                           SourceTracking
}

// StaleAnalysis retains the existing name for a stale revision review.
type StaleAnalysis = AnalysisReview

// ReviewStaleAnalysis needs a later source observation. A manual analysis
// can be newer than the last poll. The recorded upstream alone is never
// sufficient to cancel a run, so confirmation also checks the branch head.
func ReviewStaleAnalysis(source, run map[string]any) (StaleAnalysis, bool) {
	review, ok := pendingAnalysis(source, run)
	if !ok || !review.sourceAt.After(review.runAt) || !commitSHA.MatchString(review.Upstream) || review.Revision == review.Upstream {
		return StaleAnalysis{}, false
	}
	return review, true
}

// ReviewManualAnalysis identifies a parked attempt that was begun by hand, for whoever looks after
// the source, whoever began it. Automatic runs are on somebody's record too, so both manual flags must
// be explicit. A matching observation after the attempt is required before offering cancellation.
func ReviewManualAnalysis(ctx context.Context, source, run map[string]any, caller string) (AnalysisReview, bool) {
	review, ok := parkedByHand(source, run)
	requester := sourceID(userConcept, caller)
	if !ok || requester == "" {
		return AnalysisReview{}, false
	}
	tracking, ok := ReviewSourceTracking(ctx, source, caller)
	if !ok {
		return AnalysisReview{}, false
	}
	review.requester, review.tracking = requester, tracking
	return review, true
}

// parkedByHand is an analysis that somebody began and that waits for its confirmation.
func parkedByHand(source, run map[string]any) (AnalysisReview, bool) {
	review, ok := pendingAnalysis(source, run)
	return review, ok && source["autoDeploy"] == false && run["automatic"] == false && !strings.HasPrefix(review.DeploymentID, deploymentConcept+":auto-")
}

func (review AnalysisReview) Current() bool {
	return review.requester != "" && review.sourceAt.After(review.runAt) && review.Upstream == review.Revision
}

func pendingAnalysis(source, run map[string]any) (AnalysisReview, bool) {
	review := AnalysisReview{
		PackageID: value(source, "id"), AccountID: value(source, "accountId"), DeploymentID: value(run, "id"),
		Revision: value(run, "sourceVersion"), Upstream: value(source, "latestKnownVersion"), AutomaticBuilds: source["autoDeploy"] == true,
		sourceAt: packageVersion(source).UTC(), runAt: packageVersion(run).UTC(),
	}
	if review.AccountID == "" || sourceID(accountConcept, review.AccountID) != review.AccountID ||
		review.DeploymentID == "" || sourceID(deploymentConcept, review.DeploymentID) != review.DeploymentID ||
		review.PackageID == "" || sourceID(packageConcept, review.PackageID) != review.PackageID ||
		value(run, "packageId") != review.PackageID || value(run, "accountId") != review.AccountID ||
		value(source, "status") != "active" || value(source, "sourceKind") != "repo" ||
		value(run, "status") != "awaiting_confirm" || review.runAt.IsZero() || review.sourceAt.IsZero() {
		return AnalysisReview{}, false
	}
	key, err := snapshotKey(review.PackageID, review.Revision)
	report, _ := run["report"].(map[string]any)
	if err != nil || value(run, "snapshotArtifactId") != "blob://"+key || value(report, "sourceVersion") != review.Revision {
		return AnalysisReview{}, false
	}
	return review, true
}

func (review AnalysisReview) matches(ctx context.Context, source, run map[string]any, head string) bool {
	if review.requester != "" {
		current, ok := ReviewManualAnalysis(ctx, source, run, review.requester)
		return ok && review == current && review.Current() && head == review.Revision
	}
	current, ok := ReviewStaleAnalysis(source, run)
	return ok && review == current && head == review.Upstream
}

// discards is whether they have the right to repositories, which ending an analysis takes. Where
// places decide one that was begun by hand is part of building, as beginning it is.
func (s *Sources) discards(ctx context.Context, review AnalysisReview) bool {
	return byPlace() && review.requester != "" || s.capable(ctx, review.AccountID, "execute", "app:pipelines/repositories")
}

// DiscardAnalysis shares the package gate with polling and confirmation.
// It performs one terminal write. It never calls a publisher, starts a new
// analysis or removes the saved report or snapshot.
func (s *Sources) DiscardAnalysis(ctx context.Context, review AnalysisReview) error {
	caller, err := auth.RequirePersonSession(ctx)
	if err != nil || review.PackageID == "" || !s.discards(ctx, review) ||
		(review.requester != "" && sourceID(userConcept, caller) != review.requester) {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, review.PackageID)
	if err != nil {
		return err
	}
	defer unlock()
	if err = s.checkHostedIdle(ctx, review.PackageID); err != nil {
		return err
	}
	acting, err := asInstanceByPlace(ctx)
	if err != nil {
		return err
	}
	row, err := s.packageRow(acting, review.PackageID)
	if err != nil {
		return err
	}
	access := s.deployAccess
	if review.requester != "" && !byPlace() {
		access = s.trackingAccess
	}
	if err = access(ctx, row); err != nil {
		return err
	}
	run, err := s.one(acting, "packageDeploymentById", map[string]any{"deploymentId": review.DeploymentID})
	if err != nil {
		return err
	}
	if !review.matches(ctx, row, run, review.Upstream) {
		return memql.ErrRowVersionChanged
	}
	// Use the registration and poll checks on the observed revision.
	// A malformed or inaccessible project cannot authorize cancellation.
	upstream, err := s.inspectUpstream(ctx, row, false)
	if err != nil {
		return err
	}
	defer upstream.close()
	if !review.matches(ctx, row, run, upstream.version) {
		return memql.ErrRowVersionChanged
	}
	if !s.discards(ctx, review) {
		return memql.ErrCapabilityNotHeld
	}
	if err = access(ctx, row); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(acting), row)
	if err != nil {
		return err
	}
	checked = memql.ContextWithRowVersionFence(checked, deploymentConcept, review.DeploymentID, review.runAt)
	return s.write(checked, "closePackageDeployment", map[string]any{"deploymentId": review.DeploymentID, "status": "cancelled", "finishedAt": now()})
}
