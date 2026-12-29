package deployables

// repository_ticks_test.go -- what the pages about a repository show and offer where places
// decide. Whoever has "Connect a repository" gets it of every repository, and whoever added one
// has nothing by that.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

const (
	commitNow       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	repositoryOfWeb = "v1:deployables:package:shop"
)

// repositoryPages is an instance with a website that is built from a repository of somebody else,
// and with a repository that has no website.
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
		[]discoverytest.Row{repository("shop", "former"), repository("alone", "connects"), repository("placed", "places"),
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
	if len(records) != 1 || list["canRegister"] != true {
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

// A repository without a website is connected by whoever has that permission alone. They get
// nothing there of placing it, of its builds or of what is in it. They add one, too.
func TestARepositoryWithoutAWebsiteIsConnectedByThePermission(t *testing.T) {
	ask := repositoryPages(t)
	list, err := ask("connects", "placement", nil)
	if err != nil || !slices.Contains(recordsOf(list), "alone") {
		t.Fatalf("they get %v, %v", list, err)
	}
	if said, _ := json.Marshal(list); strings.Contains(string(said), "private sandbox") {
		t.Errorf("the list offers them placements: %s", said)
	}
	page, err := ask("connects", "placement", map[string]any{"selection": "alone"})
	if err != nil {
		t.Fatal(err)
	}
	if ids := recordsOf(page); !slices.Equal(ids, []string{"checkConnection"}) {
		t.Errorf("they are offered %v", ids)
	}
	facts, _ := page["facts"].([]any)
	for _, fact := range facts {
		if label := siteText(fact.(map[string]any), "label"); label == "Placement" || label == "Latest attempt" || label == "Source revision" {
			t.Errorf("they are told %v", fact)
		}
	}
	for operation, missing := range map[string]string{"analyze": "Build and try", "build": "Build and try", "place.1": "Build and try", "checkConnection": "", "setConnection.1": ""} {
		_, err := ask("connects", "placement", map[string]any{"selection": "alone", "operation": operation, "revision": "r"})
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || strings.Contains(err.Error(), "permission") != (missing != "") || !strings.Contains(err.Error(), missing) {
			t.Errorf("%s: %v", operation, err)
		}
	}
	form, err := ask("connects", "source", nil)
	if err != nil || form["canConnect"] != true || form["canPlace"] != nil || fmt.Sprint(form["recent"]) != "[map[automatic:false id:alone]]" {
		t.Errorf("the form to add one: %v, %v", form, err)
	}
	if form, err := ask("places", "source", nil); err != nil || form["canPlace"] != true || fmt.Sprint(form["recent"]) != "[map[automatic:false id:placed]]" {
		t.Errorf("the form for whoever places one: %v, %v", form, err)
	}
	for _, method := range []string{"placement", "source"} {
		if _, err := ask("former", method, nil); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "Connect a repository") {
			t.Errorf("%s for whoever builds: %v", method, err)
		}
	}
}

// waitingRun is an instance with an analysis that waits to be confirmed.
type waitingRun struct{ *writtenDown }

func (w waitingRun) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	if strings.HasPrefix(call, "query packageDeploymentById") {
		return memql.NewResultWithOutput([]map[string]any{{"id": "v1:deployables:packageDeployment:r1", "packageId": "v1:deployables:package:p1", "accountId": self,
			"report": map[string]any{"deployables": []any{map[string]any{"name": "web"}}}}}), nil
	}
	return w.writtenDown.Execute(ctx, call)
}

var errBuildBegins = errors.New("a build begins")

// A run makes a website for whoever builds and connects repositories. That is asked before
// anything is built, and again before each website is made. A run that began by itself asks nobody.
func TestARunMakesAWebsiteWithBothPermissions(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	const pkg = "v1:deployables:package:p1"
	web, _ := anArchive()
	free := discoverytest.Instance(t, auth.RoleOwner, false, "").Hostnames()
	builds := func(context.Context, string, fs.FS, packages.DeployableReport) (map[string][]byte, error) {
		return nil, errBuildBegins
	}
	for _, places := range []bool{true, false} {
		undo := auth.SetPlacesDecide(places)
		for _, c := range []struct {
			ticks            []string
			automatic, there bool
			missing          string
		}{
			{ticks: []string{"pipelines/see", "pipelines/connect"}}, {missing: "Connect a repository"}, {there: true}, {automatic: true},
		} {
			standing := auth.Standing{Place: auth.PlaceMember, Ticks: append(c.ticks, "deployables/see", "deployables/build")}
			w := &writtenDown{}
			stage := siteStage{siteID: "v1:deployables:site:web", ref: "blob://sites/web/v1/", hostname: "web.apps.example", account: self, plan: packages.DeployableReport{Name: "web", Kind: packages.KindStatic}}
			if c.there {
				w.sites, stage.prior = []map[string]any{web}, web
			}
			p := &publisher{engine: w, names: free, build: builds, active: func(context.Context, string) error { return nil }, capable: func(_ context.Context, _, verb, part string) bool {
				if !places {
					return part != "app:pipelines/repositories"
				}
				return standing.Holds(verb, part)
			}}
			run := pipelines.Run{PackageID: pkg, AccountID: self, Automatic: c.automatic, Placements: map[string]any{"web": map[string]any{"hostname": "web.apps.example"}},
				Snapshot: &pipelines.Snapshot{Tree: fstest.MapFS{}, Report: &packages.Report{OK: true, Deployables: []packages.DeployableReport{stage.plan}}}}
			refused := places && c.missing != ""
			said := func(err error) bool {
				return errors.Is(err, memql.ErrCapabilityNotHeld) && strings.Contains(err.Error(), c.missing)
			}
			if _, err := p.publish(member(nil), run); refused != said(err) || !refused && !errors.Is(err, errBuildBegins) {
				t.Errorf("places %v, %v, automatic %v, there %v: before the build %v", places, c.ticks, c.automatic, c.there, err)
			}
			// A refusal leaves the analysis waiting.
			p.engine = waitingRun{w}
			if err := p.mayConfirm(member(nil), map[string]any{"deploymentId": "r1", "confirm": true}); !c.automatic && refused != said(err) || !refused && !c.automatic && err != nil {
				t.Errorf("places %v, %v, there %v: before it is taken up %v", places, c.ticks, c.there, err)
			}
			if err := p.mayConfirm(member(nil), map[string]any{"deploymentId": "r1", "confirm": true, "placements": map[string]any{"web": map[string]any{"skip": true}}}); err != nil {
				t.Errorf("places %v, %v: left out, and %v", places, c.ticks, err)
			}
			p.engine, w.calls = w, nil
			if _, err := p.stageAll(member(nil), run, []siteStage{stage}); refused != (err != nil) || refused && (!said(err) || w.calls != nil) {
				t.Errorf("places %v, %v, automatic %v, there %v: after the build %v, %q", places, c.ticks, c.automatic, c.there, err, w.calls)
			}
		}
		undo()
	}
}

// A page that goes on after a website that is gone begins again. What could not be read is told.
func TestTheListOfPartsBeginsAgainWhereAWebsiteIsGone(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	lost := errors.New("the database does not answer")
	for what, c := range map[string]struct {
		after string
		fails error
	}{"gone": {after: "gone"}, "no website": {after: "w001.example.test"}, "not read": {"gone", lost}} {
		p := &publisher{capable: func(_ context.Context, _, verb, resource string) bool {
			return auth.Standing{Place: auth.PlaceMember, Ticks: []string{"pipelines/see", "pipelines/connect"}}.Holds(verb, resource)
		}}
		r := inventoryReader{pipelineReader: true, canRead: true, can: func(part string) bool { return p.capable(t.Context(), self, auth.VerbExecute, part) }}
		var from []any
		r.read = func(_ context.Context, name string, args map[string]any) ([]map[string]any, error) {
			if name == "sitesForParts" {
				from = append(from, args["after"])
				return nil, nil
			}
			return nil, c.fails
		}
		_, err := p.listParts(discoverytest.CallOf("connects", auth.RoleMember, "self", nil), r, self, c.after)
		if !errors.Is(err, c.fails) || c.fails == nil && (len(from) != 1 || from[0] != "!") {
			t.Errorf("%s: %v, from %v", what, err, from)
		}
	}
}

// Whoever builds and connects no repository is told who checks one.
func TestAnAnalysisThatIsBehindSaysWhoChecksTheRepository(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const next = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	source := map[string]any{"id": repositoryOfWeb, "accountId": self, "status": "active", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
		"autoDeploy": false, "latestKnownVersion": next, "createdAt": "2026-10-08T15:00:00Z", "ownerUserId": "v1:identity:user:builds"}
	run := map[string]any{"id": "v1:deployables:packageDeployment:r1", "packageId": repositoryOfWeb, "accountId": self, "status": "awaiting_confirm", "automatic": false,
		"sourceVersion": commitNow, "createdAt": "2026-10-08T14:00:00Z", "report": map[string]any{"sourceVersion": commitNow}, "snapshotArtifactId": "blob://packages/snapshots/" + repositoryOfWeb + "/" + commitNow + ".tar.gz"}
	for _, c := range []struct{ places, connects, somebody bool }{{true, false, true}, {true, true, false}, {false, true, false}} {
		undo := auth.SetPlacesDecide(c.places)
		r := inventoryReader{pipelineReader: c.connects, can: func(part string) bool { return part == partPrefix+"deploy" || c.connects }}
		v := &operationPage{changes: map[string]operation{}}
		r.cancelAnalysisReview(discoverytest.CallOf("builds", auth.RoleMember, "self", nil), v, map[string]any{"id": "v1:deployables:site:web", "status": "live", "createdAt": "2026-10-08T14:00:00Z"}, source, run)
		if len(v.Facts) != 1 || strings.Contains(v.Facts[0].Note, "somebody who may connect repositories") != c.somebody {
			t.Errorf("places %v, connects %v: %v", c.places, c.connects, v.Facts)
		}
		undo()
	}
}
