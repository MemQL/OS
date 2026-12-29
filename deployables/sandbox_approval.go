package deployables

import (
	"context"
	"slices"
	"strings"

	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

// resolved says whether what kept a build from one website is settled, so that
// the next one may go on by itself.
func (p *publisher) resolved(ctx context.Context, pkg, account string, plan packages.DeployableReport, outcome map[string]any) bool {
	if refusal, _ := outcome["refusal"].(map[string]any); refusal["code"] != leftInTheArchive {
		return p.resolvedStore(ctx, pkg, account, plan, outcome)
	}
	// A website that was left out stops the others as little the next time. One that is back
	// waits until somebody confirms a build with it.
	rows, err := p.rows(ctx, "sitesForPackage", map[string]any{"packageId": pkg})
	return err == nil && slices.ContainsFunc(rows, func(site map[string]any) bool {
		return siteText(site, "packageDeployableName") == plan.Name && siteText(site, "status") == "archived"
	})
}

// Registration can only happen after the first candidate exists. A store
// warning on that run is resolved only by a connected preview store on the
// same draft. The original receipt remains immutable. The store stays as it is,
// so where places decide no permission for stores is asked, and the instance
// reads it.
func (p *publisher) resolvedStore(ctx context.Context, pkg, account string, plan packages.DeployableReport, outcome map[string]any) bool {
	if plan.Kind != packages.KindStorefront || plan.Testing == nil || plan.Testing.Binding == nil || discovery.NeedsDataRight() && !p.capable(ctx, account, "execute", partPrefix+"store") {
		return false
	}
	rows, err := p.rows(ctx, "siteById", map[string]any{"siteId": outcome["siteId"]})
	if err != nil || len(rows) != 1 {
		return false
	}
	reader, err := asInstanceByPlace(ctx, "store")
	if err != nil {
		return false
	}
	stores, err := p.rows(reader, "storeByDomain", map[string]any{"domain": plan.Testing.Binding.Store})
	return err == nil && len(stores) == 1 && resolvedSandbox(pkg, account, plan, outcome, rows[0], stores[0])
}

func resolvedSandbox(pkg, account string, plan packages.DeployableReport, outcome, site, store map[string]any) bool {
	refusal, _ := outcome["refusal"].(map[string]any)
	if refusal["code"] != "deployable_store_unknown" || refusal["scope"] != plan.Name || plan.Testing == nil || plan.Testing.Binding == nil {
		return false
	}
	domain := plan.Testing.Binding.Store
	if domain == "" || plan.Binding != nil && plan.Binding.Store != "" && plan.Binding.Store != domain {
		return false
	}
	binding, _ := site["previewBinding"].(map[string]any)
	id := strings.TrimSuffix(domain, ".myshopify.com")
	return site["kind"] == packages.KindStorefront && site["status"] == "draft" && siteText(site, "bundleRef") == "" &&
		sameSiteID(pkg, siteText(site, "packageId")) && sameSiteID(account, siteText(site, "accountId")) &&
		sameSiteID(siteText(outcome, "siteId"), siteText(site, "id")) && siteText(site, "hostname") != "" && site["hostname"] == outcome["hostname"] &&
		siteText(site, "candidateRef") != "" && site["candidateRef"] == outcome["candidateRef"] && site["packageDeployableName"] == plan.Name && outcome["name"] == plan.Name &&
		sameSiteID(id, siteText(binding, "storeId")) && sameSiteID(id, siteText(store, "id")) && sameSiteID(account, siteText(store, "accountId")) &&
		store["domain"] == domain && storefront.HasTokenReference(store)
}
