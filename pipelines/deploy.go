package pipelines

import (
	"cmp"
	"context"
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
	"github.com/MemQL/OS/discovery"
)

// Run identifies the previously analyzed bytes that the caller confirmed. Owner is whoever added
// the source. An automatic run is the instance's own, in nobody's name.
type Run struct {
	PackageID, DeploymentID, AccountID, Owner string
	Snapshot                                  *Snapshot
	Placements                                map[string]any
	Automatic                                 bool
	open                                      *openRun
	source                                    map[string]any // as it was right before the builds
}
type PublishFunc func(context.Context, Run) ([]map[string]any, error)

// deployAccess is whether a source may be built now. Of a person their right in its organization is
// asked. The instance builds for an organization that is active, and nobody's right is asked.
func (s *Sources) deployAccess(ctx context.Context, row map[string]any) error {
	if unattended(ctx) {
		if err := s.OrganizationActive(ctx, value(row, "accountId")); err != nil {
			return err
		}
		if IsPlatformSource(row) { // GitHub is asked again below, however long the build took
			if err := s.connectionStands(ctx, row); err != nil {
				return err
			}
		}
	} else if !s.mayDeploy(ctx, value(row, "accountId")) {
		if byPlace() {
			return discovery.NotPermitted("deployables/build")
		}
		return fmt.Errorf("%w: package deployment requires access to the source account", memql.ErrCapabilityNotHeld)
	}
	return authorizePlatformSource(ctx, s.engine, s.client, row)
}
func (s *Sources) mayDeploy(ctx context.Context, account string) bool {
	return account != "" && s.capable(ctx, account, "read", "data") && s.capable(ctx, account, "read", "app:deployables") && s.capable(ctx, account, "execute", "app:deployables/deploy")
}

// standing is what the Engine offers to ask what somebody may do who is not the one who calls.
type standing interface {
	ContextForPerson(ctx context.Context, person string, role auth.Role) context.Context
	OrganizationReadContext(ctx context.Context) (context.Context, *auth.ReadFailures)
	MayAccessAccountContent(ctx context.Context, account string) bool
}

// asPerson asks something in somebody's name, by their current identity and permissions and not by
// those of whoever wants to know. Of somebody who is gone or not active the answer is no.
//
// An error means that this could not be read now, and says neither yes nor no. So it is without this
// app, where nobody has a right of it, and when it came or went while this was asked.
func (s *Sources) asPerson(ctx context.Context, person string, ask func(context.Context) (bool, error)) (bool, error) {
	e, ok := s.engine.(standing)
	if !ok {
		return false, errors.New("nobody's permissions can be read here")
	}
	app := appNow()
	if app == auth.AppOff {
		return false, errAppChanged
	}
	var role auth.Role
	var place auth.Standing
	var err error
	if byPlace() {
		place, err = s.placeOf(ctx, person)
		role = place.Place.Role()
	} else {
		role, err = s.roleOf(ctx, person)
	}
	if err != nil || role == "" {
		return false, err
	}
	actor := auth.ContextWithUserActor(auth.ContextWithClientOrigin(ctx), person)
	if byPlace() {
		actor = context.WithValue(actor, askedAbout{}, place)
	}
	actor, failures := e.OrganizationReadContext(e.ContextForPerson(memql.ContextWithFreshRead(actor), person, role))
	allowed, err := ask(actor)
	if errors.Is(err, memql.ErrCapabilityNotHeld) || errors.Is(err, memql.ErrInvalidArgument) {
		allowed, err = false, nil
	}
	if appNow() != app {
		return false, errAppChanged
	}
	// Both answers can rest on a read that failed on the way.
	if err = cmp.Or(err, failures.Err()); err != nil {
		return false, err
	}
	return allowed, nil
}

// errAppChanged is why somebody's permissions can't be read without this app.
var errAppChanged = errors.New("what somebody may do here cannot be read now: this instance does not have the app, or it changed just now")

// askedAbout is where a context has the place and the ticks of whoever asPerson asks about.
type askedAbout struct{}

// may is s.capable. Of whoever asPerson asks about it is what their place and ticks give for as long
// as it is not decided whether this app is there: then the Engine gives nobody a right of it. As
// there, what they have been given holds in the organization itself, the Owner's in every account,
// and nobody's in one whose content is kept from them.
func (s *Sources) may(ctx context.Context, account, verb, resource string) bool {
	if place, asked := ctx.Value(askedAbout{}).(auth.Standing); asked && appNow() == auth.AppUndecided {
		e, known := s.engine.(standing)
		app, permission, ok := auth.PermissionThatOpens(verb, resource)
		return known && ok && (memql.BareShortId(account) == "self" || place.Place == auth.PlaceOwner) &&
			e.MayAccessAccountContent(ctx, account) && place.GivenPermission(app, permission.ID)
	}
	return s.capable(ctx, account, verb, resource)
}

// roleOf is the role that somebody has on the instance now, and empty for somebody who is gone or
// not active.
func (s *Sources) roleOf(ctx context.Context, person string) (auth.Role, error) {
	if person == "" {
		return "", nil
	}
	server, err := asPipeline(ctx)
	if err != nil {
		return "", err
	}
	reading, failures := auth.ContextWithReadFailures(server)
	users, err := s.query(reading, "userByIdSystem", map[string]any{"userId": person})
	if err = cmp.Or(err, failures.Err()); err != nil {
		return "", err
	}
	if len(users) != 1 || users[0]["active"] == false || !same(value(users[0], "id"), person) {
		return "", nil
	}
	return auth.Role(strings.TrimSpace(value(users[0], "role"))), nil
}

// lookAgain reads the source of a run once more, since much can happen while a run fetches or
// builds. What was noted of the source meanwhile, such as a newer version, is no reason to end the
// run. Another repository, branch, connection, owner or account is. Nobody waits for an automatic
// run, so it ends too when automatic builds were turned off or the instance lost this app. Whether its organization is still active
// is asked right after this, of whatever is written then (deployAccess, and the publisher).
func (s *Sources) lookAgain(ctx context.Context, source map[string]any, automatic bool) (map[string]any, error) {
	source, err := s.currentSource(ctx, source)
	if err != nil {
		return nil, err
	}
	if automatic && source["autoDeploy"] != true {
		return nil, errors.New("automatic deployment was disabled")
	}
	if automatic && appEnded() {
		return nil, errors.New("the instance no longer has this app")
	}
	return source, nil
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
func failedRun(did, code, phase string, staged []map[string]any) map[string]any {
	args := map[string]any{"deploymentId": did, "status": "failed", "finishedAt": now(), "error": map[string]any{"code": code, "scope": phase}}
	if len(staged) > 0 {
		args["deployables"] = staged
	}
	return args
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
		var there map[string]any
		if did, there = automaticRun(pid, upstream.version, history); there != nil {
			return map[string]any{"deploymentId": did, "status": value(there, "status")}, nil
		}
	} else if newRun {
		did = rowID(deploymentConcept)
	} else {
		did = canonical(deploymentConcept, did)
	}
	for _, prior := range history {
		if underWay(prior) {
			return nil, errors.New("deployment_in_progress")
		}
		if status := value(prior, "status"); isAuto && status == "awaiting_confirm" {
			return map[string]any{"deploymentId": value(prior, "id"), "status": status}, nil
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
		open := map[string]any{"deploymentId": did, "packageId": pid, "automatic": isAuto, "accountId": value(row, "accountId"), "startedAt": now()}
		if isAuto {
			// Nobody asked for it. It is on the record of whoever added the source, as the source is.
			open["ownerUserId"] = value(row, "ownerUserId")
		} else if ac, _ := auth.AccessFromContext(ctx); ac != nil && ac.UserId != "" {
			open["requestedBy"] = ac.UserId
		} else {
			return nil, errors.New("deployment requires a user")
		}
		// Of two nodes that begin the same version one opens the run.
		absent := memql.ContextWithRowVersionFence(auth.ContextWithInternalOrigin(ctx), deploymentConcept, did, time.Time{})
		if err = s.write(absent, "openPackageDeployment", open); err != nil {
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
		waiting := memql.ContextWithRowVersionFence(auth.ContextWithInternalOrigin(ctx), deploymentConcept, did, packageVersion(dep))
		if err = s.write(waiting, "claimPackageDeploymentConfirmation", map[string]any{"deploymentId": did, "nodeId": "deployables", "heartbeatAt": now()}); err != nil {
			return nil, err
		}
	}
	run := &openRun{s: s, id: did}
	ctx, over := run.works(ctx)
	ctx, trace := packages.WithTrace(ctx)
	// Record only known event codes and the failure phase. Errors, commands and raw output may contain credentials.
	phase := "source"
	// Once opened or claimed, every failure closes the run. A caller closing the
	// connection does not cancel the cleanup of an already-claimed row.
	defer func() {
		over()
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			code := deploymentFailed
			if isAuto && phase != "record" && !errors.Is(err, packages.ErrUnbuildable) {
				code = deploymentInterrupted
			}
			failure := failedRun(did, code, phase, outcomes)
			failure["buildLogTail"] = trace.Text()
			err = errors.Join(err, run.close(cleanup, failure))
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
		if err = run.write(checked, "recordPackageDeploymentReport", map[string]any{"deploymentId": did, "report": snapshot.Report, "sourceVersion": snapshot.Version, "snapshotArtifactId": snapshot.ArtifactID}); err != nil {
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
		run.silence() // Nobody works on a run that waits for its confirmation.
		if err = run.write(ctx, "advancePackageDeployment", map[string]any{"deploymentId": did, "status": "awaiting_confirm"}); err != nil {
			return nil, err
		}
		result["status"] = "awaiting_confirm"
		return result, nil
	}
	if publish == nil {
		return nil, errors.New("deployables publisher unavailable")
	}
	fresh, err := s.lookAgain(ctx, row, isAuto)
	if err != nil {
		return nil, err
	}
	if err = s.deployAccess(ctx, fresh); err != nil {
		return nil, err
	}
	checked, err := sourceFence(ctx, fresh)
	if err != nil {
		return nil, err
	}
	if err = run.write(checked, "advancePackageDeployment", map[string]any{"deploymentId": did, "status": "building"}); err != nil {
		return nil, err
	}
	packages.Note(ctx, "confirm")
	phase = "publish"
	outcomes, err = publish(ctx, Run{PackageID: pid, DeploymentID: did, AccountID: value(row, "accountId"), Owner: value(row, "ownerUserId"), Snapshot: snapshot, Placements: placements, Automatic: isAuto, open: run, source: fresh})
	if err != nil {
		return nil, err
	}
	phase = "record"
	if outcomes == nil {
		outcomes = []map[string]any{}
	}
	if err = run.close(ctx, map[string]any{"deploymentId": did, "status": "succeeded", "finishedAt": now(), "deployables": outcomes, "buildLogTail": trace.Text()}); err != nil {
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
	instance, err := memql.ContextAsInstance(ctx, pollActor)
	if err != nil {
		return nil, err
	}
	if os.Getenv("MEMQL_HOSTED_PIPELINE_DELIVERY") == "on" {
		if _, err := s.DeliverNotifications(instance, 10); err != nil {
			s.logger.Warn("pipeline notification delivery incomplete")
		}
	}
	if appEnded() && os.Getenv(hostedImage) != "" {
		if err := s.hostedQueue().CloseQueued(instance); err != nil {
			s.logger.Warn("queued pipelines could not be closed, and the next check tries again")
		}
	}
	rows, err := s.query(instance, "packagesTrackingRepos", nil)
	if err != nil {
		return nil, err
	}
	changed, failed, ended := 0, 0, 0
	// Every connection that this check finds ended has ended at the same moment, so that whoever can
	// connect them again gets one letter about them all.
	began := time.Now()
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		updated, err := s.pollOne(instance, value(row, "id"), began)
		if updated {
			changed++
		}
		over, isOver := errors.AsType[endedConnection](err)
		if isOver {
			ended++
		}
		if err != nil {
			failed++
			if !over.known {
				s.logger.Warn("source poll failed", "package", value(row, "id"), "connection", over.why, "error", err)
			}
		}
	}
	if ended > 0 {
		if err := s.tellOfEnded(instance); err != nil {
			s.logger.Warn(EndedNotToldLine, "error", err)
		}
	}
	return nodes(map[string]any{"checked": len(rows), "updated": changed, "failed": failed})
}
func (s *Sources) pollOne(instance context.Context, id string, began time.Time) (bool, error) {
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
	// Before anything can stop the poll: a run whose node is gone keeps the source from everybody,
	// whether its connection works or not and whether GitHub answers or not. Beside a run that is
	// alive nothing is begun.
	if busy, err := s.closeAbandoned(instance, id); err != nil || busy {
		return false, err
	}
	if appEnded() {
		return false, nil
	}
	// An organization that was closed is left alone: nothing is asked or noted for it.
	if err := s.OrganizationActive(instance, value(row, "accountId")); errors.Is(err, errOrganizationClosed) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	upstream, err := s.inspectUpstream(instance, row, true)
	if err != nil && appEnded() {
		return false, nil // whatever it says, nobody's connection has ended
	}
	if err != nil {
		return false, s.noteEnded(instance, row, err, began)
	}
	defer upstream.close()
	version := upstream.version
	available := version != value(row, "deployedVersion")
	// The write also says that the source can be read again.
	changed := version != value(row, "latestKnownVersion") || row["updateAvailable"] != available || value(row, "connectionEnded") != ""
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
	// Builds are made one at a time. A run that is begun beside another build is over as soon as it
	// wants to build, and its version has one attempt less. The check that builds now comes to this
	// source as well, or a later check does.
	if s.othersBuild() || !s.building.TryLock() {
		return changed, nil
	}
	defer s.building.Unlock()
	row, err = s.currentSource(instance, row)
	if err != nil {
		return changed, err
	}
	if err = s.deployAccess(instance, row); err != nil {
		return changed, err
	}
	outcome, err = s.run(instance, row, "", false, upstream, nil, s.publisher())
	return changed, err
}
