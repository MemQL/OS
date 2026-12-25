package pipelines

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
)

// Run identifies the previously analyzed bytes that the caller confirmed.
type Run struct {
	PackageID, DeploymentID, OwnerID, AccountID string
	Snapshot                                    *Snapshot
	Placements                                  map[string]any
	Automatic                                   bool
}
type PublishFunc func(context.Context, Run) ([]map[string]any, error)

func (s *Sources) deployAccess(ctx context.Context, row map[string]any) error {
	account := value(row, "accountId")
	if account == "" || !s.capable(ctx, account, "read", "data") || !s.capable(ctx, account, "read", "app:deployables") || !s.capable(ctx, account, "execute", "app:deployables/deploy") {
		return fmt.Errorf("%w: package deployment requires access to the source account", memql.ErrCapabilityNotHeld)
	}
	return authorizePlatformSource(ctx, s.engine, s.client, row)
}
func (s *Sources) gate(ctx context.Context, pid string) (func(), error) {
	db, err := memql.ResolveWriteGatePool(s.gateDB, "repository deployment", "GateDB")
	if err != nil {
		return nil, err
	}
	return memql.AcquireWriteGate(ctx, db, "deployables:package:"+canonical(packageConcept, pid))
}

// Deploy analyzes an accessible source and parks the run, or confirms the
// analyzed bytes. Every decision is serialized across nodes per package.
//
// An assistant may not deploy, whatever its person may do. Nothing more is asked
// of the credential, because commands and pipelines deploy too, and theirs need
// not be a person's session.
func (s *Sources) Deploy(ctx context.Context, args map[string]any, publish PublishFunc) (out map[string]any, err error) {
	if _, viaAssistant := auth.AssistantSession(ctx); viaAssistant {
		return nil, memql.ErrCapabilityNotHeld
	}
	if b, _ := args["background"].(bool); b {
		return nil, errors.New("background deployment is not available")
	}
	argID := value(args, "packageId")
	if argID == "" {
		return nil, errors.New("packageId required")
	}
	row, err := s.packageRow(ctx, argID)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return nil, err
	}
	unlock, err := s.gate(ctx, argID)
	if err != nil {
		return nil, err
	}
	defer func() { unlock(); s.afterRun(ctx, argID, out) }()
	row, err = s.packageRow(ctx, argID)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, row); err != nil {
		return nil, err
	}
	if !placementCurrent(ctx, row) {
		return nil, memql.ErrRowVersionChanged
	}
	confirm, _ := args["confirm"].(bool)
	did := value(args, "deploymentId")
	if did != "" && !confirm {
		return nil, errors.New("deploymentId requires confirmation")
	}
	placements, _ := args["placements"].(map[string]any)
	return s.run(ctx, row, did, confirm, nil, placements, publish)
}

type ResolutionCheck func(ctx context.Context, packageID, accountID string, plan packages.DeployableReport, outcome map[string]any) bool

func latestApproval(newestFirst []map[string]any, resolved func(packages.DeployableReport, map[string]any) bool) *packages.Report {
	for _, row := range newestFirst {
		if value(row, "status") != "succeeded" {
			continue
		}
		plan := planFromRow(row)
		if plan == nil {
			return nil
		}
		// A partial run never authorizes the next poll to publish every target.
		outcomes, _ := row["deployables"].([]any)
		if len(outcomes) != len(plan.Deployables) {
			return nil
		}
		published := make(map[string]bool, len(outcomes))
		for _, o := range outcomes {
			entry, ok := o.(map[string]any)
			if !ok || entry["skipped"] == true || value(entry, "status") == "skipped" {
				return nil
			}
			if entry["refusal"] != nil {
				found := false
				for _, d := range plan.Deployables {
					if d.Name == value(entry, "name") && resolved != nil && resolved(d, entry) {
						found = true
						break
					}
				}
				if !found {
					return nil
				}
			}
			published[value(entry, "name")] = true
		}
		for _, d := range plan.Deployables {
			if !published[d.Name] {
				return nil
			}
		}
		return plan
	}
	return nil
}
func planFromRow(row map[string]any) *packages.Report {
	if row == nil || row["report"] == nil {
		return nil
	}
	data, err := json.Marshal(row["report"])
	if err != nil {
		return nil
	}
	var r packages.Report
	if err := json.Unmarshal(data, &r); err != nil {
		return nil
	}
	return &r
}
func failedRun(did string, staged []map[string]any, phase string) map[string]any {
	args := map[string]any{"deploymentId": did, "status": "failed", "finishedAt": now(), "error": map[string]any{"code": "deployment_failed", "scope": phase}}
	if len(staged) > 0 {
		args["deployables"] = staged
	}
	return args
}

// closeRun writes what a run came to, in the server's own name: its person may have
// lost the account meanwhile, and a run left open keeps its source from ever being
// deployed again.
func (s *Sources) closeRun(ctx context.Context, outcome map[string]any) error {
	instance, err := memql.ContextAsInstance(ctx, "system:pipelines:run")
	if err != nil {
		return err
	}
	return s.write(auth.ContextWithInternalOrigin(instance), "closePackageDeployment", outcome)
}
func (s *Sources) run(ctx context.Context, row map[string]any, did string, confirm bool, upstream *downloadedSource, placements map[string]any, publish PublishFunc) (out map[string]any, err error) {
	pid := canonical(packageConcept, value(row, "id"))
	if err := s.checkHostedIdle(ctx, pid); err != nil {
		return nil, err
	}
	isAuto := upstream != nil
	newRun := did == ""
	history, err := s.query(ctx, "packageDeployments", map[string]any{"packageId": pid})
	if err != nil {
		return nil, err
	}
	var previous *packages.Report
	if isAuto {
		sum := sha256.Sum256([]byte(pid + "\x00" + upstream.version))
		did = fmt.Sprintf("%s:auto-%x", deploymentConcept, sum[:])
	} else if newRun {
		did = rowID(deploymentConcept)
	} else {
		did = canonical(deploymentConcept, did)
	}
	for _, prior := range history {
		status := value(prior, "status")
		if isAuto && same(value(prior, "id"), did) {
			return map[string]any{"deploymentId": did, "status": status}, nil
		}
		switch status {
		case "analyzing", "building", "publishing":
			return nil, errors.New("deployment_in_progress")
		case "awaiting_confirm":
			if isAuto {
				return map[string]any{"deploymentId": value(prior, "id"), "status": status}, nil
			}
		}
	}
	if isAuto {
		// deployedVersion follows public promotion. A private draft may therefore
		// be current even though it has never had a public version.
		for _, prior := range history {
			if value(prior, "status") != "succeeded" {
				continue
			}
			if value(prior, "sourceVersion") == upstream.version {
				return map[string]any{"deploymentId": value(prior, "id"), "status": "succeeded"}, nil
			}
			break
		}
		s.callbacksMu.RLock()
		check := s.resolved
		s.callbacksMu.RUnlock()
		previous = latestApproval(history, func(d packages.DeployableReport, entry map[string]any) bool {
			return check != nil && check(ctx, pid, value(row, "accountId"), d, entry)
		})

	}
	var snapshot *Snapshot
	var outcomes []map[string]any
	if newRun {
		ac, _ := auth.AccessFromContext(ctx)
		if ac == nil || ac.UserId == "" {
			return nil, errors.New("deployment requires a user")
		}
		open := map[string]any{"deploymentId": did, "packageId": pid, "requestedBy": ac.UserId, "automatic": isAuto, "accountId": value(row, "accountId"), "startedAt": now()}
		if err = s.write(auth.ContextWithInternalOrigin(ctx), "openPackageDeployment", open); err != nil {
			return nil, err
		}
	} else {
		dep, readErr := s.one(ctx, "packageDeploymentById", map[string]any{"deploymentId": did})
		if readErr != nil {
			return nil, readErr
		}
		if !same(value(dep, "packageId"), pid) || value(dep, "status") != "awaiting_confirm" {
			return nil, errors.New("deployment is not parked for this package")
		}
		snapshot, err = s.ReadSnapshot(ctx, pid, value(dep, "snapshotArtifactId"))
		if err != nil {
			return nil, err
		}
		defer snapshot.Close()
		if !CanAutoConfirm(planFromRow(dep), snapshot.Report) {
			return nil, errors.New("stored snapshot does not match the parked run")
		}
		if err = s.write(auth.ContextWithInternalOrigin(ctx), "claimPackageDeploymentConfirmation", map[string]any{"deploymentId": did, "nodeId": "deployables", "heartbeatAt": now()}); err != nil {
			return nil, err
		}
	}
	ctx, trace := packages.WithTrace(ctx)
	// Record only known event codes and the failure phase. Errors, commands and raw output may contain credentials.
	phase := "source"
	// Once opened or claimed, every failure closes the run. A caller closing the
	// connection does not cancel the cleanup of an already-claimed row.
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			failure := failedRun(did, outcomes, phase)
			failure["buildLogTail"] = trace.Text()
			e := s.closeRun(cleanup, failure)
			err = errors.Join(err, e)
		}
	}()
	if newRun {
		if isAuto {
			snapshot, err = s.storeDownload(ctx, row, upstream)
		} else {
			download, fetchErr := s.inspectUpstream(ctx, row, true)
			if fetchErr != nil {
				return nil, fetchErr
			}
			snapshot, err = s.storeDownload(ctx, row, download)
		}
		if err != nil {
			return nil, err
		}
		defer snapshot.Close()
		packages.Note(ctx, "source")
		phase = "analysis"
		checked, err := sourceFence(auth.ContextWithInternalOrigin(ctx), row)
		if err != nil {
			return nil, err
		}
		if err = s.write(checked, "recordPackageDeploymentReport", map[string]any{"deploymentId": did, "report": snapshot.Report, "sourceVersion": snapshot.Version, "snapshotArtifactId": snapshot.ArtifactID}); err != nil {
			return nil, err
		}
		if err = s.write(checked, "recordPackageName", map[string]any{"packageId": pid, "name": snapshot.Report.Name}); err != nil {
			return nil, err
		}
		declares := make([]map[string]any, 0, len(snapshot.Report.Deployables))
		for _, d := range snapshot.Report.Deployables {
			declares = append(declares, map[string]any{"name": d.Name, "kind": d.Kind})
		}
		fresh, err := s.currentSource(ctx, row)
		if err != nil {
			return nil, err
		}
		checked, err = sourceFence(auth.ContextWithInternalOrigin(ctx), fresh)
		if err != nil {
			return nil, err
		}
		if err = s.write(checked, "recordPackageDeployables", map[string]any{"packageId": pid, "declares": declares}); err != nil {
			return nil, err
		}
	}
	packages.Note(ctx, "analysis")
	phase = "confirm"
	if isAuto {
		confirm = CanAutoConfirm(previous, snapshot.Report)
	}
	result := map[string]any{"deploymentId": did, "report": snapshot.Report, "deployables": []map[string]any{}, "awaitingConfirm": !confirm}
	if !confirm {
		if err = s.write(auth.ContextWithInternalOrigin(ctx), "advancePackageDeployment", map[string]any{"deploymentId": did, "status": "awaiting_confirm"}); err != nil {
			return nil, err
		}
		result["status"] = "awaiting_confirm"
		return result, nil
	}
	if publish == nil {
		return nil, errors.New("deployables publisher unavailable")
	}
	fresh, err := s.currentSource(ctx, row)
	if err != nil {
		return nil, err
	}
	if isAuto && fresh["autoDeploy"] != true {
		return nil, errors.New("automatic deployment was disabled")
	}
	if err = s.deployAccess(ctx, fresh); err != nil {
		return nil, err
	}
	// The publisher also uses this witness when it records a site's candidate.
	// Its build can take longer than a change to the source or its policy.
	publishCtx, err := sourceFence(ctx, fresh)
	if err != nil {
		return nil, err
	}
	if err = s.write(auth.ContextWithInternalOrigin(publishCtx), "advancePackageDeployment", map[string]any{"deploymentId": did, "status": "building"}); err != nil {
		return nil, err
	}
	packages.Note(ctx, "confirm")
	phase = "publish"
	outcomes, err = publish(publishCtx, Run{PackageID: pid, DeploymentID: did, OwnerID: value(row, "ownerUserId"), AccountID: value(row, "accountId"), Snapshot: snapshot, Placements: placements, Automatic: isAuto})
	if err != nil {
		return nil, err
	}
	phase = "record"
	if outcomes == nil {
		outcomes = []map[string]any{}
	}
	if err = s.closeRun(publishCtx, map[string]any{"deploymentId": did, "status": "succeeded", "finishedAt": now(), "deployables": outcomes, "buildLogTail": trace.Text()}); err != nil {
		return nil, err
	}
	result["status"] = "succeeded"
	result["deployables"] = outcomes
	return result, nil
}
func (s *Sources) poll(ctx context.Context, _ map[string]any, _ int) ([]memorynodes.MemoryNode, error) {
	ac, ok := auth.AccessFromContext(ctx)
	if !auth.OriginFromContext(ctx).IsInternal() || !ok || !ac.Synthetic {
		return nil, fmt.Errorf("%w: source polling requires the schedule", memql.ErrCapabilityNotHeld)
	}
	instance, err := memql.ContextAsInstance(ctx, "system:pipelines:poll")
	if err != nil {
		return nil, err
	}
	if os.Getenv("MEMQL_HOSTED_PIPELINE_DELIVERY") == "on" {
		if _, err := s.DeliverNotifications(instance, 10); err != nil {
			s.logger.Warn("pipeline notification delivery incomplete")
		}
	}
	rows, err := s.query(instance, "packagesTrackingRepos", nil)
	if err != nil {
		return nil, err
	}
	changed, failed := 0, 0
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		updated, err := s.pollOne(instance, value(row, "id"))
		if updated {
			changed++
		}
		if err != nil {
			failed++
			s.logger.Warn("source poll failed", "package", value(row, "id"), "error", err)
		}
	}
	return nodes(map[string]any{"checked": len(rows), "updated": changed, "failed": failed})
}
func (s *Sources) pollOne(instance context.Context, id string) (bool, error) {
	unlock, err := s.gate(instance, id)
	if err != nil {
		return false, err
	}
	var outcome map[string]any
	defer func() { unlock(); s.afterRun(instance, id, outcome) }()
	row, err := s.packageRow(instance, id)
	if err != nil {
		return false, err
	}
	owner := value(row, "ownerUserId")
	if owner == "" {
		return false, errors.New("source has no owner")
	}
	user, err := s.one(auth.ContextWithInternalOrigin(instance), "userByIdSystem", map[string]any{"userId": owner})
	if err != nil {
		return false, err
	}
	if !same(value(user, "id"), owner) || strings.TrimSpace(value(user, "role")) == "" || user["active"] == false {
		return false, errors.New("source owner is inactive")
	}
	ownerCtx := auth.ContextWithUserActor(auth.ContextWithClientOrigin(instance), owner)
	ownerCtx = auth.ContextWithAccess(ownerCtx, &auth.AccessContext{UserId: owner, Role: auth.Role(value(user, "role"))})
	upstream, err := s.inspectUpstream(ownerCtx, row, true)
	if err != nil {
		return false, err
	}
	defer upstream.close()
	version := upstream.version
	available := version != value(row, "deployedVersion")
	changed := version != value(row, "latestKnownVersion") || row["updateAvailable"] != available
	if changed {
		at := packageVersion(row)
		checked, err := sourceFence(auth.ContextWithInternalOrigin(instance), row)
		if err != nil {
			return false, err
		}
		if err := s.write(checked, "recordPackageUpstreamVersion", map[string]any{"packageId": id, "latestKnownVersion": version, "updateAvailable": available, "versionTime": memql.VersionTimeAfter(at, time.Now()).Format(time.RFC3339Nano)}); err != nil {
			return false, err
		}
	}
	if row["autoDeploy"] != true || !available {
		return changed, nil
	}
	row, err = s.currentSource(ownerCtx, row)
	if err != nil {
		return changed, err
	}
	if err = s.deployAccess(ownerCtx, row); err != nil {
		return changed, err
	}
	outcome, err = s.run(ownerCtx, row, "", false, upstream, nil, s.publisher())
	return changed, err
}
