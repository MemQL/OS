package deployables

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/pipelines"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// oneWebsite is a database of one account, its owner, one website and the
// source it is built from, as rows of an id and a payload under their kind. The
// engine asks for rows by their kind, and gets every row of it. The roles and
// rights that the program ships count beside these rows. The queries are counted.
type oneWebsite struct{ asked *int }

var websiteRows = map[string][][2]string{
	"v1:rbac:role": {
		{"v1:rbac:role:owner", `{"slug":"owner","rank":400,"name":"Owner","predefined":true}`},
		{"v1:rbac:role:admin", `{"slug":"admin","rank":200,"name":"Admin","predefined":true}`},
	},
	"v1:rbac:capability": {
		{"v1:rbac:capability:app", `{"roleSlug":"owner","verb":"read","resourceType":"app:deployables"}`},
		{"v1:rbac:capability:deploy", `{"roleSlug":"owner","verb":"execute","resourceType":"app:deployables/deploy"}`},
		{"v1:rbac:capability:publish", `{"roleSlug":"owner","verb":"execute","resourceType":"app:deployables/publish"}`},
		{"v1:rbac:capability:preview", `{"roleSlug":"owner","verb":"execute","resourceType":"app:deployables/preview"}`},
		{"v1:rbac:capability:data", `{"roleSlug":"owner","verb":"read","resourceType":"data"}`},
		{"v1:rbac:capability:change", `{"roleSlug":"owner","verb":"update","resourceType":"data"}`},
	},
	"v1:identity:user":            {{"v1:identity:user:u1", `{"role":"owner","active":true,"primaryEmail":"owner@example.test"}`}},
	"v1:accounts:account":         {{"v1:accounts:account:self", `{"name":"Example","status":"active","ownerUserId":"v1:identity:user:u1"}`}},
	"v1:deployables:site":         {{"v1:deployables:site:web", `{"accountId":"v1:accounts:account:self","ownerUserId":"v1:identity:user:u1","hostname":"web.example.test","status":"live","kind":"static","bundleRef":"blob://sites/web/v1/","candidateRef":"blob://sites/web/v2/","packageId":"v1:deployables:package:shop","packageDeployableName":"web"}`}},
	"v1:deployables:package":      {{"v1:deployables:package:shop", `{"accountId":"v1:accounts:account:self","ownerUserId":"v1:identity:user:u1","status":"active","sourceKind":"repo","repoUrl":"https://github.com/example/shop"}`}},
	"v1:deployables:customDomain": {{"v1:deployables:customDomain:d1", `{"accountId":"v1:accounts:account:self","ownerUserId":"v1:identity:user:u1","siteId":"v1:deployables:site:web","hostname":"shop.example.test","status":"live"}`}},
}

func (d oneWebsite) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (oneWebsite) Driver() driver.Driver                          { return nil }
func (d oneWebsite) Prepare(query string) (driver.Stmt, error)    { return kindQuery{d, query}, nil }
func (oneWebsite) Close() error                                   { return nil }
func (oneWebsite) Begin() (driver.Tx, error)                      { return nil, errors.New("no transactions") }

type kindQuery struct {
	oneWebsite
	query string
}

var kindAsked = regexp.MustCompile(`concept"? (?:=|IN) \(?'([^']+)'`)

func (kindQuery) NumInput() int                              { return -1 }
func (kindQuery) Exec([]driver.Value) (driver.Result, error) { return nil, errors.New("no writes") }
func (q kindQuery) Query([]driver.Value) (driver.Rows, error) {
	*q.asked++
	if strings.Contains(q.query, "FROM deployables_audience") {
		return &viewRows{left: []health.View{madeUpVisit}}, nil
	}
	if kind := kindAsked.FindStringSubmatch(q.query); kind != nil {
		return &kindRows{kind[1], websiteRows[kind[1]]}, nil
	}
	return &kindRows{}, nil
}

type kindRows struct {
	kind string
	left [][2]string
}

func (*kindRows) Columns() []string {
	return []string{"id", "createdAt", "createdBy", "concept", "type", "schema", "payload", "metadata", "provenance"}
}
func (*kindRows) Close() error { return nil }
func (r *kindRows) Next(out []driver.Value) error {
	if len(r.left) == 0 {
		return io.EOF
	}
	copy(out, []driver.Value{r.left[0][0], time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "test", r.kind, "object",
		[]byte("{}"), []byte(r.left[0][1]), []byte("{}"), []byte(`{"kind":"system","name":"test"}`)})
	r.left = r.left[1:]
	return nil
}

// madeUpVisit is the one consented page view of the website.
var madeUpVisit = health.View{At: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC), Visitor: "v1", Event: "e1",
	Page: "/products/sample", Source: "Direct", Device: "Desktop", Browser: "Other", OS: "Other"}

type viewRows struct{ left []health.View }

func (*viewRows) Columns() []string {
	return []string{"site_id", "at", "visitor", "page", "source", "device", "browser", "os", "country"}
}
func (*viewRows) Close() error { return nil }
func (r *viewRows) Next(out []driver.Value) error {
	if len(r.left) == 0 {
		return io.EOF
	}
	v := r.left[0]
	copy(out, []driver.Value{"web", v.At, v.Visitor, v.Page, v.Source, v.Device, v.Browser, v.OS, v.Country})
	r.left = r.left[1:]
	return nil
}

// visitorReport is the report a node computes from that visit, an hour after it.
func visitorReport(t *testing.T) health.Summary {
	t.Helper()
	report, err := health.AudienceReport([]health.View{madeUpVisit}, madeUpVisit.At.Add(time.Hour), "visits")
	if err != nil {
		t.Fatal(err)
	}
	return report
}

const theOwner = "v1:identity:user:u1"

// ownersCall is a call of the account's owner, whose token has these claims
// beside their name.
func ownersCall(claims map[string]any) context.Context {
	all := map[string]any{"sub": theOwner}
	for name, value := range claims {
		all[name] = value
	}
	ctx := auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: theOwner, Role: auth.RoleOwner})
	return auth.ContextWithSessionAccount(ctx, theOwner, auth.SessionAccount{Account: "self", SetBy: auth.SessionAccountChosen})
}

// signedIn is the call with the role that a sign-in reads for its person.
func signedIn(t *testing.T, ctx context.Context, engine *memql.MemQLEngine) context.Context {
	t.Helper()
	rows := auth.QueryRunnerFunc(func(ctx context.Context, query string) (any, error) {
		result, err := engine.Execute(ctx, query)
		if err != nil || result == nil {
			return nil, err
		}
		return result.OutputPayload(), nil
	})
	claims, _ := auth.ClaimsFromContext(ctx)
	ac, err := auth.NewIdentityResolver(rows, engine.Logger).LoadFromClaims(ctx, claims)
	if err != nil {
		t.Fatal(err)
	}
	return auth.ContextWithAccess(ctx, ac)
}

// through marks a call as an assistant's, for that person.
func through(ctx context.Context, person string) context.Context {
	return auth.ContextWithAssistantSession(ctx, auth.AssistantCaller{UserID: person, SessionID: "s1", Label: "helper", Account: "self"})
}

// withOneWebsite is the publisher over that database, and the count of its
// queries.
func withOneWebsite(t *testing.T) (*publisher, *int) {
	t.Helper()
	t.Setenv("MEMQL_DATABASE_DSN", "")
	t.Setenv("MEMQL_DSL_PATH", "")
	t.Setenv("MEMQL_DSL_ALLOW_SKIPS", "")
	t.Setenv("MEMQL_DOMAIN", "example.test")
	// What a website has sections for goes by this setting.
	t.Setenv("MEMQL_SITE_ACCESS", "")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, skips, err := memql.LoadUnifiedConceptsWithSkips(logger); err != nil || len(skips) > 0 {
		t.Fatal("the DSL", err, skips)
	}
	asked := new(int)
	db := bun.NewDB(sql.OpenDB(oneWebsite{asked}), pgdialect.New())
	t.Cleanup(func() { db.Close() })
	engine, err := memql.New(db)
	if err != nil {
		t.Fatal(err)
	}
	engine.Logger = logger
	if err := engine.Init(nodes.DefaultRegistry()); err != nil {
		t.Fatal(err)
	}
	// What a node does as it starts: it reads what each role may do.
	if err := engine.ReloadCapabilityCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { auth.SetCapabilityCatalog(nil) })
	// A report as a node reads it. The node computes its periods up to the
	// moment it is asked, so they are computed here up to a fixed one.
	report := visitorReport(t)
	p := &publisher{engine: engine, capable: engine.OrganizationCapable, health: func(ctx context.Context, account, site, metric, after string) (map[string]any, error) {
		answer, err := (health.Store{DB: db.DB}).ReadAudiencePage(ctx, account, site, metric, after)
		if err != nil {
			return nil, err
		}
		// Only a report is put in a report's place, so that anything the store
		// puts around its own is noticed.
		if _, ok := answer["summary"].(health.Summary); !ok {
			return nil, fmt.Errorf("the store's summary is a %T", answer["summary"])
		}
		answer["summary"] = report
		return answer, nil
	}}
	// The sources as a node makes them, but with no pool for their lock.
	for _, app := range memql.RegisteredPlugins() {
		if app.Name == "pipelines" {
			sources, err := app.Factory(memql.PluginContext{Engine: engine, Logger: logger})
			if err != nil {
				t.Fatal(err)
			}
			p.sources = sources.(*pipelines.Sources)
		}
	}
	return p, asked
}

// answer runs one of the publisher's methods and decodes what it answers.
func answer(ctx context.Context, p *publisher, method string, args map[string]any) (map[string]any, error) {
	rows, err := p.inventoryCall(method)(ctx, args, 0)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(rows[0].Payload, &out)
}

// The calls that the owner of the website may make: the reads an assistant may
// make for them, and the rest.
var offeredCalls = map[string]map[string]any{
	"inventory": {"accountId": "self"},
	"details":   {"accountId": "self", "siteId": "web"},
	"health":    {"accountId": "self", "siteId": "web", "metric": "visits"},
}
var otherCalls = map[string]map[string]any{
	"section":   {"accountId": "self", "siteId": "web", "section": "release"},
	"change":    {"accountId": "self", "siteId": "web", "section": "release", "operation": "publish", "revision": "r1"},
	"placement": {"accountId": "self"},
	"source":    {"accountId": "self"},
}

// everyInput names the website in all the ways the provider's handlers take.
var everyInput = map[string]any{"accountId": "self", "siteId": "web", "storeId": "s1", "section": "release", "operation": "publish", "revision": "r1",
	"packageId": "shop", "deployable": "web", "candidateRef": "blob://sites/web/v2/", "action": "promote"}

// An assistant reads the account's websites, one of them and its reports
// exactly as its person does. Only the two sections about the repository of a
// website's source are not named to it, since they ask for the person's own
// session. Every other handler the provider has refuses it before the database
// is asked anything, whether or not the catalogue names what runs it.
func TestDeployablesAdmitsAnAssistantForItsOfferedReadsOnly(t *testing.T) {
	discoverytest.BothWays(t, testDeployablesAdmitsAnAssistantForItsOfferedReadsOnly)
}

func testDeployablesAdmitsAnAssistantForItsOfferedReadsOnly(t *testing.T) {
	p, asked := withOneWebsite(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	for method, args := range offeredCalls {
		own, err := answer(ownersCall(nil), p, method, args)
		if err != nil || len(own) == 0 {
			t.Fatalf("the person's own %s: %v %v", method, own, err)
		}
		if sections, ok := own["sections"].([]any); ok {
			own["sections"] = slices.DeleteFunc(slices.Clone(sections), func(s any) bool { return s == "tracking" || s == "sourceConnection" })
			if len(own["sections"].([]any)) != len(sections)-2 {
				t.Errorf("the person's own sections: %v", sections)
			}
		}
		if got, err := answer(helper, p, method, args); err != nil || !reflect.DeepEqual(got, own) {
			t.Errorf("%s through the assistant: %v %v, want %v", method, got, err, own)
		}
		// The connection's account is the session's, as a person's is. No
		// other is even looked up.
		elsewhere := maps.Clone(args)
		elsewhere["accountId"] = "other"
		*asked = 0
		if got, err := answer(helper, p, method, elsewhere); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || *asked != 0 {
			t.Errorf("%s of another account through the assistant: %v %v, after %d queries", method, got, err, *asked)
		}
	}
	for _, method := range p.Capabilities() {
		if offeredCalls[method.Name] != nil {
			continue
		}
		*asked = 0
		if rows, err := method.Handler(helper, everyInput, 0); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || *asked != 0 {
			t.Errorf("an assistant's %s: %v %v, after %d queries", method.Name, rows, err, *asked)
		}
	}
}

// Deploying and publishing are refused to an assistant outright, whatever its
// person may do. Everybody who could do either before still can: the person, a
// command with their token and a pipeline's service account. Here a deploy goes
// on to the source's lock, which this database cannot give, and a publication
// to the claim of the site's address, the first thing it writes.
func TestDeployingAndPublishingRefuseAnAssistantAndNobodyElse(t *testing.T) {
	discoverytest.BothWays(t, testDeployingAndPublishingRefuseAnAssistantAndNobodyElse)
}

func testDeployingAndPublishingRefuseAnAssistantAndNobodyElse(t *testing.T) {
	p, asked := withOneWebsite(t)
	for method, end := range map[string]error{"deploy": memql.ErrWriteGatePoolMissing, "publishSiteVersion": sql.ErrNoRows} {
		handlers := p.Capabilities()
		run := handlers[slices.IndexFunc(handlers, func(c memql.IntegrationCapability) bool { return c.Name == method })].Handler
		for what, claims := range map[string]map[string]any{
			"the person":                        nil,
			"a command with the person's token": {"pat_id": "p1"},
			"a pipeline's service account":      {"class": "service_account"},
		} {
			*asked = 0
			if _, err := run(ownersCall(claims), everyInput, 0); !errors.Is(err, end) || *asked == 0 {
				t.Errorf("%s of %s: %v, after %d queries", method, what, err, *asked)
			}
		}
		*asked = 0
		if rows, err := run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), everyInput, 0); rows != nil || err != memql.ErrCapabilityNotHeld || *asked != 0 {
			t.Errorf("%s of an assistant: %v %v, after %d queries", method, rows, err, *asked)
		}
	}
}

// Every call that no assistant brought is let in or refused as
// auth.RequirePersonSession decides, whatever the method.
func TestAPersonIsAdmittedAsBefore(t *testing.T) {
	discoverytest.BothWays(t, testAPersonIsAdmittedAsBefore)
}

func testAPersonIsAdmittedAsBefore(t *testing.T) {
	p, asked := withOneWebsite(t)
	for what, ctx := range map[string]context.Context{
		"a signed-in person":      ownersCall(nil),
		"a personal access token": ownersCall(map[string]any{"pat_id": "p1"}),
		"a badge":                 ownersCall(map[string]any{"class": "badge"}),
		"an assistant's token that came in another way": ownersCall(map[string]any{"class": "assistant"}),
		"the person's borrowed authority":               auth.ContextWithUserActor(ownersCall(nil), theOwner),
		"the cluster":                                   auth.ContextWithSystemActor(ownersCall(nil), "test"),
		"nobody":                                        context.Background(),
	} {
		_, refused := auth.RequirePersonSession(ctx)
		if (refused == nil) != (what == "a signed-in person") {
			t.Fatalf("%s: %v", what, refused)
		}
		for _, calls := range []map[string]map[string]any{offeredCalls, otherCalls} {
			for method, args := range calls {
				*asked = 0
				_, err := answer(ctx, p, method, args)
				if (*asked == 0) != (refused != nil) || refused != nil && !errors.Is(err, memql.ErrCapabilityNotHeld) {
					t.Errorf("%s of %s: %v, after %d queries", method, what, err, *asked)
				}
			}
		}
	}
	if page, err := answer(ownersCall(nil), p, "section", otherCalls["section"]); err != nil || page["section"] != "release" {
		t.Error("the person's own section:", page, err)
	}
}

// What the websites' marks name is in the answers: the rows, their ids, each
// field and both ends of a page. Where a website is built from, its sections
// and its versions stay out.
func TestDeployablesOfferWhatTheyAnswer(t *testing.T) {
	discoverytest.BothWays(t, testDeployablesOfferWhatTheyAnswer)
}

func testDeployablesOfferWhatTheyAnswer(t *testing.T) {
	marks := map[string]discovery.Mark{}
	for _, m := range discovery.Marks() {
		if m.App == "deployables" {
			marks[m.Operation] = m
		}
	}
	if offered := slices.Sorted(maps.Keys(marks)); !slices.Equal(offered, []string{"deployableDetails", "deployableHealth", "deployableInventory"}) {
		t.Fatal("offered:", offered)
	}
	p, _ := withOneWebsite(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	for operation, method := range map[string]string{"deployableInventory": "inventory", "deployableDetails": "details", "deployableHealth": "health"} {
		read := marks[operation].Offered.Read
		if read == nil {
			t.Fatal(operation, "is not offered as a read")
		}
		record, err := answer(helper, p, method, offeredCalls[method])
		if err != nil {
			t.Fatal(operation, err)
		}
		if read.Rows != "" {
			rows, _ := record[read.Rows].([]any)
			if len(rows) != 1 {
				t.Fatalf("%s has no rows under %q: %v", operation, read.Rows, record)
			}
			record, _ = rows[0].(map[string]any)
			if record[read.Key] != "web" {
				t.Errorf("%s: the id at %q is %v", operation, read.Key, record[read.Key])
			}
		}
		for _, field := range read.Fields {
			if _, ok := record[field.Name]; !ok {
				t.Errorf("%s answers no %q", operation, field.Name)
			}
			if slices.Contains([]string{"source", "sections", "production", "sandbox", "latest", "reportPlacements", "reportUnread"}, field.Name) {
				t.Errorf("%s offers %q", operation, field.Name)
			}
		}
	}
	list := marks["deployableInventory"]
	var page map[string]any
	data, _ := json.Marshal(inventoryPage{Next: "web.example.test"})
	if err := json.Unmarshal(data, &page); err != nil || page[list.Offered.Read.Next] != "web.example.test" || list.Inputs[list.Offered.Read.After] != discovery.Cursor {
		t.Errorf("no page after %q by %q: %s %v", list.Offered.Read.Next, list.Offered.Read.After, data, list.Inputs)
	}
}

// A website's values are what an assistant is told that they are.
func TestAWebsiteIsWhatAnAssistantIsTold(t *testing.T) {
	withOneWebsite(t) // for the DSL
	const list, details, reports = "deployableInventory.list", "deployableDetails.read", "deployableHealth.read"
	statuses := offeredtest.Words(t, sites.SiteConcept, "status")
	offeredtest.Says(t, list, "note", statuses...)
	offeredtest.Says(t, details, "status", statuses...)
	offeredtest.Says(t, details, "kind", offeredtest.Words(t, sites.SiteConcept, "kind")...)

	const account, id = "v1:accounts:account:self", sites.SiteConcept + ":web"
	website := map[string]any{"id": id, "accountId": account, "hostname": "web.example.test", "status": "draft", "kind": "spa"}
	var domains []map[string]any
	for _, status := range offeredtest.Words(t, "v1:deployables:customDomain", "status") {
		domains = append(domains, map[string]any{"accountId": account, "siteId": id, "hostname": status + ".example.test", "status": status})
	}
	db := sql.OpenDB(oneWebsite{new(int)})
	t.Cleanup(func() { db.Close() })
	store := health.Store{DB: db}
	r := inventoryReader{can: func(string) bool { return true },
		read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			if name == "customDomainsForSite" {
				return domains, nil
			}
			return []map[string]any{website}, nil
		},
		health: func(ctx context.Context, account, site, metric, after string) (map[string]any, error) {
			if metric == "visits" {
				return store.ReadAudiencePage(ctx, account, site, metric, after)
			}
			return store.Read(ctx, account, site, metric)
		}}

	offeredtest.Says(t, list, "label", "The website's name, or its address when it was given none")
	offeredtest.Says(t, list, "note", "Its address, then its status")
	for name, label := range map[string]string{"": "web.example.test", "Shop": "Shop"} {
		website["packageDeployableName"] = name
		if page, err := r.list(t.Context(), account, ""); err != nil || len(page.Records) != 1 || page.Records[0].Label != label || page.Records[0].Note != "web.example.test · draft" {
			t.Errorf("with the name %q it is listed as %+v, %v", name, page.Records, err)
		}
	}

	offeredtest.Says(t, details, "domains", "one still being set up is left out")
	if website, err := r.one(t.Context(), account, "web", ""); err != nil || website["domains"] != "live.example.test" {
		t.Errorf("of a domain in every status it names %v, %v", website["domains"], err)
	}

	offeredtest.Says(t, reports, "summary", "a null is unknown, not zero, and coverage says why")
	offeredtest.Says(t, reports, "coverage", "or why there are none")
	offeredtest.Says(t, reports, "updated", "null when summary is null")
	if none, err := r.one(t.Context(), account, "web", "requests"); err != nil || none["summary"] != nil || none["updated"] != nil || none["coverage"] != "No recorded public requests." {
		t.Errorf("with nothing to report it answers %v, %v", none, err)
	}
	offeredtest.Says(t, reports, "summary", "For each period (windows) totals, measures over time, ranks and how many intervals had data (sampling)")
	offeredtest.Says(t, reports, "updated", "When the newest request or page view in the figures was made")
	report, err := r.one(t.Context(), account, "web", "visits")
	if err != nil || report["updated"] != madeUpVisit.At.Format(time.RFC3339) {
		t.Errorf("a report whose last visit was at %s is of %v, %v", madeUpVisit.At, report["updated"], err)
	}
	day := visitorReport(t).Periods[0]
	unknown := slices.IndexFunc(day.Series[0].Points, func(b health.Bucket) bool { return b.Value == nil })
	known := slices.IndexFunc(day.Series[0].Points, func(b health.Bucket) bool { return b.Value != nil && *b.Value == 1 })
	if day.ID != "day" || unknown < 0 || known < 0 || day.Sampling == nil || day.Sampling.Observed != 1 || day.Sampling.Possible != len(day.Series[0].Points) {
		t.Errorf("one visit makes the day %+v", day)
	}
}

// The domains of a website are read by the instance's owner alone. For anybody
// else the value is empty, also when a domain works, and an assistant is told so.
func TestTheInstancesOwnerAloneIsShownTheDomains(t *testing.T) {
	discoverytest.RolesDecide(t)
	const client = discoverytest.Client
	offeredtest.Says(t, "deployableDetails.read", "domains", "only the instance's owner is shown them")
	for _, person := range []struct {
		who     string
		role    auth.Role
		account string
		domains string
	}{
		{"the instance's owner", auth.RoleOwner, "self", "www.example.com"},
		{"the instance's owner, in a client's account", auth.RoleOwner, client, "www.example.com"},
		{"a developer", auth.RoleDeveloper, "self", ""},
		{"an administrator", auth.RoleAdmin, "self", ""},
		{"the client themselves", auth.RoleWriter, client, ""},
	} {
		account := "v1:accounts:account:" + person.account
		e := discoverytest.Instance(t, person.role, false, "",
			discoverytest.Row{Kind: "v1:accounts:account", ID: client, Fields: map[string]any{
				"name": "client", "status": "active", "ownerUserId": theOwner, "allowedApps": []string{"app:interface", "app:deployables"}}},
			discoverytest.Row{Kind: sites.SiteConcept, ID: "web", Fields: map[string]any{
				"accountId": account, "hostname": "web.example.test", "kind": "static", "status": "live"}},
			discoverytest.Row{Kind: "v1:deployables:customDomain", ID: "own", Fields: map[string]any{
				"accountId": account, "siteId": sites.SiteConcept + ":web", "hostname": "www.example.com", "status": "live"}})
		p := &publisher{engine: e, capable: e.OrganizationCapable}
		website, err := answer(discoverytest.AssistantIn(person.role, person.account), p, "details", map[string]any{"accountId": person.account, "siteId": "web"})
		if err != nil || website["status"] != "live" || website["domains"] != person.domains {
			t.Errorf("the assistant of %s is shown the domains %q of a website that is %v: %v", person.who, website["domains"], website["status"], err)
		}
	}
}

// A website opens at its main address too, and nothing that comes there is in a
// report. So an empty report does not say that nobody came, and an assistant is
// told what it leaves out.
func TestAReportCountsWhatComesThroughTheAccountsOwnDomains(t *testing.T) {
	const address, domain = "web.example.test", "www.example.com"
	offeredtest.Says(t, "deployableHealth.read", "coverage", "unless imported, they count only what came through the account's own domains")
	website := app.Row{ID: sites.SiteConcept + ":web", Fields: map[string]any{"accountId": "v1:accounts:account:self", "hostname": address,
		"kind": "static", "status": "live", "bundleRef": "blob://sites/web/v1/", "settings": map[string]any{"consentBanner": "on", "audienceAnalytics": "on"}}}
	var requests, views int
	h := sites.Handler{
		Lookup: func(_ context.Context, host string) (app.Row, bool, error) { return website, host == address, nil },
		Alias:  func(_ context.Context, host string) (app.Row, bool, error) { return website, host == domain, nil },
		Runtime: func(w http.ResponseWriter, _ *http.Request, _ app.Row) bool {
			w.WriteHeader(http.StatusOK)
			return true
		},
		Observe: func(string, string, int, int64, time.Duration, bool) { requests++ },
		Audience: func(w http.ResponseWriter, _ *http.Request, _, _ string) {
			views++
			w.WriteHeader(http.StatusNoContent)
		},
	}
	ask := func(method, host, path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "https://"+host+path, nil))
		return w.Code
	}
	for host, counted := range map[string]int{address: 0, domain: 1} {
		requests, views = 0, 0
		if status := ask(http.MethodGet, host, "/"); status != http.StatusOK || requests != counted {
			t.Errorf("a visit at %s is answered %d and counted %d times, want %d", host, status, requests, counted)
		}
		if ask(http.MethodPost, host, sites.SystemPath+"/audience"); views != counted {
			t.Errorf("a page view at %s is counted %d times, want %d", host, views, counted)
		}
	}
}

// What needs a record is told to an assistant from the mark alone, before any
// record is named, so the mark has its own words. They say no more than the
// read shows.
func TestDeployablesRecordReadsHaveTheirOwnWords(t *testing.T) {
	want := map[string]string{
		"deployableDetails": "Read one site's address, kind, status and domains.",
		"deployableHealth":  "Read request health or consented visitor statistics for one website in UTC.",
	}
	got := map[string]string{}
	for _, m := range discovery.Marks() {
		if m.App == "deployables" && m.RequiresRecord {
			got[m.Operation] = m.Effect
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the words are %q, want %q", got, want)
	}
}

// An assistant is told that its person has a website's private sandbox, by the
// title alone, so that it can say what is theirs to do. Without the website or
// its sandbox there is nothing to tell. A person is told as before, when the
// call is their own session.
func TestAnAssistantIsToldOfTheSandboxItsPersonHas(t *testing.T) {
	discoverytest.BothWays(t, testAnAssistantIsToldOfTheSandboxItsPersonHas)
}

func testAnAssistantIsToldOfTheSandboxItsPersonHas(t *testing.T) {
	p, _ := withOneWebsite(t)
	engine := p.engine.(*memql.MemQLEngine)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	// A session of the person's own, with the role a sign-in read for them.
	person := signedIn(t, ownersCall(map[string]any{"sid": "s1"}), engine)
	for what, tc := range map[string]struct {
		ctx   context.Context
		facts any
		told  bool
	}{
		"through the assistant":                 {helper, websiteFacts{sandbox: true}, true},
		"a website without a sandbox":           {helper, websiteFacts{}, false},
		"no website":                            {helper, nil, false},
		"the person":                            {person, websiteFacts{sandbox: true}, true},
		"a token that names no session":         {ownersCall(nil), websiteFacts{sandbox: true}, false},
		"an assistant's token from another way": {ownersCall(map[string]any{"class": "assistant"}), websiteFacts{sandbox: true}, false},
		"the person's borrowed authority":       {auth.ContextWithUserActor(helper, theOwner), websiteFacts{sandbox: true}, false},
	} {
		if told := sandboxAllowed(tc.ctx, discovery.Request{Facts: tc.facts}); told != tc.told {
			t.Errorf("%s: told %v, want %v", what, told, tc.told)
		}
	}
	// The catalogue asks this first, and it leaves the title to say.
	if _, ok := engine.DiscoverableFunction(helper, "sitePreviewOpen"); !ok {
		t.Error("the catalogue has no sitePreviewOpen for an assistant")
	}
}

// Opening the sandbox hands out a pass to a browser, so it stays with the
// person's own session.
func TestAnAssistantDoesNotOpenTheSandbox(t *testing.T) {
	helper := through(ownersCall(map[string]any{"class": "assistant", "sid": "s1"}), theOwner)
	// With no storage behind it, a call that got past the first question would
	// not come back.
	if _, _, err := (&sitePreview{}).target(helper, map[string]any{"siteId": "web"}, ""); !errors.Is(err, sandboxDenied) {
		t.Error("an assistant's sandbox:", err)
	}
}

// The door for assistants cuts these answers down to the fields of each mark.
// Its tests read them from files, so each file has to hold what the publisher
// answers.
func TestTheFilesTheDoorsTestsReadAreThePublishersAnswers(t *testing.T) {
	discoverytest.BothWays(t, testTheFilesTheDoorsTestsReadAreThePublishersAnswers)
}

func testTheFilesTheDoorsTestsReadAreThePublishersAnswers(t *testing.T) {
	p, _ := withOneWebsite(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	for operation, method := range map[string]string{"deployableInventory": "inventory", "deployableDetails": "details", "deployableHealth": "health"} {
		answered, err := answer(helper, p, method, offeredCalls[method])
		if err != nil {
			t.Fatal(operation, err)
		}
		file, err := os.ReadFile("testdata/assistant/" + operation + ".json")
		var kept map[string]any
		if err == nil {
			err = json.Unmarshal(file, &kept)
		}
		if err != nil || !reflect.DeepEqual(kept, answered) {
			data, _ := json.Marshal(answered)
			t.Errorf("the file of %s does not hold what is answered (%v):\n%s", operation, err, data)
		}
	}
}
