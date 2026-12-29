//go:build live

package live

// wholesale_intake_live_test.go -- the wholesale application form on a fresh
// instance. A visitor's post on a live storefront, and on its sandbox, is
// written by the app, on the site's owner's record, once the store's
// applications are open, and answered as the form's pages expect; every way
// around the form is refused and writes nothing.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
	_ "github.com/MemQL/OS/wholesale"
	"github.com/MemQL/OS/wholesale/fields"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestWholesaleIntakeLive(t *testing.T) { eachWay(t, testWholesaleIntakeLive) }

func testWholesaleIntakeLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "wholesale intake"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	// The steps post to one site more often than the surface lets one client
	// post in a minute by default.
	t.Setenv("MEMQL_SHOPPER_FORM_RATE_PER_MINUTE", "100")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Setenv("MEMQL_REVIEW_LINKS", "on")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	apiNode, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := helps(t, ctx, identity, owner, "wholesale/see")
	developer.connect(t, ctx, api)
	member := enrol(t, ctx, identity, owner, "user")
	member.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	ownerID := "v1:identity:user:" + memql.BareShortId(fmt.Sprint(me[0]["id"]))
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}

	// A live storefront in self with a candidate for its sandbox, bound to the
	// live store, its forms and reads on. Its sandbox previews a store of its
	// own from step 5.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const siteID, host = "wholesale-shop", "wholesale-shop.example.test"
	const liveStore, previewStore = "wholesale-live-store", "wholesale-preview-store"
	sandbox := sites.SandboxPrefix + host
	bundle := func(site, body string) string {
		t.Helper()
		ref, err := sites.UploadBundle(ctx, files, site, map[string][]byte{"index.html": []byte(body)})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	mutate("createSite", map[string]any{"siteId": siteID, "hostname": host, "accountId": "self", "kind": "shopify_storefront",
		"bundleRef": bundle(siteID, "live version"), "status": "live"})
	mutate("setSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": bundle(siteID, "candidate")})
	mutate("createStore", map[string]any{"storeId": liveStore, "domain": liveStore + ".myshopify.com"})
	mutate("createStore", map[string]any{"storeId": previewStore, "domain": previewStore + ".myshopify.com", "isDevelopment": true})
	mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": liveStore})
	mutate("updateSiteShopperForms", map[string]any{"siteId": siteID, "shopperForms": true})

	const form = "/_memql/forms/wholesale/application"
	post := func(at string, values url.Values, cookies ...*http.Cookie) shopperAnswer {
		t.Helper()
		return askSite(t, ctx, public, at, http.MethodPost, form, values.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + at}, cookies...)
	}
	application := func(email string) url.Values {
		return url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {email}}
	}
	landsOn := func(step string, a shopperAnswer, location string) {
		t.Helper()
		if a.code != http.StatusSeeOther || a.header.Get("Location") != location {
			t.Fatalf("step %s: the post answered %d to %q (%q), want 303 to %s", step, a.code, a.header.Get("Location"), a.body, location)
		}
	}
	const thanks, closed = "/wholesale/thank-you", "/wholesale/problem?reason=applications_closed"
	settings := func(person *livePerson, store string, open bool) error {
		t.Helper()
		_, err := person.queries.ExecuteNamed(ctx, "wholesaleSetSettings", call(t, "builtin wholesaleSetSettings",
			map[string]any{"storeId": store, "siteId": siteID, "applicationsOpen": open}))
		return err
	}
	openStore := func(store string, open bool) {
		t.Helper()
		if err := settings(owner, store, open); err != nil {
			t.Fatalf("the owner's set-up of %s: %v", store, err)
		}
	}

	// What the instance holds, read in the node, as the instance and fresh:
	// the rows of a concept as stored, in the canonical form a client never
	// sees.
	instance, err := memql.ContextAsInstance(ctx, "system:wholesale-test")
	if err != nil {
		t.Fatal(err)
	}
	held := func(concept string) map[string]map[string]any {
		t.Helper()
		res, err := apiNode.Engine().Execute(memql.ContextWithFreshRead(instance), "concept=="+concept)
		if err != nil {
			t.Fatalf("read the %s rows: %v", concept, err)
		}
		rows := map[string]map[string]any{}
		for _, row := range memql.MaterializeRows(res) {
			id := fmt.Sprint(row["id"])
			if !strings.HasPrefix(id, concept+":") || row["deleted"] == true {
				continue
			}
			if payload, ok := row["payload"].(map[string]any); ok {
				row = payload
			}
			rows[memql.BareShortId(id)] = row
		}
		return rows
	}
	applications := func() map[string]map[string]any {
		t.Helper()
		return held("v1:wholesale:application")
	}
	unchanged := func(step string, before map[string]map[string]any) {
		t.Helper()
		if after := applications(); len(after) != len(before) {
			t.Fatalf("step %s: %d applications, want the %d there were: something was written", step, len(after), len(before))
		}
	}

	// 1. The owner opens the live store's applications through its site. A
	// post of the three fields from the site's own page lands on the thank-you
	// page, written by the app for the site's organization on the owner's record:
	// the owner reads it, and the instance holds it with the owner and the account
	// canonical, the store and the site bare.
	openStore(liveStore, true)
	checkWorkflows(t, ctx, owner, fm{"app": "wholesale", "recordId": memql.BareShortId(liveStore)}, "wholesale.intake", "!wholesale.reveal")
	const first = "buyer@example.test"
	if a := post(host, application(first)); a.code != http.StatusSeeOther || a.header.Get("Location") != thanks {
		t.Fatalf("step 1: the first post answered %d to %q (%q): the application was not written", a.code, a.header.Get("Location"), a.body)
	}
	read := owner.mustRows(t, ctx, "applicationsForStore", call(t, "query applicationsForStore", map[string]any{"storeId": liveStore}))
	if len(read) != 1 || read[0]["companyName"] != "Example Co" || read[0]["applicantName"] != "Ada Example" ||
		read[0]["applicantEmail"] != first || read[0]["source"] != "storefront" {
		t.Fatalf("step 1: the owner reads %v, want the one application posted", read)
	}
	generated := func(name string, args map[string]any) map[string]any {
		t.Helper()
		rows := owner.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatal("missing generated result")
		}
		return rows[0]
	}
	sections := func(section string) map[string]any {
		return generated("deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": section})
	}
	// A developer helps run the instance. They decide nothing in the shop, with every right
	// that a merchant has.
	operator := func(name string, args map[string]any) map[string]any {
		t.Helper()
		if auth.PlacesDecide() {
			// Without the permission for a page they are refused it, and are shown nothing there.
			if result, err := developer.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args)); err != nil {
				if !strings.Contains(err.Error(), "capability_not_held") {
					t.Fatalf("%s: %v", name, err)
				}
				return map[string]any{"records": []any{}}
			} else if len(result.Rows()) == 1 {
				return result.Rows()[0]
			}
		}
		rows := developer.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatal("missing generated result")
		}
		return rows[0]
	}
	if rows := fmt.Sprint(sections("stores")["facts"]); !strings.Contains(rows, liveStore+".myshopify.com") {
		t.Fatal("unavailable store")
	}
	check := sections("wholesale")
	if strings.Contains(fmt.Sprint(check), first) || strings.Contains(fmt.Sprint(check), "Example Co") || !strings.Contains(fmt.Sprint(check["facts"]), "Open") {
		t.Fatal("unexpected application projection")
	}
	if len(check["records"].([]any)) != 0 {
		t.Fatal("writes enabled by default")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	// Only a granted merchant may decide, and the first decision is final
	// except for a subsequent revocation of approval.
	review := map[string]any{"accountId": "self", "siteId": siteID, "section": "applications"}
	queue := sections("applications")["records"].([]any)
	if len(queue) != 1 || strings.Contains(fmt.Sprint(queue), first) {
		t.Fatal("unsafe review queue")
	}
	review["selection"] = queue[0].(map[string]any)["id"]
	discoveryTarget := func(a map[string]any) map[string]any {
		target := map[string]any{"app": "deployables", "recordId": siteID, "section": a["section"]}
		if id, ok := a["selection"]; ok {
			target["selection"] = id
		}
		return target
	}
	available := func(p *livePerson, a map[string]any) string {
		t.Helper()
		raw := discoveryRead(t, ctx, p, "appForMe", discoveryTarget(a))
		if strings.Contains(raw, "Example feedback") || strings.Contains(raw, "Private feedback") || strings.Contains(raw, first) {
			t.Fatal("record values in discovery")
		}
		return raw
	}
	merchants := []struct{ verb, resource string }{{"read", "app:wholesale"}, {"execute", "app:deployables/reviews"}, {"update", "data"}, {"read", "data"}, {"execute", "app:deployables/wholesale"}, {"create", "data"}}
	// Where places decide, a member decides with these ticks, and whoever helps without them.
	decides := []string{"wholesale/decide", "wholesale/set-up", "reviews/decide"}
	allow := func(person string) {
		t.Helper()
		if auth.PlacesDecide() {
			if person == "user-one" {
				mayToo(t, ctx, owner, person, decides...)
			}
			return
		}
		for _, part := range merchants {
			g := generated("grantSet", map[string]any{"subjectKind": "user", "subjectId": person, "verb": part.verb, "resourceType": part.resource, "effect": "allow"})
			if g["ok"] != true {
				t.Fatal("review grant unavailable", part.resource)
			}
		}
	}
	allow("developer-one")
	if strings.Contains(available(developer, review), "deployableChange.") {
		t.Error("cluster operator inherited merchant decision")
	}
	if records := operator("deployableSection", review)["records"].([]any); len(records) != 0 {
		t.Fatal("cluster operator offered a decision")
	}
	// Whoever owns the instance decides as a merchant does.
	if !strings.Contains(available(owner, review), "deployableChange.approve") || !strings.Contains(fmt.Sprint(generated("deployableSection", review)["records"]), "approve") {
		t.Error("whoever owns the instance is offered no decision")
	}
	person := func(op string, a map[string]any) map[string]any {
		rows := member.mustRows(t, ctx, op, call(t, "builtin "+op, a))
		if len(rows) != 1 {
			t.Fatal("missing review")
		}
		return rows[0]
	}
	if _, e := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", review)); e == nil {
		t.Fatal("ungranted reader")
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = db.ExecContext(ctx, string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,author,body,rating)
 VALUES ('v1:accounts:account:self','wholesale-shop','wholesale-live-store','one','sample','Reader','Example feedback',4),
 ('v1:accounts:account:self','wholesale-shop','another','two','sample','Other','Private feedback',1)`); err != nil {
		t.Fatal(err)
	}
	item := map[string]any{"accountId": "self", "siteId": siteID, "section": "reviews", "selection": "one"}
	if _, e := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", item)); e == nil {
		t.Fatal("ungranted review")
	}
	if rr := sections("reviews")["records"].([]any); len(rr) != 1 || strings.Contains(fmt.Sprint(rr), "feedback") {
		t.Fatal("review list scope")
	}
	waiting := sections("waitingReviews")
	if rows, facts := fmt.Sprint(waiting["records"]), fmt.Sprint(waiting["facts"]); !strings.Contains(rows, "4 of 5") || !strings.Contains(rows, "Waiting") || strings.Contains(rows, "Reader") || strings.Contains(rows, "feedback") || !strings.Contains(facts, "1 waiting") || !strings.Contains(facts, "1 total") {
		t.Fatal("queue counts or scoped projection")
	}
	if panel := operator("deployableSection", item); len(panel["records"].([]any)) != 0 {
		t.Fatal("operator can moderate")
	}
	if panel := generated("deployableSection", item); !strings.Contains(fmt.Sprint(panel["records"]), "publishReview") {
		t.Fatal("whoever owns the instance cannot moderate")
	}
	allow("user-one")
	joins(t, ctx, owner, "user-one", decides...)
	member.signIn(t, ctx, identity, "merchant")
	member.connect(t, ctx, api)
	published := func(want bool) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+public+"/_memql/reads/reviews/published?productHandle=sample&limit=200", nil)
		req.Host = host
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		data, e := io.ReadAll(resp.Body)
		if e != nil || resp.StatusCode != 200 || strings.Contains(string(data), "Private feedback") || strings.Contains(string(data), "actor") || strings.Contains(string(data), "Example feedback") != want {
			t.Fatalf("review publication: %d %s, want the review: %v", resp.StatusCode, data, want)
		}
	}
	published(false)
	mod := func(action string) {
		panel := person("deployableSection", item)
		got := available(member, item)
		if !strings.Contains(got, "deployableChange."+action) || !strings.Contains(got, fmt.Sprint(panel["revision"])) {
			t.Errorf("missing review action %s", action)
		}
		if !strings.Contains(fmt.Sprint(panel["subject"]), "Example feedback") || strings.Contains(fmt.Sprint(panel["subject"]), "Reader") {
			t.Fatal("confirmation context")
		}
		if !strings.Contains(fmt.Sprint(panel["facts"]), "Example feedback") {
			t.Fatal("review text missing")
		}
		req := maps.Clone(item)
		req["revision"] = panel["revision"]
		req["operation"] = action
		if person("deployableChange", req)["applied"] != action {
			t.Fatal("decision not applied")
		}
		if _, e := member.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", req)); e == nil {
			t.Fatal("replay")
		}
	}
	mod("escalate")
	mod("publishReview")
	published(false)
	// Whoever decides about reviews removes one where places decide, and nobody is named for it.
	if panel := person("deployableSection", item); strings.Contains(fmt.Sprint(panel["records"]), "removeReview") != auth.PlacesDecide() {
		t.Fatal("unnamed approver")
	}
	if len(sections("waitingReviews")["records"].([]any)) != 0 || len(sections("publishedReviews")["records"].([]any)) != 1 {
		t.Fatal("review state filtering")
	}
	audit := maps.Clone(item)
	audit["section"] = "reviewLog"
	if rr := sections("reviewLog")["records"].([]any); len(rr) != 2 || !strings.Contains(fmt.Sprint(rr), "Publish review") {
		t.Fatal("missing audit log")
	} else {
		audit["selection"] = rr[1].(map[string]any)["id"]
		page := person("deployableSection", audit)
		if strings.Contains(fmt.Sprint(rr), "Reader") || strings.Contains(fmt.Sprint(rr), "feedback") || !strings.Contains(fmt.Sprint(rr), "sample") || !strings.Contains(fmt.Sprint(sections("reviewLog")["facts"]), "2 decisions") {
			t.Fatal("decision queue context")
		}
		related := page["related"].(map[string]any)
		if related["id"] != "decision."+fmt.Sprint(audit["selection"]) || !strings.Contains(fmt.Sprint(related["note"]), "published") {
			t.Fatal("decision did not resolve scoped review")
		}
		if !strings.Contains(fmt.Sprint(page["facts"]), "Flag for attention") || len(page["records"].([]any)) > 0 {
			t.Fatal("decision detail")
		}
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_review_policy(account_id,site_id,store_id,display,approver) VALUES ('v1:accounts:account:self','wholesale-shop','wholesale-live-store',true,'user-one')`); err != nil {
		t.Fatal(err)
	}
	published(true)
	mod("removeReview.reviewer_request")
	published(false)
	mod("publishReview")
	published(true)
	if _, err = db.ExecContext(ctx, `UPDATE deployables_reviews SET title='Edited' WHERE review_id='one'`); err != nil {
		t.Fatal(err)
	}
	published(false)
	edited := person("deployableSection", audit)
	if !strings.Contains(fmt.Sprint(edited["facts"]), "revision 1") || !strings.Contains(fmt.Sprint(edited["related"]), "revision 2") || !strings.Contains(fmt.Sprint(edited["related"]), "waiting") {
		t.Fatal("prior decision and edited review were confused")
	}
	if rows := fmt.Sprint(sections("waitingReviews")["records"]); !strings.Contains(rows, "Edited") || strings.Contains(rows, "Reader") {
		t.Fatal("current title")
	}
	linked := maps.Clone(item)
	linked["selection"] = edited["related"].(map[string]any)["id"]
	if p := person("deployableSection", linked); !strings.Contains(fmt.Sprint(p["subject"]), "Edited") || !strings.Contains(fmt.Sprint(p["subject"]), "revision 2") {
		t.Fatal("fresh linked review")
	}
	outside := maps.Clone(linked)
	var foreign int64
	err = db.QueryRowContext(ctx, `INSERT INTO deployables_review_decisions(account_id,site_id,store_id,review_id,version,revision,actor,action,reason)
 VALUES ('v1:accounts:account:self','wholesale-shop','another','two',1,1,'user-one','escalate','') RETURNING sequence_id`).Scan(&foreign)
	if err != nil {
		t.Fatal(err)
	}
	outside["selection"] = fmt.Sprintf("decision.%d", foreign)
	if _, err := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", outside)); err == nil {
		t.Fatal("cross-store decision link")
	}
	mod("declineReview.spam_or_advertising")
	published(false)
	if _, err := owner.queries.ExecuteNamed(ctx, "publishedProductReviews", call(t, "builtin publishedProductReviews", map[string]any{"siteId": siteID, "storeId": liveStore, "productHandle": "sample"})); err == nil {
		t.Fatal("direct shopper read")
	}
	if panel := person("deployableSection", item); !strings.Contains(fmt.Sprint(panel["facts"]), "declined") {
		t.Fatal("missing decision")
	}
	// More than a page of matches, plus unrelated later rows. Search
	// happens in the scoped source before totals, ordering and paging.
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,author,body,rating)
 SELECT 'v1:accounts:account:self','wholesale-shop','wholesale-live-store','sample-'||i,'indigo',
 CASE WHEN i<=27 THEN 'Ocean %_ pack' ELSE 'Unrelated' END,'NameOnly','BodyOnly',4 FROM generate_series(1,55) i`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO deployables_review_decisions(account_id,site_id,store_id,review_id,version,revision,actor,action,reason)
 SELECT account_id,site_id,store_id,review_id,1,1,'ActorOnly','escalate','' FROM deployables_reviews WHERE product='indigo'`); err != nil {
		t.Fatal(err)
	}
	filtered := func(section, search string, after any) map[string]any {
		a := map[string]any{"accountId": "self", "siteId": siteID, "section": section, "searchKey": search}
		if after != nil {
			a["after"] = after
		}
		return person("deployableSection", a)
	}
	for _, invalid := range []map[string]any{
		{"section": "reviews", "searchKey": strings.Repeat("x", 81)},
		{"section": "reviews", "selection": "sample-1", "searchKey": "indigo"},
		{"section": "applications", "searchKey": "indigo"},
	} {
		invalid["accountId"], invalid["siteId"] = "self", siteID
		if _, err := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", invalid)); err == nil {
			t.Fatal("invalid search allowed")
		}
	}
	for _, section := range []string{"reviews", "waitingReviews", "reviewWork", "reviewLog"} {
		found := filtered(section, "oCeAn %_", nil)
		first := found["records"].([]any)
		cursor, _ := found["next"].(string)
		if len(first) != 25 || cursor == "" || !strings.Contains(fmt.Sprint(found["facts"]), "27 ") || strings.Contains(fmt.Sprint(found), "Only") || strings.Contains(fmt.Sprint(found), "oCeAn") {
			t.Fatal("scoped literal search", section)
		}
		tail := filtered(section, "oCeAn %_", cursor)
		if len(tail["records"].([]any)) != 2 || tail["next"] != nil {
			t.Fatal("search pagination")
		}
		seen := map[string]bool{}
		for _, r := range append(first, tail["records"].([]any)...) {
			id, _ := r.(map[string]any)["id"].(string)
			if id == "" || seen[id] {
				t.Fatal("missing or repeated match")
			}
			seen[id] = true
		}
		drift := map[string]any{"accountId": "self", "siteId": siteID, "section": section, "searchKey": "indigo", "after": cursor}
		if _, err := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", drift)); err == nil {
			t.Fatal("cursor reused for another filter")
		}
		for _, phrase := range []string{"Only", "%__", "Private feedback"} {
			if len(filtered(section, phrase, nil)["records"].([]any)) != 0 {
				t.Fatal("private field or wildcard match")
			}
		}
	}
	for _, phrase := range []string{"spam or advertising", "Decline", "eDited", "Flag for attention", "INDIGO"} {
		if len(filtered("reviewLog", phrase, nil)["records"].([]any)) == 0 {
			t.Fatal("decision filter")
		}
	}
	if len(filtered("publishedReviews", "indigo", nil)["records"].([]any)) != 0 {
		t.Fatal("wrong publication queue")
	}
	// An edited anchor must not silently move the next page to another priority.
	firstWork := person("deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": "reviewWork"})
	anchor := firstWork["records"].([]any)[24].(map[string]any)["id"]
	cursor, _ := firstWork["next"].(string)
	if len(cursor) != 64 {
		t.Fatal("unbounded priority page cursor")
	}
	if _, err = db.ExecContext(ctx, `UPDATE deployables_reviews SET body='Changed' WHERE account_id='v1:accounts:account:self' AND site_id=$1 AND store_id=$2 AND review_id=$3`, siteID, liveStore, anchor); err != nil {
		t.Fatal(err)
	}
	drift := map[string]any{"accountId": "self", "siteId": siteID, "section": "reviewWork", "after": cursor}
	if _, err := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", drift)); err == nil {
		t.Fatal("stale review task anchor")
	}
	checkReviewManagement(t, ctx, db, siteID, member, person, func(section string) map[string]any {
		return operator("deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": section})
	}, func(op string, args map[string]any) bool {
		_, err := member.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, args))
		return err != nil
	})

	t.Run("buyer review link", func(t *testing.T) { checkReviewLinks(t, ctx, db, public, host, person) })
	decide := func(action string) {
		page := person("deployableSection", review)
		got := available(member, review)
		if !strings.Contains(got, "deployableChange."+action) || !strings.Contains(got, fmt.Sprint(page["revision"])) {
			t.Errorf("missing decision %s", action)
		}
		if !strings.Contains(fmt.Sprint(page["records"]), action) {
			t.Fatal("decision unavailable", action)
		}
		req := map[string]any{"accountId": "self", "siteId": siteID, "section": review["section"], "selection": review["selection"], "operation": action, "revision": page["revision"]}
		if person("deployableChange", req)["applied"] != action {
			t.Fatal("decision failed")
		}
		if _, e := member.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", req)); e == nil {
			t.Fatal("stale decision repeated")
		}
	}
	accessQueue := func(section string, size int) {
		queue := person("deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": section})
		records := queue["records"].([]any)
		if len(records) != size || strings.Contains(fmt.Sprint(records), first) || size == 1 && records[0].(map[string]any)["id"] != review["selection"] {
			t.Fatal("wrong buyer access queue", section)
		}
	}
	for _, section := range []string{"accessPending", "wholesaleWork", "reviewWork"} {
		if _, err := developer.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", map[string]any{"accountId": "self", "siteId": siteID, "section": section})); err == nil {
			t.Fatal("operator received merchant queue", section)
		}
		sections(section)
	}
	for _, who := range []*livePerson{member, owner, developer} {
		target := fm{"app": "deployables", "recordId": siteID, "section": "applications"}
		raw := discoveryRead(t, ctx, who, "appForMe", target)
		if strings.Contains(raw, "searchKey") || strings.Contains(raw, first) || strings.Contains(raw, `"name":"stage"`) != (who != developer) {
			t.Error("private filter or unscoped merchant stages")
		}
		if who != developer {
			for _, state := range []string{"ready", "approved", "rejected", "revoked"} {
				if !strings.Contains(raw, "\""+state+"\"") {
					t.Error("missing merchant filter", state)
				}
			}
			target["selection"] = review["selection"]
			if strings.Contains(discoveryRead(t, ctx, who, "appForMe", target), `"name":"stage"`) {
				t.Error("stage filter on detail")
			}
		}
	}
	checkStage := func(stage string, n int) {
		a := map[string]any{"accountId": "self", "siteId": siteID, "section": "applications", "stage": stage}
		if _, err := developer.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", a)); err == nil {
			t.Fatal("operator received merchant filter")
		}
		page := person("deployableSection", a)
		rows := page["records"].([]any)
		if page["stage"] != stage || len(rows) != n || n == 1 && rows[0].(map[string]any)["id"] != review["selection"] || strings.Contains(fmt.Sprint(page), first) {
			t.Fatal("wrong stage projection", stage)
		}
	}
	checkStage("ready", 1)
	checkStage("rejected", 0)
	accessQueue("accessPending", 0)
	decide("approve")
	checkStage("approved", 1)
	checkStage("ready", 0)
	accessQueue("accessPending", 1)
	if _, err := member.queries.ExecuteNamed(ctx, "wholesaleRecordDecision", call(t, "builtin wholesaleRecordDecision", map[string]any{"applicationId": review["selection"], "transition": "grantVerified"})); err == nil {
		t.Fatal("unreviewed fulfillment")
	}
	review["section"] = "accessPending"
	decide("grantFailed")
	accessQueue("accessPending", 0)
	accessQueue("accessFailed", 1)
	review["section"] = "accessFailed"
	decide("grantRetry")
	accessQueue("accessPending", 1)
	review["section"] = "accessPending"
	decide("grantVerified")
	accessQueue("accessPending", 0)
	review["section"] = "applications"
	if page := person("deployableSection", review); !strings.Contains(fmt.Sprint(page["facts"]), "Approved") || !strings.Contains(fmt.Sprint(page["facts"]), "Access verified") {
		t.Fatal("approval and access are separate")
	}
	decide("revoke")
	checkStage("approved", 0)
	checkStage("revoked", 1)
	accessQueue("accessPending", 1)
	decide("removalFailed")
	accessQueue("accessFailed", 1)
	decide("removalRetry")
	decide("removalVerified")
	accessQueue("accessPending", 0)
	accessQueue("accessFailed", 0)
	if strings.Contains(available(member, review), "deployableChange.") {
		t.Error("decision offered on terminal state")
	}
	if page := person("deployableSection", review); len(page["records"].([]any)) != 0 || !strings.Contains(fmt.Sprint(page["facts"]), "Revoked") {
		t.Fatal("missing terminal decision")
	}

	// An approver also needs current publishing authority. Losing the
	// grant after a review invalidates the existing confirmation.
	displayScope := fm{"accountId": "self", "siteId": siteID, "section": "reviewSettings"}
	// Where places decide, whoever decides about reviews hides them, and loses it with that.
	canHide := func() bool {
		if auth.PlacesDecide() {
			if _, err := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", displayScope)); err != nil {
				return false
			}
		}
		return strings.Contains(available(member, displayScope), "deployableChange.hideReviews")
	}
	if strings.Contains(available(developer, displayScope), "deployableChange.hideReviews") {
		t.Fatal("whoever helps to run the instance hides reviews")
	}
	if canHide() != auth.PlacesDecide() {
		t.Fatal("unapproved review controls")
	}
	if !strings.Contains(available(owner, displayScope), "deployableChange.hideReviews") {
		t.Fatal("whoever owns the instance cannot hide reviews")
	}
	var publish map[string]any
	if auth.PlacesDecide() {
		// It takes nothing more.
	} else if publish = generated("grantSet", fm{"subjectKind": "user", "subjectId": "user-one", "verb": "execute", "resourceType": "app:deployables/publish", "effect": "allow"}); publish["ok"] != true {
		t.Fatal("publish grant refused")
	}
	current := person("deployableSection", displayScope)
	checkProjection(t, ctx, member, displayScope, current["revision"], "hideReviews")
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, "user-one", "wholesale/decide", "wholesale/set-up")
	} else if generated("grantRevoke", fm{"grantId": publish["grantId"]})["ok"] != true {
		t.Fatal("the publish grant stays")
	}
	if canHide() {
		t.Fatal("stale review display authority")
	}
	displayScope["operation"], displayScope["revision"] = "hideReviews", current["revision"]
	if _, e := member.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", displayScope)); e == nil {
		t.Fatal("revoked display change")
	}
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, "user-one", decides...)
	}
	t.Run("review privacy", func(t *testing.T) {
		// Discovery describes export and erasure exactly where the planner offers them.
		described := func(op string, args map[string]any) map[string]any {
			v := person(op, args)
			for _, key := range []string{"exportReviews", "eraseReviewer"} {
				if op == "deployableSection" && strings.Contains(fmt.Sprint(v["records"]), key) {
					checkProjection(t, ctx, member, args, v["revision"], key)
				}
			}
			return v
		}
		checkReviewPrivacy(t, ctx, db, siteID, described, generated, operator, func(args map[string]any) bool {
			who := member
			if auth.PlacesDecide() {
				who = owner
			}
			_, e := who.queries.ExecuteNamed(ctx, "deployableChange", call(t, "builtin deployableChange", args))
			return e != nil
		})
	})
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, "user-one")
	} else {
		leaves(t, ctx, owner, "user-one")
	}
	discoveryDenied(t, ctx, member, "appForMe", discoveryTarget(review))
	if _, e := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", item)); e == nil {
		t.Fatal("revoked moderator")
	}
	if _, e := member.queries.ExecuteNamed(ctx, "deployableSection", call(t, "builtin deployableSection", review)); e == nil {
		t.Fatal("revoked merchant")
	}
	for _, section := range []string{"wholesale", "settings"} {
		for _, operation := range []string{"close", "open"} {
			page := sections(section)
			if generated("deployableChange", map[string]any{"accountId": "self", "siteId": siteID, "section": section, "revision": page["revision"], "operation": operation})["applied"] != operation {
				t.Fatal("toggle failed")
			}
		}
	}
	for _, input := range []struct{ section, operation, key, value string }{
		{"settings", "configure", "theme", "light"}, {"settings", "configureTest", "theme", "dark"}, {"stores", "bindTest", "", previewStore},
	} {
		page := sections(input.section)
		if input.section == "stores" {
			options, ok := page["choices"].([]any)
			if !ok || len(options) < 2 {
				t.Fatal("missing authorized store choices")
			}
			seen := map[string]bool{}
			for _, row := range options {
				option := row.(map[string]any)
				id := option["id"].(string)
				label := id + ".myshopify.com"
				if id == previewStore {
					label += " · Development store"
				}
				if option["label"] == label {
					seen[id] = true
				}
				if len(option) > 3 || option["storefrontTokenRef"] != nil {
					t.Fatal("unexpected store projection")
				}
			}
			if !seen[liveStore] || !seen[previewStore] {
				t.Fatal("incomplete placement options")
			}
		}
		req := map[string]any{"accountId": "self", "siteId": siteID, "section": input.section, "revision": page["revision"], "operation": input.operation, "entry": input.value}
		if input.key != "" {
			req["field"] = input.key
		}
		generated("deployableChange", req)
	}
	placed := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": siteID}))[0]
	if placed["settings"].(map[string]any)["theme"] != "light" || placed["sandboxSettings"].(map[string]any)["theme"] != "dark" || placed["previewBinding"].(map[string]any)["storeId"] != previewStore || placed["binding"].(map[string]any)["storeId"] != liveStore {
		t.Fatal("destinations crossed")
	}
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID})
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	stored := applications()
	if len(stored) != 1 {
		t.Fatalf("step 1: the instance holds %d applications, want 1", len(stored))
	}
	for id, row := range stored {
		if row["ownerUserId"] != ownerID || row["storeId"] != liveStore || row["siteId"] != siteID ||
			row["accountId"] != "v1:accounts:account:self" || row["source"] != "storefront" {
			t.Fatalf("step 1: application %s is held as %v", id, row)
		}
	}
	t.Logf("step 1: the post is 303 to %s; the owner reads one application, held with ownerUserId %s, storeId %s, siteId %s, accountId v1:accounts:account:self",
		thanks, ownerID, liveStore, siteID)

	// 2. The first application was revoked by now, so its address applies again:
	// a second one is written. The same address once more, in another case and
	// with spaces, writes nothing and lands on the same page.
	landsOn("2", post(host, application(first)), thanks)
	again := applications()
	if len(again) != len(stored)+1 {
		t.Fatalf("step 2: %d applications after the revoked address applied again, want %d", len(again), len(stored)+1)
	}
	stored = again
	landsOn("2", post(host, application("  BUYER@example.TEST ")), thanks)
	unchanged("2", stored)
	// An address that only contains that one is somebody else's, so it applies.
	// And the one that is held in capitals is no other address, with letters
	// beyond ASCII either.
	for _, c := range []struct {
		email string
		more  int
	}{{"new-" + first, 1}, {first + ".example", 1}, {"JÜRGEN@KÖLN.example", 1}, {"jürgen@köln.example", 0}} {
		landsOn("2", post(host, application(c.email)), thanks)
		if again = applications(); len(again) != len(stored)+c.more {
			t.Fatalf("step 2: %d applications after %s applied, want %d", len(again), c.email, len(stored)+c.more)
		}
		stored = again
	}
	t.Logf("step 2: the revoked address is 303 to %s with a second application, and once more with nothing written", thanks)

	// 3. With the store closed, a new address and the first one are both
	// refused by name, and nothing is written. This is the declared refusal
	// through the real engine.
	openStore(liveStore, false)
	for _, email := range []string{"second@example.test", first} {
		a := post(host, application(email))
		if a.header.Get("Location") == "/wholesale/problem?reason=failed" {
			t.Fatalf("step 3: a closed store answered failed: the refusal is lost in the error chain the shopper surface " +
				"reads with errors.As, which is the surface's to fix")
		}
		landsOn("3", a, closed)
	}
	unchanged("3", stored)
	openStore(liveStore, true)
	t.Logf("step 3: closed, a new address and the first one are both 303 to %s, nothing written; reopened", closed)

	// 4. A site of another account cannot reach the store: Deployables refuses
	// to bind a site of client-b to the store of self, at creation and after,
	// so a post on that site never reaches the builtin.
	if !auth.PlacesDecide() { // where there is one organization
		mutate("createClientAccount", map[string]any{"accountId": "client-b", "name": "Second account"})
		const otherSite, otherHost = "wholesale-other", "wholesale-other.example.test"
		created := map[string]any{"siteId": otherSite, "hostname": otherHost, "accountId": "client-b", "kind": "shopify_storefront",
			"bundleRef": bundle(otherSite, "other"), "status": "live"}
		bound := map[string]any{}
		for k, v := range created {
			bound[k] = v
		}
		bound["binding"] = map[string]any{"storeId": liveStore}
		_, createdBound := owner.queries.ExecuteNamed(ctx, "createSite", call(t, "mutation createSite", bound))
		if createdBound == nil {
			t.Fatal("step 4: a site of client-b was created bound to the store of self")
		}
		mutate("createSite", created)
		_, boundAfter := owner.queries.ExecuteNamed(ctx, "updateSiteStoreBinding", call(t, "mutation updateSiteStoreBinding",
			map[string]any{"siteId": otherSite, "storeId": liveStore}))
		if boundAfter == nil {
			t.Fatal("step 4: a site of client-b was bound to the store of self")
		}
		mutate("updateSiteShopperForms", map[string]any{"siteId": otherSite, "shopperForms": true})
		if a := post(otherHost, application("third@example.test")); a.code != http.StatusNotFound || a.header.Get("X-Memql-Shopper-Refusal") != "not_available" {
			t.Fatalf("step 4: a post on the site of client-b answered %d (%q) %q, want 404 not_available", a.code, a.header.Get("X-Memql-Shopper-Refusal"), a.body)
		}
		unchanged("4", stored)
		t.Logf("step 4: a site of client-b is refused the store of self, created bound (%v) and bound after (%v); its post is 404 not_available; nothing written",
			createdBound, boundAfter)
	}

	// 5. The sandbox posts against the store it previews. While that store is
	// not set up, the post is refused by name; once it is open, the post is
	// written for the preview store.
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID, "storeId": previewStore})
	pass := sandboxPass(t, ctx, public, sandbox, owner)
	landsOn("5", post(sandbox, application("preview-closed@example.test"), pass...), closed)
	unchanged("5", stored)
	openStore(previewStore, true)
	landsOn("5", post(sandbox, application("preview@example.test"), pass...), thanks)
	previewed := applications()
	if len(previewed) != len(stored)+1 {
		t.Fatalf("step 5: %d applications after the sandbox's post, want %d", len(previewed), len(stored)+1)
	}
	for id, row := range previewed {
		if _, before := stored[id]; !before && row["storeId"] != previewStore {
			t.Fatalf("step 5: the sandbox's application is held for store %v, want %s", row["storeId"], previewStore)
		}
	}
	stored = previewed
	// A store can keep its records after its site moves. Stop offering
	// tasks against a detached store while keeping its history intact.
	previewTarget := fm{"app": "wholesale", "recordType": "store", "recordId": memql.BareShortId(previewStore)}
	verifyBound := func(bound bool) {
		offer := discoveryRead(t, ctx, owner, "appForMe", previewTarget)
		for _, op := range []string{"applicationsForStore", "wholesaleSettingsById", "wholesale.intake"} {
			if strings.Contains(offer, op) != bound {
				t.Errorf("%s did not follow the current store binding (%v)", op, bound)
			}
		}
	}
	verifyBound(true)
	mutate("updateSitePreviewBinding", fm{"siteId": siteID})
	verifyBound(false)
	mutate("updateSitePreviewBinding", fm{"siteId": siteID, "storeId": previewStore})
	verifyBound(true)
	t.Logf("step 5: on the sandbox, before its store is set up the post is 303 to %s; once open it is 303 to %s, written for %s", closed, thanks, previewStore)

	// 6. Every way around the form is refused and writes nothing: the builtin
	// called by someone who is not the site's owner, the write mutation called
	// by anyone, and a raw insert of either concept.
	refused := func(person *livePerson, name, statement string) {
		t.Helper()
		_, err := person.queries.ExecuteNamed(ctx, name, statement)
		if err == nil {
			t.Fatalf("step 6: %s was not refused", statement)
		}
		t.Logf("step 6: %s is refused: %v", name, err)
	}
	direct := map[string]any{"storeId": liveStore, "siteId": siteID, "submissionId": "direct-1", "accountId": "self",
		"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "direct@example.test"}
	refused(developer, "wholesaleSubmitApplication", call(t, "builtin wholesaleSubmitApplication", direct))
	row := map[string]any{"applicationId": "forged-1", "ownerUserId": ownerID, "storeId": liveStore, "siteId": siteID,
		"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "forged@example.test", "accountId": "self",
		"source": "storefront", "submittedAt": time.Now().UTC().Format(time.RFC3339)}
	refused(owner, "createApplicationRow", call(t, "mutation createApplicationRow", row))
	refused(developer, "createApplicationRow", call(t, "mutation createApplicationRow", row))
	insert := func(concept, id string, fields map[string]any) string {
		t.Helper()
		payload, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("insert(%s, id=%s, payload=%s)", parser.QuoteString(concept), parser.QuoteString(id), payload)
	}
	refused(owner, "insert", insert("v1:wholesale:application", "forged-2", map[string]any{"ownerUserId": ownerID, "storeId": liveStore,
		"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": "forged@example.test", "accountId": "self"}))
	refused(owner, "insert", insert("v1:wholesale:wholesaleSettings", "forged-store", map[string]any{"ownerUserId": ownerID,
		"storeId": "forged-store", "accountId": "self", "applicationsOpen": true}))
	unchanged("6", stored)
	if _, ok := held("v1:wholesale:wholesaleSettings")["forged-store"]; ok {
		t.Fatal("step 6: a raw insert wrote a settings row")
	}
	t.Logf("step 6: refused, nothing written: the developer's direct builtin call, the owner's and the developer's createApplicationRow, the owner's raw insert of each concept")

	// 7. A store is set up by the cluster's operators: a signed-in user who is
	// not one is refused, and the store stays open.
	notOperator := settings(member, liveStore, false)
	if notOperator == nil {
		t.Fatal("step 7: a user who is not an operator set the store up")
	}
	if s := held("v1:wholesale:wholesaleSettings")[liveStore]; s == nil || s["applicationsOpen"] != true {
		t.Fatalf("step 7: the live store's settings are %v, want open", s)
	}
	t.Logf("step 7: a user's wholesaleSetSettings is refused (%v), and the live store stays open", notOperator)

	// 8. Two calls of the builtin by the site's owner at once, at one
	// submission id with two addresses: both are answered, and one
	// application is written at that id.
	twin := &livePerson{token: owner.token}
	twin.connect(t, ctx, api)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, person := range []*livePerson{owner, twin} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			args := map[string]any{"storeId": liveStore, "siteId": siteID, "submissionId": "race-1", "accountId": "self",
				"companyName": "Example Co", "applicantName": "Ada Example", "applicantEmail": fmt.Sprintf("race-%d@example.test", i)}
			_, errs[i] = person.queries.ExecuteNamed(ctx, "wholesaleSubmitApplication", call(t, "builtin wholesaleSubmitApplication", args))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("step 8: call %d: %v", i, err)
		}
	}
	raced := applications()
	if _, ok := raced["race-1"]; !ok || len(raced) != len(stored)+1 {
		t.Fatalf("step 8: %d applications, race-1 held %v; want one more, at race-1", len(raced), ok)
	}
	stored = raced
	t.Logf("step 8: two calls at once at race-1 are both answered, and one application is held at race-1 (%v)", stored["race-1"]["applicantEmail"])

	// 9. A name longer than the form's bound is the surface's own refusal, and
	// nothing is written.
	long := application("long@example.test")
	long.Set("applicantName", strings.Repeat("n", 121))
	landsOn("9", post(host, long), "/wholesale/problem?reason=invalid")
	unchanged("9", stored)
	t.Logf("step 9: an applicantName of 121 bytes is 303 to /wholesale/problem?reason=invalid, nothing written")

	// 10. The owner declares thirteen fields for the live store, two of them
	// sealed and one a number. A set-up that then names none keeps them. A
	// post of all sixteen fields lands on the thank-you page; its row holds
	// the eleven plain values, the number as a number, and the two sealed ones
	// as ciphertext with their fingerprints. The owner reads the application
	// without the ciphertext, and reveals one sealed field.
	declaration := []map[string]any{
		{"name": "segment", "required": true, "enum": []string{"A", "B"}},
		{"name": "band", "required": true, "enum": []string{"low", "mid", "high"}},
		{"name": "street", "required": true, "maxLength": 200},
		{"name": "town", "required": true, "maxLength": 120},
		{"name": "region", "required": true, "maxLength": 60},
		{"name": "postcode", "required": true, "maxLength": 20},
		{"name": "branches", "numeric": true, "minimum": 1, "maximum": 9999},
		{"name": "homepage", "maxLength": 300},
		{"name": "telephone", "maxLength": 40},
		{"name": "permit", "maxLength": 60, "sealed": true},
		{"name": "taxId", "maxLength": 20, "sealed": true},
		{"name": "referral", "maxLength": 200},
		{"name": "notes", "maxLength": 4000},
	}
	declare := func(store string, decl []map[string]any) {
		t.Helper()
		if _, err := owner.queries.ExecuteNamed(ctx, "wholesaleSetSettings", call(t, "builtin wholesaleSetSettings",
			map[string]any{"storeId": store, "siteId": siteID, "applicationsOpen": true, "fields": decl})); err != nil {
			t.Fatalf("the owner's declaration for %s: %v", store, err)
		}
	}
	declare(liveStore, declaration)
	openStore(liveStore, true)
	if kept, _ := held("v1:wholesale:wholesaleSettings")[liveStore]["applicationFields"].([]any); len(kept) != len(declaration) {
		t.Fatalf("step 10: the live store's settings hold %d fields after a set-up that names none, want the %d declared", len(kept), len(declaration))
	}
	const taxID, permit = "12-3456789", "RS-0042-7781"
	full := func(email string) url.Values {
		v := application(email)
		for k, s := range map[string]string{"segment": "A", "band": "mid", "street": "1 Example Street", "town": "Example Town",
			"region": "EX", "postcode": "00000", "branches": "3", "homepage": "https://example.test", "telephone": "555-0100",
			"permit": permit, "taxId": taxID, "referral": "A trade fair", "notes": "Two shops and a stall."} {
			v.Set(k, s)
		}
		return v
	}
	byAddress := func(step, email string) (map[string]any, string) {
		t.Helper()
		for id, row := range applications() {
			if row["applicantEmail"] == email {
				return row, id
			}
		}
		t.Fatalf("step %s: no application from %s is held", step, email)
		return nil, ""
	}
	landsOn("10", post(host, full("fields@example.test")), thanks)
	fieldsRow, fieldsID := byAddress("10", "fields@example.test")
	plain := map[string]any{"segment": "A", "band": "mid", "street": "1 Example Street", "town": "Example Town",
		"region": "EX", "postcode": "00000", "branches": float64(3), "homepage": "https://example.test", "telephone": "555-0100",
		"referral": "A trade fair", "notes": "Two shops and a stall."}
	if !reflect.DeepEqual(fieldsRow["details"], plain) {
		t.Fatalf("step 10: the row holds the details %v, want %v", fieldsRow["details"], plain)
	}
	if fingerprints := map[string]any{"permit": "...7781", "taxId": "...6789"}; !reflect.DeepEqual(fieldsRow["sealedFingerprints"], fingerprints) {
		t.Fatalf("step 10: the row holds the fingerprints %v, want %v", fieldsRow["sealedFingerprints"], fingerprints)
	}
	sealedValues, _ := fieldsRow["sealedDetails"].(map[string]any)
	for field, value := range map[string]string{"permit": permit, "taxId": taxID} {
		cipher, _ := sealedValues[field].(string)
		if cipher == "" || strings.Contains(cipher, value) || strings.Contains(cipher, value[len(value)-4:]) {
			t.Fatalf("step 10: %s is not held as ciphertext alone", field)
		}
	}
	if len(sealedValues) != 2 {
		t.Fatalf("step 10: the row seals %d values, want 2", len(sealedValues))
	}
	ownRead := owner.mustRows(t, ctx, "applicationById", call(t, "query applicationById", map[string]any{"applicationId": fieldsID}))
	if len(ownRead) != 1 || ownRead[0]["details"] == nil || ownRead[0]["sealedFingerprints"] == nil {
		t.Fatalf("step 10: the owner reads %d applications at %s, want one with its details and fingerprints", len(ownRead), fieldsID)
	}
	if _, ok := ownRead[0]["sealedDetails"]; ok {
		t.Fatal("step 10: the owner's read of the application carries its ciphertext")
	}
	protectedApp := fm{"app": "wholesale", "recordType": "application", "recordId": memql.BareShortId(fieldsID)}
	ownOffer := discoveryRead(t, ctx, owner, "appForMe", protectedApp)
	if !strings.Contains(ownOffer, "wholesale.reveal") || strings.Contains(ownOffer, taxID) || strings.Contains(ownOffer, "taxId") || strings.Contains(ownOffer, "sealedFingerprints") || strings.Contains(ownOffer, "wholesaleRevealApplicationField") {
		t.Error("audited field review missing or disclosed field material")
	}
	if strings.Contains(discoveryRead(t, ctx, developer, "myApps", nil), `"id":"wholesale"`) && strings.Contains(discoveryRead(t, ctx, developer, "appForMe", protectedApp), "wholesale.reveal") {
		t.Error("developer inherited reveal offer")
	}
	revealed := owner.mustRows(t, ctx, "wholesaleRevealApplicationField", call(t, "builtin wholesaleRevealApplicationField",
		map[string]any{"applicationId": fieldsID, "field": "taxId"}))
	if len(revealed) != 1 || revealed[0]["field"] != "taxId" || revealed[0]["value"] != taxID {
		t.Fatalf("step 10: the owner's reveal of taxId answered %d rows, the posted value: %v", len(revealed),
			len(revealed) == 1 && revealed[0]["value"] == taxID)
	}
	stored = applications()
	t.Logf("step 10: thirteen fields declared and kept by a set-up naming none; a post of sixteen is 303 to %s; the row holds 11 plain values (branches %v), fingerprints %v and 2 ciphertexts; the owner's read carries no ciphertext; the owner's reveal of taxId answers the posted value",
		thanks, fieldsRow["details"].(map[string]any)["branches"], fieldsRow["sealedFingerprints"])

	// 11. A sealed field is the owner's: the developer's reveal is refused as
	// a part not held, and so is the developer's set-up that names fields, the
	// store's own with taxId no longer sealed, which leaves the declaration as
	// the owner made it. The developer's set-up that names none is admitted
	// and keeps it. A post that adds an input the store does not declare lands
	// on the thank-you page, and the input reaches no row.
	notHeld := func(what string, err error) {
		t.Helper()
		var refusal *client.QueryError
		if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || refusal.ProtocolCode != "capability_not_held" {
			t.Fatalf("step 11: %s: %v, want PermissionDenied capability_not_held", what, err)
		}
	}
	_, developerReveal := developer.queries.ExecuteNamed(ctx, "wholesaleRevealApplicationField", call(t, "builtin wholesaleRevealApplicationField",
		map[string]any{"applicationId": fieldsID, "field": "taxId"}))
	notHeld("the developer's reveal", developerReveal)
	owners, err := fields.Parse(declaration)
	if err != nil {
		t.Fatal(err)
	}
	declaredNow := func(after string) {
		t.Helper()
		decl, err := fields.Parse(held("v1:wholesale:wholesaleSettings")[liveStore]["applicationFields"])
		if err != nil || !reflect.DeepEqual(fields.Values(decl), fields.Values(owners)) {
			t.Fatalf("step 11: after %s the live store declares %v (%v), want the owner's %v", after, fields.Values(decl), err, fields.Values(owners))
		}
	}
	unsealed := make([]map[string]any, len(declaration))
	for i, field := range declaration {
		unsealed[i] = maps.Clone(field)
		if field["name"] == "taxId" {
			delete(unsealed[i], "sealed")
		}
	}
	if auth.PlacesDecide() { // where setting a store up is a permission of its own
		mayToo(t, ctx, owner, "developer-one", "wholesale/see", "wholesale/set-up")
	}
	_, developerDeclares := developer.queries.ExecuteNamed(ctx, "wholesaleSetSettings", call(t, "builtin wholesaleSetSettings",
		map[string]any{"storeId": liveStore, "siteId": siteID, "applicationsOpen": true, "fields": unsealed}))
	notHeld("the developer's set-up unsealing taxId", developerDeclares)
	declaredNow("the developer's refused set-up")
	if err := settings(developer, liveStore, true); err != nil {
		t.Fatalf("step 11: the developer's set-up naming no fields: %v", err)
	}
	declaredNow("the developer's set-up naming none")
	rogue := full("rogue@example.test")
	rogue.Set("rogue", "x")
	landsOn("11", post(host, rogue), thanks)
	rogueRow, _ := byAddress("11", "rogue@example.test")
	if details, _ := rogueRow["details"].(map[string]any); len(details) != len(plain) || details["rogue"] != nil {
		t.Fatalf("step 11: the row holds the details %v, want the %d declared and no rogue", details, len(plain))
	}
	stored = applications()
	t.Logf("step 11: the developer's reveal (%v) and set-up unsealing taxId (%v) are refused PermissionDenied capability_not_held, "+
		"and the store keeps the owner's declaration, as it does after the developer's set-up naming none; a post adding rogue=x is "+
		"303 to %s and its row's details hold no rogue", developerReveal, developerDeclares, thanks)

	// 12. Two stores, two declarations: the preview store declares only
	// segment, of C and D. On the sandbox, a post of segment C and of a sealed
	// field the preview store does not declare is written with segment alone
	// and nothing sealed; on the live host the same segment is the surface's
	// own refusal, and nothing is written.
	declare(previewStore, []map[string]any{{"name": "segment", "enum": []string{"C", "D"}}})
	preview := application("preview-fields@example.test")
	preview.Set("segment", "C")
	preview.Set("taxId", "99-1234567")
	landsOn("12", post(sandbox, preview, pass...), thanks)
	previewRow, _ := byAddress("12", "preview-fields@example.test")
	if !reflect.DeepEqual(previewRow["details"], map[string]any{"segment": "C"}) || previewRow["storeId"] != previewStore ||
		previewRow["sealedDetails"] != nil || previewRow["sealedFingerprints"] != nil {
		t.Fatalf("step 12: the sandbox's row holds the details %v for store %v, sealed %v",
			previewRow["details"], previewRow["storeId"], previewRow["sealedFingerprints"])
	}
	stored = applications()
	live := full("live-c@example.test")
	live.Set("segment", "C")
	landsOn("12", post(host, live), "/wholesale/problem?reason=invalid")
	unchanged("12", stored)
	t.Logf("step 12: on the sandbox, segment=C and an undeclared sealed field are 303 to %s with details {segment: C} and nothing sealed; on the live host segment=C is 303 to /wholesale/problem?reason=invalid, nothing written",
		thanks)

	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	joins(t, ctx, owner, "user-one", decides...)
	member.signIn(t, ctx, identity, "merchant")
	member.connect(t, ctx, api)
	exerciseWholesaleProgram(t, ctx, member, siteID, fieldsID, person, operator)
	leaves(t, ctx, owner, "user-one")
}
