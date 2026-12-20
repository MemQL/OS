package deployables

import (
	"context"
	"fmt"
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
	report, _ := run["report"].(map[string]any)
	manifest, _ := report["manifest"].(map[string]any)
	if manifest == nil {
		return
	}
	spec, _ := manifest["pipeline"].(map[string]any)
	if spec == nil {
		v.fact("Manifest pipeline", "No pipeline declared in the latest analysis.")
		return
	}
	stages, _ := spec["stages"].([]any)
	steps := 0
	for _, item := range stages {
		stage, _ := item.(map[string]any)
		items, _ := stage["steps"].([]any)
		steps += len(items)
	}
	count := func(n int, name string) string {
		if n != 1 {
			name += "s"
		}
		return fmt.Sprintf("%d %s", n, name)
	}
	v.fact("Manifest pipeline", count(len(stages), "stage")+" and "+count(steps, "step")+" declared. The operator runs this pipeline separately.")
	v.fact("Analyzed revision", siteText(run, "sourceVersion"))
}

func applyTracking(ctx context.Context, p *publisher, cmd operation, op string) error {
	review, ok := cmd.fields["tracking"].(pipelines.SourceTracking)
	if !ok || p == nil || p.sources == nil {
		return inventoryDenied
	}
	checked := memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
	return p.sources.ChangeTracking(checked, review, op)
}
