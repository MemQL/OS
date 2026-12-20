package pipelines

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
)

// HostedReview stays server-side. The generated page receives only structural
// facts and the action names. Include the queue version in the page revision
// to invalidate an open confirmation even if a second attempt looks identical.
type HostedReview struct {
	Status          HostedStatus
	Steps           int
	Revision, Fence string
	target          HostedTarget
	source          SourceTracking
}

func hostedTarget(source SourceTracking, run map[string]any, person, image string) (HostedTarget, bool) {
	reg := source.registration
	plan, err := InspectDeclaration(run)
	owner := sourceID("v1:identity:user", person)
	key, keyErr := snapshotKey(reg.packageID, plan.Revision)
	if err != nil || keyErr != nil || source.archived || source.version.IsZero() || packageVersion(run).IsZero() ||
		value(run, "status") != "succeeded" || value(run, "snapshotArtifactId") != "blob://"+key ||
		owner == "" || !same(value(run, "ownerUserId"), owner) || value(run, "packageId") != reg.packageID || value(run, "accountId") != reg.accountID {
		return HostedTarget{}, false
	}
	target := HostedTarget{Account: reg.accountID, Package: reg.packageID, Owner: owner, Deployment: value(run, "id"), Revision: plan.Revision, Image: image, Steps: plan.Steps}
	return target, target.declarationValid()
}

func (s *Sources) hostedQueue() HostedQueue {
	if s.hostedDB == nil {
		return HostedQueue{}
	}
	return HostedQueue{DB: s.hostedDB()}
}

const hostedImage = "MEMQL_HOSTED_PIPELINE_IMAGE"

// ReviewHosted is called after ReviewSourceTracking has checked ownership.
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
	target, ok := hostedTarget(source, run, caller, image)
	if !ok {
		return HostedReview{}, nil
	}
	target, status, err := s.hostedQueue().Lookup(ctx, target)
	if err != nil {
		return HostedReview{}, err
	}
	fence := sha256.Sum256([]byte(fmt.Sprintf("%#v|%#v|%s|%s", target, status, source.version.Format(time.RFC3339Nano), packageVersion(run).UTC().Format(time.RFC3339Nano))))
	return HostedReview{Status: status, Steps: target.Steps, Revision: target.Revision, Fence: fmt.Sprintf("%x", fence), target: target, source: source}, nil
}

// ChangeHosted serializes with automatic deployments, manual changes and
// archiving. Workers use a separate compare-and-swap on the exact attempt.
func (s *Sources) ChangeHosted(ctx context.Context, review HostedReview, action string) error {
	caller, err := auth.RequirePersonSession(ctx)
	pkg := review.target.Package
	if err != nil || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" || review.Fence == "" || pkg == "" || !review.Status.Allows(action) || sourceID("v1:identity:user", caller) != review.target.Owner {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, pkg)
	if err != nil {
		return err
	}
	defer unlock()
	row, err := s.one(ctx, "packageById", map[string]any{"packageId": pkg})
	if err != nil {
		return err
	}
	source, ok := ReviewSourceTracking(row, caller)
	if !ok || source != review.source {
		return memql.ErrRowVersionChanged
	}
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	runs, err := s.query(ctx, "packageDeployments", map[string]any{"packageId": pkg})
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
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	if _, err = s.hostedQueue().Request(ctx, target, fresh.Status, action); err != nil {
		return memql.ErrRowVersionChanged
	}
	return nil
}

// A package cannot advance past an outstanding attempt. This also covers
// interrupted workers whose cluster cleanup has not been acknowledged.
func (s *Sources) checkHostedIdle(ctx context.Context, pkg string) error {
	if os.Getenv(hostedImage) == "" {
		return nil
	}
	busy, err := s.hostedQueue().Busy(ctx, pkg)
	if err != nil || busy {
		return memql.ErrRowVersionChanged
	}
	return nil
}
