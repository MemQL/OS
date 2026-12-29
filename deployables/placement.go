package deployables

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/pipelines"
)

func (r inventoryReader) canPlace() bool { return r.placing() == nil }

// placing is nil for whoever may place a repository as a website. Where places decide that
// takes two permissions, and the refusal names the one that is missing.
func (r inventoryReader) placing() (err error) {
	discovery.ByPlace(func() bool {
		if !r.canRegister() || !r.preview || !r.can(partPrefix+"deploy") || !r.can(partPrefix+"preview") {
			err = inventoryDenied
		}
		return err == nil
	}, func() bool {
		switch {
		case os.Getenv("MEMQL_GENERATED_CHANGES") != "on" || r.can == nil:
			err = inventoryDenied
		case !r.preview:
			err = discovery.NotPermitted("deployables/build")
		case !r.pipelineReader || !r.can("app:pipelines/repositories"):
			err = discovery.NotPermitted("pipelines/connect")
		}
		return err == nil
	})
	return err
}

// A package can precede every website in the account. Keep this review
// separate from website reads and derive every destination on the server.
func (r inventoryReader) placement(ctx context.Context, account string, args map[string]any) (*operationPage, error) {
	actor, err := auth.RequirePersonSession(ctx)
	if err != nil {
		return nil, inventoryDenied
	}
	// Where places decide, whoever may only connect a repository has the half about its connection.
	placing := r.placing()
	if placing != nil && (discovery.NeedsDataRight() || !r.canRegister()) {
		return nil, placing
	}
	for k, x := range args {
		switch k {
		case "accountId", "selection", "operation", "revision":
			if s, ok := x.(string); !ok || s == "" {
				return nil, memql.ErrInvalidArgument
			}
		default:
			return nil, memql.ErrInvalidArgument
		}
	}
	if name, _, _ := strings.Cut(siteText(args, "operation"), "."); placing != nil && name != "" && pageParts["sourceConnection"].changes[name] == nil {
		return nil, placing
	}
	key := siteText(args, "selection")
	v := &operationPage{ID: "placements", Section: "placements", Host: "Package placements", changes: map[string]operation{}, Facts: []inventoryRecord{}, Records: []inventoryRecord{}, Links: []inventoryRecord{}}
	rev := []any{actor, account, key}
	if key == "" {
		rows, err := r.ofRepository(auth.ContextWithInternalOrigin(ctx), "placementSources", map[string]any{"accountId": account})
		if err != nil {
			return nil, err
		}
		if len(rows) > 100 {
			return nil, inventoryDenied
		}
		for _, s := range rows {
			id, ok := strings.CutPrefix(siteText(s, "id"), "v1:deployables:package:")
			if !ok || s["sourceKind"] != "repo" || s["status"] != "active" || s["accountId"] != account {
				return nil, inventoryDenied
			}
			ended, manual := siteText(s, "connectionEnded") != "", s["autoDeploy"] == false
			if !inventoryID.MatchString(id) || !manual && !ended {
				continue
			}
			_, theirs := pipelines.ReviewSourceTracking(ctx, s, actor)
			_, connects := r.connectionReview(ctx, nil, s)
			switch {
			case connects && ended:
				v.Records = append(v.Records, inventoryRecord{id, id, "Connect this repository again"})
			case theirs && manual && placing == nil:
				v.Records = append(v.Records, inventoryRecord{id, id, "Review private sandbox placements"})
			case connects:
				v.Records = append(v.Records, inventoryRecord{id, id, "Review its connection"})
			}
		}
		if len(v.Records) == 0 {
			v.fact("Getting started", "Add a repository first. Active repositories that you look after appear here while automatic builds are off, and those that you can connect again.")
		}
		if len(rows) == 100 {
			v.fact("Scope", "Showing up to 100 recent repositories.")
		}
	} else {
		if !inventoryID.MatchString(key) {
			return nil, inventoryDenied
		}
		pkg := "v1:deployables:package:" + key
		rows, err := r.ofRepository(ctx, "packageById", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, err
		}
		if len(rows) != 1 || rows[0]["id"] != pkg || rows[0]["accountId"] != account || rows[0]["status"] != "active" {
			return nil, inventoryDenied
		}
		source := rows[0]
		tracking, places := pipelines.ReviewSourceTracking(ctx, source, actor)
		places = places && placing == nil && source["autoDeploy"] == false // what builds by itself is not placed by hand
		_, connects := r.connectionReview(ctx, nil, source)
		if !places && !connects {
			return nil, inventoryDenied
		}
		v.Host = key
		rev = append(rev, rowTime(source, "createdAt").UTC().Format(time.RFC3339Nano))
		// Connection reviews also contribute their version to this page.
		if connects {
			connection, err := populateConnection(ctx, &r, v, source)
			if err != nil {
				return nil, err
			}
			rev = append(rev, connection)
		}
		if !places { // They connect it, and no more.
			return v.reviewed(rev)
		}
		runs, err := r.read(ctx, "packageDeployments", map[string]any{"packageId": pkg})
		if err != nil {
			return nil, err
		}
		busy, err := tracking.Busy(runs)
		if err != nil {
			return nil, err
		}
		if len(runs) > 0 {
			latest := runs[0]
			v.fact("Latest attempt", siteText(latest, "status"))
			rev = append(rev, latest["id"], latest["status"], rowTime(latest, "createdAt").UTC().Format(time.RFC3339Nano))
		}
		if !busy && siteText(source, "connectionEnded") != "" {
			v.fact("Placement", "Connect the repository again first.")
		} else if !busy {
			v.change(source, "analyze", "Analyze package", "Read the latest revision and prepare a placement review. No website is created or published.", "builtin packageDeploy", map[string]any{"packageId": pkg})
		} else if runs[0]["status"] == "awaiting_confirm" {
			other, err := tracking.Busy(runs[1:])
			if err != nil || other {
				return nil, inventoryDenied
			}
			run := runs[0]
			review, ok := pipelines.ReviewManualAnalysis(ctx, source, run, actor)
			if !ok {
				return nil, inventoryDenied
			}
			v.fact("Source revision", review.Revision)
			if tracking.Allows("checkSource", busy) {
				v.change(source, "checkSource", "Check upstream revision", "Check the repository again before cancelling a pending analysis. No build or publication runs.", "", map[string]any{"tracking": tracking})
			}
			rev = append(rev, review.Revision, review.Upstream)
			if stale, ok := pipelines.ReviewStaleAnalysis(source, run); ok {
				v.discardAction(source, stale)
			} else {
				if review.Current() {
					v.change(source, "cancelAnalysis", "Cancel pending analysis", "Cancel this analysis if the branch still matches. Existing placements stay unchanged.", "", map[string]any{"review": review})
				}
				existing, err := r.read(ctx, "sitesForPackage", map[string]any{"packageId": pkg})
				if err != nil {
					return nil, err
				}
				if !v.initialPlacements(source, run, existing) {
					v.fact("Placement", "Cannot verify the destinations. Check the manifest, package activity and existing websites.")
				}
				rev = append(rev, run["report"], existing)
			}
		} else {
			v.fact("Placement", "Wait for the current package operation to finish, then refresh.")
		}
	}
	return v.reviewed(rev)
}

// reviewed is the page with the revision of everything that it was made from.
func (v *operationPage) reviewed(rev []any) (*operationPage, error) {
	b, err := json.Marshal([]any{rev, v.Records})
	if err != nil {
		return nil, err
	}
	v.Revision = fmt.Sprintf("%x", sha256.Sum256(b))
	return v, nil
}

// A partial run must mark every other entry skipped, including any sibling
// that already has a destination. No custom domain or store is attached.
func (v *operationPage) initialPlacements(source, run map[string]any, existing []map[string]any) bool {
	pkg, account := siteText(source, "id"), siteText(source, "accountId")
	report, _ := run["report"].(map[string]any)
	raw, _ := report["deployables"].([]any)
	if report["ok"] != true || len(raw) == 0 || len(raw) > 8 {
		return false
	}
	placed := map[string]map[string]any{}
	hosts := map[string]bool{}
	for _, s := range existing {
		name, host := siteText(s, "packageDeployableName"), siteText(s, "hostname")
		key, ok := strings.CutPrefix(siteText(s, "id"), sites.SiteConcept+":")
		if !ok || !inventoryID.MatchString(key) || s["packageId"] != pkg || s["accountId"] != account || placed[name] != nil || name == "" || reviewedSite(s) == "" || validateGeneratedHost(host, siteDomain()) != nil || hosts[host] {
			return false
		}
		placed[name] = s
		hosts[host] = true
	}
	var names, newNames []string
	destinations := map[string]string{}
	kinds := map[string]string{}
	for _, entry := range raw {
		item, _ := entry.(map[string]any)
		name, kind := siteText(item, "name"), siteText(item, "kind")
		if !inventoryID.MatchString(name) || kinds[name] != "" || item["problem"] != nil {
			return false
		}
		switch kind {
		case packages.KindStatic, packages.KindStorefront, packages.KindSPA:
		default:
			return false
		}
		names = append(names, name)
		kinds[name] = kind
		if s := placed[name]; s != nil {
			if s["kind"] != kind {
				return false
			}
			continue
		}
		deployment, _ := item["deployment"].(map[string]any)
		slug := siteText(deployment, "slug")
		if slug == "" {
			key := sha256.Sum256([]byte(pkg + "\x00" + name))
			slug = fmt.Sprintf("app-%x", key[:8])
		}
		host := slug + "." + siteDomain()
		if hosts[host] || validateGeneratedHost(host, siteDomain()) != nil {
			return false
		}
		destinations[name] = host
		hosts[host] = true
		newNames = append(newNames, name)
	}
	if len(newNames) == 0 {
		v.fact("Placement", "All apps already have websites. Review staging in Versions and builds.")
		return true
	}
	for _, name := range names {
		if host := destinations[name]; host != "" {
			v.fact(name, kinds[name]+" · "+host+" · New private sandbox")
		} else {
			v.fact(name, "Existing website · Skipped")
		}
	}
	v.fact("Store connections", "New storefronts start unbound. Choose stores separately after staging.")
	add := func(action, label, only string) {
		places := map[string]any{}
		var notes []string
		for _, name := range names {
			host := destinations[name]
			if host == "" || only != "" && only != name {
				places[name] = map[string]any{"skip": true}
				continue
			}
			notes = append(notes, name+" → "+host)
			places[name] = map[string]any{"hostname": host, "accountId": account, "target": "candidate", "reviewedSite": "absent"}
		}
		note := "Build revision " + siteText(run, "sourceVersion") + " and stage private drafts for " + strings.Join(notes, " · ") + ". No public release, store connection or change to existing websites."
		if len(notes) > 1 {
			note += " A failure can leave some drafts created."
		}
		if only != "" {
			note += " To place other apps, analyze again."
		}
		v.change(source, action, label, note, "builtin packageDeploy", map[string]any{"packageId": pkg, "deploymentId": run["id"], "confirm": true, "placements": places})
	}
	if len(newNames) == 1 {
		add("build", "Create private sandbox", "")
	} else {
		add("build", "Create all missing sandboxes", "")
		for i, name := range newNames {
			add(fmt.Sprintf("place.%d", i+1), "Place only "+name, name)
		}
	}
	return true
}
