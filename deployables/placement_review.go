package deployables

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
)

// Review the complete set before exposing even one destination. The app
// cannot choose an account, a host or a subset on the client's behalf.
func (r inventoryReader) placementReview(ctx context.Context, account string, v *operationPage, site, source, run map[string]any) []string {
	stages, byName := r.packageDestinations(ctx, account, site, source, run, true)
	if len(stages) == 0 {
		return nil
	}
	pkg := siteText(source, "id")
	places := map[string]any{}
	notes := []string{}
	rev := []string{siteText(run, "sourceVersion")}
	leftOut := ""
	for _, stage := range stages {
		if stage.archived {
			// Should it come back meanwhile, it still gets nothing that nobody has seen.
			places[stage.plan.Name] = map[string]any{"skip": true}
			leftOut += " " + stage.plan.Name + " is archived and is left out."
			rev = append(rev, stage.plan.Name, reviewedSite(stage.prior))
			continue
		}
		if !r.samePreviewStore(ctx, account, stage.prior, byName[stage.plan.Name]) {
			v.fact("Sandbox store", "Check Store connections and the testing store in the package manifest before staging. A build cannot switch stores.")
			return nil
		}
		places[stage.plan.Name] = map[string]any{"hostname": stage.hostname, "accountId": account, "target": "candidate", "reviewedSite": reviewedSite(stage.prior)}
		notes = append(notes, stage.plan.Name+" → "+stage.hostname)
		rev = append(rev, stage.siteID, stage.plan.Name, stage.plan.Kind, stage.hostname, rowTime(stage.prior, "createdAt").UTC().Format(time.RFC3339Nano))
	}
	for i, line := range notes {
		v.fact(fmt.Sprintf("Sandbox %d", i+1), line)
	}
	msg := fmt.Sprintf("Stage revision %s in all %d private sandboxes. %s. A failure can leave some candidates replaced. Production stays unchanged.", siteText(run, "sourceVersion"), len(notes), strings.Join(notes, " · "))
	label := "Build and stage all candidates"
	if len(notes) == 1 {
		label = "Build and stage"
		msg = "Stage revision " + siteText(run, "sourceVersion") + " in the private sandbox for " + notes[0] + ". Production remains unchanged."
	}
	v.change(source, "build", label, msg+leftOut+" Store bindings stay unchanged.", "builtin packageDeploy", map[string]any{"packageId": pkg, "deploymentId": run["id"], "confirm": true, "placements": places})
	return rev
}

// A testing store declared in a manifest must already be connected to
// the sandbox. Do not expose a proposed domain to an ungranted reader.
func (r inventoryReader) samePreviewStore(ctx context.Context, account string, site, plan map[string]any) bool {
	if plan["testing"] == nil {
		return true
	}
	testing, ok := plan["testing"].(map[string]any)
	if !ok || siteText(site, "kind") != packages.KindStorefront {
		return false
	}
	if testing["binding"] == nil {
		return true
	}
	binding, ok := testing["binding"].(map[string]any)
	if !ok {
		return false
	}
	domain := siteText(binding, "store")
	if domain == "" {
		return binding["store"] == nil || binding["store"] == ""
	}
	// The store stays as it is, so where places decide it takes no permission of its own. It is
	// compared all the same, and the page names it to nobody.
	if discovery.NeedsDataRight() && !r.can(partPrefix+"store") {
		return false
	}
	current, _ := site["previewBinding"].(map[string]any)
	id := memql.BareShortId(siteText(current, "storeId"))
	if !inventoryID.MatchString(id) {
		return false
	}
	stores, err := asInstanceByPlace(ctx, "store")
	if err != nil {
		return false
	}
	rows, err := r.read(stores, "storeById", map[string]any{"storeId": id})
	if err != nil || len(rows) != 1 {
		return false
	}
	owner, err := memql.BareAccountID(siteText(rows[0], "accountId"))
	return err == nil && "v1:accounts:account:"+owner == account && sameSiteID(siteText(rows[0], "id"), id) && siteText(rows[0], "domain") == domain
}

// A build review and a later comparison must resolve the same complete
// set of authorized destinations. Never return a partial list of siblings.
func (r inventoryReader) packageDestinations(ctx context.Context, account string, site, source, run map[string]any, confirm bool) ([]siteStage, map[string]map[string]any) {
	report, _ := run["report"].(map[string]any)
	raw, _ := report["deployables"].([]any)
	if len(raw) < 1 || len(raw) > 8 || report["ok"] != true || confirm && len(raw) > 1 && run["automatic"] == true {
		return nil, nil
	}
	if version := siteText(report, "sourceVersion"); version != "" && version != siteText(run, "sourceVersion") {
		return nil, nil
	}
	pkg := siteText(source, "id")
	plans := make([]packages.DeployableReport, 0, len(raw))
	byName := map[string]map[string]any{}
	for _, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok || !inventoryID.MatchString(siteText(item, "name")) || item["problem"] != nil {
			return nil, nil
		}
		switch siteText(item, "kind") {
		case packages.KindStatic, packages.KindSPA, packages.KindStorefront:
		default:
			return nil, nil
		}
		byName[siteText(item, "name")] = item
		plans = append(plans, packages.DeployableReport{Name: siteText(item, "name"), Kind: siteText(item, "kind")})
	}
	// Where places don't decide, a build is reviewed with no website of the repository archived.
	leavesOut := discovery.ByPlace(func() bool { return !confirm }, func() bool { return true })
	rows := []map[string]any{site}
	if len(plans) > 1 {
		var err error
		rows, err = r.read(ctx, "sitesForPackage", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, nil
		}
		// An archived website that the manifest no longer names has no part in this.
		rows = slices.DeleteFunc(slices.Clone(rows), func(s map[string]any) bool {
			return leavesOut && siteText(s, "status") == "archived" && byName[siteText(s, "packageDeployableName")] == nil
		})
		if len(rows) != len(plans) {
			return nil, nil
		}
	}
	seen := map[string]bool{}
	selected := siteText(site, "id")
	for _, s := range rows {
		id := siteText(s, "id")
		key, ok := strings.CutPrefix(id, sites.SiteConcept+":")
		if !ok || !inventoryID.MatchString(key) || seen[id] || siteText(s, "accountId") != account || siteText(s, "packageId") != pkg || rowTime(s, "createdAt").IsZero() {
			return nil, nil
		}
		if id == selected && (siteText(s, "packageDeployableName") != siteText(site, "packageDeployableName") || siteText(s, "kind") != siteText(site, "kind") || siteText(s, "hostname") != siteText(site, "hostname") || !rowTime(site, "createdAt").Equal(rowTime(s, "createdAt"))) {
			return nil, nil
		}
		switch siteText(s, "status") {
		case "draft", "disabled", "live":
		case "archived":
			if !leavesOut {
				return nil, nil
			}
		default:
			return nil, nil
		}
		seen[id] = true
	}
	if !seen[selected] {
		return nil, nil
	}
	stages, err := prepareStages(pkg, account, siteDomain(), false, plans, nil, rows, func(a, part string) bool { return a == account && r.can(partPrefix+part) })
	if err != nil || len(stages) != len(plans) {
		return nil, nil
	}
	for _, stage := range stages {
		if stage.prior == nil || stage.skip && !stage.archived {
			return nil, nil
		}
	}
	return stages, byName
}
