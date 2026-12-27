//go:build live

package live

// instance_owner_live_test.go -- whoever owns the instance does in the organization that
// somebody else owns what its pages offer, with no place in it: they decide on an application
// and on a review, take one down that another person was named for, erase what a writer wrote,
// give a website an access code, look after its web addresses and archive it. A developer and an
// admin of the instance do none of it. They also look after a repository that somebody else added.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/siteaccess"
)

const deskHost = "desk.example.test"

// sampleReviews gives the website shop reviews for which somebody else is named, and makes the
// website outlet, which has one and names nobody. The website desk has a closed part.
func sampleReviews(t *testing.T, ctx context.Context, db *sql.DB, owner *livePerson) {
	t.Helper()
	owner.mustRows(t, ctx, "createSite", call(t, "mutation createSite", fm{"siteId": "outlet", "hostname": "outlet.example.test", "accountId": "self", "kind": "shopify_storefront", "bundleRef": "blob://sites/outlet/v1/", "status": "live"}))
	owner.mustRows(t, ctx, "createStore", call(t, "mutation createStore", fm{"storeId": "beta", "domain": "outlet.myshopify.com"}))
	owner.mustRows(t, ctx, "updateSiteStoreBinding", call(t, "mutation updateSiteStoreBinding", fm{"siteId": "outlet", "storeId": "beta"}))
	gatedDesk(t, ctx, db, owner, "self", deskHost)
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{string(schema),
		`INSERT INTO deployables_review_policy(account_id,site_id,store_id,display,approver) VALUES('v1:accounts:account:self','shop','alpha',true,'somebody')`,
		`INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,body,state) VALUES
 ('v1:accounts:account:self','shop','alpha','waits','item','Title','private-text','waiting'),
 ('v1:accounts:account:self','shop','alpha','shows','item','Title','private-text','published'),
 ('v1:accounts:account:self','shop','alpha','leaves','item','Title','private-text','published'),
 ('v1:accounts:account:self','outlet','beta','lone','item','Title','private-text','published'),
 ('v1:accounts:account:self','outlet','beta','gone','item','Title','private-text','published')`} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
}

// changes opens a page as this person and confirms one operation of it.
func (p *livePerson) changes(t *testing.T, ctx context.Context, read, write string, asked fm, operation string, more fm) (client.Row, error) {
	page, err := p.queries.ExecuteNamed(ctx, read, call(t, "builtin "+read, asked))
	if err != nil {
		return nil, err
	}
	confirmed := maps.Clone(asked)
	confirmed["operation"], confirmed["revision"] = operation, page.Rows()[0]["revision"]
	maps.Copy(confirmed, more)
	done, err := p.queries.ExecuteNamed(ctx, write, call(t, "builtin "+write, confirmed))
	if err != nil {
		return nil, err
	}
	if row := done.Rows()[0]; row["applied"] == operation {
		return row, nil
	}
	return nil, fmt.Errorf("answered %v", done.Rows())
}

// instanceOwnerLooksAfterASource has the owner of the instance look after a repository that the
// developer added with their own token. Its connection stays the developer's: whoever owns the
// instance may put one of their own in its place, and neither checks theirs nor reads what it is
// called. An admin of the instance does none of it.
func instanceOwnerLooksAfterASource(t *testing.T, ctx context.Context, owner, developer, admin *livePerson) {
	t.Helper()
	upstream := sourceFixture(t)
	const manifest = "formatVersion: 1\nname: guide\ndeployables: [{name: guide, kind: static, path: ., deployment: {slug: guide}}]"
	files := map[string]string{"memql-package.yaml": manifest, "dist/index.html": "guide"}
	upstream.advance(t, strings.Repeat("a", 40), files)
	saved, err := developer.queries.ExecuteNamed(ctx, "sourceCredentialCreate", call(t, "builtin sourceCredentialCreate", fm{"label": "Guide", "host": "github.com", "token": upstream.token}))
	if err != nil {
		t.Fatal("the developer cannot save a connection")
	}
	developer.mustRows(t, ctx, "createPackage", call(t, "mutation createPackage", fm{"packageId": "guide", "accountId": "self", "name": "guide",
		"sourceKind": "repo", "repoUrl": upstream.repoURL, "repoRef": "main", "credentialId": saved.Rows()[0]["credentialId"], "autoDeploy": false}))

	list, one := fm{"accountId": "self"}, fm{"accountId": "self", "selection": "guide"}
	reads := func(p *livePerson, name string, asked fm) string {
		t.Helper()
		result, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, asked))
		if err != nil {
			return ""
		}
		return fmt.Sprint(result.Rows())
	}
	for who, p := range map[string]*livePerson{"the developer": developer, "the Instance Owner": owner, "the admin": admin} {
		if listed := strings.Contains(reads(p, "deployablePlacement", list), "Review private sandbox placements"); listed != (p != admin) {
			t.Errorf("%s has the repository to place: %v", who, listed)
		}
		if connects := strings.Contains(reads(p, "deployablePlacement", one), "checkConnection"); connects != (p == developer) {
			t.Errorf("%s is offered its connection: %v", who, connects)
		}
	}
	places := func(p *livePerson, operation string) {
		t.Helper()
		if _, err := p.changes(t, ctx, "deployablePlacement", "deployablePlacement", one, operation, nil); err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
	}
	// Each of the two cancels what the other began, and the owner places the website.
	places(developer, "analyze")
	places(owner, "checkSource")
	places(owner, "cancelAnalysis")
	places(owner, "analyze")
	places(developer, "checkSource")
	places(developer, "cancelAnalysis")
	places(owner, "analyze")
	places(owner, "build")
	site := owner.mustRows(t, ctx, "sitesForPackage", call(t, "query sitesForPackage", fm{"packageId": "guide"}))
	if len(site) != 1 || site[0]["status"] != "draft" || site[0]["candidateRef"] == nil || site[0]["candidateRef"] == "" {
		t.Fatalf("the website that the Instance Owner placed reads %v", site)
	}
	tracking := fm{"accountId": "self", "siteId": memql.BareShortId(fmt.Sprint(site[0]["id"])), "section": "tracking"}
	upstream.advance(t, strings.Repeat("b", 40), files)
	for _, c := range []struct{ operation, status, observed string }{
		{"checkSource", "active", strings.Repeat("b", 40)}, {"archiveSource", "archived", strings.Repeat("b", 40)}, {"restoreSource", "active", strings.Repeat("b", 40)},
	} {
		if _, err := admin.changes(t, ctx, "deployableSection", "deployableChange", tracking, c.operation, nil); err == nil {
			t.Errorf("%s by the admin", c.operation)
		}
		if _, err := owner.changes(t, ctx, "deployableSection", "deployableChange", tracking, c.operation, nil); err != nil {
			t.Fatalf("%s: %v", c.operation, err)
		}
		if row := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", fm{"packageId": "guide"})); len(row) != 1 || row[0]["status"] != c.status || row[0]["latestKnownVersion"] != c.observed ||
			memql.BareShortId(fmt.Sprint(row[0]["ownerUserId"])) != developer.id {
			t.Errorf("after %s the repository reads %v", c.operation, row)
		}
	}
	connection := maps.Clone(tracking)
	connection["section"] = "sourceConnection"
	if theirs := reads(developer, "deployableSection", connection); !strings.Contains(theirs, "checkConnection") || !strings.Contains(theirs, "Guide") {
		t.Errorf("the connection reads %s for the developer", theirs)
	}
	if page := reads(owner, "deployableSection", connection); !strings.Contains(page, "Somebody else's") || strings.Contains(page, "checkConnection") || strings.Contains(page, "Guide") || strings.Contains(page, developer.id) {
		t.Errorf("the connection of the developer reads %s for the Instance Owner", page)
	}
	if page := reads(admin, "deployableSection", connection); page != "" {
		t.Errorf("the connection of the developer reads %s for the admin", page)
	}
}

// instanceOwnerWorks has the owner of the instance do each of it, after the others tried.
func instanceOwnerWorks(t *testing.T, ctx context.Context, db *sql.DB, public string, owner *livePerson, others map[string]*livePerson) {
	t.Helper()
	code := siteaccess.Digest("the closed part of the website desk")
	connectionSecret("access code", code)
	applications := owner.mustRows(t, ctx, "applicationsForStore", call(t, "query applicationsForStore", fm{"storeId": "alpha"}))
	if len(applications) == 0 {
		t.Fatal("no application to decide on")
	}
	application := memql.BareShortId(fmt.Sprint(applications[0]["id"]))
	changes := func(p *livePerson, site, section, selection, operation string, more fm) (client.Row, error) {
		asked := fm{"accountId": "self", "siteId": site, "section": section}
		if selection != "" {
			asked["selection"] = selection
		}
		return p.changes(t, ctx, "deployableSection", "deployableChange", asked, operation, more)
	}
	only := func(what string, does func(p *livePerson) error) {
		t.Helper()
		for _, role := range []string{"developer", "admin"} {
			if err := does(others[role]); err == nil {
				t.Errorf("the %s %s", role, what)
			}
		}
		if err := does(owner); err != nil {
			t.Errorf("the Instance Owner %s: %v", what, err)
		}
	}
	for _, c := range []struct {
		what, site, section, selection, operation string
		more                                      fm
	}{
		{"approves an application", "shop", "applications", application, "approve", nil},
		{"publishes a review", "shop", "reviews", "waits", "publishReview", nil},
		{"takes a review down that somebody else is named for", "shop", "reviews", "shows", "removeReview.unrelated", nil},
		{"erases what a writer wrote", "shop", "reviews", "leaves", "eraseReviewer", nil},
		{"takes a review down that nobody is named for", "outlet", "reviews", "lone", "removeReview.unrelated", nil},
		{"erases what a writer wrote where nobody is named", "outlet", "reviews", "gone", "eraseReviewer", nil},
		{"gives a website an access code", "desk", "siteAccess", "gate-reports", "issueAccess",
			fm{"passLabelKey": "Reports", "passSubjectKey": "", "passMinutesKey": "90", "passDigestKey": siteaccess.Digest(code)}},
	} {
		only(c.what, func(p *livePerson) error {
			_, err := changes(p, c.site, c.section, c.selection, c.operation, c.more)
			return err
		})
	}
	for _, site := range []string{"shop", "outlet"} {
		only("downloads the reviews of "+site, func(p *livePerson) error {
			file, err := changes(p, site, "reviewSettings", "", "exportReviews", nil)
			if text := fmt.Sprint(file["document"]); err == nil && (!json.Valid([]byte(text)) || !strings.Contains(text, "memql.reviews.export/v1")) {
				err = fmt.Errorf("the file reads %.60s", text)
			}
			return err
		})
	}
	only("hides the reviews", func(p *livePerson) error {
		_, err := changes(p, "shop", "reviewSettings", "", "hideReviews", nil)
		return err
	})

	// The record says who did it, and not who was named.
	var states, decisions, hidden string
	if err := db.QueryRowContext(ctx, `SELECT (SELECT string_agg(review_id||' '||state,', ' ORDER BY review_id) FROM deployables_reviews),
 (SELECT string_agg(DISTINCT actor,', ') FROM deployables_review_decisions),
 (SELECT string_agg(actor||' '||action,', ') FROM deployables_review_policy_changes)`).Scan(&states, &decisions, &hidden); err != nil {
		t.Fatal(err)
	}
	if states != "gone removed, leaves removed, lone removed, shows removed, waits published" || decisions != owner.id || hidden != owner.id+" hideReviews" {
		t.Errorf("the reviews are %s, decided by %q, and hidden by %q", states, decisions, hidden)
	}
	detail := owner.mustRows(t, ctx, "deployableSection", call(t, "builtin deployableSection", fm{"accountId": "self", "siteId": "shop", "section": "applications", "selection": application}))
	if facts := fmt.Sprint(detail[0]["facts"]); !strings.Contains(facts, "Approved") {
		t.Errorf("the application reads %s", facts)
	}
	for given, want := range map[string]int{code: http.StatusOK, siteaccess.Digest("another code"): http.StatusForbidden} {
		answer := pageRequest{method: http.MethodPost, address: public, host: deskHost, origin: "https://" + deskHost, path: "/_memql/access", body: fm{"code": given}}.send(t, ctx)
		if answer.status != want {
			t.Errorf("the website answers %d to a code, want %d", answer.status, want)
		}
	}

	only("adds a web address", func(p *livePerson) error {
		_, err := p.queries.ExecuteNamed(ctx, "customDomainAdd", call(t, "builtin customDomainAdd", fm{"siteId": "shop", "hostname": "www.shop.example"}))
		return err
	})
	addresses := func(p *livePerson) []client.Row {
		t.Helper()
		result, err := p.queries.ExecuteNamed(ctx, "customDomainsForSite", call(t, "query customDomainsForSite", fm{"siteId": "shop"}))
		if err != nil {
			return nil
		}
		return result.Rows()
	}
	seen := addresses(owner)
	if len(seen) != 1 || len(addresses(others["developer"])) != 0 || len(addresses(others["admin"])) != 0 {
		t.Fatalf("the Instance Owner sees the web addresses %v, or somebody else sees one", seen)
	}
	address := fm{"domainId": seen[0]["id"]}
	if said := owner.mustRows(t, ctx, "customDomainDNSGuidance", call(t, "builtin customDomainDNSGuidance", address)); !strings.Contains(fmt.Sprint(said), "_memql-verify.www.shop.example") {
		t.Errorf("what a web address waits for reads %v", said)
	}
	only("removes a web address", func(p *livePerson) error {
		_, err := p.queries.ExecuteNamed(ctx, "removeCustomDomain", call(t, "mutation removeCustomDomain", address))
		return err
	})
	only("archives a website", func(p *livePerson) error {
		_, err := p.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf(`insert(%s, id=%s, payload={"status":"archived"})`,
			parser.QuoteString("v1:deployables:site"), parser.QuoteString("v1:deployables:site:outlet")))
		return err
	})
	if site := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", fm{"siteId": "outlet"})); len(site) != 1 || site[0]["status"] != "archived" {
		t.Errorf("the archived website reads %v", site)
	}
}
