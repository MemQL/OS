//go:build live

package live

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery/discoverytest"
	_ "github.com/MemQL/OS/wholesale"
	"github.com/uptrace/bun/driver/pgdriver"
)

// TestPeopleCommandLive runs the people commands as the people who would: first on an
// instance whose one owner holds both owner roles, then with an Organization
// Owner and an Instance Owner, who does everything. What a role opens is judged by the work itself: a
// decision on a wholesale application, a published review and a saved audience,
// each asked for over the connection the person had open all along.
func TestPeopleCommandLive(t *testing.T) {
	discoverytest.RolesDecide(t)
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 14*time.Minute)
	defer cancel()
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	m := signInMailbox{&fakeACS{key: key, next: http.DefaultTransport}, make(chan string, 1)}
	http.DefaultTransport = m
	t.Cleanup(func() { http.DefaultTransport = m.next })
	const endpoint = "https://" + liveACSHost
	dsn := dbtest.EmptyDatabase(t, "people by command")
	for name, value := range map[string]string{
		"MEMQL_DATABASE_DSN":                  dsn,
		"MEMQL_FILE_STORAGE_DIR":              t.TempDir(),
		"MEMQL_DOMAIN":                        "example.test",
		"MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin,
		"MEMQL_SHOPPER_FORM_RATE_PER_MINUTE":  "100",
		"MEMQL_GENERATED_CHANGES":             "on",
		"MEMQL_PRODUCT_REVIEWS":               "on",
		secret.EnvMasterKey:                   hex.EncodeToString(master),
	} {
		t.Setenv(name, value)
	}
	_, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	bff, web, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	owner.mustRows(t, ctx, "emailSetConnection", call(t, "builtin emailSetConnection", map[string]any{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)}))

	// A shop that takes wholesale applications and holds reviews.
	const shop, store, host = "people-shop", "people-shop-store", "people-shop.example.test"
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := sites.UploadBundle(ctx, files, shop, map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"mutation createSite", map[string]any{"siteId": shop, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"}},
		{"mutation createStore", map[string]any{"storeId": store, "domain": store + ".example.test"}},
		{"mutation updateSiteStoreBinding", map[string]any{"siteId": shop, "storeId": store}},
		{"mutation updateSiteShopperForms", map[string]any{"siteId": shop, "shopperForms": true}},
		{"builtin wholesaleSetSettings", map[string]any{"siteId": shop, "storeId": store, "applicationsOpen": true,
			"fields": []map[string]any{{"name": "taxId", "maxLength": 20, "sealed": true}}}},
	} {
		_, name, _ := strings.Cut(c.name, " ")
		owner.mustRows(t, ctx, name, call(t, c.name, c.args))
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	defer db.Close()
	schema, err := os.ReadFile("deployables/reviews.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}

	n := newsletterLive{binary: binary, api: api, node: bff, owner: owner, people: []*livePerson{owner}}
	runs := func(p *livePerson, args ...string) map[string]any {
		t.Helper()
		out, said, err := n.osDeploy(t, ctx, p, args...)
		if err != nil {
			t.Fatalf("os-deploy %q: %s", args, said)
		}
		return out
	}
	refuses := func(p *livePerson, says string, args ...string) {
		t.Helper()
		if out, said, err := n.osDeploy(t, ctx, p, args...); err == nil || !strings.Contains(said, says) {
			t.Errorf("os-deploy %q answered %v, %q; want a refusal that says %q", args, out, said, says)
		} else {
			t.Logf("os-deploy %s: %s", strings.Join(args, " "), said)
		}
	}
	// joins opens the link person-invite or person-link printed, as the person.
	joins := func(out map[string]any, state string) *livePerson {
		t.Helper()
		p := &livePerson{passkey: newPasskey(t, liveOrigin)}
		if status, body := p.register(t, signIn, "Enrolment "+codeOf(t, out)); status != http.StatusOK {
			t.Fatalf("the link of %s: %d %s", state, status, body)
		}
		p.signIn(t, ctx, signIn, state)
		p.connect(t, ctx, api)
		n.people = append(n.people, p)
		return p
	}

	// The work of each app, and work none of the three roles opens.
	asks := func(p *livePerson, name string, args map[string]any) (map[string]any, error) {
		_, bare, _ := strings.Cut(name, " ")
		res, err := p.queries.ExecuteNamed(ctx, bare, call(t, name, args))
		if err != nil {
			return nil, err
		}
		if len(res.Rows()) == 0 {
			return nil, errors.New("no row")
		}
		return res.Rows()[0], nil
	}
	jobs, application := 0, ""
	instance, err := memql.ContextAsInstance(ctx, "system:people-test")
	if err != nil {
		t.Fatal(err)
	}
	type job struct {
		name string
		do   func(p *livePerson, id string) error
	}
	work := []job{
		{"wholesale", func(p *livePerson, id string) error {
			form := url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {id + "@example.test"}, "taxId": {"98-7654321"}}
			if a := askSite(t, ctx, public, host, http.MethodPost, "/_memql/forms/wholesale/application", form.Encode(),
				map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + host}); a.code != http.StatusSeeOther {
				t.Fatalf("the application: %d %s", a.code, a.body)
			}
			res, err := bff.Engine().Execute(memql.ContextWithFreshRead(instance), "concept==v1:wholesale:application")
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range memql.MaterializeRows(res) {
				payload, _ := row["payload"].(map[string]any)
				if payload == nil {
					payload = row
				}
				if payload["applicantEmail"] == id+"@example.test" {
					application = memql.BareShortId(fmt.Sprint(row["id"]))
					_, err := asks(p, "builtin wholesaleRecordDecision", map[string]any{"applicationId": application, "transition": "reject"})
					return err
				}
			}
			t.Fatal("the application is not held")
			return nil
		}},
		{"reviews", func(p *livePerson, id string) error {
			if _, err := db.ExecContext(ctx, `INSERT INTO deployables_reviews(account_id,site_id,store_id,review_id,product,title,body)
 VALUES('v1:accounts:account:self',$1,$2,$3,'item','Title','Text')`, shop, store, id); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"accountId": "self", "siteId": shop, "section": "reviews", "selection": id}
			page, err := asks(p, "builtin deployableSection", args)
			if err != nil {
				return err
			}
			args["operation"], args["revision"] = "publishReview", page["revision"]
			_, err = asks(p, "builtin deployableChange", args)
			return err
		}},
		{"email", func(p *livePerson, id string) error {
			_, err := asks(p, "builtin campaignSaveAudience", map[string]any{"audienceId": id, "accountId": "self", "name": id})
			return err
		}},
		{"sealed fields", func(p *livePerson, id string) error {
			_, err := asks(p, "builtin wholesaleRevealApplicationField", map[string]any{"applicationId": application, "field": "taxId"})
			return err
		}},
		{"wholesale settings", func(p *livePerson, id string) error {
			_, err := asks(p, "builtin wholesaleSetSettings", map[string]any{"siteId": shop, "storeId": store, "applicationsOpen": true})
			return err
		}},
		{"site", func(p *livePerson, id string) error {
			_, err := asks(p, "mutation updateSiteShopperForms", map[string]any{"siteId": shop, "shopperForms": true})
			return err
		}},
		{"sign-ins", func(p *livePerson, id string) error {
			_, err := asks(p, "mutation createUser", map[string]any{"userId": id, "displayName": id, "primaryEmail": id + "@example.test", "role": "viewer"})
			return err
		}},
		{"grants", func(p *livePerson, id string) error {
			row, err := asks(p, "builtin grantSet", map[string]any{"subjectKind": "user", "subjectId": "nobody", "verb": "read", "resourceType": "app:campaigns", "effect": "allow"})
			if err == nil && row["code"] == "grant_caller_not_permitted" {
				err = errors.New("grant_caller_not_permitted")
			}
			return err
		}},
	}
	try := func(p *livePerson, name string) error {
		jobs++
		return work[slices.IndexFunc(work, func(j job) bool { return j.name == name })].do(p, fmt.Sprintf("job-%d", jobs))
	}
	// opens compares the work a person can do, and what they can read, with want.
	opens := func(step string, p *livePerson, want ...string) {
		t.Helper()
		var got []string
		for _, w := range work {
			if err := try(p, w.name); err == nil {
				got = append(got, w.name)
			} else if slices.Contains(want, w.name) {
				t.Logf("%s: %s: %v", step, w.name, err)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: open %q, want %q", step, got, want)
		}
		for query, app := range map[string]string{"applicationsForStore": "wholesale", "audiences": "email", "searchUsers": "sign-ins"} {
			args := map[string]map[string]any{"applicationsForStore": {"storeId": store}, "audiences": {"accountId": "self"}, "searchUsers": {"search": "example"}}[query]
			res, err := p.queries.ExecuteNamed(ctx, query, call(t, "query "+query, args))
			if reads := err == nil && len(res.Rows()) > 0; reads != slices.Contains(want, app) {
				t.Errorf("%s: %s read: %v, want %v", step, query, reads, !reads)
			}
		}
	}

	again := func(p *livePerson, at string) {
		t.Helper()
		p.signIn(t, ctx, at, "again")
		p.connect(t, ctx, api)
	}
	role := func(by *livePerson, email, role, was string) {
		t.Helper()
		if out := runs(by, "person-role", "--person", email, "--role", role); out["role"] != role || out["was"] != was {
			t.Errorf("person-role %s %s answered %v, want it in place of %q", email, role, out, was)
		}
	}
	const ana, bea = "ana@example.test", "bea@example.test"
	var everything []string
	for _, w := range work {
		everything = append(everything, w.name)
	}

	// 1. One owner with both roles sets the three roles up, invites somebody and
	// changes what they hold. The person stays on the connection they opened
	// first: every change counts at their next request.
	opens("the owner of everything", owner, everything...)
	openTo := func(p *livePerson, want string) {
		t.Helper()
		if out := runs(p, "my-access"); fmt.Sprint(out["opens"]) != want {
			t.Errorf("my-access answered %v, want %s", out["opens"], want)
		}
	}
	openTo(owner, "map[email:true reviews:true wholesale:true]")
	// A group with a role's name is there already, and somebody is in it. The first
	// run shows them and opens nothing to them, and makes no other group.
	const dana = "dana@example.test"
	joined := runs(owner, "person-invite", "--email", dana, "--name", "Dana Example", "--role", "member")
	taken, revision := "", owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", map[string]any{"accountId": "self"}))[0]["revision"]
	for _, args := range []map[string]any{{"operation": "createGroup", "name": "Email only"}, {"operation": "groupMembers", "userIds": []any{joined["id"]}}} {
		args["accountId"], args["revision"], args["groupId"] = "self", revision, taken
		page := owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", args))[0]
		revision = page["revision"]
		if id, made := page["groupId"].(string); made {
			taken = id
		}
	}
	opened := func() int {
		return len(owner.mustRows(t, ctx, "grantsForSubject", call(t, "query grantsForSubject", map[string]any{"subjectKind": "group", "subjectId": taken})))
	}
	for _, args := range [][]string{{"person-roles"}, {"person-roles", "--email", taken}} {
		out := runs(owner, args...)
		if out["ready"] != false || out["confirm"] == nil || fmt.Sprint(out["groups"]) != "map[email:"+taken+"]" || fmt.Sprint(out["people"]) != fmt.Sprintf("map[email:[map[email:%s id:%s name:Dana Example]]]", dana, joined["id"]) {
			t.Fatalf("%v answered %v", args, out)
		}
		refuses(owner, "nothing was changed: --confirm is not for the people who are in these groups now", append(args, "--confirm", "0123456789abcdef")...)
		if n := opened(); n != 0 {
			t.Errorf("%v opened %d things before it was confirmed", args, n)
		}
	}
	waits := runs(owner, "person-roles")
	if out := runs(owner, "person-roles", "--confirm", fmt.Sprint(waits["confirm"])); out["ready"] != true || opened() == 0 || len(out["groups"].(map[string]any)) != 3 {
		t.Fatalf("person-roles, confirmed, answered %v", out)
	}
	for range 2 {
		if out := runs(owner, "person-roles"); out["ready"] != true || fmt.Sprint(out["people"]) != fmt.Sprint(waits["people"]) {
			t.Fatalf("person-roles answered %v", out)
		}
	}
	runs(owner, "person-remove", "--person", dana)
	invited := runs(owner, "person-invite", "--email", ana, "--name", "Ana Example", "--role", "wholesale")
	if invited["role"] != "wholesale" || invited["added"] != true || invited["next"] != nil {
		t.Fatalf("person-invite answered role %v, added %v, next %v", invited["role"], invited["added"], invited["next"])
	}
	first := joins(invited, "ana")
	// Inviting them again changes no role they have.
	refuses(owner, "Ana Example has the role wholesale already, and an invitation does not change it, so nothing was done. This does: person-role --person "+ana+" --role email", "person-invite", "--email", ana, "--role", "email")
	if out := runs(owner, "person-invite", "--email", ana, "--role", "wholesale"); out["role"] != "wholesale" || out["added"] != false || out["link"] != nil {
		t.Errorf("person-invite answered %v for the role they have", out)
	}
	openTo(first, "map[email:false reviews:false wholesale:true]")
	opens("wholesale", first, "wholesale")
	role(owner, ana, "reviews", "wholesale")
	opens("reviews in its place", first, "reviews")
	role(owner, ana, "email", "reviews")
	opens("email in its place", first, "email")
	role(owner, ana, "viewer", "email")
	opens("a viewer", first)
	role(owner, ana, "wholesale,reviews,email", "viewer")
	opens("all three", first, "wholesale", "reviews", "email")
	openTo(first, "map[email:true reviews:true wholesale:true]")
	// Somebody whose sign-in is off is found by address and by id, and the
	// answer says that it is off, not that they have none.
	anaID, _ := invited["id"].(string)
	suspend(t, ctx, owner, anaID, true)
	for _, who := range []string{ana, anaID} {
		refuses(owner, "a sign-in that is switched off", "person-link", "--person", who)
		refuses(owner, "a sign-in that is switched off", "owner-access", "--person", who, "--state", "on")
	}
	refuses(owner, "a sign-in that is switched off", "person-invite", "--email", ana, "--role", "email")
	suspend(t, ctx, owner, anaID, false)
	refuses(owner, "nobody has no sign-in here", "person-link", "--person", "nobody")
	again(first, signIn)
	refuses(first, "its Owner or an Admin", "people")
	refuses(first, "its Owner or an Admin", "person-role", "--person", ana, "--role", "admin")
	if out := runs(owner, "person-remove", "--person", ana); out["was"] != "wholesale,reviews,email" {
		t.Errorf("person-remove answered %v", out)
	}
	opens("removed", first)
	first.connect(t, ctx, api)
	opens("removed, on a new connection", first)
	refuses(owner, "Ana Example is not in this organization", "person-remove", "--person", ana)
	refuses(owner, "you cannot change your own role", "person-role", "--person", "owner@example.test", "--role", "viewer")

	// Here a role above viewer is a role of the instance too, which a sign-in
	// carries: taken away, that sign-in opens no new connection.
	role(owner, ana, "developer", "")
	again(first, signIn)
	if err := try(first, "site"); err != nil {
		t.Errorf("a developer: %v", err)
	}
	role(owner, ana, "viewer", "developer")
	refuses(first, "could not connect", "my-access")
	again(first, signIn)
	opens("a viewer after a new sign-in", first)
	// Somebody suspended is on no list. They are taken out all the same, and are out
	// when they are let in again.
	role(owner, ana, "wholesale", "viewer")
	suspend(t, ctx, owner, anaID, true)
	if out := runs(owner, "person-remove", "--person", "Ana@Example.test"); out["id"] != anaID || out["suspended"] != true || out["was"] != "wholesale" {
		t.Errorf("person-remove answered %v for somebody suspended", out)
	}
	refuses(owner, "Ana Example is suspended and is not in this organization", "person-remove", "--person", ana)
	suspend(t, ctx, owner, anaID, false)
	refuses(owner, "Ana Example is not in this organization", "person-remove", "--person", ana)
	again(first, signIn)
	opens("removed while suspended", first)
	role(owner, ana, "viewer", "")
	// A client's organization has its own list, and none of the three roles.
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": "client-b", "name": "Second organization"}))
	invited = runs(owner, "person-invite", "--account", "client-b", "--email", "cleo@example.test", "--role", "member")
	if invited["role"] != "member" || !strings.Contains(fmt.Sprint(runs(owner, "people", "--account", "client-b")["people"]), "cleo@example.test") ||
		strings.Contains(fmt.Sprint(runs(owner, "people")["people"]), "cleo@example.test") {
		t.Errorf("person-invite into a client's organization answered role %v", invited["role"])
	}
	refuses(owner, "has the role member already, and an invitation does not change it, so nothing was done. This does: person-role --person cleo@example.test --role viewer --account client-b",
		"person-invite", "--account", "client-b", "--email", "cleo@example.test", "--role", "viewer")
	refuses(owner, "roles of the instance's main organization", "person-role", "--account", "client-b", "--person", "cleo@example.test", "--role", "email")
	runs(owner, "person-remove", "--account", "client-b", "--person", "cleo@example.test")
	runs(owner, "person-remove", "--person", ana)

	// 2. The same instance with two owners. The Organization Owner manages the
	// people. The Instance Owner, who has no role in the organization, does that too,
	// adds sign-ins and gives links.
	hosted := separateOwnerRoles(t, ctx, endpoint)
	again(owner, hosted)
	next := &livePerson{passkey: newPasskey(t, liveOrigin)}
	handOver(t, ctx, hosted, owner, next, "next@example.test", "Next Owner", func() string { return <-m.mail })
	again(next, hosted)
	again(owner, hosted)
	n.people = append(n.people, next)
	// From here the commands go to the API's web address, as memql-owner sends them.
	n.api = "ws://" + web
	opens("the Organization Owner", next)
	opens("the Instance Owner with no role in the organization", owner, everything...)
	openTo(owner, "map[email:true reviews:true wholesale:true]")
	refuses(owner, "Ana Example does not own the organization", "owner-access", "--person", ana, "--state", "on")
	refuses(owner, "Instance Owner does not own the organization", "owner-access", "--person", "owner@example.test", "--state", "on")
	runs(owner, "owner-access", "--person", "next@example.test", "--state", "on")
	opens("the Organization Owner with owner-access", next, "wholesale", "reviews", "email")
	openTo(next, "map[email:true reviews:true wholesale:true]")
	runs(owner, "owner-access", "--person", "next@example.test", "--state", "off")
	openTo(next, "map[email:false reviews:false wholesale:false]")
	opens("the Organization Owner without it", next)
	refuses(next, "only the Instance Owner", "owner-access", "--person", "next@example.test", "--state", "on")

	halfway := runs(next, "person-roles")
	command, _ := halfway["next"].(string)
	command, ok := strings.CutPrefix(command, "the Instance Owner runs: ")
	if halfway["ready"] != false || !ok {
		t.Fatalf("person-roles answered the Organization Owner %v", halfway)
	}
	for _, args := range [][]string{strings.Fields(command), {"person-roles"}} {
		if out := runs(owner, args...); out["ready"] != true {
			t.Errorf("%s answered %v", args, out)
		}
	}

	refuses(next, "person-invite --email "+bea+" --role email", "person-invite", "--email", bea, "--role", "email")
	invited = runs(owner, "person-invite", "--email", bea, "--role", "email")
	if invited["role"] != "email" || invited["next"] != nil {
		t.Fatalf("person-invite answered the Instance Owner role %v, next %v", invited["role"], invited["next"])
	}
	second := joins(invited, "bea")
	opens("email from the Instance Owner", second, "email")
	list := n
	list.owner = second
	audience := list.audienceOf(t, ctx, "self", "from-bea", "none")
	runs(second, "email-status", "--account", "self")
	runs(second, "email-links", "--account", "self", "--site", shop, "--hostname", host)
	consent := filepath.Join(t.TempDir(), "consent.txt")
	if err := os.WriteFile(consent, []byte("I want the shop's news by email."), 0o600); err != nil {
		t.Fatal(err)
	}
	runs(second, "newsletter", "--site", shop, "--audience", audience, "--consent-file", consent, "--state", "on")
	if out := runs(second, "wholesale-applications", "--site", shop, "--store", store); len(out["applications"].([]any)) != 0 {
		t.Errorf("somebody with email alone reads wholesale applications: %v", out)
	}
	role(next, bea, "wholesale", "email")
	opens("wholesale from the Organization Owner", second, "wholesale")
	if out := runs(second, "wholesale-applications", "--site", shop, "--store", store, "--limit", "1"); len(out["applications"].([]any)) != 1 {
		t.Errorf("wholesale-applications answered %v", out)
	}
	role(owner, bea, "reviews", "wholesale")
	role(owner, bea, "wholesale", "reviews")
	refuses(next, "Instance Owner helps run the instance itself", "person-role", "--person", "owner@example.test", "--role", "wholesale")
	// Here the organization's own roles are no roles of the instance, and open
	// none of this work, also after a new sign-in.
	was := "wholesale"
	for _, held := range []string{"member", "developer", "admin"} {
		role(next, bea, held, was)
		opens(held+" of the organization alone", second)
		again(second, signIn)
		opens(held+" of the organization alone, signed in anew", second)
		was = held
	}
	role(next, ana, "member", "")
	refuses(second, "Next Owner owns the organization", "person-remove", "--person", "next@example.test")
	refuses(second, "you are its admin", "person-role", "--person", ana, "--role", "admin")
	role(second, ana, "reviews", "member")
	role(second, ana, "member", "reviews")
	role(next, bea, "wholesale", "admin")

	// 3. Somebody lost their passkey. Nobody but who runs the instance can give
	// the link, it works once, and it signs in as that person alone.
	again(first, hosted)
	for _, p := range []*livePerson{next, first, second} {
		refuses(p, "where roles decide the Instance Owner: person-link --person", "person-link", "--person", bea)
	}
	lost := *second
	out := runs(owner, "person-link", "--person", bea)
	stranger := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if status, body := stranger.register(t, hosted, "Enrolment "+codeOf(t, out)+"x"); status == http.StatusOK {
		t.Errorf("a made-up code was taken: %s", body)
	}
	second = joins(out, "bea with a new passkey")
	opens("back with a new passkey", second, "wholesale")
	if got := fmt.Sprint(runs(second, "my-access")["email"]); got != bea {
		t.Errorf("the link signed in %s", got)
	}
	if status, body := stranger.register(t, hosted, "Enrolment "+codeOf(t, out)); status == http.StatusOK {
		t.Errorf("a used link was taken again: %s", body)
	}

	// 4. Taken away by the Organization Owner, on the connection that was open.
	// Nobody removed the lost passkey, so it still signs in: with the person
	// removed, it opens nothing.
	runs(next, "person-remove", "--person", bea)
	opens("removed by the Organization Owner", second)
	again(&lost, hosted)
	opens("removed, with the lost passkey", &lost)
	// Once a role is set up, whoever has it is named and nobody is asked. The
	// Organization Owner opens nothing, so they confirm nothing either.
	role(next, ana, "email", "member")
	for _, p := range []*livePerson{next, owner} {
		if out := runs(p, "person-roles"); out["confirm"] != nil || out["ready"] != (p == owner) || !strings.Contains(fmt.Sprint(out["people"]), ana) {
			t.Errorf("person-roles answered %v", out)
		}
	}
	role(next, ana, "member", "email")

	// 5. Somebody suspended, taken out by the Organization Owner, who can look no
	// address up and gives the id.
	suspend(t, ctx, owner, anaID, true)
	refuses(next, "If they are suspended, no list names them, and the Instance Owner runs: person-remove --person "+ana, "person-remove", "--person", ana)
	if out := runs(next, "person-remove", "--person", anaID); out["suspended"] != true || out["was"] != nil {
		t.Errorf("person-remove answered the Organization Owner %v for somebody suspended", out)
	}
	suspend(t, ctx, owner, anaID, false)
	refuses(owner, "Ana Example is not in this organization", "person-remove", "--person", ana)
}

// codeOf takes the code out of the link a command printed, which is the page's.
func codeOf(t *testing.T, out map[string]any) string {
	t.Helper()
	link, _ := out["link"].(string)
	code, ok := strings.CutPrefix(link, "https://os.test/identity/enroll#code=")
	if !ok || code == "" {
		t.Fatalf("no link of the page: %q", link)
	}
	code, err := url.QueryUnescape(code)
	if err != nil {
		t.Fatal(err)
	}
	return code
}
