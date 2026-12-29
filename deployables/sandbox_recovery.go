package deployables

import (
	"context"
	"path"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/deployables/storefront"
	"github.com/MemQL/OS/discovery"
)

// Only the private candidate changes. Use the current production pointer
// or a successful result for precisely this site, never a client-supplied ref.
func (r inventoryReader) recoverCandidate(ctx context.Context, v *operationPage, s, run, outcome map[string]any, ref string) []string {
	id, host := siteText(s, "id"), siteText(s, "hostname")
	prefix, ok := sites.BundlePrefix(id, ref)
	if !ok || !r.preview || r.can == nil || !r.can(partPrefix+"preview") || validateGeneratedHost(host, siteDomain()) != nil || sites.SandboxHost(host) == "" {
		return nil
	}
	switch s["status"] {
	case "live", "disabled", "draft":
	default:
		return nil
	}
	staged := siteText(s, "candidateRef")
	effect := "Set the empty sandbox to " + path.Base(prefix)
	if staged != "" {
		prior, ok := sites.BundlePrefix(id, staged)
		if !ok || prior == prefix {
			return nil
		}
		effect = "Replace the private candidate " + path.Base(prior) + " with " + path.Base(prefix)
	}
	action, label := "recoverSandbox", "Restore sandbox from production"
	if run != nil {
		if !r.can(partPrefix+"deploy") || run["status"] != "succeeded" || run["accountId"] != s["accountId"] || run["packageId"] != s["packageId"] || rowTime(run, "createdAt").IsZero() ||
			outcome["siteId"] != id || outcome["refusal"] != nil || outcome["skipped"] == true || outcome["status"] == "skipped" || siteText(s, "packageDeployableName") == "" || outcome["name"] != s["packageDeployableName"] ||
			outcome["accountId"] != nil && outcome["accountId"] != s["accountId"] || outcome["hostname"] != nil && outcome["hostname"] != host || outcome["version"] != nil && outcome["version"] != path.Base(prefix) {
			return nil
		}
		action, label = "recoverBuild", "Stage this build in sandbox"
	} else if ref != siteText(s, "bundleRef") {
		return nil
	}
	rev := []string{action, id, host, staged, ref, siteText(s, "bundleRef"), siteText(s, "status")}
	store := ""
	if s["kind"] == packages.KindStorefront {
		binding, valid := s["previewBinding"].(map[string]any)
		if !valid && s["previewBinding"] != nil {
			return nil
		}
		key := memql.BareShortId(siteText(binding, "storeId"))
		if key == "" {
			store = " The sandbox has no store connection."
		} else {
			// The store stays as it is, so where places decide it takes no permission of its own.
			// It is checked all the same, and only whoever has that permission is told its name.
			told := r.can(partPrefix + "store")
			if !inventoryID.MatchString(key) || !told && discovery.NeedsDataRight() {
				return nil
			}
			stores, err := asInstanceByPlace(ctx, "store")
			if err != nil {
				return nil
			}
			rows, err := r.read(stores, "storeById", map[string]any{"storeId": key})
			if err != nil || len(rows) != 1 || !sameSiteID(siteText(rows[0], "id"), key) || !storefront.StoreInAccount(s, rows[0]) || siteText(rows[0], "domain") == "" {
				return nil
			}
			if store = " The store of the sandbox is checked."; told {
				store = " Sandbox store · " + storeLabel(memql.BareShortId(siteText(s, "accountId")), key, rows[0]) + "."
			}
			rev = append(rev, key, store, rowTime(rows[0], "createdAt").UTC().Format(time.RFC3339Nano))
		}
	}
	note := effect + " on " + sites.SandboxHost(host) + ". Production, settings and store connections stay unchanged." + store
	v.change(s, action, label, note, "mutation setSiteCandidate", map[string]any{"siteId": id, "candidateRef": ref})
	return rev
}

// The serving node needs the immutable entry file even for a build still
// listed in history. Fail closed before dropping an existing candidate.
func (cmd operation) recoverable(ctx context.Context, p *publisher) bool {
	prefix, ok := sites.BundlePrefix(cmd.id, siteText(cmd.fields, "candidateRef"))
	if !ok || p == nil || p.readBundle == nil {
		return false
	}
	_, err := p.readBundle(ctx, prefix+"index.html", packages.DefaultMaxFileBytes)
	return err == nil
}
