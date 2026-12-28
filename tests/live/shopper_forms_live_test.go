//go:build live

package live

// shopper_forms_live_test.go -- a site's forms and reads on a fresh instance.
// A live storefront bound to a store answers declared reads and a declared
// form at its own host once its owner turns its switch on, and as any other
// system path while it is off. They run as nobody: a read finds what anybody may
// see, and neither the site's own row nor its store's, which the owner reads
// signed in. Its sandbox answers them only to a browser with a pass, and only
// once the sandbox has a store of its own. Each host answers for its own store.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/sites"
)

// The routes the test reaches. The site and store reads are the instance's own
// queries, and the site and store the surface stamps reach both: the site query
// takes the site, the store query the store. The hours are of a kind that anybody
// may read (openingHours), and their query takes both. The form names a construct
// that does not exist, so it answers as the test expects only when the surface
// refuses the post before anything runs.
func init() {
	// A declaration needs a field; the test never sends this one.
	for name, construct := range map[string]string{"site": "siteById", "store": "storeById", "hours": "hoursOfAStore"} {
		shopper.RegisterRead(shopper.Read{
			App: "livetest", Name: name, Kind: shopper.KindQuery, Construct: construct,
			Fields: []shopper.Field{{Name: "note"}},
		})
	}
	shopper.RegisterForm(shopper.Form{
		App: "livetest", Name: "never", Construct: "noSuchBuiltin",
		Fields:     []shopper.Field{{Name: "note", Required: true}},
		RedirectOK: "/ok", RedirectError: "/problem",
	})
}

// openingHours mounts a kind that anybody may read, with the hours of a store on a
// site. Whatever starts after it has the kind.
func openingHours(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "hoursfixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"memql.toml":     "memql = \"1.0\"\nedition = \"2026\"\n",
		"concepts.memql": "@serverWritten\n@rowAuthz(public, reason=\"The hours hang on the door.\")\nconcept hours {\n siteId string!\n storeId string!\n open string!\n}",
		"shapes.memql":   "@row\nshape hours hoursFull {\n row.id\n open\n}",
		"queries.memql":  "query hours hoursOfAStore {\n args {\n  siteId string!\n  storeId string!\n }\n filter row => row.siteId == args.siteId && row.storeId == args.storeId\n shape hoursFull\n}",
		"mutations.memql": "@serverOnly\nmutation hours setHours {\n args {\n  hoursId string!\n  siteId string!\n  storeId string!\n  open string!\n }\n" +
			" insert {\n  accept { siteId, storeId, open }\n  stamp { id: args.hoursId }\n }\n}",
	} {
		if err := os.WriteFile(filepath.Join(root, "hoursfixture", name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MEMQL_DSL_PATH", root)
	if mounted := dsl.MountRuntimeDomainsFromEnv(nil); len(mounted) != 1 {
		t.Fatal("the hours are not there")
	}
	t.Cleanup(func() { dsl.UnregisterTree("hoursfixture") })
}

// shopperAnswer is one answer of the sites node.
type shopperAnswer struct {
	code   int
	header http.Header
	body   []byte
}

// askSite sends one request to the sites node at public for host, following no
// redirect.
func askSite(t *testing.T, ctx context.Context, public, host, method, target, body string, header map[string]string, cookies ...*http.Cookie) shopperAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+public+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for k, v := range header {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return shopperAnswer{res.StatusCode, res.Header, b}
}

// sandboxPass opens the sandbox at host for person as a browser does: the
// gate's challenge with the browser's cookie, a ticket for that challenge from
// siteSandboxAuthorizeBrowser, and the ticket exchanged at the sandbox's own
// address. It returns the browser's cookie and the pass.
func sandboxPass(t *testing.T, ctx context.Context, public, host string, person *livePerson) []*http.Cookie {
	t.Helper()
	challenged := askSite(t, ctx, public, host, http.MethodGet, "/", "", nil)
	var fields map[string]string
	if challenged.code != http.StatusUnauthorized || json.Unmarshal(challenged.body, &fields) != nil {
		t.Fatalf("%s: no challenge: %d", host, challenged.code)
	}
	browser := (&http.Response{Header: challenged.header}).Cookies()
	if len(browser) != 1 || browser[0].Name != "__Host-memql-sandbox-browser" {
		t.Fatalf("%s: the challenge set %d cookies", host, len(browser))
	}
	const name = "siteSandboxAuthorizeBrowser"
	rows := person.mustRows(t, ctx, name, call(t, "builtin "+name, map[string]any{"siteId": fields["siteId"], "hostname": host, "challenge": fields["challenge"]}))
	if len(rows) != 1 {
		t.Fatalf("%s: %d rows for a ticket", host, len(rows))
	}
	ticket, _ := rows[0]["ticket"].(string)
	if len(ticket) != 64 {
		t.Fatalf("%s: no ticket", host)
	}
	payload, _ := json.Marshal(map[string]string{"ticket": ticket})
	entered := askSite(t, ctx, public, host, http.MethodPost, sites.SandboxEnterPath, string(payload),
		map[string]string{"Origin": "https://" + host, "Content-Type": "application/json"}, browser[0])
	pass := (&http.Response{Header: entered.header}).Cookies()
	if entered.code != http.StatusNoContent || len(pass) != 1 || pass[0].Name != "__Host-memql-sandbox" {
		t.Fatalf("%s: the ticket's exchange: %d", host, entered.code)
	}
	return []*http.Cookie{browser[0], pass[0]}
}

func TestShopperFormsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "forms and reads"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	openingHours(t)
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	bff, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	mutate := func(name string, args map[string]any) {
		t.Helper()
		owner.mustRows(t, ctx, name, call(t, "mutation "+name, args))
	}

	// A live storefront with a candidate for its sandbox, bound to one store.
	// Its sandbox previews a store of its own only from step 4.
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const siteID, host = "forms-shop", "forms-shop.example.test"
	const liveStore, previewStore = "forms-live-store", "forms-preview-store"
	sandbox := sites.SandboxPrefix + host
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
	mutate("createStore", map[string]any{"storeId": liveStore, "domain": liveStore + ".myshopify.com"})
	mutate("createStore", map[string]any{"storeId": previewStore, "domain": previewStore + ".myshopify.com", "isDevelopment": true})
	mutate("updateSiteStoreBinding", map[string]any{"siteId": siteID, "storeId": liveStore})
	instance := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(ctx, "tests:hours"))
	for store, open := range map[string]string{liveStore: "9 to 5", previewStore: "by appointment"} {
		// As the surface stamps them: the store as the binding holds it, and the site's id in full.
		if _, err := bff.Engine().Execute(instance, call(t, "mutation setHours", map[string]any{
			"hoursId": store, "siteId": sites.SiteConcept + ":" + siteID, "storeId": store, "open": open})); err != nil {
			t.Fatal(err)
		}
	}

	const siteRead, storeRead, hoursRead = "/_memql/reads/livetest/site", "/_memql/reads/livetest/store", "/_memql/reads/livetest/hours"
	const form = "/_memql/forms/livetest/never"
	ask := func(host, method, target, body string, header map[string]string, cookies ...*http.Cookie) shopperAnswer {
		t.Helper()
		return askSite(t, ctx, public, host, method, target, body, header, cookies...)
	}
	posted := func(origin string) map[string]string {
		return map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": origin}
	}
	// theHours fails unless the hours read at a host answered exactly one row, its
	// store's own.
	theHours := func(at string, a shopperAnswer, want string) {
		t.Helper()
		var doc struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(a.body, &doc); err != nil || len(doc.Data) != 1 || doc.Data[0]["open"] != want {
			t.Fatalf("GET %s%s answered %q, want exactly its store's hours, %s", at, hoursRead, a.body, want)
		}
	}

	// 1. While the switch is off, the read and the form answer as any other
	// system path does, header for header: a plain 404 that no cache keeps.
	for _, tc := range []struct {
		method, target, body string
		header               map[string]string
	}{
		{http.MethodGet, siteRead, "", nil},
		{http.MethodGet, storeRead, "", nil},
		{http.MethodGet, hoursRead, "", nil},
		{http.MethodPost, form, "note=x", posted("https://" + host)},
	} {
		off := ask(host, tc.method, tc.target, tc.body, tc.header)
		other := ask(host, tc.method, "/_memql/nothing", tc.body, tc.header)
		off.header.Del("Date")
		other.header.Del("Date")
		if other.code != http.StatusNotFound || other.header.Get("Cache-Control") != "no-store" ||
			off.code != other.code || !bytes.Equal(off.body, other.body) || !reflect.DeepEqual(off.header, other.header) {
			t.Fatalf("%s %s with the switch off = %d %v %q, want what %s /_memql/nothing answers: %d %v %q",
				tc.method, tc.target, off.code, off.header, off.body, tc.method, other.code, other.header, other.body)
		}
	}
	t.Logf("switch off: GET %s, GET %s, GET %s and POST %s answer what the same requests to /_memql/nothing answer: 404, Cache-Control: no-store, no refusal header", siteRead, storeRead, hoursRead, form)

	// 2. The owner turns it on. What anybody may see is answered, for the store of
	// this site, and a cache may keep it for a minute.
	mutate("updateSiteShopperForms", map[string]any{"siteId": siteID, "shopperForms": true})
	on := ask(host, http.MethodGet, hoursRead, "", nil)
	if on.code != http.StatusOK || on.header.Get("Cache-Control") != "public, max-age=60" || on.header.Get("X-Memql-Shopper-Refusal") != "" {
		t.Fatalf("GET %s with the switch on = %d %q %q", hoursRead, on.code, on.header.Get("Cache-Control"), on.body)
	}
	theHours(host, on, "9 to 5")
	// The site's own row and its store's (its domain and token reference) are
	// people's to read, and a visitor is nobody: each read is refused, and says no
	// more than that it failed. No cache keeps that.
	for _, read := range []string{siteRead, storeRead} {
		if hidden := ask(host, http.MethodGet, read, "", nil); hidden.code != http.StatusBadGateway || hidden.header.Get("Cache-Control") != "no-store" || string(hidden.body) != `{"error":"failed"}` {
			t.Fatalf("GET %s with the switch on = %d %q %q, want 502 and no row", read, hidden.code, hidden.header.Get("Cache-Control"), hidden.body)
		}
	}
	// What refuses them is who reads, not what is asked: the owner, signed
	// in, runs the same query through the API with exactly the arguments the
	// surface stamps for this site, the store its binding names as the site
	// row holds it and the site's id in full, and finds the store.
	held := owner.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": siteID}))
	if len(held) != 1 {
		t.Fatalf("query siteById: %d rows, want the site's", len(held))
	}
	binding, _ := held[0]["binding"].(map[string]any)
	stamped := map[string]any{"storeId": binding["storeId"], "siteId": sites.SiteConcept + ":" + siteID}
	signedIn := owner.mustRows(t, ctx, "storeById", call(t, "query storeById", stamped))
	if len(signedIn) != 1 || signedIn[0]["domain"] != liveStore+".myshopify.com" {
		t.Fatalf("query storeById %v for the owner signed in: %v, want exactly the bound store's row", stamped, signedIn)
	}
	t.Logf("switch on: GET %s at %s is 200 public, max-age=60 with its store's hours; GET %s and GET %s are 502 with no row, and the owner signed in reads the store with the same arguments, %v", hoursRead, host, siteRead, storeRead, stamped)

	// 3. A post from the site's own page without the required field goes back
	// to the form's error page; the same post from another site is refused.
	invalid := ask(host, http.MethodPost, form, "", posted("https://"+host))
	if invalid.code != http.StatusSeeOther || invalid.header.Get("Location") != "/problem?reason=invalid" || invalid.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("POST %s with no note = %d to %q (%q)", form, invalid.code, invalid.header.Get("Location"), invalid.header.Get("Cache-Control"))
	}
	foreign := ask(host, http.MethodPost, form, "", posted("https://elsewhere.example"))
	if foreign.code != http.StatusForbidden || foreign.header.Get("X-Memql-Shopper-Refusal") != "origin" {
		t.Fatalf("POST %s from another origin = %d with refusal %q", form, foreign.code, foreign.header.Get("X-Memql-Shopper-Refusal"))
	}
	t.Logf("POST %s with no note is 303 to /problem?reason=invalid; from https://elsewhere.example it is 403 origin", form)

	// 4. On the sandbox host the gate stands before both: a read and a post
	// with no pass are its refusals.
	gated := ask(sandbox, http.MethodGet, hoursRead, "", nil)
	var instruction map[string]string
	if gated.code != http.StatusUnauthorized || json.Unmarshal(gated.body, &instruction) != nil || instruction["challenge"] == "" || gated.header.Get("X-Memql-Shopper-Refusal") != "" {
		t.Fatalf("GET %s%s with no pass = %d, want the gate's challenge", sandbox, hoursRead, gated.code)
	}
	refused := ask(sandbox, http.MethodPost, form, "", posted("https://"+sandbox))
	if refused.code != http.StatusForbidden || refused.header.Get("X-Memql-Shopper-Refusal") != "" || !bytes.Contains(refused.body, []byte(`"error_id"`)) {
		t.Fatalf("POST %s%s with no pass = %d %q, want the gate's refusal", sandbox, form, refused.code, refused.body)
	}
	// With a pass, while the sandbox has no store of its own, the read is
	// refused there and still answers at the site's own host: the sandbox
	// never falls back to the store the live site is bound to.
	pass := sandboxPass(t, ctx, public, sandbox, owner)
	storeless := ask(sandbox, http.MethodGet, hoursRead, "", nil, pass...)
	if storeless.code != http.StatusNotFound || storeless.header.Get("X-Memql-Shopper-Refusal") != "not_available" {
		t.Fatalf("GET %s%s with a pass and no preview store = %d with refusal %q, want 404 not_available", sandbox, hoursRead, storeless.code, storeless.header.Get("X-Memql-Shopper-Refusal"))
	}
	if still := ask(host, http.MethodGet, hoursRead, "", nil); still.code != http.StatusOK {
		t.Fatalf("GET %s%s while the sandbox has no store = %d, want 200", host, hoursRead, still.code)
	}
	// Once it previews a store of its own, the read answers there, kept by no
	// cache, and the post reaches the form. A pass admits the sandbox as it
	// was when entered, preview store included, so the change takes a new one.
	mutate("updateSitePreviewBinding", map[string]any{"siteId": siteID, "storeId": previewStore})
	pass = sandboxPass(t, ctx, public, sandbox, owner)
	previewed := ask(sandbox, http.MethodGet, hoursRead, "", nil, pass...)
	if previewed.code != http.StatusOK || previewed.header.Get("Cache-Control") != "private, no-store" || previewed.header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET %s%s with a pass = %d %q %q", sandbox, hoursRead, previewed.code, previewed.header.Get("Cache-Control"), previewed.header.Get("Referrer-Policy"))
	}
	theHours(sandbox, previewed, "by appointment")
	sent := ask(sandbox, http.MethodPost, form, "", posted("https://"+sandbox), pass...)
	if sent.code != http.StatusSeeOther || sent.header.Get("Location") != "/problem?reason=invalid" {
		t.Fatalf("POST %s%s with a pass = %d to %q", sandbox, form, sent.code, sent.header.Get("Location"))
	}
	t.Logf("sandbox: with no pass the read is the gate's 401 and the post its 403; with a pass and no preview store the read is 404 not_available while %s answers 200; with the preview store it is 200 private, no-store with that store's hours, and the post reaches the form", host)
}
