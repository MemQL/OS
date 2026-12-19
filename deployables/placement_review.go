package deployables

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
)

// Review the complete set before exposing even one destination. The app
// cannot choose an account, a host or a subset on the client's behalf.
func (r inventoryReader) placementReview(ctx context.Context, account string, v *operationPage, site, source, run map[string]any) []string {
	report, _ := run["report"].(map[string]any)
	raw, _ := report["deployables"].([]any)
	if len(raw) < 2 || len(raw) > 8 || report["ok"] != true || run["automatic"] == true {
		return nil
	}
	if version := siteText(report, "sourceVersion"); version != "" && version != siteText(run, "sourceVersion") {
		return nil
	}
	pkg := siteText(source, "id")
	plans := make([]packages.DeployableReport, 0, len(raw))
	for _, entry := range raw {
		item, ok := entry.(map[string]any)
		if !ok || !inventoryID.MatchString(siteText(item, "name")) || item["problem"] != nil {
			return nil
		}
		switch siteText(item, "kind") {
		case packages.KindStatic, packages.KindSPA, packages.KindStorefront:
		default:
			return nil
		}
		plans = append(plans, packages.DeployableReport{Name: siteText(item, "name"), Kind: siteText(item, "kind")})
	}
	rows, err := r.read(ctx, "sitesForPackage", map[string]any{"packageId": pkg})
	if err != nil || len(rows) != len(plans) {
		return nil
	}
	seen := map[string]bool{}
	selected := siteText(site, "id")
	for _, s := range rows {
		id := siteText(s, "id")
		key, ok := strings.CutPrefix(id, sites.SiteConcept+":")
		if !ok || !inventoryID.MatchString(key) || seen[id] || siteText(s, "accountId") != account || siteText(s, "packageId") != pkg || rowTime(s, "createdAt").IsZero() {
			return nil
		}
		if id == selected && (siteText(s, "packageDeployableName") != siteText(site, "packageDeployableName") || siteText(s, "kind") != siteText(site, "kind") || siteText(s, "hostname") != siteText(site, "hostname") || !rowTime(site, "createdAt").Equal(rowTime(s, "createdAt"))) {
			return nil
		}
		switch siteText(s, "status") {
		case "draft", "disabled", "live":
		default:
			return nil
		}
		seen[id] = true
	}
	if !seen[selected] {
		return nil
	}
	stages, err := prepareStages(pkg, account, siteDomain(), false, plans, nil, rows, func(a, part string) bool { return a == account && r.can(partPrefix+part) })
	if err != nil || len(stages) != len(plans) {
		return nil
	}
	places := map[string]any{}
	notes := []string{}
	rev := []string{siteText(run, "sourceVersion")}
	for _, stage := range stages {
		if stage.prior == nil || stage.skip {
			return nil
		}
		places[stage.plan.Name] = map[string]any{"hostname": stage.hostname, "accountId": account, "target": "candidate"}
		notes = append(notes, stage.plan.Name+" → "+stage.hostname)
		rev = append(rev, stage.siteID, stage.plan.Name, stage.plan.Kind, stage.hostname, rowTime(stage.prior, "createdAt").UTC().Format(time.RFC3339Nano))
	}
	for i, line := range notes {
		v.fact(fmt.Sprintf("Sandbox %d", i+1), line)
	}
	msg := fmt.Sprintf("Stage revision %s in all %d private sandboxes. %s. A failure can leave some candidates replaced. Production stays unchanged.", siteText(run, "sourceVersion"), len(notes), strings.Join(notes, " · "))
	v.change(source, "build", "Build and stage all candidates", msg, "builtin packageDeploy", map[string]any{"packageId": pkg, "deploymentId": run["id"], "confirm": true, "placements": places})
	return rev
}
