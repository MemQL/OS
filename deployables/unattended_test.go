package deployables

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

// writtenDown keeps what it is asked to do, and knows some stores and websites.
type writtenDown struct {
	memql.IntegrationEngineAccess
	stores, sites []map[string]any
	calls         []string
}

func (w *writtenDown) Execute(_ context.Context, call string) (*memql.ExecuteResult, error) {
	w.calls = append(w.calls, call)
	if strings.HasPrefix(call, "query storeByDomain") {
		return memql.NewResultWithOutput(slices.Clone(w.stores)), nil
	}
	if strings.HasPrefix(call, "query sitesForPackage") {
		return memql.NewResultWithOutput(slices.Clone(w.sites)), nil
	}
	return nil, nil
}

// A run that began by itself is the instance's own. A website that it makes is on the record of
// whoever added the source. One that a person's run makes is on that person's, whom the row's own
// stamp names.
func TestAWebsiteOfAnAutomaticRunIsOnTheRecordOfWhoeverAddedTheSource(t *testing.T) {
	stage := siteStage{siteID: "v1:deployables:site:new", ref: "blob://sites/new/v1/", hostname: "new.example.test", account: "v1:accounts:account:self", plan: packages.DeployableReport{Name: "web", Kind: packages.KindStatic}}
	for automatic, names := range map[bool]bool{true: true, false: false} {
		w := &writtenDown{}
		run := pipelines.Run{PackageID: "v1:deployables:package:p1", Owner: "v1:identity:user:adder", Automatic: automatic}
		if err := (&publisher{engine: w}).stage(t.Context(), run, stage); err != nil || len(w.calls) != 1 {
			t.Fatal(err, w.calls)
		}
		if strings.Contains(w.calls[0], `ownerUserId: "v1:identity:user:adder"`) != names {
			t.Errorf("automatic %v: %s", automatic, w.calls[0])
		}
	}
}

// The instance stages a version and nothing more. It never shows one to a website's visitors, whatever
// asks it to.
func TestTheInstanceStagesAndDoesNotPublish(t *testing.T) {
	discoverytest.BothWays(t, testTheInstanceStagesAndDoesNotPublish)
}

func testTheInstanceStagesAndDoesNotPublish(t *testing.T) {
	instance, err := memql.ContextAsInstance(t.Context(), "system:pipelines:poll")
	if err != nil {
		t.Fatal(err)
	}
	person := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: "u1", Role: auth.RoleDeveloper})
	for mutation, stages := range map[string]bool{"stagePackageSite": true, "setSiteCandidate": true, "stagePackageSiteWithPreviewStore": true, "promoteSiteCandidate": false, "updateSiteStatus": false, "bindSiteStore": false} {
		w := &writtenDown{}
		p := &publisher{engine: w}
		if err := p.write(instance, mutation, map[string]any{"siteId": "one"}); (err == nil) != stages || (len(w.calls) == 1) != stages || !stages && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v, after %q", mutation, err, w.calls)
		}
		if err := p.write(person, mutation, map[string]any{"siteId": "one"}); err != nil {
			t.Errorf("a person's %s: %v", mutation, err)
		}
	}
}

// The instance sees the stores of every account. A manifest still finds one of the website's own
// account alone, and whoever reads the run is not told of any other.
func TestAManifestFindsAStoreOfItsOwnAccountAlone(t *testing.T) {
	const own, client = "v1:accounts:account:self", "v1:accounts:account:client"
	store := func(id, account string, deleted bool) map[string]any {
		return map[string]any{"id": "v1:deployables:store:" + id, "accountId": account, "deleted": deleted}
	}
	for what, c := range map[string]struct {
		stores []map[string]any
		want   string
	}{
		"its own":                    {[]map[string]any{store("a", own, false)}, "a"},
		"one of another account":     {[]map[string]any{store("b", client, false)}, ""},
		"its own beside another one": {[]map[string]any{store("b", client, false), store("a", own, false)}, "a"},
		"its own, which is deleted":  {[]map[string]any{store("a", own, true)}, ""},
		"two of its own":             {[]map[string]any{store("a", own, false), store("c", own, false)}, ""},
		"none":                       {nil, ""},
	} {
		p := &publisher{engine: &writtenDown{stores: c.stores}, capable: func(context.Context, string, string, string) bool { return true }}
		binding, note, err := p.storeBinding(t.Context(), own, &packages.ManifestBinding{Store: "shop.example.test"})
		if err != nil || siteText(binding, "storeId") != c.want || (note == "") != (c.want != "") {
			t.Errorf("%s: %v, %q, %v", what, binding, note, err)
		}
	}
}

// A run that began by itself asks nobody's right. It stages while the organization that its website is
// in is active, which need not be the one of its source. Where it goes on it stops here at the next
// thing, the list of web addresses, which a test has none of.
func TestAnAutomaticRunStagesInAnActiveOrganizationAlone(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "example.test")
	const pkg, own, client = "v1:deployables:package:p1", "v1:accounts:account:self", "v1:accounts:account:client"
	closed := errors.New("closed")
	for website, stops := range map[string]bool{own: false, client: true} {
		p := &publisher{
			engine: &writtenDown{sites: []map[string]any{{"id": "v1:deployables:site:web", "packageId": pkg, "packageDeployableName": "web", "kind": packages.KindStatic, "accountId": website, "hostname": "web.example.test", "status": "live"}}},
			active: func(_ context.Context, account string) error {
				if account == client {
					return closed
				}
				return nil
			},
			capable: func(_ context.Context, account, verb, part string) bool {
				t.Errorf("the right to %s %s in %s is asked", verb, part, account)
				return true
			},
		}
		run := pipelines.Run{PackageID: pkg, AccountID: own, Automatic: true, Snapshot: &pipelines.Snapshot{Tree: fstest.MapFS{}, Report: &packages.Report{OK: true, Deployables: []packages.DeployableReport{{Name: "web", Kind: packages.KindStatic}}}}}
		if _, err := p.publish(t.Context(), run); err == nil || errors.Is(err, closed) != stops {
			t.Errorf("a website in %s: %v", website, err)
		}
	}
}

// Builds take a while. So before its versions are staged a run is asked once more, for its source and
// for each website: one that began by itself whether their organization is still active, and one of a
// person whether they still may.
func TestARunIsAskedAgainOnceItsVersionsAreBuilt(t *testing.T) {
	const source, own, client = "v1:accounts:account:source", "v1:accounts:account:self", "v1:accounts:account:client"
	stages := func() []siteStage {
		var all []siteStage
		for name, account := range map[string]string{"own": own, "client": client} {
			all = append(all, siteStage{siteID: "v1:deployables:site:" + name, ref: "blob://sites/" + name + "/v1/", hostname: name + ".example.test", account: account,
				prior: map[string]any{"id": "v1:deployables:site:" + name}, plan: packages.DeployableReport{Name: name, Kind: packages.KindStatic}})
		}
		slices.SortFunc(all, func(a, b siteStage) int { return strings.Compare(b.siteID, a.siteID) })
		return all
	}
	closed := errors.New("closed")
	for _, automatic := range []bool{true, false} {
		for ended, staged := range map[string]int{"": 2, client: 1, own: 0, source: 0} {
			w := &writtenDown{}
			p := &publisher{engine: w,
				active: func(_ context.Context, account string) error {
					if !automatic {
						t.Error("a person's run asks whether an organization is active")
					}
					if account == ended {
						return closed
					}
					return nil
				},
				capable: func(_ context.Context, account, _, _ string) bool {
					if automatic {
						t.Error("a run that began by itself asks for somebody's right")
					}
					return account != ended
				},
			}
			want := closed
			if !automatic {
				want = memql.ErrCapabilityNotHeld
			}
			run := pipelines.Run{PackageID: "v1:deployables:package:p1", AccountID: source, Automatic: automatic}
			if _, err := p.stageAll(t.Context(), run, stages()); (err == nil) != (ended == "") || err != nil && !errors.Is(err, want) || len(w.calls) != staged {
				t.Errorf("automatic %v, ended in %q: %v, after %q", automatic, ended, err, w.calls)
			}
		}
	}
	// Where a website is, its person needs both rights. For the source the first is enough.
	for _, c := range []struct {
		account, right string
		staged         int
	}{{client, "deploy", 1}, {client, "preview", 1}, {source, "deploy", 0}, {source, "preview", 2}} {
		w := &writtenDown{}
		p := &publisher{engine: w, capable: func(_ context.Context, account, _, part string) bool {
			return account != c.account || part != partPrefix+c.right
		}}
		if _, err := p.stageAll(t.Context(), pipelines.Run{AccountID: source}, stages()); (err == nil) != (c.staged == 2) || len(w.calls) != c.staged {
			t.Errorf("without the right to %s in %s: %v, after %q", c.right, c.account, err, w.calls)
		}
	}
}

// unusedLink is a database that knows one link for a review, which nobody has used yet.
type unusedLink struct{ reviewDB }

func (l unusedLink) Connect(context.Context) (driver.Conn, error) { return l, nil }
func (l unusedLink) Begin() (driver.Tx, error)                    { return l, nil }
func (unusedLink) Commit() error                                  { return nil }
func (unusedLink) Rollback() error                                { return nil }
func (unusedLink) Prepare(query string) (driver.Stmt, error) {
	if strings.HasPrefix(query, "SELECT i.state='pending'") {
		return &reviewDB{}, nil // no invitation of this link is in doubt
	}
	return &reviewDB{[][]driver.Value{{"", true, false}}}, nil
}

// asRegistered runs a call for visitors with the handler that it is registered with, and hands nobody
// its rows, as the engine does.
type asRegistered struct {
	handlers map[string]memql.IntegrationCapability
}

func (r asRegistered) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	node, err := parser.ParseExpression(statement)
	if err != nil {
		return nil, err
	}
	call, ok := node.(*parser.FunctionCallExpr)
	if !ok || r.handlers[call.Name].Handler == nil {
		return nil, errors.New("not a call for visitors: " + statement)
	}
	_, err = r.handlers[call.Name].Handler(ctx, call.Args, 0)
	return memql.NewResultWithOutput(map[string]memorynodes.MemoryNode{}), err
}

// A visitor is nobody, whom the engine hands no rows. What the two reads of the reviews answer reaches
// them all the same, because their handlers are registered to answer visitors.
func TestTheReadsOfTheReviewsAnswerVisitors(t *testing.T) {
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_LINKS", "on")
	links, none := sql.OpenDB(unusedLink{}), sql.OpenDB(reviewDB{})
	defer links.Close()
	defer none.Close()
	site := shopper.Site{ID: "v1:deployables:site:shop", OwnerUserID: "v1:identity:user:u1", AccountID: "v1:accounts:account:c1", StoreID: "store", Enabled: true}
	link := "&requestToken=" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, read := range []struct {
		path, construct, handler, says string
		db                             *sql.DB
	}{
		{"published?productHandle=hat", "publishedProductReviews", "publishedReviews", `"reviews":[]`, none},
		{"draft?productHandle=hat" + link, "reviewsDraftFromLink", "reviewDraft", `"state":"new"`, links},
	} {
		p := &publisher{reviewDB: func() *sql.DB { return read.db }}
		handlers := map[string]memql.IntegrationCapability{}
		for _, c := range p.Capabilities() {
			if c.Name == read.handler {
				handlers[read.construct] = c
			}
		}
		h, w := shopper.Handler{Engine: asRegistered{handlers}, Limits: shopper.NewLimits(100, 100)}, httptest.NewRecorder()
		h.Serve(w, httptest.NewRequest("GET", "https://shop.example.test/_memql/reads/reviews/"+read.path, nil), site)
		if w.Code != 200 || !strings.Contains(w.Body.String(), read.says) {
			t.Errorf("%s answers %d %s", read.path, w.Code, w.Body)
		}
	}
}
