package deployables

// repository_ticks_test.go -- what the pages about a repository show and offer where places
// decide. Whoever has "Connect a repository" gets it of every repository, and whoever added one
// has nothing by that.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

const (
	commitNow       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	repositoryOfWeb = "v1:deployables:package:shop"
)

// repositoryPages is an instance with a website that is built from a repository of somebody else.
// ask is a call of somebody.
func repositoryPages(t *testing.T) (ask func(who, method string, args map[string]any) (map[string]any, error)) {
	t.Helper()
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	repository := func(id, adder string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:deployables:package", ID: id, Fields: map[string]any{"accountId": self, "name": id, "sourceKind": "repo", "repoUrl": "https://github.com/example/" + id,
			"repoRef": "main", "latestKnownVersion": commitNow, "autoDeploy": false, "status": "active", "ownerUserId": "v1:identity:user:" + adder}}
	}
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("connects", auth.PlaceMember, "pipelines/see", "pipelines/connect"),
		discoverytest.OnTheTeam("places", auth.PlaceMember, "pipelines/see", "pipelines/connect", "deployables/see", "deployables/build"),
		discoverytest.OnTheTeam("former", auth.PlaceMember, "pipelines/see", "deployables/see", "deployables/build"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		[]discoverytest.Row{repository("shop", "former"),
			{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{"accountId": self, "packageId": repositoryOfWeb, "hostname": "web.example.test", "kind": "static", "status": "live"}}})...)
	p := &publisher{engine: engine, capable: engine.OrganizationCapable}
	return func(who, method string, args map[string]any) (map[string]any, error) {
		role := auth.RoleMember
		if who == "manages" {
			role = auth.RoleManager
		}
		all := map[string]any{"accountId": "self"}
		for k, v := range args {
			all[k] = v
		}
		return answer(discoverytest.CallOf(who, role, "self", nil), p, method, all)
	}
}

func recordsOf(page map[string]any) (ids []string) {
	records, _ := page["records"].([]any)
	for _, r := range records {
		record, _ := r.(map[string]any)
		ids = append(ids, siteText(record, "id"))
	}
	return ids
}

func TestThePagesOfARepositoryGoByThePermissionToConnect(t *testing.T) {
	ask := repositoryPages(t)
	section := func(who, name string) ([]string, error) {
		page, err := ask(who, "section", map[string]any{"siteId": "web", "section": name})
		return recordsOf(page), err
	}
	for _, who := range []string{"connects", "places", "manages"} {
		if ids, err := section(who, "tracking"); err != nil || !slices.Contains(ids, "checkSource") || !slices.Contains(ids, "archiveSource") || !slices.Contains(ids, "automation") {
			t.Errorf("tracking for %s: %v, %v", who, ids, err)
		}
		if ids, err := section(who, "sourceConnection"); err != nil || !slices.Contains(ids, "checkConnection") {
			t.Errorf("the connection for %s: %v, %v", who, ids, err)
		}
	}
	for _, name := range []string{"tracking", "sourceConnection"} {
		if _, err := section("former", name); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "Connect a repository") {
			t.Errorf("%s for whoever added it: %v", name, err)
		}
	}
	for who, offered := range map[string]bool{"places": true, "manages": true, "former": false} {
		if ids, err := section(who, "source"); err != nil || slices.Contains(ids, "automation") != offered {
			t.Errorf("the source for %s: %v, %v", who, ids, err)
		}
		details, err := ask(who, "details", map[string]any{"siteId": "web"})
		sections, _ := details["sections"].([]any)
		if err != nil || slices.Contains(sections, any("tracking")) != offered || slices.Contains(sections, any("sourceConnection")) != offered {
			t.Errorf("the website for %s: %v, %v", who, sections, err)
		}
		list, err := ask(who, "inventory", nil)
		if err != nil || (list["canRegister"] == true) != offered {
			t.Errorf("%s may add a repository: %v, %v", who, list["canRegister"], err)
		}
		placements, err := ask(who, "placement", nil)
		if (err == nil) != offered || offered && !slices.Contains(recordsOf(placements), "shop") {
			t.Errorf("the repositories for %s: %v, %v", who, placements, err)
		}
	}
}

// Whoever has the permission alone sees no websites, and gets a list of those with a repository.
func TestWhoeverConnectsRepositoriesGetsTheirWebsites(t *testing.T) {
	ask := repositoryPages(t)
	list, err := ask("connects", "inventory", nil)
	if err != nil {
		t.Fatal(err)
	}
	records, _ := list["records"].([]any)
	if len(records) != 1 {
		t.Fatalf("they get %v", list)
	}
	record, _ := records[0].(map[string]any)
	sections, _ := record["sections"].([]any)
	if record["id"] != "web" || !slices.Equal(sections, []any{"tracking", "sourceConnection"}) {
		t.Errorf("they get %v", record)
	}
	for _, change := range []string{"checkSource", "automation"} {
		// They may make it. This one was reviewed at another state of the page.
		_, err := ask("connects", "change", map[string]any{"siteId": "web", "section": "tracking", "operation": change, "revision": "r"})
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || strings.Contains(err.Error(), "permission") {
			t.Errorf("%s: %v", change, err)
		}
	}
}

// Whoever builds a website ends an analysis that waits, as they begin one.
func TestAnAnalysisIsEndedByWhoeverBuilds(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	source := map[string]any{"id": repositoryOfWeb, "accountId": self, "status": "active", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
		"autoDeploy": false, "latestKnownVersion": commitNow, "createdAt": "2026-10-08T15:00:00Z", "ownerUserId": "v1:identity:user:somebody"}
	run := map[string]any{"id": "v1:deployables:packageDeployment:r1", "packageId": repositoryOfWeb, "accountId": self, "status": "awaiting_confirm", "automatic": false,
		"sourceVersion": commitNow, "createdAt": "2026-10-08T14:00:00Z", "report": map[string]any{"sourceVersion": commitNow}, "snapshotArtifactId": "blob://packages/snapshots/" + repositoryOfWeb + "/" + commitNow + ".tar.gz"}
	may := ticked("build")
	r := inventoryReader{can: func(part string) bool { return may(context.Background(), self, auth.VerbExecute, part) }}
	v := &operationPage{changes: map[string]operation{}}
	r.cancelAnalysisReview(discoverytest.CallOf("builds", auth.RoleMember, "self", nil), v, map[string]any{"id": "v1:deployables:site:web", "status": "live", "createdAt": "2026-10-08T14:00:00Z"}, source, run)
	if _, ok := v.changes["cancelAnalysis"]; !ok {
		t.Errorf("it is not offered: %v", v.Facts)
	}
}

// The list of whoever has only a part reads the repositories of a page of websites together, and
// asks what they may do once.
func TestTheListOfPartsReadsAPageAtATime(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	const websites = 60
	list := func(built int) (reads []string, asked int) {
		p := &publisher{capable: func(_ context.Context, _, verb, resource string) bool {
			asked++
			return auth.Standing{Place: auth.PlaceMember, Ticks: []string{"pipelines/see", "pipelines/connect"}}.Holds(verb, resource)
		}}
		r := inventoryReader{pipelineReader: true, canRead: true, can: func(part string) bool { return p.capable(t.Context(), self, auth.VerbExecute, part) }}
		r.read = func(_ context.Context, name string, args map[string]any) (rows []map[string]any, _ error) {
			reads = append(reads, name)
			if name == "packagesForParts" {
				for _, id := range args["packageIds"].([]string) {
					rows = append(rows, map[string]any{"id": id, "accountId": self, "sourceKind": "repo", "status": "active", "repoUrl": "https://github.com/example/shop",
						"autoDeploy": false, "createdAt": "2026-10-08T14:00:00Z", "ownerUserId": "v1:identity:user:somebody"})
				}
				return rows, nil
			}
			for i := range websites {
				host := fmt.Sprintf("w%03d.example.test", i)
				if host <= siteText(args, "after") || len(rows) == 51 {
					continue
				}
				site := map[string]any{"id": fmt.Sprintf("v1:deployables:site:s%03d", i), "accountId": self, "hostname": host, "status": "live"}
				if i < built {
					site["packageId"] = fmt.Sprintf("v1:deployables:package:p%03d", i)
				}
				rows = append(rows, site)
			}
			return rows, nil
		}
		page, err := p.listParts(discoverytest.CallOf("connects", auth.RoleMember, "self", nil), r, self, "")
		if err != nil || len(page.Records) != min(built, 50) {
			t.Fatalf("%d of %d websites: %v", len(page.Records), built, err)
		}
		return reads, asked
	}
	reads, asked := list(50)
	if !slices.Equal(reads, []string{"sitesForParts", "packagesForParts"}) {
		t.Errorf("a page of 50 is read by %v", reads)
	}
	if _, few := list(1); asked != few {
		t.Errorf("for 50 websites it is asked %d times what they may do, and for one %d times", asked, few)
	}
}
