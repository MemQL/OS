package pipelines

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// HostedReview stays server-side. The generated page receives only structural
// facts and the action names. Include the queue version in the page revision
// to invalidate an open confirmation even if a second attempt looks identical.
type HostedReview struct {
	Status          HostedStatus
	PreviousImage   bool
	Steps           int
	Revision, Fence string
	target          HostedTarget
	source          SourceTracking
}

// hostedTarget is the pipeline of a run, for whoever looks after the repository. The job belongs to
// whoever added it, whoever asks for it.
func hostedTarget(ctx context.Context, source SourceTracking, run map[string]any, person, image string) (HostedTarget, bool) {
	reg := source.registration
	plan, err := InspectDeclaration(run)
	key, keyErr := snapshotKey(reg.packageID, plan.Revision)
	if err != nil || keyErr != nil || source.archived || source.version.IsZero() || packageVersion(run).IsZero() ||
		value(run, "status") != "succeeded" || value(run, "snapshotArtifactId") != "blob://"+key ||
		!discovery.ByPlace(func() bool {
			return source.AddedBy(person) || discovery.InstanceOwnerIn(ctx, reg.accountID, person)
		}, func() bool { return person != "" }) || value(run, "packageId") != reg.packageID || value(run, "accountId") != reg.accountID {
		return HostedTarget{}, false
	}
	target := HostedTarget{Account: reg.accountID, Package: reg.packageID, Owner: source.adder, Deployment: value(run, "id"), Revision: plan.Revision, Image: image, Steps: plan.Steps}
	return target, target.declarationValid()
}

func (s *Sources) hostedQueue() HostedQueue {
	if s.hostedDB == nil {
		return HostedQueue{}
	}
	return HostedQueue{DB: s.hostedDB()}
}

const hostedImage = "MEMQL_HOSTED_PIPELINE_IMAGE"

// ReviewHosted is called after ReviewSourceTracking has checked who looks after the source.
// An unset operator image disables the feature without requiring the table.
func (s *Sources) ReviewHosted(ctx context.Context, source SourceTracking, run map[string]any) (HostedReview, error) {
	image := os.Getenv(hostedImage)
	if image == "" {
		return HostedReview{}, nil
	}
	if !jobImage.MatchString(image) {
		return HostedReview{}, invalidPipeline
	}
	caller, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return HostedReview{}, memql.ErrCapabilityNotHeld
	}
	target, ok := hostedTarget(ctx, source, run, caller, image)
	if !ok {
		return HostedReview{}, nil
	}
	target, status, err := s.hostedQueue().lookup(ctx, target, true)
	if err != nil {
		return HostedReview{}, err
	}
	fence := sha256.Sum256([]byte(fmt.Sprintf("%#v|%#v|%s|%s", target, status, source.version.Format(time.RFC3339Nano), packageVersion(run).UTC().Format(time.RFC3339Nano))))
	return HostedReview{PreviousImage: target.Image != image, Status: status, Steps: target.Steps, Revision: target.Revision, Fence: fmt.Sprintf("%x", fence), target: target, source: source}, nil
}

// ChangeHosted serializes with automatic deployments, manual changes and
// archiving. Workers use a separate compare-and-swap on the exact attempt.
func (s *Sources) ChangeHosted(ctx context.Context, review HostedReview, action, siteID string, siteAt time.Time) error {
	caller, err := auth.RequirePersonSession(ctx)
	pkg := review.target.Package
	if err != nil || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" || review.PreviousImage || review.Fence == "" || pkg == "" || !review.Status.Allows(action) {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, pkg)
	if err != nil {
		return err
	}
	defer unlock()
	reading, err := asInstanceByPlace(ctx)
	if err != nil {
		return err
	}
	row, err := s.one(reading, "packageById", map[string]any{"packageId": pkg})
	if err != nil {
		return err
	}
	source, ok := ReviewSourceTracking(ctx, row, caller)
	if !ok || source != review.source {
		return memql.ErrRowVersionChanged
	}
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	runs, err := s.query(reading, "packageDeployments", map[string]any{"packageId": pkg})
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		return memql.ErrRowVersionChanged
	}
	fresh, err := s.ReviewHosted(ctx, source, runs[0])
	if err != nil || fresh != review {
		return memql.ErrRowVersionChanged
	}
	target := fresh.target
	if action == "rerunFailedPipeline" && (!target.valid() || !fresh.Status.ValidFor(target.Steps)) {
		return memql.ErrRowVersionChanged
	}
	if action != "cancelPipeline" {
		if s.reader == nil {
			return memql.ErrCapabilityNotHeld
		}
		key, err := snapshotKey(pkg, target.Revision)
		if err != nil {
			return invalidPipeline
		}
		raw, err := s.reader.ReadWithLimit(ctx, key, PipelineArchiveLimit)
		if err != nil {
			return invalidPipeline
		}
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		if target.Archive != "" && target.Archive != digest {
			return memql.ErrRowVersionChanged
		}
		target.Archive = digest
		// Only queue archives the isolated runner can compile without ignoring
		// a step, condition, image override or requested credential.
		plan, _, err := preparePipeline(raw, target.Revision, target.Image)
		if err != nil || len(plan) != target.Steps {
			return invalidPipeline
		}
	}
	if err = s.recheckHosted(ctx, fresh, caller, siteID, siteAt); err != nil {
		return err
	}
	if _, err = s.hostedQueue().Request(ctx, target, fresh.Status, action); err != nil {
		return memql.ErrRowVersionChanged
	}
	return nil
}

func (t HostedTarget) currentSite(site map[string]any, id string, at time.Time) bool {
	return hostedQualified("v1:deployables:site", id) && value(site, "id") == id && value(site, "status") != "archived" &&
		value(site, "packageId") == t.Package && value(site, "accountId") == t.Account && !at.IsZero() && packageVersion(site).Equal(at)
}

// Queue writes do not pass through Engine mutation fences. Re-read content
// access, membership, permissions and both bindings after archive preparation.
func (s *Sources) recheckHosted(ctx context.Context, review HostedReview, person, siteID string, at time.Time) error {
	if os.Getenv(hostedImage) != review.target.Image {
		return memql.ErrCapabilityNotHeld
	}
	return s.recheckTracking(ctx, review.source, review.target, person, siteID, at)
}

// recheckTracking is that second look. What could not be read is an error of its
// own, and not a refusal.
func (s *Sources) recheckTracking(ctx context.Context, expected SourceTracking, target HostedTarget, person, siteID string, at time.Time) (err error) {
	engine, ok := s.engine.(*memql.MemQLEngine)
	if !ok || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return memql.ErrCapabilityNotHeld
	}
	ctx, failures := engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	defer func() { err = cmp.Or(discovery.Unread(ctx, failures), err) }()
	accounts, err := engine.PersonAccounts(ctx, person)
	if err != nil {
		return err
	}
	member := false
	for _, m := range accounts {
		if accountConcept+":"+m.AccountID == target.Account {
			member = true
			break
		}
	}
	if !member || !engine.MayAccessAccountContent(ctx, target.Account) {
		return memql.ErrCapabilityNotHeld
	}
	reading, err := asInstanceByPlace(ctx)
	if err != nil {
		return err
	}
	row, err := s.packageRow(reading, target.Package)
	if err != nil {
		return err
	}
	if source, ok := ReviewSourceTracking(ctx, row, person); !ok || source != expected {
		return memql.ErrRowVersionChanged
	}
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	sites, err := s.query(reading, "siteById", map[string]any{"siteId": siteID})
	if err != nil {
		return err
	}
	if len(sites) != 1 || !target.currentSite(sites[0], siteID, at) {
		return memql.ErrRowVersionChanged
	}
	return nil
}

// A package cannot advance past an outstanding attempt. This also covers
// interrupted workers whose cluster cleanup has not been acknowledged. Any node
// can ask, whether or not it has the settings of the queue.
func (s *Sources) checkHostedIdle(ctx context.Context, pkg string) error {
	queue := s.hostedQueue()
	busy, err := queue.installed(ctx)
	if busy && err == nil {
		busy, err = queue.Busy(ctx, pkg)
	}
	if err != nil || busy {
		return memql.ErrRowVersionChanged
	}
	return nil
}
