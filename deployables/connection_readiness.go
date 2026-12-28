package deployables

import (
	"context"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

// Registration is metadata only. It uses the existing builtin
// and accepts no store ID, domain, credential or version from the browser.
func (r inventoryReader) reviewTestStore(ctx context.Context, v *operationPage, site map[string]any, ids, domains map[string]bool) []string {
	// Where places decide the permission for stores is enough, whoever added the repository.
	byPlace := !discovery.NeedsDataRight()
	if !byPlace && (!r.owner || !r.canPlace()) || !r.can(partPrefix+"store") || site["kind"] != "shopify_storefront" {
		return nil
	}
	ac, ok := auth.AccessFromContext(ctx)
	if !ok || ac == nil || !byPlace && !ac.IsClusterOwner() || ac.Synthetic {
		return nil
	}
	actor, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return nil
	}
	account := siteText(site, "accountId")
	if session, bound := auth.SessionAccountFromContext(ctx); bound && account != "v1:accounts:account:"+session.Account || !bound && account != "v1:accounts:account:self" {
		return nil
	}
	if site["status"] != "draft" && site["status"] != "live" && site["status"] != "disabled" {
		return nil
	}
	binding, ok := site["previewBinding"].(map[string]any)
	if !ok && site["previewBinding"] != nil || binding["storeId"] != nil && binding["storeId"] != "" {
		return nil
	}
	id, ref := siteText(site, "id"), siteText(site, "candidateRef")
	if _, ok := sites.BundlePrefix(id, ref); !ok {
		return nil
	}
	pkg, name := siteText(site, "packageId"), siteText(site, "packageDeployableName")
	if !strings.HasPrefix(pkg, "v1:deployables:package:") || name == "" {
		return nil
	}
	args := map[string]any{"packageId": pkg}
	sources, err := r.read(ctx, "packageById", args)
	if err != nil || len(sources) != 1 {
		return nil
	}
	source := sources[0]
	// Whoever owns the instance looks after every repository of its own organization.
	theirs := func(person any) bool {
		return byPlace || person == actor || discovery.InstanceOwnerIn(ctx, account, actor)
	}
	if source["id"] != pkg || source["accountId"] != account || !theirs(source["ownerUserId"]) || source["status"] != "active" || source["autoDeploy"] != false || rowTime(source, "createdAt").IsZero() {
		return nil
	}
	runs, err := r.read(ctx, "packageDeployments", args)
	if err != nil || len(runs) == 0 {
		return nil
	}
	// Stay on the latest successful manual placement. Older candidate
	// recovery does not grant registration for an obsolete testing plan.
	run := runs[0]
	report, _ := run["report"].(map[string]any)
	if run["status"] != "succeeded" || run["packageId"] != pkg || run["accountId"] != account || run["automatic"] != false || !theirs(run["requestedBy"]) || rowTime(run, "createdAt").IsZero() || report["ok"] != true {
		return nil
	}
	found := false
	outcomes, _ := run["deployables"].([]any)
	for _, raw := range outcomes {
		result, _ := raw.(map[string]any)
		if result["siteId"] != id && result["name"] != name {
			continue
		}
		if found || result["refusal"] != nil || result["siteId"] != id || result["name"] != name || result["candidateRef"] != ref {
			return nil
		}
		found = true
	}
	if !found {
		return nil
	}
	domain := storefront.SandboxRegistrationDomain(site, run)
	key := strings.TrimSuffix(domain, ".myshopify.com")
	if domain == "" || domains[domain] || ids[key] {
		return nil
	}
	stores, err := asInstanceByPlace(ctx, "store")
	if err != nil {
		return nil
	}
	existing, err := r.read(stores, "storeById", map[string]any{"storeId": key})
	if err != nil || len(existing) > 0 {
		return nil
	}
	v.change(site, "registerTestStore", "Register sandbox store", "Register "+domain+" from the staged testing declaration. This creates only a store record. Both bindings stay unchanged. Verify the store type and complete private setup before connecting it.", "builtin shopifySandboxStoreEnsure", map[string]any{"siteId": id, "candidateRef": ref, "domain": domain})
	return []string{"registerTestStore", ref, domain, siteText(run, "id"), rowTime(run, "createdAt").UTC().Format(time.RFC3339Nano), rowTime(source, "createdAt").UTC().Format(time.RFC3339Nano)}
}

func registeredSandboxStore(fields map[string]any, rows []map[string]any) bool {
	domain := siteText(fields, "domain")
	return domain != "" && len(rows) == 1 && rows[0]["reason"] == "ok" && rows[0]["shopDomain"] == domain && rows[0]["storeId"] == strings.TrimSuffix(domain, ".myshopify.com")
}

func (v *operationPage) connectionSetup(label string, site, store map[string]any) []string {
	status, version := storefront.ConnectionSetup(store)
	v.fact(label+" connection", status)
	v.fact(label+" API", version)
	key := "bundleRef"
	if label == "Sandbox" {
		key = "candidateRef"
	}
	if _, ok := sites.BundlePrefix(siteText(site, "id"), siteText(site, key)); !ok {
		note := "Publish a reviewed version before serving visitors."
		if label == "Sandbox" {
			note = "Stage a build or restore the sandbox from Production and sandbox."
		}
		v.fact(label+" version", note)
	}
	return []string{label, siteText(store, "id"), siteText(store, "domain"), status, version, rowTime(store, "createdAt").UTC().Format(time.RFC3339Nano)}
}
