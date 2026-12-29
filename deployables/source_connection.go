package deployables

import (
	"context"
	"fmt"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

// Both an existing site and a package awaiting its first placement reach
// this review. The ordinal is local to the reviewed page. The revision
// covers its full mapping, including the owner and the selected package.
func populateConnection(ctx context.Context, r *inventoryReader, v *operationPage, source map[string]any, site ...map[string]any) ([]string, error) {
	var destination map[string]any
	if len(site) > 0 {
		destination = site[0]
	}
	actor, err := auth.RequirePersonSession(ctx)
	review, ok := r.connectionReview(ctx, destination, source)
	if err != nil || !ok {
		return nil, inventoryDenied
	}
	options, err := r.registrationConnections(ctx, actor)
	if err != nil {
		return nil, err
	}
	runs, err := r.ofRepository(ctx, "packageDeployments", map[string]any{"packageId": source["id"]})
	if err != nil {
		return nil, err
	}
	busy, err := review.ConnectionBusy(ctx, source, runs, actor)
	if err != nil {
		return nil, err
	}
	if !busy && len(runs) > 0 && r.hosted != nil {
		hosted, err := r.hosted(ctx, review, runs[0])
		switch hosted.Status.State {
		case "", "cancelled", "failed", "succeeded":
			busy = err != nil
		default:
			busy = true
		}
	}
	branch := siteText(source, "repoRef")
	if branch == "" {
		branch = "HEAD"
	}
	auto := source["autoDeploy"] == true
	rev := []string{"sourceConnection", actor, siteText(source, "accountId"), siteText(source, "id"), rowTime(source, "createdAt").UTC().Format(time.RFC3339Nano), review.Repository(), branch, siteText(source, "credentialId"), siteText(source, "status"), fmt.Sprint(auto), fmt.Sprint(busy)}
	v.fact("Repository", review.Repository())
	v.fact("Tracked revision", branch)
	v.fact("Latest observed revision", siteText(source, "latestKnownVersion"))
	v.endedConnection(source)
	selected := "Unavailable. Choose another connection to restore access."
	if siteText(source, "credentialId") != "" && !review.ReadBy(actor) {
		selected = "Somebody else's. Choose one of yours to use that instead."
	}
	if destination == nil {
		destination = source
	}
	for i, choice := range append([]sourceConnection{{Label: publicConnection}}, options...) {
		full := ""
		if choice.ID != "" {
			full = registrationCredential + ":" + choice.ID
		}
		// The server reads the current row version again at confirmation. A
		// background heartbeat can advance it without changing this mapping.
		rev = append(rev, full, choice.Label)
		target, valid := review.Connection(full, choice.at)
		if !valid {
			continue
		}
		fields := map[string]any{"connection": target}
		if target.Current() {
			selected = choice.Label
			v.change(destination, "checkConnection", "Check current connection", "Verify "+review.Repository()+" ("+branch+") using "+selected+" and record the latest revision without building or publishing.", "", fields)
			continue
		}
		if busy || discovery.NeedsDataRight() && !r.sourceWriter {
			continue
		}
		label := "Use " + choice.Label
		if i == 0 {
			label = "Use public access without a saved connection"
		}
		note := "Verify " + review.Repository() + " (" + branch + ") and record the latest revision. Switch all websites in this package only if access works. Keep the current build policy and placements."
		if auto {
			note += " Automatic builds remain on."
		}
		v.change(destination, fmt.Sprintf("setConnection.%d", i), label, note, "", fields)
	}
	v.fact("Current connection", selected)
	if busy {
		v.fact("Change connection", "Finish the active build or pipeline before switching connections.")
	}
	if source["status"] == "archived" {
		v.fact("Source tracking", "Archived. Reconnecting leaves scheduled checks paused.")
	}
	if len(options) == 0 {
		v.fact("Saved connections", "No active GitHub connections are available to this account holder.")
	}
	v.fact("Add a GitHub connection", "To save one of your own, use os-deploy credential --label NAME with your approved private setup, then reopen this page. Keep access tokens out of the form.")
	return rev, nil
}

func applyConnection(ctx context.Context, p *publisher, cmd operation) error {
	review, ok := cmd.fields["connection"].(pipelines.ConnectionReview)
	if !ok || p == nil || p.sources == nil {
		return inventoryDenied
	}
	if cmd.concept == "v1:deployables:site" {
		ctx = memql.ContextWithRowVersionFence(ctx, cmd.concept, cmd.id, cmd.at)
	} else if cmd.concept != "v1:deployables:package" {
		return inventoryDenied
	}
	return p.sources.ChangeConnection(ctx, review)
}
