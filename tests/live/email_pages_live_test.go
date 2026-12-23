//go:build live

package live

// email_pages_live_test.go -- the pages an email links to, on a fresh
// instance's two sites nodes. Links sealed with the instance's link key open
// the unsubscribe, preferences, confirm and view pages on every production
// host of their account's sites and on no other host. A GET or a HEAD writes
// nothing; a provider's one-click unsubscribes once, through either node; a
// confirm posted through both nodes at once grants once; a link sealed with
// the key before a rotation still opens; a page whose person's key another
// process holds asks to be tried again; and no node logs a token.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/campaigns"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/uptrace/bun/driver/pgdriver"
)

func TestEmailPagesLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "email link pages"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	_, publicA, _ := startSourceTestNode(t, ctx, "sites")
	_, publicB := startNewsletterSitesNode(t, ctx, "source-test-sites-b")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(me) != 1 {
		t.Fatalf("the owner reads itself as %v", me)
	}
	nl := newsletterLive{binary: binary, api: api, node: bff, owner: owner, ownerID: fmt.Sprint(me[0]["id"]), people: []*livePerson{owner}}
	ownerCtx := memql.ContextWithFreshRead(nl.ownerContext(ctx))
	front := campaigns.NewStore(bff.Engine())
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, said, err := nl.osDeploy(t, ctx, owner, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, said)
		}
		return out
	}
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	// instant is a time a row holds: its own times come as time.Time, the
	// times the app wrote as RFC 3339 text; empty is a time it holds none of.
	instant := func(v any) time.Time {
		if at, ok := v.(time.Time); ok {
			return at
		}
		at, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(v))
		return at
	}
	empty := func(v any) bool { return v == nil || instant(v).IsZero() }

	// The link key, made by the owner and read here as the instance holds it.
	if made := deploy("email-link-key"); made["status"] != "made" {
		t.Fatalf("email-link-key printed %v, want made", made)
	}
	firstKey := liveLinkKey(t, ctx, bff, "EMAIL_LINK_KEY")

	// Two live storefronts of self, links-shop and more-shop, made as
	// TestShopperFormsLive makes its own, their forms never turned on.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	storefront := func(siteID, host string) {
		t.Helper()
		live, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("live version")})
		if err != nil {
			t.Fatal(err)
		}
		candidate, err := sites.UploadBundle(ctx, files, siteID, map[string][]byte{"index.html": []byte("candidate")})
		if err != nil {
			t.Fatal(err)
		}
		mutate("createSite", map[string]any{"siteId": siteID, "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": live, "status": "live"})
		mutate("setSiteCandidate", map[string]any{"siteId": siteID, "candidateRef": candidate})
		mutate("createStore", map[string]any{"storeId": siteID + "-store", "domain": siteID + "-store.example.test"})
		mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": siteID + "-store"})
	}
	const linksShop, linksHost, moreHost = "links-shop", "links-shop.example.test", "more-shop.example.test"
	const liveDomain, pendingDomain = "www.links-shop.example", "shop.links-shop.example"
	storefront(linksShop, linksHost)
	storefront("more-shop", moreHost)

	// www.links-shop.example bound to links-shop and live, as the sweep marks
	// it; shop.links-shop.example bound and still waiting for its records.
	added := owner.mustRows(t, ctx, "customDomainAdd", call(t, "builtin customDomainAdd", map[string]any{"siteId": linksShop, "hostname": liveDomain}))
	if len(added) != 1 || added[0]["status"] != "pending_dns" || added[0]["domainId"] == nil {
		t.Fatalf("customDomainAdd %s answered %v", liveDomain, added)
	}
	domains, err := memql.ContextAsInstance(ctx, "system:deployables:domains")
	if err != nil {
		t.Fatal(err)
	}
	marked := time.Now().UTC().Format(time.RFC3339)
	for _, mark := range []struct {
		mutation string
		args     map[string]any
	}{
		{"markCustomDomainVerified", map[string]any{"domainId": fmt.Sprint(added[0]["domainId"]), "verifiedAt": marked, "lastCheckedAt": marked}},
		{"markCustomDomainLive", map[string]any{"domainId": fmt.Sprint(added[0]["domainId"]), "issuedAt": marked, "lastCheckedAt": marked}},
	} {
		if _, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(domains), call(t, "mutation "+mark.mutation, mark.args)); err != nil {
			t.Fatalf("%s: %v", mark.mutation, err)
		}
	}
	if waiting := owner.mustRows(t, ctx, "customDomainAdd", call(t, "builtin customDomainAdd", map[string]any{"siteId": linksShop, "hostname": pendingDomain})); len(waiting) != 1 ||
		waiting[0]["status"] != "pending_dns" {
		t.Fatalf("customDomainAdd %s answered %v", pendingDomain, waiting)
	}

	// self's links open on links-shop; the audiences news, which asks no
	// confirmation, and confirm, which requires it; the template letter. No
	// journey.
	if out := deploy("email-links", "--account", "self", "--site", linksShop, "--hostname", linksHost); out["hostname"] != linksHost {
		t.Fatalf("email-links printed %v", out)
	}
	// apply runs email-apply over the files given and answers each item's id
	// by its kind and slug.
	apply := func(given map[string]string) map[string]string {
		t.Helper()
		dir := t.TempDir()
		for name, content := range given {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ids := map[string]string{}
		items, _ := deploy("email-apply", "--account", "self", "--dir", dir)["items"].([]any)
		for _, item := range items {
			f, _ := item.(map[string]any)
			if issues, _ := f["issues"].([]any); len(issues) != 0 {
				t.Fatalf("email-apply said of %v %v the issues %v", f["kind"], f["slug"], issues)
			}
			ids[fmt.Sprint(f["kind"], " ", f["slug"])] = fmt.Sprint(f["id"])
		}
		return ids
	}
	letterFiles := func(subject string) map[string]string {
		return map[string]string{
			"templates/letter.json": `{"name": "Letter", "subject": "` + subject + `", "status": "ready"}`,
			"templates/letter.txt":  "A letter.\n\nLeave the list: {{unsubscribeUrl}}\n",
		}
	}
	given := letterFiles("The first letter")
	given["audiences.json"] = `[{"slug": "news", "name": "News", "confirmation": "none"}, {"slug": "confirm", "name": "Confirm", "confirmation": "required"}]`
	ids := apply(given)
	news, confirmList, letter := ids["audience news"], ids["audience confirm"], ids["template letter"]
	if news == "" || confirmList == "" || letter == "" {
		t.Fatalf("email-apply made %v, want the audiences news and confirm and the template letter", ids)
	}

	// reader, subscribed to news, and joiner, waiting to confirm in confirm,
	// added through the API node's Store on a site's borrowed authority, as
	// the shopper surface lends it.
	borrowed := auth.ContextWithUserActor(auth.ContextWithClientOrigin(ctx), nl.ownerID)
	borrowed = auth.ContextWithCallAccount(borrowed, "self")
	borrowed = auth.ContextWithUnattendedAccount(borrowed, "self")
	const reader, joiner = "page-reader", "page-joiner"
	const readerAddress, joinerAddress = "reader@example.test", "joiner@example.test"
	if err := front.AddRecipient(borrowed, reader, news, readerAddress, "", "manual", "self", "subscribed", nil); err != nil {
		t.Fatalf("adding %s: %v", readerAddress, err)
	}
	if err := front.AddRecipient(borrowed, joiner, confirmList, joinerAddress, "", "signup", "self", "pending", nil); err != nil {
		t.Fatalf("adding %s: %v", joinerAddress, err)
	}
	person := func(id string) campaigns.Recipient {
		t.Helper()
		r, found, err := front.RecipientByID(ownerCtx, id)
		if err != nil || !found {
			t.Fatalf("reading %s: %v %v", id, found, err)
		}
		return r
	}

	// The links a step would mail them, sealed with the first key, for the
	// owner, the person, self and the person's digest.
	readerDigest := campaigns.EmailDigest(readerAddress)
	readerUnsubscribe := campaigns.UnsubscribePayload{OwnerUserID: nl.ownerID, RecipientID: reader, AccountID: "self", EmailDigest: readerDigest}
	readerLink := campaigns.LinkPayload{OwnerUserID: nl.ownerID, RecipientID: reader, AccountID: "self", EmailDigest: readerDigest}
	joinerConfirm := campaigns.LinkPayload{OwnerUserID: nl.ownerID, RecipientID: joiner, AccountID: "self",
		EmailDigest: campaigns.EmailDigest(joinerAddress), ExpiresAt: time.Now().Add(30 * 24 * time.Hour).Unix()}
	built := func(link string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	unsubscribe := built(campaigns.UnsubscribeURL(linksHost, firstKey, readerUnsubscribe))
	preferences := built(campaigns.PreferencesURL(linksHost, firstKey, readerLink))
	confirm := built(campaigns.ConfirmURL(linksHost, firstKey, joinerConfirm))
	tokenOf := func(link string) string {
		u, _ := url.Parse(link)
		return u.Query().Get("token")
	}
	// ask sends a request for link's path and query to the sites node at
	// public, for host.
	ask := func(public, host, method, link, body string, header map[string]string, cookies ...*http.Cookie) shopperAnswer {
		t.Helper()
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		return askSite(t, ctx, public, host, method, u.RequestURI(), body, header, cookies...)
	}
	posted := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	// oneClick posts reader's unsubscribe link as a provider posts RFC 8058's
	// one-click: no Origin and no Sec-Fetch-Site.
	oneClick := func(public string) shopperAnswer {
		t.Helper()
		return ask(public, linksHost, http.MethodPost, unsubscribe, "List-Unsubscribe=One-Click", posted)
	}
	plainNotFound := func(what string, got shopperAnswer) {
		t.Helper()
		if got.code != http.StatusNotFound || got.header.Get("Cache-Control") != "no-store" || got.header.Get("X-Memql-Shopper-Refusal") != "" ||
			string(got.body) != "404 page not found\n" {
			t.Fatalf("%s answered %d, Cache-Control %q, refusal %q, %q; want the plain no-store 404",
				what, got.code, got.header.Get("Cache-Control"), got.header.Get("X-Memql-Shopper-Refusal"), got.body)
		}
	}
	answered := func(what string, got shopperAnswer, status int, says string) {
		t.Helper()
		if got.code != status || !bytes.Contains(got.body, []byte(says)) {
			t.Fatalf("%s answered %d %s, want %d and %q", what, got.code, got.body, status, says)
		}
	}

	// What the instance holds, read as the instance, fresh, on the API node;
	// and the versions of rows, counted where they are stored.
	instance, err := memql.ContextAsInstance(ctx, "system:email-pages-test")
	if err != nil {
		t.Fatal(err)
	}
	serverRead := func(name string, args map[string]any) []map[string]any {
		t.Helper()
		res, err := bff.Engine().Execute(auth.ContextWithInternalOrigin(memql.ContextWithFreshRead(instance)), call(t, "query "+name, args))
		if err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		return memql.MaterializeRows(res)
	}
	// suppressionOf is the id the app derives for account's opt-out of
	// address; optOut reads that opt-out.
	suppressionOf := func(account, address string) string {
		return hash("campaigns/organization-suppression\x00" + account + "\x00" + campaigns.EmailDigest(address))
	}
	optOut := func(account, address string) []map[string]any {
		t.Helper()
		return serverRead("suppressionForOrganization", map[string]any{"suppressionId": suppressionOf(account, address), "accountId": account})
	}
	consents := func(address string) []map[string]any {
		t.Helper()
		return serverRead("consentEventsBySubscriber", map[string]any{"emailDigest": campaigns.EmailDigest(address)})
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	versions := func(id string) int {
		t.Helper()
		return count(`SELECT count(*) FROM "MemoryNodes" WHERE id = $1`, id)
	}
	// consentVersions counts the consent events that name the person, in
	// either spelling of their id.
	consentVersions := func(recipient string) int {
		t.Helper()
		return count(`SELECT count(*) FROM "MemoryNodes" WHERE concept = 'v1:campaigns:consentEvent' AND payload->>'recipientId' IN ($1, $2)`,
			recipient, "v1:campaigns:recipient:"+recipient)
	}
	suppressionRow, readerRow := "v1:campaigns:suppression:"+suppressionOf("self", readerAddress), "v1:campaigns:recipient:"+reader

	// 1. (A mail scanner.) GET and HEAD of reader's unsubscribe and
	// preferences links and joiner's confirm link, on A: each page's 200,
	// kept by no cache, sending no referrer, under the pages' policy; a HEAD
	// with the GET's length on the wire and no body. Nothing is written, and
	// the site's switch is still off.
	const pagePolicy = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"
	for _, link := range []string{unsubscribe, preferences, confirm} {
		path := strings.SplitN(strings.TrimPrefix(link, "https://"+linksHost), "?", 2)[0]
		got := ask(publicA, linksHost, http.MethodGet, link, "", nil)
		head := ask(publicA, linksHost, http.MethodHead, link, "", nil)
		for method, a := range map[string]shopperAnswer{http.MethodGet: got, http.MethodHead: head} {
			if a.code != http.StatusOK || a.header.Get("Cache-Control") != "no-store" || a.header.Get("Referrer-Policy") != "no-referrer" ||
				a.header.Get("Content-Security-Policy") != pagePolicy {
				t.Fatalf("%s %s answered %d, Cache-Control %q, Referrer-Policy %q, policy %q; want 200 under the pages' headers",
					method, path, a.code, a.header.Get("Cache-Control"), a.header.Get("Referrer-Policy"), a.header.Get("Content-Security-Policy"))
			}
		}
		length := strconv.Itoa(len(got.body))
		if len(got.body) == 0 || got.header.Get("Content-Length") != length || len(head.body) != 0 || head.header.Get("Content-Length") != length {
			t.Fatalf("%s: GET sent %d bytes with Content-Length %q, HEAD %d bytes with Content-Length %q; want the GET's length on both and no body on HEAD",
				path, len(got.body), got.header.Get("Content-Length"), len(head.body), head.header.Get("Content-Length"))
		}
	}
	if r := person(reader); r.SubscriptionStatus != "subscribed" {
		t.Fatalf("after the scanner, reader is %s, want subscribed", r.SubscriptionStatus)
	}
	if r := person(joiner); r.SubscriptionStatus != "pending" {
		t.Fatalf("after the scanner, joiner is %s, want pending", r.SubscriptionStatus)
	}
	for _, address := range []string{readerAddress, joinerAddress} {
		if rows, events := optOut("self", address), consents(address); len(rows) != 0 || len(events) != 0 {
			t.Fatalf("after the scanner, %s has the opt-out %v and the consent events %v, want none", address, rows, events)
		}
	}
	if rows := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": linksShop})); len(rows) != 1 || rows[0]["shopperForms"] == true {
		t.Fatalf("siteById answers %v, want the switch off", rows)
	}

	// 2. (One-click, repeated.) A provider's one-click of reader's link on A
	// opts the mailbox out of self, unsubscribes reader and records one
	// withdraw. The same POST on B is answered the same, and writes nothing.
	answered("reader's one-click on A", oneClick(publicA), http.StatusOK, "<h1>Unsubscribed</h1>")
	if sup, found, err := front.SuppressionForSend(memql.ContextWithFreshRead(ctx), "self", readerDigest); err != nil || !found || sup.Reason != "unsubscribed" {
		t.Fatalf("after the one-click, self's opt-out of reader reads %+v %v %v, want unsubscribed", sup, found, err)
	}
	if r := person(reader); r.SubscriptionStatus != "unsubscribed" {
		t.Fatalf("after the one-click, reader is %s, want unsubscribed", r.SubscriptionStatus)
	}
	if events := consents(readerAddress); len(events) != 1 || events[0]["kind"] != "withdraw" || events[0]["source"] != "one_click" ||
		memql.BareShortId(fmt.Sprint(events[0]["recipientId"])) != reader {
		t.Fatalf("after the one-click, reader's consent events are %v, want one withdraw from the one-click naming reader", events)
	}
	stored := [3]int{versions(suppressionRow), versions(readerRow), consentVersions(reader)}
	if stored[0] < 1 || stored[1] < 2 || stored[2] != 1 {
		t.Fatalf("after the one-click, the opt-out has %d versions, reader %d and reader's consent %d; want the opt-out, reader written twice and one consent event", stored[0], stored[1], stored[2])
	}
	answered("reader's one-click on B", oneClick(publicB), http.StatusOK, "<h1>Unsubscribed</h1>")
	if again := [3]int{versions(suppressionRow), versions(readerRow), consentVersions(reader)}; again != stored {
		t.Fatalf("the one-click on B wrote: the opt-out, reader and reader's consent have %v versions, want %v", again, stored)
	}

	// 3. (Hosts.) reader's link opens on every production host of self's
	// sites: links-shop's live custom domain and more-shop. On links-shop's
	// sandbox, with a pass, on the domain waiting for its records and on a
	// host no site serves, it is the plain no-store 404. A DELETE reaches no
	// page.
	for _, host := range []string{liveDomain, moreHost} {
		answered("reader's link on "+host, ask(publicA, host, http.MethodGet, unsubscribe, "", nil), http.StatusOK, "Unsubscribe me")
	}
	sandbox := sites.SandboxPrefix + linksHost
	pass := sandboxPass(t, ctx, publicA, sandbox, owner)
	plainNotFound("reader's link on "+sandbox, ask(publicA, sandbox, http.MethodGet, unsubscribe, "", nil, pass...))
	plainNotFound("reader's link on "+pendingDomain, ask(publicA, pendingDomain, http.MethodGet, unsubscribe, "", nil))
	plainNotFound("reader's link on nowhere.example.test", ask(publicA, "nowhere.example.test", http.MethodGet, unsubscribe, "", nil))
	// No route of the sites node takes a DELETE, so on alpha.6 the Engine's
	// own sign-in check answers it, 401 with its envelope, before the node's
	// mux or any page (app/config.go, appRouteSurface). The page branch's own
	// 405 is the unit tests'.
	deleted := ask(publicA, linksHost, http.MethodDelete, unsubscribe, "", nil)
	var envelope struct {
		Code string `json:"code"`
	}
	if deleted.code != http.StatusUnauthorized || json.Unmarshal(deleted.body, &envelope) != nil || envelope.Code != "unauthenticated" {
		t.Fatalf("DELETE of reader's link answered %d %s, want the Engine's 401 unauthenticated before any page", deleted.code, deleted.body)
	}

	// 4. (Another account.) A link sealed with the instance's key for reader
	// but naming client-b is the plain 404 on self's site, GET and POST, and
	// no opt-out of client-b is written.
	foreign := readerUnsubscribe
	foreign.AccountID = "client-b"
	elsewhere := built(campaigns.UnsubscribeURL(linksHost, firstKey, foreign))
	plainNotFound("GET of client-b's link", ask(publicA, linksHost, http.MethodGet, elsewhere, "", nil))
	plainNotFound("POST of client-b's link", ask(publicA, linksHost, http.MethodPost, elsewhere, "List-Unsubscribe=One-Click", posted))
	if rows := optOut("client-b", readerAddress); len(rows) != 0 {
		t.Fatalf("client-b's link wrote the opt-out %v", rows)
	}

	// 5. (A confirm twice at once.) joiner's confirm, posted as its button
	// posts it through A and B at once: both are told joiner is subscribed,
	// joiner is subscribed and confirmed, and one consent event names joiner.
	pressed := url.Values{"token": {tokenOf(confirm)}, "action": {"confirm"}}.Encode()
	var raced [2]shopperAnswer
	var wg sync.WaitGroup
	for i, public := range []string{publicA, publicB} {
		wg.Go(func() { raced[i] = ask(public, linksHost, http.MethodPost, confirm, pressed, posted) })
	}
	wg.Wait()
	answered("joiner's confirm through A", raced[0], http.StatusOK, "You're subscribed.")
	answered("joiner's confirm through B", raced[1], http.StatusOK, "You're subscribed.")
	if r := person(joiner); r.SubscriptionStatus != "subscribed" || r.ConfirmedAt.IsZero() {
		t.Fatalf("after the confirms, joiner is %s, confirmed at %v; want subscribed and confirmed", r.SubscriptionStatus, r.ConfirmedAt)
	}
	if n := consentVersions(joiner); n != 1 {
		t.Fatalf("after the confirms, %d consent events name joiner, want one", n)
	}

	// 6. (Preferences.) reader's preferences on A offer to subscribe again;
	// doing so lifts self's opt-out and subscribes reader. Unsubscribing on
	// B opts the mailbox out again and unsubscribes reader.
	answered("reader's preferences", ask(publicA, linksHost, http.MethodGet, preferences, "", nil), http.StatusOK, "Subscribe again")
	choose := func(action string) string {
		return url.Values{"token": {tokenOf(preferences)}, "action": {action}}.Encode()
	}
	answered("subscribe again on A", ask(publicA, linksHost, http.MethodPost, preferences, choose("subscribe"), posted), http.StatusOK, "You're subscribed.")
	if rows := optOut("self", readerAddress); len(rows) != 1 || empty(rows[0]["liftedAt"]) {
		t.Fatalf("after subscribing again, self's opt-out of reader reads %v, want it lifted", rows)
	}
	if r := person(reader); r.SubscriptionStatus != "subscribed" {
		t.Fatalf("after subscribing again, reader is %s, want subscribed", r.SubscriptionStatus)
	}
	answered("unsubscribe on B", ask(publicB, linksHost, http.MethodPost, preferences, choose("unsubscribe"), posted), http.StatusOK, "You're unsubscribed.")
	if rows := optOut("self", readerAddress); len(rows) != 1 || !empty(rows[0]["liftedAt"]) {
		t.Fatalf("after unsubscribing again, self's opt-out of reader reads %v, want it in force", rows)
	}
	if r := person(reader); r.SubscriptionStatus != "unsubscribed" {
		t.Fatalf("after unsubscribing again, reader is %s, want unsubscribed", r.SubscriptionStatus)
	}

	// 7. (The view.) letter's view link for reader shows letter as it was
	// sent, under the view's policy. Once letter changes, the same link still
	// shows the first subject, and a link at the new revision the new one.
	const viewPolicy = "default-src 'none'; img-src data: https:; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox allow-popups allow-top-navigation-by-user-activation"
	revision := func(subject string) string {
		t.Helper()
		got, found, err := front.TemplateByID(ownerCtx, letter)
		if err != nil || !found || got.Subject != subject {
			t.Fatalf("letter reads %+v %v %v, want the subject %q", got, found, err, subject)
		}
		return got.Revision
	}
	viewAt := func(revision string) string {
		p := readerLink
		p.TemplateID, p.TemplateRevision = letter, revision
		return built(campaigns.ViewURL(linksHost, firstKey, p))
	}
	shows := func(what, link, subject string) {
		t.Helper()
		got := ask(publicA, linksHost, http.MethodGet, link, "", nil)
		if got.code != http.StatusOK || got.header.Get("Content-Security-Policy") != viewPolicy || !bytes.Contains(got.body, []byte("<title>"+subject+"</title>")) {
			t.Fatalf("%s answered %d under %q: %s; want 200 under the view's policy, with the subject %q", what, got.code, got.header.Get("Content-Security-Policy"), got.body, subject)
		}
	}
	firstRevision := revision("The first letter")
	view := viewAt(firstRevision)
	shows("letter's view link", view, "The first letter")
	apply(letterFiles("The second letter"))
	secondRevision := revision("The second letter")
	if secondRevision == firstRevision {
		t.Fatalf("letter changed and kept its revision %s", firstRevision)
	}
	shows("letter's first view link once letter changed", view, "The first letter")
	newView := viewAt(secondRevision)
	shows("a view link at letter's new revision", newView, "The second letter")

	// 8. (A rotation.) The key rotates. Links sealed with the first key still
	// open, on A and on B. A link sealed with a key the instance never held is
	// not valid, and a node logs a warning naming that key's id and nothing
	// of the link.
	if rotated := deploy("email-link-key", "--rotate"); rotated["status"] != "rotated" {
		t.Fatalf("email-link-key --rotate printed %v", rotated)
	}
	answered("reader's link after the rotation, on A", ask(publicA, linksHost, http.MethodGet, unsubscribe, "", nil), http.StatusOK, "Unsubscribe me")
	answered("reader's preferences after the rotation, on B", ask(publicB, linksHost, http.MethodGet, preferences, "", nil), http.StatusOK, "Subscribe again")
	never := make([]byte, 32)
	if _, err := rand.Read(never); err != nil {
		t.Fatal(err)
	}
	strangerKey := base64.RawURLEncoding.EncodeToString(never)
	stranger := built(campaigns.UnsubscribeURL(linksHost, strangerKey, readerUnsubscribe))
	answered("a link under a key the instance never held", ask(publicA, linksHost, http.MethodGet, stranger, "", nil), http.StatusBadRequest, "This link is not valid")
	const unknownKey = "campaigns: refused an email link signed by a key this node does not hold; os-deploy email-link-key --rotate keeps the previous key"
	warned := 0
	for _, path := range nodeLogPaths(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for line := range bytes.Lines(data) {
			var record map[string]any
			if json.Unmarshal(line, &record) != nil || record["msg"] != unknownKey {
				continue
			}
			if record["keyId"] != campaigns.UnsubscribeKeyID(strangerKey) || record["page"] != "unsubscribe" || bytes.Contains(line, []byte(tokenOf(stranger))) {
				t.Fatalf("%s logged %s, want the unsubscribe page and the key id %s, and no token", filepath.Base(path), line, campaigns.UnsubscribeKeyID(strangerKey))
			}
			warned++
		}
	}
	if warned != 1 {
		t.Fatalf("the nodes logged %d warnings of a key they do not hold, want one", warned)
	}

	// 9. (A busy key.) reader subscribes again, so a one-click has the
	// opt-out, a withdraw and reader to write. Another process holds reader's
	// key: a one-click waits the Engine's six seconds for it and asks to be
	// tried again in half a minute, with nothing written. Once the key is
	// given back, the one-click answers and writes each of the three once.
	answered("subscribe again on A before the key is held", ask(publicA, linksHost, http.MethodPost, preferences, choose("subscribe"), posted),
		http.StatusOK, "You're subscribed.")
	gates, err := database.NewGatePool(os.Getenv("MEMQL_DATABASE_DSN"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gates.Close() })
	holder, err := memql.AcquireGateHold(ctx, gates, 0, "campaign-journey:recipient:"+reader)
	if err != nil {
		t.Fatalf("holding reader's key: %v", err)
	}
	before := [3]int{versions(suppressionRow), versions(readerRow), consentVersions(reader)}
	began := time.Now()
	busy := oneClick(publicB)
	waited := time.Since(began)
	if busy.code != http.StatusServiceUnavailable || busy.header.Get("Retry-After") != "30" || !bytes.Contains(busy.body, []byte("Please try again")) {
		t.Fatalf("a one-click while reader's key is held answered %d with Retry-After %q: %s; want 503, 30 and the retry page", busy.code, busy.header.Get("Retry-After"), busy.body)
	}
	if waited < 5*time.Second {
		t.Errorf("the one-click gave up on reader's key after %s, want the Engine's six seconds", waited)
	}
	if after := [3]int{versions(suppressionRow), versions(readerRow), consentVersions(reader)}; after != before {
		t.Fatalf("the one-click while reader's key was held wrote: the opt-out, reader and reader's consent have %v versions, want %v", after, before)
	}
	holder.Release()
	answered("the one-click once reader's key is given back", oneClick(publicB), http.StatusOK, "<h1>Unsubscribed</h1>")

	// The pages name the organization by the name its owner gave it last.
	if named := deploy("organization-name", "--account", "self", "--name", "Oak & Pine"); named["name"] != "Oak & Pine" {
		t.Fatalf("organization-name printed %v", named)
	}
	answered("the page after the rename", ask(publicA, linksHost, http.MethodGet, unsubscribe, "", nil), http.StatusOK, "Oak &amp; Pine")
	if after, want := [3]int{versions(suppressionRow), versions(readerRow), consentVersions(reader)}, [3]int{before[0] + 1, before[1] + 1, before[2] + 1}; after != want {
		t.Fatalf("the one-click once reader's key was given back left the opt-out, reader and reader's consent with %v versions, want %v: one each", after, want)
	}

	// 10. (No token in a log.) No node's log holds a token of the links
	// above, as sent or as escaped in a query.
	logs := nodeLogPaths(t)
	if len(logs) != 4 {
		t.Fatalf("the test knows %d nodes' logs, want the sign-in, API and two sites nodes'", len(logs))
	}
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, link := range []string{unsubscribe, preferences, confirm, elsewhere, view, newView, stranger} {
			if token := tokenOf(link); bytes.Contains(data, []byte(token)) || bytes.Contains(data, []byte(url.QueryEscape(token))) {
				t.Errorf("%s holds the token of %s", filepath.Base(path), strings.SplitN(link, "?", 2)[0])
			}
		}
	}
	t.Logf("the pages opened on self's production hosts alone, wrote once through two nodes, and logged no token; the busy key waited %s", waited)
}

// liveLinkKey is the link key the instance holds under name, EMAIL_LINK_KEY
// or EMAIL_LINK_KEY_PREVIOUS: its one secret row, read fresh as the instance
// on the API node api and opened under the nodes' master key, as C3's live
// test opens it.
func liveLinkKey(t *testing.T, ctx context.Context, api *app.Node, name string) string {
	t.Helper()
	reader, err := memql.ContextAsInstance(ctx, "system:campaigns:link-key")
	if err != nil {
		t.Fatal(err)
	}
	res, err := api.Engine().Execute(memql.ContextWithFreshRead(reader), "concept==v1:platform:globalSecret&&payload.name=="+parser.QuoteString(name))
	if err != nil {
		t.Fatalf("read the instance secrets named %s: %v", name, err)
	}
	var keys []string
	for _, row := range memql.MaterializeRows(res) {
		payload, ok := row["payload"].(map[string]any)
		if !ok {
			payload = row
		}
		if !strings.HasPrefix(fmt.Sprint(row["id"]), "v1:platform:globalSecret:") || row["deleted"] == true || payload["name"] != name {
			continue
		}
		key, err := secret.Decrypt(fmt.Sprint(payload["encryptedValue"]))
		if err != nil {
			t.Fatalf("the secret %s does not open under the nodes' master key: %v", name, err)
		}
		keys = append(keys, key)
	}
	if len(keys) != 1 {
		t.Fatalf("the instance holds %d secrets named %s, want one", len(keys), name)
	}
	return keys[0]
}
