package pipelines

import (
	"cmp"
	"context"
	"maps"
	"os"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
)

// ConnectionReview is built from the package and the signed-in owner's
// current saved choices. A browser supplies neither an ID nor a token.
type ConnectionReview struct {
	source SourceTracking
	target string
	at     time.Time
}

func (r SourceTracking) Connection(id string, at time.Time) (ConnectionReview, bool) {
	if r.registration.packageID == "" || (id == "" && (!at.IsZero() || isPlatformRepository(r.registration.repo))) ||
		(id != "" && (at.IsZero() || sourceID(credentialConcept, id) != id)) {
		return ConnectionReview{}, false
	}
	return ConnectionReview{source: r, target: id, at: at.UTC()}, true
}

func (c ConnectionReview) Current() bool {
	return c.target == c.source.registration.credentialID
}

// A parked manual analysis is immutable. It needs a working connection
// before anybody can recheck the branch and cancel it, including when
// the old connection was revoked. Leave its bytes and review untouched.
func (r SourceTracking) ConnectionBusy(ctx context.Context, row map[string]any, runs []map[string]any, caller string) (bool, error) {
	if current, ok := ReviewSourceTracking(ctx, row, caller); !ok || current != r || !r.AddedBy(caller) {
		return false, memql.ErrCapabilityNotHeld
	}
	busy := false
	for _, run := range runs {
		pending, err := r.Busy([]map[string]any{run})
		if err != nil {
			return false, err
		}
		if pending {
			if _, parked := ReviewManualAnalysis(ctx, row, run, caller); !parked {
				busy = true
			}
		}
	}
	return busy, nil
}

// ChangeConnection rechecks a repository or replaces its saved connection
// in place. For recovery the provider must authorize the replacement on the
// same repository, even if the old credential is no longer usable.
func (s *Sources) ChangeConnection(ctx context.Context, review ConnectionReview) error {
	caller, err := auth.RequirePersonSession(ctx)
	pkg := review.source.registration.packageID
	if err != nil || pkg == "" || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return memql.ErrCapabilityNotHeld
	}
	unlock, err := s.gate(ctx, pkg)
	if err != nil {
		return err
	}
	defer unlock()
	args := map[string]any{"packageId": pkg}
	row, err := s.one(ctx, "packageById", args)
	if err != nil {
		return err
	}
	current, ok := ReviewSourceTracking(ctx, row, caller)
	if !ok || current != review.source || !current.AddedBy(caller) {
		return memql.ErrRowVersionChanged
	}
	if validated, ok := current.Connection(review.target, review.at); !ok || validated != review {
		return memql.ErrCapabilityNotHeld
	}
	candidate := maps.Clone(row)
	candidate["credentialId"] = review.target
	if err = s.connectionAccess(ctx, caller, candidate, !review.Current()); err != nil {
		return err
	}
	if !review.Current() {
		if err = s.checkHostedIdle(ctx, pkg); err != nil {
			return err
		}
		runs, err := s.query(ctx, "packageDeployments", args)
		if err != nil {
			return err
		}
		busy, err := current.ConnectionBusy(ctx, row, runs, caller)
		if err != nil {
			return err
		}
		if busy {
			return memql.ErrRowVersionChanged
		}
	}
	// No heartbeat or package write on a failed check. Reuse qualification
	// and platform checks from registration, never fall back to public access.
	upstream, err := s.inspectUpstream(ctx, candidate, false)
	if err != nil {
		return err
	}
	defer upstream.close()
	if err = s.connectionAccess(ctx, caller, candidate, !review.Current()); err != nil {
		return err
	}
	checked, err := sourceFence(auth.ContextWithInternalOrigin(ctx), row)
	if err != nil {
		return err
	}
	if review.target != "" {
		checked = memql.ContextWithRowVersionFence(checked, credentialConcept, review.target, review.at)
	}
	args["latestKnownVersion"] = upstream.version
	args["updateAvailable"] = upstream.version != value(row, "deployedVersion")
	args["versionTime"] = memql.VersionTimeAfter(current.version, time.Now()).Format(time.RFC3339Nano)
	if review.Current() {
		return s.write(checked, "recordPackageUpstreamVersion", args)
	}
	replacement := current.registration
	replacement.credentialID = review.target
	args["credentialId"] = review.target
	return s.write(withCheckedRegistration(checked, replacement, caller), "setSourceConnection", args)
}

// The provider call can outlive an account or grant change. Both checks
// need independent scope evidence, before the fetch and before the write.
// What could not be read is an error of its own, and not a refusal.
func (s *Sources) connectionAccess(ctx context.Context, person string, candidate map[string]any, changing bool) (err error) {
	engine, ok := s.engine.(*memql.MemQLEngine)
	if !ok || os.Getenv("MEMQL_GENERATED_CHANGES") != "on" {
		return memql.ErrCapabilityNotHeld
	}
	account := value(candidate, "accountId")
	if current, bound := auth.SessionAccountFromContext(ctx); bound && accountConcept+":"+current.Account != account {
		return memql.ErrCapabilityNotHeld
	}
	ctx, failures := engine.OrganizationReadContext(memql.ContextWithFreshRead(ctx))
	defer func() { err = cmp.Or(discovery.Unread(ctx, failures), err) }()
	accounts, err := engine.PersonAccounts(ctx, person)
	if err != nil {
		return err
	}
	for _, m := range accounts {
		if accountConcept+":"+m.AccountID != account {
			continue
		}
		if !engine.MayAccessAccountContent(ctx, account) || changing && !s.capable(ctx, account, "update", auth.ResourceData) {
			return memql.ErrCapabilityNotHeld
		}
		return s.trackingAccess(ctx, candidate)
	}
	return memql.ErrCapabilityNotHeld
}
