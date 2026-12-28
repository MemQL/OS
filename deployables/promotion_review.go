package deployables

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

// The release page and confirmation use the same fresh projection. Neither
// reads secret values. Publication still uses the original fenced operation.
func (r inventoryReader) promotionReview(ctx context.Context, v *operationPage, site map[string]any, current, staged string) []string {
	hold := func(reason string) []string { v.fact("Publish check", reason); return nil }
	full, host := siteText(site, "id"), siteText(site, "hostname")
	pkg, name := siteText(site, "packageId"), siteText(site, "packageDeployableName")
	status := siteText(site, "status")
	switch {
	case status == "archived":
		return hold("This site is archived.")
	case r.can == nil || !r.can(partPrefix+"publish"):
		return hold("Publishing requires publish access for this account.")
	case os.Getenv("MEMQL_GENERATED_CHANGES") != "on":
		return hold("Publishing is disabled in this interface.")
	case siteText(site, "candidateRef") == "":
		return hold("No candidate available. Review and stage a version in Versions and builds.")
	case staged == "" || current == "" && siteText(site, "bundleRef") != "":
		return hold("Cannot verify the candidate or production version for this website. Check Versions and builds.")
	case staged == current:
		return hold("Production already has the same version. Stage another revision to publish a change.")
	case pkg == "" || name == "":
		return hold("Check the package and app placement in Versions and builds.")
	case validateGeneratedHost(host, siteDomain()) != nil:
		return hold("Check the website hostname in Domains and verification.")
	case rowTime(site, "createdAt").IsZero() || status != "live" && status != "draft" && status != "disabled":
		return hold("Reload to verify this website’s status and version.")
	}
	runs, err := r.read(ctx, "packageDeployments", map[string]any{"packageId": pkg})
	if err != nil {
		return hold("Cannot verify package activity. Reload Versions and builds.")
	}
	rev := []string{pkg, name, host, status, siteText(site, "bundleRef"), siteText(site, "candidateRef")}
	recovery := "Before publishing, verify a recovery version in Versions and builds."
	if current == "" {
		recovery = "There is no previous production version. Take the site offline if needed."
	}
	for i, run := range runs {
		if siteText(run, "accountId") != siteText(site, "accountId") || siteText(run, "packageId") != pkg {
			return hold("Cannot verify this package’s history. Check Versions and builds.")
		}
		if i == 0 {
			switch siteText(run, "status") {
			case "succeeded", "failed", "refused", "abandoned", "cancelled":
			case "awaiting_confirm":
				return hold("Resolve the pending analysis in Versions and builds, then review the candidate again.")
			default:
				return hold("Check the latest attempt in Versions and builds. Wait for it to finish and review the candidate again.")
			}
			rev = append(rev, siteText(run, "id"), siteText(run, "status"), rowTime(run, "createdAt").UTC().Format(time.RFC3339Nano))
		}
		if current != "" && recordedProduction(run, site) {
			recovery = "To recover, open Versions and builds and review restoring " + current + "."
		}
	}
	destination, routes, ok := r.publishRoutes(ctx, site)
	if !ok {
		return hold("Cannot verify the destination. Check Domains and verification.")
	}
	rev = append(rev, routes...)
	store, connection, ok := r.publishStore(ctx, site)
	if !ok {
		return hold("Cannot verify the production store. Check Store connections.")
	}
	rev = append(rev, connection...)
	caution := ""
	if len(runs) > 0 && runs[0]["status"] == "failed" {
		caution = "The latest attempt failed. Verify the candidate in Versions and builds before publishing."
		v.fact("Publish check", caution)
	} else {
		v.fact("Publish check", "Ready for review")
	}
	v.fact("Destination", destination)
	v.fact("Production store", store)
	previous := "Replace " + current + " with " + staged
	if current == "" {
		previous = "Set the first production version to " + staged
	}
	effect := "Visitors receive the change immediately."
	if status != "live" {
		effect = "The site stays offline. Choose Go live separately to start serving this version."
	}
	sandbox := "Publishing clears the private sandbox candidate. To reopen the sandbox, restore it from production or stage another build."
	v.fact("After publishing", effect+" "+sandbox)
	v.fact("Recovery", recovery)
	note := previous + " on " + destination + ". " + effect + " " + sandbox + " " + recovery
	if store != "" {
		note += " " + store
	}
	if caution != "" {
		note = caution + " " + note
	}
	rev = append(rev, note)
	v.change(site, "promote", "Publish staged version", note, "builtin packagePublishSiteVersion", map[string]any{"siteId": full, "deployable": name, "packageId": pkg, "candidateRef": site["candidateRef"], "action": "promote"})
	return rev
}

// Only a successful outcome for this exact site can be the recovery
// version. Absence from the recent page is not proof that none exists.
func recordedProduction(run, site map[string]any) bool {
	if run["status"] != "succeeded" {
		return false
	}
	outcomes, _ := run["deployables"].([]any)
	for _, raw := range outcomes {
		item, _ := raw.(map[string]any)
		if siteText(item, "siteId") != siteText(site, "id") || siteText(item, "name") != siteText(site, "packageDeployableName") || item["refusal"] != nil {
			continue
		}
		ref := siteText(item, "bundleRef")
		if ref == "" {
			ref = siteText(item, "candidateRef")
		}
		if ref != "" && ref == siteText(site, "bundleRef") {
			return true
		}
	}
	return false
}

func (r inventoryReader) publishRoutes(ctx context.Context, site map[string]any) (string, []string, bool) {
	rows, err := r.domainsOf(ctx, siteText(site, "id"))
	if err != nil {
		return "", nil, false
	}
	hosts := []string{siteText(site, "hostname")}
	var rev []string
	for _, d := range rows {
		owner, err := memql.BareAccountID(siteText(d, "accountId"))
		if err != nil || "v1:accounts:account:"+owner != siteText(site, "accountId") || siteText(d, "siteId") != siteText(site, "id") {
			return "", nil, false
		}
		if d["status"] != "live" {
			continue
		}
		host := siteText(d, "hostname")
		if clean, err := memql.CanonicalHostname(host); err != nil || clean != host {
			return "", nil, false
		}
		hosts = append(hosts, host)
		rev = append(rev, siteText(d, "id"), host, rowTime(d, "createdAt").UTC().Format(time.RFC3339Nano))
	}
	destination := strings.Join(hosts[:min(4, len(hosts))], ", ")
	if len(rows) >= 100 {
		destination += " and all other live domains. Verify the full list in Domains and verification"
	} else if len(hosts) > 4 {
		destination += fmt.Sprintf(" and %d other live domains", len(hosts)-4)
	}
	// Where places decide, whoever has no permission for domains is shown none here.
	if !discovery.NeedsDataRight() && !r.can(partPrefix+"domains") {
		destination += " and every custom domain that it has"
	}
	return destination, rev, true
}

func (r inventoryReader) publishStore(ctx context.Context, site map[string]any) (string, []string, bool) {
	if site["kind"] != packages.KindStorefront {
		return "", nil, true
	}
	if !r.can(partPrefix + "store") {
		return "Bindings stay unchanged. Ask a store manager to verify production before publishing.", nil, true
	}
	binding, _ := site["binding"].(map[string]any)
	id := memql.BareShortId(siteText(binding, "storeId"))
	if id == "" {
		return "No production store is bound. Verify the design in Store connections before publishing.", nil, true
	}
	stores, err := asInstanceByPlace(ctx, "store")
	if err != nil {
		return "", nil, false
	}
	rows, err := r.read(stores, "storeById", map[string]any{"storeId": id})
	if err != nil || len(rows) != 1 || !sameSiteID(siteText(rows[0], "id"), id) || !storefront.StoreInAccount(site, rows[0]) {
		return "", nil, false
	}
	row := rows[0]
	owner, err := memql.BareAccountID(siteText(row, "accountId"))
	if err != nil || siteText(site, "accountId") != "v1:accounts:account:"+owner {
		return "", nil, false
	}
	label := storeLabel(owner, id, row)
	if label == "" {
		return "", nil, false
	}
	msg := "Bindings stay unchanged. Verify " + label + " in Store connections."
	if !storefront.HasTokenReference(row) {
		msg += " A storefront connection is missing."
	}
	return msg, []string{id, msg, rowTime(row, "createdAt").UTC().Format(time.RFC3339Nano)}, true
}
