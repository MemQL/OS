//go:build live

package live

// custom_domain_live_test.go -- a custom domain on a fresh instance: the owner
// binds one to a live site and reads the DNS records it needs; the sweep
// records what DNS said; the binding goes live and the sites node answers at
// the hostname with the site's live version; removal stops the answer at once
// and, once closed, lets the hostname be bound again.
//
// The sweep is run here on the API node's own engine under the schedule's
// system identity rather than waited for. Its certificate and route need a
// cluster, so the steps the cluster takes are written as the sweep writes them.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/health"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/uptrace/bun/driver/pgdriver"
)

// shortID is the form of a row's short id: a UUID.
var shortID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func TestCustomDomainLive(t *testing.T) {
	discoverytest.RolesDecide(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "custom domains"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_PUBLIC_REQUEST_HEALTH", "on")
	t.Setenv("MEMQL_CONSENTED_AUDIENCE", "on")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	apiNode, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	developer.connect(t, ctx, api)

	exec := func(p *livePerson, name string, args map[string]any) ([]client.Row, error) {
		parts := strings.Fields(name)
		r, err := p.queries.ExecuteNamed(ctx, parts[1], call(t, name, args))
		if err != nil {
			return nil, err
		}
		return r.Rows(), nil
	}
	one := func(p *livePerson, name string, args map[string]any) client.Row {
		t.Helper()
		rows, err := exec(p, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(rows) != 1 {
			t.Fatalf("%s returned %d rows", name, len(rows))
		}
		return rows[0]
	}
	refused := func(p *livePerson, name string, args map[string]any, code string) {
		t.Helper()
		_, err := exec(p, name, args)
		var reply *client.QueryError
		if !errors.As(err, &reply) || code != "" && reply.Code != code || !engineReference.MatchString(reply.Reference) {
			t.Fatalf("%s %v: want a %s refusal with a public reference, got %v", name, args, code, err)
		}
	}
	get := func(host string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+public+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(body)
	}
	// The schedule's identity: a system actor, with internal origin.
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "custom-domain-schedule"))
	sweep := func() client.Row {
		t.Helper()
		res, err := apiNode.Engine().Execute(schedule, "builtin customDomainReconcile()")
		if err != nil {
			t.Fatalf("sweep: %v", err)
		}
		rows := memql.MaterializeRows(res)
		if len(rows) != 1 {
			t.Fatalf("sweep returned %v", rows)
		}
		return rows[0]
	}
	instance, err := memql.ContextAsInstance(ctx, "system:deployables:domains")
	if err != nil {
		t.Fatal(err)
	}
	internal := func(name string, args map[string]any) {
		t.Helper()
		q, err := parser.RenderCall("mutation "+name, args)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := apiNode.Engine().Execute(auth.ContextWithInternalOrigin(instance), q); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	// A live site with a live version and a staged candidate.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const siteID = "domains-shop"
	live, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("live version")})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("candidate")})
	if err != nil {
		t.Fatal(err)
	}
	one(owner, "mutation createSite", map[string]any{"siteId": siteID, "hostname": "domains-shop.example.test", "accountId": "self", "kind": "static", "bundleRef": live, "status": "live"})
	one(owner, "mutation setSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": candidate})
	if code, body := get("domains-shop.example.test"); code != 200 || body != "live version" {
		t.Fatalf("the site's own host: %d %q", code, body)
	}

	// The owner binds a hostname of the client's own and gets its records.
	// Clients see bare ids; the server takes either form.
	bare := func(v any) string { s := fmt.Sprint(v); return s[strings.LastIndex(s, ":")+1:] }
	added := one(owner, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "WWW.Shop.Example."})
	short := bare(added["domainId"])
	if !shortID.MatchString(short) || bare(added["siteId"]) != siteID || added["hostname"] != "www.shop.example" || added["status"] != "pending_dns" {
		t.Fatalf("add returned %v", added)
	}
	domainID := "v1:deployables:customDomain:" + short
	row := one(owner, "query customDomainById", map[string]any{"domainId": domainID})
	token, _ := row["token"].(string)
	if token == "" || row["status"] != "pending_dns" || bare(row["siteId"]) != siteID || bare(row["id"]) != short {
		t.Fatalf("the binding reads %v", row)
	}
	if records := fmt.Sprint(added["records"]); !strings.Contains(records, "_memql-verify.www.shop.example") || !strings.Contains(records, token) {
		t.Fatalf("records %s lack the TXT ownership record", records)
	}
	if records := fmt.Sprint(one(owner, "builtin customDomainDNSGuidance", map[string]any{"domainId": domainID})["records"]); !strings.Contains(records, token) {
		t.Fatalf("guidance %s lacks the token", records)
	}

	// What is refused, with nothing written.
	refused(owner, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "www.shop.example"}, "InvalidArgument")
	refused(owner, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "domains-shop.example.test"}, "InvalidArgument")
	refused(owner, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "api.example.test"}, "InvalidArgument")
	refused(owner, "builtin customDomainAdd", map[string]any{"siteId": "no-such-site", "hostname": "other.shop.example"}, "InvalidArgument")
	// The sweep's own steps are server-only. Engine alpha.6 answers a client
	// with the public code Internal; what matters is the refusal.
	refused(owner, "mutation markCustomDomainLive", map[string]any{"domainId": domainID, "issuedAt": time.Now().UTC().Format(time.RFC3339), "lastCheckedAt": time.Now().UTC().Format(time.RFC3339)}, "")
	if _, err := developer.queries.ExecuteNamed(ctx, "customDomainAdd", call(t, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "dev.shop.example"})); err == nil {
		t.Fatal("a developer bound a custom domain: binding one is the instance owner's")
	}
	_, err = owner.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)",
		parser.QuoteString("v1:deployables:customDomain"), parser.QuoteString(domainID), `{"status":"live"}`))
	if err == nil {
		t.Fatal("a direct write moved the binding live")
	}
	if rows := one(owner, "query customDomainsForSite", map[string]any{"siteId": siteID}); bare(rows["id"]) != short || rows["status"] != "pending_dns" {
		t.Fatalf("after the refusals, the site's bindings: %v", rows)
	}
	// While the binding waits for DNS, its Domains page names the command that
	// shows the ownership value, and never holds the value.
	pending := one(owner, "builtin deployableSection", map[string]any{"siteId": siteID, "accountId": "self", "section": "domains"})
	if facts := fmt.Sprint(pending["facts"]); !strings.Contains(facts, "os-deploy domain --id "+short+" ") || strings.Contains(facts, token) {
		t.Fatalf("the Domains page reads %s", facts)
	}
	if rows, err := exec(developer, "query customDomainsForSite", map[string]any{"siteId": siteID}); err == nil && len(rows) != 0 {
		t.Fatalf("a developer reads the instance's bindings: %v", rows)
	}

	// Every write stores a new version of the row; count them where they are.
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	schema, err := os.ReadFile("deployables/health/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	versions := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "MemoryNodes" WHERE id = $1`, domainID).Scan(&n); err != nil {
			t.Fatalf("count the binding's versions: %v", err)
		}
		return n
	}
	created := versions()

	// The sweep finds no ownership record: the binding waits, saying why.
	if pass := sweep(); fmt.Sprint(pass["checked"]) != "1" || fmt.Sprint(pass["verified"]) != "0" {
		t.Fatalf("first pass: %v", pass)
	}
	row = one(owner, "query customDomainById", map[string]any{"domainId": domainID})
	if row["status"] != "verifying" || row["failureReason"] != "dns_token_missing" || row["lastCheckedAt"] == nil {
		t.Fatalf("after the first pass: %v", row)
	}
	// A pass that finds the same again stores nothing: two passes in which
	// only the time changed stored one version of the binding.
	if pass := sweep(); fmt.Sprint(pass["checked"]) != "1" || fmt.Sprint(pass["verified"]) != "0" || fmt.Sprint(pass["failed"]) != "0" {
		t.Fatalf("second pass: %v", pass)
	}
	if stored := versions() - created; stored != 1 {
		t.Fatalf("two passes that found the same stored %d versions of the binding, want 1", stored)
	}
	if again := one(owner, "query customDomainById", map[string]any{"domainId": domainID}); fmt.Sprint(again) != fmt.Sprint(row) {
		t.Fatalf("a pass that found the same changed the binding:\n%v\nwas\n%v", again, row)
	}
	if code, _ := get("www.shop.example"); code != 404 {
		t.Fatalf("a binding that is not live answered %d", code)
	}

	// The cluster's part, as the sweep writes it: verified, then live.
	now := time.Now().UTC().Format(time.RFC3339)
	internal("markCustomDomainVerified", map[string]any{"domainId": domainID, "verifiedAt": now, "lastCheckedAt": now})
	internal("markCustomDomainLive", map[string]any{"domainId": domainID, "issuedAt": now, "lastCheckedAt": now})
	if code, body := get("www.shop.example"); code != 200 || body != "live version" {
		t.Fatalf("the live binding answered %d %q, want the site's live version", code, body)
	}
	if code, _ := get(sites.SandboxPrefix + "www.shop.example"); code != 404 {
		t.Fatalf("a sandbox answered at the custom domain: %d", code)
	}
	if pass := sweep(); fmt.Sprint(pass["checked"]) != "0" {
		t.Fatalf("a live binding was walked again: %v", pass)
	}

	// The request, its alias and the reporting key must agree. The previous
	// default host, unbound host and sandbox reads must contribute nothing.
	scope := map[string]any{"accountId": "self", "siteId": siteID}
	if one(owner, "builtin deployableDetails", scope)["domains"] != "www.shop.example" {
		t.Fatal("missing domain")
	}
	section := map[string]any{"accountId": "self", "siteId": siteID, "section": "release"}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	controls := one(owner, "builtin deployableSection", section)
	checkProjection(t, ctx, owner, section, controls["revision"], "pause")
	domainsScope := fm{"siteId": siteID, "accountId": "self", "section": "domains"}
	domainView := one(owner, "builtin deployableSection", domainsScope)
	checkProjection(t, ctx, owner, domainsScope, domainView["revision"], "addDomain", "remove."+memql.BareShortId(domainID))
	checkWorkflows(t, ctx, owner, fm{"app": "deployables", "recordId": siteID, "section": "domains"}, "deployables.domainGuidance", "deployables.preview")
	if !strings.Contains(fmt.Sprint(controls["records"]), "pause") {
		t.Fatal("missing authorized action")
	}
	change := map[string]any{"accountId": "self", "siteId": siteID, "section": "release", "revision": controls["revision"], "operation": "pause"}
	if _, err := exec(owner, "builtin deployableChange", map[string]any{"accountId": "self", "siteId": siteID, "section": "release", "revision": "stale", "operation": "pause"}); err == nil {
		t.Fatal("stale change accepted")
	}
	if one(owner, "builtin deployableChange", change)["applied"] != "pause" {
		t.Fatal("pause failed")
	}
	if _, err := exec(owner, "builtin deployableChange", change); err == nil {
		t.Fatal("replayed change")
	}
	change["revision"] = one(owner, "builtin deployableSection", section)["revision"]
	change["operation"] = "resume"
	if one(owner, "builtin deployableChange", change)["applied"] != "resume" {
		t.Fatal("resume failed")
	}
	change["operation"] = "pause"
	change["revision"] = one(owner, "builtin deployableSection", section)["revision"]
	scope["metric"] = "requests"
	deadline := time.Now().Add(35 * time.Second)
	for {
		answer := one(owner, "builtin deployableHealth", scope)
		if answer["summary"] != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no measurements after flush: %v", answer["coverage"])
		}
		time.Sleep(time.Second)
	}
	archiveScope := map[string]any{"accountId": "self", "siteId": siteID, "metric": "history-requests"}
	histSQL, err := os.ReadFile("deployables/health/history.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(histSQL)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_history SELECT 'v1:accounts:account:self',$1,current_date-i,64,0,0,123,0,array_fill(1::bigint,ARRAY[64]),NULL,NULL,NULL,NULL FROM generate_series(1,14) i`, siteID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(one(owner, "builtin deployableHealth", archiveScope)["summary"]), "previousStart") {
		t.Fatal("missing owner history")
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(sum(requests),0) FROM deployables_request_health WHERE site_id=$1", siteID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("want exactly one public request, got %d (%v)", count, err)
	}

	// Two weeks of one consented view per UTC day. Include tomorrow's midnight
	// so the weekly comparison remains complete if this test crosses midnight.
	audienceSQL, err := os.ReadFile("deployables/health/audience.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(audienceSQL)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_audience
		(account_id,site_id,at,visitor,event,page,source,device,browser,os)
		SELECT account,site,date_trunc('day', now(), 'UTC')-i*interval '24 hours',
			'visitor-'||i,'event-'||i,page,'Direct','Desktop','Other','Other'
		FROM generate_series(-1,13) i CROSS JOIN (VALUES
			('v1:accounts:account:self',$1::text,'/catalogue'),
			('v1:accounts:account:self','unlisted','/unlisted'),
			('v1:accounts:account:other',$1::text,'/unrelated')
		) AS fixture(account,site,page)`, siteID); err != nil {
		t.Fatal(err)
	}

	// A viewer signs in to the newly granted account. Revocation takes
	// effect on that same session for direct reads and the inventory.
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	member := map[string]any{"groupId": "acct-self", "userId": "viewer-one"}
	inventory := map[string]any{"accountId": "self"}
	deny := func() {
		t.Helper()
		if _, err := exec(viewer, "builtin deployableInventory", inventory); err == nil {
			t.Fatal("outsider saw inventory")
		}
		if _, err := exec(viewer, "builtin deployableInventory", map[string]any{"accountId": "self", "metric": "visitors"}); err == nil {
			t.Fatal("outsider saw overview")
		}
		if _, err := exec(viewer, "builtin deployableDetails", map[string]any{"accountId": "self", "siteId": siteID}); err == nil {
			t.Fatal("outsider saw website details")
		}
		if _, err := exec(viewer, "builtin deployableSection", section); err == nil {
			t.Fatal("outsider saw controls")
		}
		if _, err := exec(viewer, "builtin deployableHealth", archiveScope); err == nil {
			t.Fatal("outsider saw history")
		}
		if _, err := exec(viewer, "builtin deployableHealth", scope); err == nil {
			t.Fatal("outsider saw measurements")
		}
	}
	deny()
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", member))
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	if records := fmt.Sprint(one(viewer, "builtin deployableInventory", inventory)["records"]); !strings.Contains(records, siteID) {
		t.Fatal("inventory lacks standalone site")
	}
	if one(viewer, "builtin deployableInventory", map[string]any{"accountId": "self", "metric": "visitors"})["coverage"] == nil {
		t.Fatal("no overview coverage")
	}
	if _, err := exec(viewer, "builtin deployableChange", change); err == nil {
		t.Fatal("viewer changed live status")
	}
	details := one(viewer, "builtin deployableDetails", map[string]any{"accountId": "self", "siteId": siteID})
	if details["domains"] != "" || details["settings"] != nil || details["hostname"] != "domains-shop.example.test" {
		t.Fatal("wrong viewer projection")
	}
	viewerAudience := map[string]any{"accountId": "self", "siteId": siteID, "metric": "visitors"}
	if r := one(viewer, "builtin deployableHealth", viewerAudience); r["coverage"] == nil || r["healthAllowed"] != false {
		t.Fatal("viewer missing audience or exposed health")
	}
	for _, part := range []string{"settings", "stores", "buildSettings", "reviews", "applications", "wholesale"} {
		if _, err := exec(viewer, "builtin deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": part}); err == nil {
			t.Fatalf("viewer opened %s directly", part)
		}
	}
	if _, err := exec(viewer, "builtin deployableHealth", scope); err == nil {
		t.Fatal("viewer saw operator data")
	}
	if _, err := exec(viewer, "builtin deployableHealth", archiveScope); err == nil {
		t.Fatal("member missing health grant saw archive")
	}
	checkGraph := func(row client.Row, metric, rank, label string) {
		t.Helper()
		var summary health.Summary
		data, err := json.Marshal(row["summary"])
		if err != nil || json.Unmarshal(data, &summary) != nil {
			t.Fatal("invalid member report")
		}
		for _, w := range summary.Periods {
			if w.ID != "week" {
				continue
			}
			if len(w.Series) != 1 || w.Series[0].ID != metric || len(w.Series[0].Points) != 7 || len(w.Series[0].Before) != 7 {
				t.Fatalf("missing current or prior %s series", metric)
			}
			if got := w.Ranks[rank]; len(got) != 1 || got[0].Label != label || got[0].Count != 7 {
				t.Fatalf("wrong %s ranking scope for %s", rank, metric)
			}
			return
		}
		t.Fatal("missing weekly comparison")
	}
	for _, metric := range []string{"visitors", "visits", "views", "depth", "bounce"} {
		row := one(viewer, "builtin deployableHealth", map[string]any{"accountId": "self", "siteId": siteID, "metric": metric})
		if row["healthAllowed"] != false || row["historyAllowed"] != false {
			t.Fatal("reader gained operator statistics")
		}
		checkGraph(row, metric, "pages", "/catalogue")
		if metric != "depth" && metric != "bounce" {
			checkGraph(one(viewer, "builtin deployableInventory", map[string]any{"accountId": "self", "metric": metric}), metric, "sites", siteID)
		}
	}
	for _, metric := range []string{"requests", "history-visitors"} {
		if _, err := exec(viewer, "builtin deployableInventory", map[string]any{"accountId": "self", "metric": metric}); err == nil {
			t.Fatal("restricted metric accepted in overview", metric)
		}
	}
	for _, args := range []map[string]any{
		{"accountId": "self", "siteId": siteID, "metric": "history-visitors"},
		{"accountId": "other", "siteId": siteID, "metric": "visitors"},
		{"accountId": "self", "siteId": "unlisted", "metric": "visitors"},
	} {
		if _, err := exec(viewer, "builtin deployableHealth", args); err == nil {
			t.Fatal("viewer received an out-of-scope report")
		}
	}

	// The generated form submits a single reviewed patch for one placement.
	settingsScope := map[string]any{"accountId": "self", "siteId": siteID, "section": "settings"}
	edit := map[string]any{"accountId": "self", "siteId": siteID, "section": "settings", "operation": "configureTest", "revision": one(owner, "builtin deployableSection", settingsScope)["revision"], "edits": `[{"field":"theme","entry":"blue"},{"field":"layout","entry":"large"}]`}
	checkProjection(t, ctx, owner, settingsScope, edit["revision"], "configure", "configureTest", "open")
	if strings.Contains(discoveryRead(t, ctx, viewer, "appForMe", fm{"app": "deployables", "recordId": siteID, "section": "settings"}), "deployableChange.") {
		t.Fatal("unavailable settings offered")
	}
	batch := discovered(t, ctx, owner, fm{"app": "deployables", "recordId": siteID, "section": "settings"})["deployableChange.configureTestBatch"]
	validBatch := false
	for _, f := range batch.Inputs {
		if f.Name == "field" || f.Name == "entry" {
			t.Error("conflicting settings controls")
		}
		if f.Name == "edits" && f.Required && f.Source == "previous" {
			validBatch = true
		}
	}
	if !validBatch || !batch.Confirm {
		t.Error("missing batch of reviewed settings")
	}
	if _, err := exec(viewer, "builtin deployableChange", edit); err == nil {
		t.Fatal("viewer edited settings")
	}
	if one(owner, "builtin deployableChange", edit)["applied"] != "configureTest" {
		t.Fatal("grouped edit")
	}
	if _, err := exec(owner, "builtin deployableChange", edit); err == nil {
		t.Fatal("accepted stale settings revision")
	}
	edit["revision"] = one(owner, "builtin deployableSection", settingsScope)["revision"]
	edit["edits"] = `[{"field":"layout","remove":true},{"field":"theme","entry":"green"}]`
	if one(owner, "builtin deployableChange", edit)["applied"] != "configureTest" {
		t.Fatal("sandbox edit")
	}
	facts := fmt.Sprint(one(owner, "builtin deployableSection", settingsScope)["facts"])
	if !strings.Contains(facts, "theme") || strings.Contains(facts, "layout") || !strings.Contains(facts, "0 production only, 1 sandbox only") {
		t.Fatal("placement isolation")
	}
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", member))
	deny()
	if _, err := exec(viewer, "builtin deployableHealth", viewerAudience); err == nil {
		t.Fatal("revoked viewer still reads audience")
	}
	developerMember := map[string]any{"groupId": "acct-self", "userId": "developer-one"}
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", developerMember))
	developer.signIn(t, ctx, identity, "member")
	developer.connect(t, ctx, api)
	if result := one(developer, "builtin deployableHealth", scope); result["summary"] == nil || result["healthAllowed"] != true {
		t.Fatal("authorized developer missing health")
	}
	if _, err := exec(developer, "builtin deployableHealth", archiveScope); err == nil {
		t.Fatal("developer received owner archive")
	}
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", developerMember))
	if _, err := exec(developer, "builtin deployableHealth", scope); err == nil {
		t.Fatal("revoked developer retained health")
	}

	// Removal stops the answer at once; the sweep frees the hostname.
	if removed := one(owner, "mutation removeCustomDomain", map[string]any{"domainId": domainID}); removed["status"] != "removing" {
		t.Fatalf("remove returned %v", removed)
	}
	if code, _ := get("www.shop.example"); code != 404 {
		t.Fatalf("a removing binding answered %d", code)
	}
	// There is no cluster here, so the sweep cannot delete the route and the
	// certificate of a binding that was verified. It keeps the binding in
	// removing and says why, rather than closing it over objects that may
	// still exist.
	if pass := sweep(); fmt.Sprint(pass["checked"]) != "1" || fmt.Sprint(pass["removed"]) != "0" {
		t.Fatalf("the removal pass without a cluster: %v", pass)
	}
	if row = one(owner, "query customDomainById", map[string]any{"domainId": domainID}); row["status"] != "removing" || row["failureReason"] != "removal_failed" || row["failureDetail"] == "" {
		t.Fatalf("after a removal pass without a cluster: %v", row)
	}
	// The cluster's part, as the sweep does it once both objects are gone:
	// the binding is closed and its hostname released.
	internal("markCustomDomainRemoved", map[string]any{"domainId": domainID, "removedAt": time.Now().UTC().Format(time.RFC3339), "lastCheckedAt": time.Now().UTC().Format(time.RFC3339)})
	if err := apiNode.Engine().Hostnames().Free(ctx, "www.shop.example", domainID); err != nil {
		t.Fatalf("release the hostname: %v", err)
	}
	if row = one(owner, "query customDomainById", map[string]any{"domainId": domainID}); row["status"] != "removed" || row["removedAt"] == nil {
		t.Fatalf("after removal: %v", row)
	}
	refused(owner, "mutation removeCustomDomain", map[string]any{"domainId": domainID}, "InvalidArgument")
	again := one(owner, "builtin customDomainAdd", map[string]any{"siteId": siteID, "hostname": "www.shop.example"})
	if bare(again["domainId"]) == short || again["status"] != "pending_dns" {
		t.Fatalf("the freed hostname could not be bound again: %v", again)
	}
}
