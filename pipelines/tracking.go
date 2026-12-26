package pipelines

import (
	"context"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// SourceTracking is a server-side review of the existing repository. Source
// credentials never become operands that an Interface client may supply.
type SourceTracking struct {
	registration        registrationSource
	adder               string
	version             time.Time
	archived, automatic bool
}

// ReviewSourceTracking answers for whoever looks after a repository: whoever added it, and
// whoever owns the instance, for every one of its own organization. A repository of the platform
// is only for whoever added it, since what may be done with it goes by their access at GitHub.
func ReviewSourceTracking(ctx context.Context, row map[string]any, caller string) (SourceTracking, bool) {
	source, err := readRegistrationSource(row, "id")
	status := value(row, "status")
	at := packageVersion(row)
	if err != nil || at.IsZero() || value(row, "sourceKind") != "repo" || (status != "active" && status != "archived") ||
		source.packageID != value(row, "id") ||
		source.accountID != value(row, "accountId") || len(source.ref) > 200 || strings.ContainsAny(source.ref, "\r\n\x00") {
		return SourceTracking{}, false
	}
	review := SourceTracking{registration: source, adder: sourceID("v1:identity:user", value(row, "ownerUserId")), version: at.UTC(), archived: status == "archived", automatic: row["autoDeploy"] == true}
	if !review.AddedBy(caller) && (isPlatformRepository(source.repo) || !discovery.InstanceOwnerIn(ctx, source.accountID, caller)) {
		return SourceTracking{}, false
	}
	return review, true
}

// AddedBy is whether this person added the repository. The token it is read with is theirs, and
// so are its connection and the notices of its pipeline.
func (r SourceTracking) AddedBy(person string) bool { return same(r.adder, person) }

func (r SourceTracking) Repository() string {
	return r.registration.repo.owner + "/" + r.registration.repo.name
}

func (r SourceTracking) Allows(op string, busy bool) bool {
	switch op {
	case "checkSource":
		return !r.archived
	case "archiveSource":
		return !r.archived && !r.automatic && !busy
	case "restoreSource":
		return r.archived && !r.automatic
	default:
		return false
	}
}

// An open attempt must remain confirmable or able to finish. The Interface
// shows a page of history. The writer checks all pages under the package gate.
func (r SourceTracking) Busy(rows []map[string]any) (bool, error) {
	busy := false
	for _, run := range rows {
		if value(run, "accountId") != r.registration.accountID || value(run, "packageId") != r.registration.packageID {
			return false, memql.ErrCapabilityNotHeld
		}
		switch value(run, "status") {
		case "succeeded", "failed", "abandoned", "refused", "cancelled":
		default:
			busy = true
		}
	}
	return busy, nil
}

func (s *Sources) trackingAccess(ctx context.Context, row map[string]any) error {
	account := value(row, "accountId")
	if !s.capable(ctx, account, "read", "app:pipelines") || !s.capable(ctx, account, "execute", "app:pipelines/repositories") {
		return memql.ErrCapabilityNotHeld
	}
	return s.deployAccess(ctx, row)
}

// ChangeTracking leaves automatic deployment off during archive and restore.
// An explicit source check records only a verified upstream observation.
func (s *Sources) ChangeTracking(ctx context.Context, review SourceTracking, op string) error {
	caller, err := auth.RequirePersonSession(ctx)
	pkg := review.registration.packageID
	if err != nil || pkg == "" || !review.Allows(op, false) {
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
	if current, ok := ReviewSourceTracking(ctx, row, caller); !ok || current != review {
		return memql.ErrRowVersionChanged
	}
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(ctx), row)
	if err != nil {
		return err
	}
	switch op {
	case "archiveSource":
		if err := s.checkHostedIdle(ctx, pkg); err != nil {
			return err
		}
		runs, err := s.query(ctx, "packageDeployments", map[string]any{"packageId": pkg})
		if err != nil {
			return err
		}
		busy, err := review.Busy(runs)
		if err != nil {
			return err
		}
		if busy {
			return memql.ErrRowVersionChanged
		}
		return s.write(checked, "setTrackedSourceStatus", map[string]any{"packageId": pkg, "status": "archived"})
	case "restoreSource":
		if err = s.checkRegistration(ctx, review.registration, review.adder); err != nil {
			return err
		}
		if err = s.trackingAccess(ctx, row); err != nil {
			return err
		}
		checked = withCheckedRegistration(checked, review.registration, caller)
		return s.write(checked, "setTrackedSourceStatus", map[string]any{"packageId": pkg, "status": "active"})
	case "checkSource":
		d, err := s.inspectUpstream(ctx, row, false)
		if err != nil {
			return err
		}
		defer d.close()
		if err = s.trackingAccess(ctx, row); err != nil {
			return err
		}
		return s.write(checked, "recordPackageUpstreamVersion", map[string]any{
			"packageId": pkg, "latestKnownVersion": d.version, "updateAvailable": d.version != value(row, "deployedVersion"),
			"versionTime": memql.VersionTimeAfter(review.version, time.Now()).Format(time.RFC3339Nano),
		})
	}
	return memql.ErrInvalidArgument
}
