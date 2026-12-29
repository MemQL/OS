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
	adder, reader       string // who added it, and whose connection it is read with
	version             time.Time
	archived, automatic bool
}

// ReviewSourceTracking answers for whoever looks after a repository: whoever added it, and
// whoever owns the instance, for every one of its own organization. A repository of the platform
// is only for whoever connected it, since what may be done with it goes by their access at GitHub.
// Where places decide every other one is for whoever may connect repositories, which each of the
// callers asks.
func ReviewSourceTracking(ctx context.Context, row map[string]any, caller string) (SourceTracking, bool) {
	review, ok := reviewSource(row)
	if !ok {
		return SourceTracking{}, false
	}
	looksAfter := discovery.ByPlace(func() bool {
		return review.AddedBy(caller) || discovery.InstanceOwnerIn(ctx, review.registration.accountID, caller)
	}, func() bool { return caller != "" })
	if isPlatformRepository(review.registration.repo) {
		looksAfter = review.ReadBy(caller)
	}
	if !looksAfter {
		return SourceTracking{}, false
	}
	return review, true
}

// ReviewSourceConnection answers for whoever may connect a repository: whoever added it, whoever
// owns the instance, for every one of its own organization, and whose connection it is read with
// now. Once that has ended, it is everybody who may add repositories there, which is not asked here.
// Each connects it with a connection of their own. Where places decide it is always everybody who
// may connect repositories, which each of the callers asks.
func ReviewSourceConnection(ctx context.Context, row map[string]any, caller string) (SourceTracking, bool) {
	review, ok := reviewSource(row)
	if !ok || caller == "" || !discovery.ByPlace(func() bool {
		return review.AddedBy(caller) || review.ReadBy(caller) || discovery.InstanceOwnerIn(ctx, review.registration.accountID, caller) || value(row, "connectionEnded") != ""
	}, func() bool { return true }) {
		return SourceTracking{}, false
	}
	return review, true
}

func reviewSource(row map[string]any) (SourceTracking, bool) {
	source, err := readRegistrationSource(row, "id")
	status := value(row, "status")
	at := packageVersion(row)
	if err != nil || at.IsZero() || value(row, "sourceKind") != "repo" || (status != "active" && status != "archived") ||
		source.packageID != value(row, "id") ||
		source.accountID != value(row, "accountId") || len(source.ref) > 200 || strings.ContainsAny(source.ref, "\r\n\x00") {
		return SourceTracking{}, false
	}
	return SourceTracking{registration: source, adder: sourceID(userConcept, value(row, "ownerUserId")), reader: sourceID(userConcept, ReadBy(row)),
		version: at.UTC(), archived: status == "archived", automatic: row["autoDeploy"] == true}, true
}

// AddedBy is whether this person added the repository. The notices of its pipeline are theirs.
func (r SourceTracking) AddedBy(person string) bool { return same(r.adder, person) }

// ReadBy is whether the repository is read with this person's connection, or would be if it had one.
func (r SourceTracking) ReadBy(person string) bool { return same(r.reader, person) }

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
	if byPlace() {
		if err := s.mayConnect(ctx, account); err != nil {
			return err
		}
		return authorizePlatformSource(ctx, s.engine, s.client, row)
	}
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
	acting, err := asInstanceByPlace(ctx)
	if err != nil {
		return err
	}
	row, err := s.one(acting, "packageById", map[string]any{"packageId": pkg})
	if err != nil {
		return err
	}
	if current, ok := ReviewSourceTracking(ctx, row, caller); !ok || current != review {
		return memql.ErrRowVersionChanged
	}
	if err = s.trackingAccess(ctx, row); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(acting), row)
	if err != nil {
		return err
	}
	switch op {
	case "archiveSource":
		if err := s.checkHostedIdle(ctx, pkg); err != nil {
			return err
		}
		runs, err := s.query(acting, "packageDeployments", map[string]any{"packageId": pkg})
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
		d, err := s.inspectUpstream(ctx, row, false)
		if err != nil {
			return err
		}
		d.close()
		if err = s.trackingAccess(ctx, row); err != nil {
			return err
		}
		checked = withCheckedRegistration(checked, review.registration, caller, review.reader)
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
