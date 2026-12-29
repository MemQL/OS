package deployables

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

func (r inventoryReader) trackingReview(ctx context.Context, site, source map[string]any) (pipelines.SourceTracking, bool) {
	return r.sourceReview(ctx, site, source, pipelines.ReviewSourceTracking)
}

// connectionReview is for whoever may connect the repository, who need not look after it.
func (r inventoryReader) connectionReview(ctx context.Context, site, source map[string]any) (pipelines.SourceTracking, bool) {
	if !r.canRead {
		return pipelines.SourceTracking{}, false
	}
	return r.sourceReview(ctx, site, source, pipelines.ReviewSourceConnection)
}

// asksOfSources says whether they have what every part about a website's repository takes. Where
// places decide that is the permission to connect one, and not the one to build besides.
func (r inventoryReader) asksOfSources(site map[string]any) bool {
	return site["status"] != "archived" && r.pipelineReader && r.can != nil && r.can("app:pipelines/repositories") &&
		(!discovery.NeedsDataRight() || r.can(partPrefix+"deploy"))
}

// ofRepository reads a repository, or its builds, for a part of a page. Where places decide the part
// has asked for its own permission, which need not be the one to see websites. So the instance reads
// it, and whoever uses this holds the record to the account that was asked about.
func (r inventoryReader) ofRepository(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
	reading, err := asInstanceByPlace(ctx, "repository")
	if err != nil {
		return nil, err
	}
	return r.read(reading, name, args)
}

func (r inventoryReader) sourceReview(ctx context.Context, site, source map[string]any, review func(context.Context, map[string]any, string) (pipelines.SourceTracking, bool)) (pipelines.SourceTracking, bool) {
	user, err := auth.RequirePersonSession(ctx)
	if err != nil || !r.asksOfSources(site) {
		return pipelines.SourceTracking{}, false
	}
	return review(ctx, source, user)
}

// endedConnection says of a repository that can no longer be read with its connection why that is and
// what it means, to whoever looks at one of its websites. It names nobody.
func (v *operationPage) endedConnection(source map[string]any) {
	why := pipelines.EndedReason(source)
	if why == "" {
		return
	}
	who := "the Instance Owner or a Developer connects the repository again."
	if !discovery.NeedsDataRight() {
		who = "somebody who may connect repositories connects it again."
	}
	v.fact("Repository connection", "Ended: "+why+". The websites stay as they are. Changes to them are not built until "+who)
	v.fact("Connection ended", siteText(source, "connectionEndedAt"))
}

func (r inventoryReader) sourceTracking(ctx context.Context, v *operationPage, site, source map[string]any) ([]string, error) {
	review, ok := r.trackingReview(ctx, site, source)
	if !ok {
		return nil, inventoryDenied
	}
	runs, err := r.ofRepository(ctx, "packageDeployments", map[string]any{"packageId": source["id"]})
	if err != nil {
		return nil, err
	}
	busy, err := review.Busy(runs)
	if err != nil {
		return nil, err
	}
	branch := siteText(source, "repoRef")
	if branch == "" {
		branch = "HEAD"
	}
	archived, auto := source["status"] == "archived", source["autoDeploy"] == true
	v.fact("Repository", review.Repository())
	v.fact("Tracked revision", branch)
	v.fact("Source tracking", map[bool]string{true: "Archived", false: "Active"}[archived])
	v.fact("Latest observed revision", siteText(source, "latestKnownVersion"))
	v.fact("Automatic builds", map[bool]string{true: "On", false: "Off"}[auto])
	v.endedConnection(source)
	rev := []string{review.Repository(), branch, siteText(source, "status"), fmt.Sprint(auto), siteText(source, "latestKnownVersion")}
	hostedBusy := false
	if len(runs) > 0 {
		plan := v.pipelineDeclaration(runs[0])
		rev = append(rev, siteText(runs[0], "id"), rowTime(runs[0], "createdAt").UTC().Format(time.RFC3339Nano), siteText(runs[0], "status"))
		if !archived && r.hosted != nil {
			hosted, err := r.hosted(ctx, review, runs[0])
			if err != nil || hosted.Fence != "" {
				hostedBusy = v.hostedPipeline(site, plan, hosted, err)
				rev = append(rev, hosted.Fence)
			}
		}
	} else {
		v.fact("Manifest pipeline", "No package analysis yet.")
	}
	if !archived && r.notifications != nil {
		inbox, err := r.notifications(ctx, review)
		discovery.NoteReadFailure(ctx, err)
		if err != nil || inbox.Fence != "" {
			v.pipelineNotifications(site, inbox, err)
			rev = append(rev, inbox.Fence)
		}
	}
	dest := review.Repository() + " (" + branch + ")"
	action := func(name, label, note string) {
		if review.Allows(name, busy || hostedBusy) {
			v.change(site, name, label, note, "", map[string]any{"tracking": review})
		}
	}
	action("checkSource", "Check upstream revision", "Check "+dest+" and record the latest revision. This does not start a build or change automatic builds.")
	action("archiveSource", "Archive source", "Stop scheduled checks and new deployments from "+dest+" for all websites in this package. Keep the source, deployment history, published sites and sandboxes.")
	action("restoreSource", "Restore source", "Verify "+dest+" and restart scheduled checks for all websites in this package. Automatic builds stay off. Published sites and sandboxes stay unchanged.")
	if !discovery.NeedsDataRight() && (auto || !archived) {
		// Whoever has this page need not have the one with the source, which takes seeing websites.
		v.change(source, "automation", map[bool]string{true: "Stop automatic builds", false: "Enable automatic builds"}[auto], "This changes the update policy for the entire package.",
			"builtin packageSetAutoDeploy", map[string]any{"packageId": source["id"], "autoDeploy": !auto})
	}
	if auto && !discovery.NeedsDataRight() {
		v.fact("Source lifecycle", "Stop automatic builds before archiving or restoring the source.")
	} else if auto {
		v.fact("Source lifecycle", "Turn off automatic builds in Source and automation before archiving or restoring the source.")
	} else if hostedBusy {
		v.fact("Source lifecycle", "Archiving requires a confirmed idle pipeline. Reopen tracking to check its status.")
	} else if busy && !archived {
		v.fact("Source lifecycle", "Finish pending attempts in Versions and builds before archiving this source.")
	}
	return rev, nil
}

// failedPhase is the phase in which a build failed, in the words of the page, and empty for one
// that did not fail.
func failedPhase(run map[string]any) string {
	return map[string]string{
		"source": "Fetch and inspect source", "analysis": "Save analysis",
		"confirm": "Confirm and check permissions", "publish": "Build and stage", "record": "Record result",
	}[pipelines.FailedPhase(run)]
}

// Keep commands, images, logs and user-supplied names out of view.
func (v *operationPage) pipelineDeclaration(run map[string]any) pipelines.Declaration {
	if siteText(run, "status") == "failed" {
		v.fact("Package failure", cmp.Or(failedPhase(run), "Phase unavailable")+". See Versions and builds for this attempt.")
	}
	plan, err := pipelines.InspectDeclaration(run)
	switch err {
	case pipelines.ErrNoAnalysis:
		v.fact("Manifest pipeline", "No saved manifest for the latest package attempt.")
		return pipelines.Declaration{}
	case pipelines.ErrNoPipeline:
		v.fact("Manifest pipeline", "No pipeline declared in the latest analysis.")
		return pipelines.Declaration{}
	case nil:
	default:
		v.fact("Manifest pipeline", "Stage details unavailable. Check the saved revision, stage order, dependencies, step limits and timeouts.")
		return pipelines.Declaration{}
	}
	count := func(n int, name string) string {
		if n != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s", n, name)
	}
	v.fact("Manifest pipeline", count(len(plan.Stages), "stage")+" and "+count(plan.Steps, "step")+" declared. Job results are separate from package deployments.")
	v.fact("Analyzed revision", plan.Revision)
	for i, stage := range plan.Stages {
		parts := []string{count(len(stage.Timeouts), "step")}
		if n := len(stage.Requires); n > 4 {
			parts = append(parts, fmt.Sprintf("Requires %d earlier stages", n))
		} else if n > 0 {
			refs := []string{}
			for _, ref := range stage.Requires {
				refs = append(refs, fmt.Sprintf("stage %d", ref))
			}
			parts = append(parts, "Requires "+strings.Join(refs, ", "))
		}
		limits := []string{}
		for j, d := range stage.Timeouts {
			if d > 0 {
				limits = append(limits, fmt.Sprintf("Step %d timeout %s", j+1, d))
			}
		}
		if len(limits) > 4 {
			parts = append(parts, fmt.Sprintf("%d explicit timeouts", len(limits)))
		} else {
			parts = append(parts, limits...)
		}
		v.fact(fmt.Sprintf("Stage %d", i+1), strings.Join(parts, " · "))
	}
	return plan
}

// Return true when outstanding work cannot be ruled out. Read failures
// withhold archive and job actions but keep ordinary upstream checks available.
func (v *operationPage) hostedPipeline(site map[string]any, plan pipelines.Declaration, review pipelines.HostedReview, err error) bool {
	s := review.Status
	state := map[string]string{
		"": "No attempts yet", "queued": "Queued", "running": "Running",
		"cancelling": "Cancellation requested", "cleanup": "Cleanup pending",
		"succeeded": "Succeeded", "failed": "Failed", "cancelled": "Cancelled",
	}[s.State]
	if err != nil || plan.Revision == "" || review.Revision != plan.Revision || plan.Steps != review.Steps ||
		state == "" || !s.ValidFor(plan.Steps) {
		v.fact("Hosted pipeline", "Status unavailable.")
		return true
	}
	if s.State != "" {
		state = fmt.Sprintf("Attempt %d · %s · Steps completed %d of %d", s.Attempt, state, s.Completed, plan.Steps)
	}
	v.fact("Hosted pipeline", state)
	if s.Reused > 0 {
		v.fact("Retry scope", fmt.Sprintf("Starts at step %d of %d. Earlier steps passed in a previous attempt.", s.Reused+1, plan.Steps))
	}
	if s.FailedStep > 0 {
		v.fact("Failed step", fmt.Sprintf("Step %d failed. Cleanup confirmed.", s.FailedStep))
	}
	if review.PreviousImage {
		v.fact("Worker", "This attempt used a previous worker image. A new deployment is required before another run.")
		return !s.Allows("rerunPipeline")
	}
	action := func(op, label, note string) {
		if s.Allows(op) {
			v.change(site, op, label, note, "", map[string]any{"hosted": review})
		}
	}
	note := "Queue every pipeline step at " + review.Revision + ". An operator must pick up the job to execute repository commands in isolation. This does not publish or deploy."
	action("runPipeline", "Run pipeline", note)
	action("rerunPipeline", "Rerun pipeline", note)
	action("rerunFailedPipeline", "Rerun failed steps", fmt.Sprintf("Resume at step %d of %d and run any previously skipped steps that follow. Keep the earlier successes from attempt %d. An operator runs the same revision %s in isolation. This does not publish or deploy.", s.FailedStep, plan.Steps, s.Attempt, review.Revision))
	action("cancelPipeline", "Cancel pipeline", fmt.Sprintf("Request cancellation of attempt %d at %s. A running job may continue until the operator acknowledges cancellation and finishes cleanup.", s.Attempt, review.Revision))
	return s.State == "queued" || s.State == "running" || s.State == "cancelling" || s.State == "cleanup"
}

func applyTracking(ctx context.Context, p *publisher, cmd operation, op string) error {
	if p == nil || p.sources == nil {
		return inventoryDenied
	}
	checked := memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
	if inbox, ok := cmd.fields["notifications"].(pipelines.NotificationReview); ok {
		return p.sources.ChangeNotifications(checked, inbox, op, cmd.id, cmd.at)
	}
	if op == "runPipeline" || op == "rerunPipeline" || op == "rerunFailedPipeline" || op == "cancelPipeline" {
		review, ok := cmd.fields["hosted"].(pipelines.HostedReview)
		if !ok || review.Fence == "" || !review.Status.Allows(op) {
			return inventoryDenied
		}
		return p.sources.ChangeHosted(checked, review, op, cmd.id, cmd.at)
	}
	review, ok := cmd.fields["tracking"].(pipelines.SourceTracking)
	if !ok {
		return inventoryDenied
	}
	return p.sources.ChangeTracking(checked, review, op)
}
