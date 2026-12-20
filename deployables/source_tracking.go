package deployables

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/pipelines"
)

func (r inventoryReader) trackingReview(ctx context.Context, site, source map[string]any) (pipelines.SourceTracking, bool) {
	user, err := auth.RequirePersonSession(ctx)
	if err != nil || site["status"] == "archived" || !r.pipelineReader || r.can == nil || !r.can("app:pipelines/repositories") || !r.can(partPrefix+"deploy") {
		return pipelines.SourceTracking{}, false
	}
	return pipelines.ReviewSourceTracking(source, user)
}

func (r inventoryReader) sourceTracking(ctx context.Context, v *operationPage, site, source map[string]any) ([]string, error) {
	review, ok := r.trackingReview(ctx, site, source)
	if !ok {
		return nil, inventoryDenied
	}
	runs, err := r.read(ctx, "packageDeployments", map[string]any{"packageId": source["id"]})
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
	rev := []string{review.Repository(), branch, siteText(source, "status"), fmt.Sprint(auto), siteText(source, "latestKnownVersion")}
	if len(runs) > 0 {
		v.pipelineDeclaration(runs[0])
		rev = append(rev, siteText(runs[0], "id"), rowTime(runs[0], "createdAt").UTC().Format(time.RFC3339Nano), siteText(runs[0], "status"))
	} else {
		v.fact("Manifest pipeline", "No package analysis yet.")
	}
	dest := review.Repository() + " (" + branch + ")"
	action := func(name, label, note string) {
		if review.Allows(name, busy) {
			v.change(site, name, label, note, "", map[string]any{"tracking": review})
		}
	}
	action("checkSource", "Check upstream revision", "Check "+dest+" and record the latest revision. This does not start a build or change automatic builds.")
	action("archiveSource", "Archive source", "Stop scheduled checks and new deployments from "+dest+" for all websites in this package. Keep the source, deployment history, published sites and sandboxes.")
	action("restoreSource", "Restore source", "Verify "+dest+" and restart scheduled checks for all websites in this package. Automatic builds stay off. Published sites and sandboxes stay unchanged.")
	if auto {
		v.fact("Source lifecycle", "Turn off automatic builds in Source and automation before archiving or restoring the source.")
	} else if busy && !archived {
		v.fact("Source lifecycle", "Finish pending attempts in Versions and builds before archiving this source.")
	}
	return rev, nil
}

// The manifest declares a pipeline. The separate operator runner owns job
// outcomes. Keep commands, images, logs and user-supplied names out of view.
func (v *operationPage) pipelineDeclaration(run map[string]any) {
	if siteText(run, "status") == "failed" {
		failure, _ := run["error"].(map[string]any)
		phase := ""
		if siteText(failure, "code") == "deployment_failed" {
			phase = map[string]string{
				"source": "Fetch and inspect source", "analysis": "Save analysis",
				"confirm": "Confirm and check permissions", "publish": "Build and stage", "record": "Record result",
			}[siteText(failure, "scope")]
		}
		if phase == "" {
			phase = "Phase unavailable"
		}
		v.fact("Package failure", phase+". See Versions and builds for this attempt.")
	}
	plan, err := pipelines.InspectDeclaration(run)
	switch err {
	case pipelines.ErrNoAnalysis:
		v.fact("Manifest pipeline", "No saved manifest for the latest package attempt.")
		return
	case pipelines.ErrNoPipeline:
		v.fact("Manifest pipeline", "No pipeline declared in the latest analysis.")
		return
	case nil:
	default:
		v.fact("Manifest pipeline", "Stage details unavailable. Check the saved revision, stage order, dependencies, step limits and timeouts.")
		return
	}
	count := func(n int, name string) string {
		if n != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s", n, name)
	}
	v.fact("Manifest pipeline", count(len(plan.Stages), "stage")+" and "+count(plan.Steps, "step")+" declared. Job results stay with the operator.")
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
}

func applyTracking(ctx context.Context, p *publisher, cmd operation, op string) error {
	review, ok := cmd.fields["tracking"].(pipelines.SourceTracking)
	if !ok || p == nil || p.sources == nil {
		return inventoryDenied
	}
	checked := memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
	return p.sources.ChangeTracking(checked, review, op)
}
