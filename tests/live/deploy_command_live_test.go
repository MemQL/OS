//go:build live

package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
)

type storefrontProbeFixture struct {
	next   http.RoundTripper
	tokens map[string]string
}

func (f storefrontProbeFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	domain := r.URL.Hostname()
	if !strings.HasSuffix(domain, ".myshopify.com") {
		return f.next.RoundTrip(r)
	}
	code := http.StatusForbidden
	body := "{}"
	if token, ok := f.tokens[domain]; ok && r.URL.Host == domain && r.Method == http.MethodPost && r.URL.Path == "/api/2026-07/graphql.json" && r.Header.Get("X-Shopify-Storefront-Access-Token") == token {
		code = http.StatusOK
		body = `{"data":{"shop":{"name":"fixture"}}}`
	}
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// Exercise the shipped operator program as an external process with only
// an endpoint and a signed-in person's token. The nodes own all server keys.
func TestDeployCommandLive(t *testing.T) { eachWay(t, testDeployCommandLive) }

func testDeployCommandLive(t *testing.T) {
	const binary = "bin/os-deploy"
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("build the deployment command through make test-live: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "deployment command"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	repo := sourceFixture(t)
	const domain = "command-store.myshopify.com"
	const storefrontToken = "fixture-storefront-public-access"
	const sandboxDomain = "command-sandbox.myshopify.com"
	const sandboxToken = "fixture-sandbox-public-access"
	http.DefaultTransport = storefrontProbeFixture{next: repo, tokens: map[string]string{
		domain:                        storefrontToken,
		sandboxDomain:                 sandboxToken,
		"initial-store.myshopify.com": sandboxToken,
	}}
	const manifest = "formatVersion: 1\nname: sample\ndeployables:\n  - name: web\n    path: web\n    kind: static\n    deployment: {slug: command-web}\n    build: {command: sh build.sh, output: dist}\n  - name: shop\n    path: shop\n    kind: shopify_storefront\n    deployment: {slug: command-shop}\n    binding: {store: command-store.myshopify.com}\n    testing: {binding: {store: command-sandbox.myshopify.com}}\n"
	advance := func(letter string) {
		t.Helper()
		repo.advance(t, strings.Repeat(letter, 40), map[string]string{
			"memql-package.yaml": manifest, "web/revision": letter,
			"web/build.sh":         "set -eu\nmkdir -p dist\ncat revision > dist/index.html\n",
			"shop/dist/index.html": "storefront fixture",
		})
	}
	advance("a")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	worker, workbench, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+workbench)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	enrols := func() *livePerson {
		if auth.PlacesDecide() { // where an Admin is a Manager
			return enrolAs(t, ctx, identity, owner, "admin-one", "user")
		}
		return enrol(t, ctx, identity, owner, "admin")
	}
	admin := enrols()
	admin.connect(t, ctx, api)
	dev := enrol(t, ctx, identity, owner, "developer")
	dev.connect(t, ctx, api)
	type invocation struct {
		stdout, stderr string
		err            error
	}
	endpoint := api
	invoke := func(person *livePerson, args ...string) invocation {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = []string{"MEMQL_ENDPOINT=" + endpoint, "MEMQL_ACCESS_TOKEN=" + person.token}
		switch args[0] {
		case "credential":
			cmd.Env = append(cmd.Env, "MEMQL_REPO_TOKEN="+repo.token)
		case "sandbox-store":
			cmd.Env = append(cmd.Env, "MEMQL_STOREFRONT_TOKEN="+sandboxToken)
		case "store":
			cmd.Env = append(cmd.Env, "MEMQL_STOREFRONT_TOKEN="+storefrontToken)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return invocation{stdout.String(), stderr.String(), err}
	}
	checkOutput := func(result invocation) {
		t.Helper()
		for _, s := range []string{owner.token, admin.token, dev.token, repo.token, storefrontToken, sandboxToken} {
			if strings.Contains(result.stdout, s) || strings.Contains(result.stderr, s) {
				t.Fatal("the command exposed a credential in its output")
			}
		}
	}
	run := func(person *livePerson, wantSuccess bool, args ...string) (map[string]any, string) {
		t.Helper()
		result := invoke(person, args...)
		checkOutput(result)
		if (result.err == nil) != wantSuccess {
			t.Fatalf("%s success=%t: stderr=%q", args[0], result.err == nil, result.stderr)
		}
		if !wantSuccess {
			return nil, result.stderr + result.stdout
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(result.stdout), &row); err != nil {
			t.Fatalf("%s returned invalid JSON: %v", args[0], err)
		}
		return row, ""
	}
	ok := func(args ...string) map[string]any { t.Helper(); r, _ := run(owner, true, args...); return r }
	field := func(r map[string]any, key string) string {
		t.Helper()
		v, _ := r[key].(string)
		if v == "" {
			t.Fatalf("operator response missing %s", key)
		}
		return v
	}
	get := func(host, path string, code int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+public+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != code {
			t.Fatalf("GET %s%s HTTP %d, want %d", host, path, response.StatusCode, code)
		}
		b, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// The API answers the same over gRPC and over its web socket. Neither has
	// TLS here, which both may do without on this computer alone.
	reference := regexp.MustCompile(`ERR-[a-f0-9]{32}`)
	for _, endpoint = range []string{api, "ws://" + web} {
		if entries, ok := ok("list")["packages"].([]any); !ok || len(entries) != 0 {
			t.Fatal("new instance was not empty")
		}
		_, refusal := run(admin, false, "credential", "--label", "command")
		if !reference.MatchString(refusal) || strings.Contains(refusal, "capability_not_held") {
			t.Fatal("operator refusal must preserve the public reference and keep diagnostics private")
		}
	}
	if _, refusal := run(&livePerson{token: "nobodys-token"}, false, "list"); !strings.Contains(refusal, "(HTTP 401, unauthenticated, ERR-") || !reference.MatchString(refusal) {
		t.Fatalf("a token of nobody's: %q", refusal)
	}
	ok("credential-revoke", "--id", field(ok("credential", "--label", "over the web socket"), "credentialId"))
	endpoint = api
	credential := field(ok("credential", "--label", "command"), "credentialId")
	t.Run("competing source registrations", func(t *testing.T) {
		const id = "command-racing-package"
		arguments := func(ref string) []string {
			return []string{"register", "--package", id, "--account", "self", "--repo", repo.repoURL, "--ref", ref, "--credential", credential}
		}
		type attempt struct {
			ref    string
			result invocation
		}
		start := make(chan struct{})
		results := make(chan attempt, 2)
		for _, ref := range []string{"first", "second"} {
			go func() {
				<-start
				results <- attempt{ref, invoke(owner, arguments(ref)...)}
			}()
		}
		close(start)
		var winner, loser string
		for range 2 {
			r := <-results
			checkOutput(r.result)
			if r.result.err == nil {
				winner = r.ref
			} else {
				loser = r.ref
			}
		}
		if winner == "" || loser == "" {
			t.Fatal("expected exactly one successful source registration")
		}
		for _, trial := range []struct {
			ref      string
			accepted bool
		}{{winner, true}, {loser, false}} {
			result := invoke(owner, arguments(trial.ref)...)
			checkOutput(result)
			if (result.err == nil) != trial.accepted {
				t.Fatalf("register %q on retry, success=%t", trial.ref, result.err == nil)
			}
		}
		rows := owner.mustRows(t, ctx, "packageById", call(t, "query packageById", map[string]any{"packageId": "v1:deployables:package:" + id}))
		if len(rows) != 1 || rows[0]["repoRef"] != winner {
			t.Fatal("stored source disagrees with the original winning registration")
		}
	})
	const pkg = "command-package"
	register := []string{"register", "--package", pkg, "--account", "self", "--repo", repo.repoURL, "--ref", "main", "--credential", credential}
	ok(register...)
	ok(register...)
	start := func() string {
		t.Helper()
		r := ok("analyze", "--package", pkg)
		if r["status"] != "awaiting_confirm" {
			t.Fatalf("analysis status %v", r["status"])
		}
		return field(r, "deploymentId")
	}
	publish := func(id, name string) map[string]any {
		t.Helper()
		return ok("publish", "--package", pkg, "--run", id, "--deployable", name)
	}
	const host = "command-web.example.test"
	a := start()
	get(host, "/", 404)
	ok("confirm", "--package", pkg, "--run", a)
	ok("confirm", "--package", pkg, "--run", a)
	get(host, "/", 404)
	draft := ok("status", "--package", pkg, "--run", a, "--deployable", "shop")
	draftID, draftHost := field(draft, "siteId"), field(draft, "hostname")
	get(draftHost, "/", 404)
	unbound := checkSandbox(t, ctx, public, draftHost, owner, true)
	for _, path := range []string{"/", "/product/example", "/index.html"} {
		requireStoreSetup(t, unbound(path, 200))
	}
	unbound("/assets/app.js", 404)
	setup := []string{"sandbox-store", "--site", draftID, "--domain", sandboxDomain, "--api-version", "2026-07"}
	run(owner, false, "sandbox-store", "--site", draftID, "--domain", domain)
	run(admin, false, setup...)
	if !auth.PlacesDecide() { // where a Developer is a Manager, and may
		run(dev, false, setup...)
	}
	ok(setup...)
	// Browser admission is scoped to the original preview binding.
	unbound("/", http.StatusUnauthorized)
	unbound("/runtime-config.json", http.StatusUnauthorized)
	ok(setup...)
	if ok("sandbox", "--site", draftID)["url"] != "https://test--"+draftHost+"/" {
		t.Fatal("unexpected preview URL")
	}
	run(admin, false, "sandbox", "--site", draftID)
	if auth.PlacesDecide() {
		opens := func(p *livePerson) string {
			out, _ := run(p, true, "my-access")
			return fmt.Sprint(out["opens"])
		}
		for who, p := range map[string]*livePerson{"Owner": owner, "Manager": dev} {
			if got := opens(p); got != "map[email:true reviews:true wholesale:true]" {
				t.Errorf("my-access as the %s: %s", who, got)
			}
		}
		if got := opens(admin); got != "map[email:false reviews:false wholesale:false]" {
			t.Errorf("my-access as a member: %s", got)
		}
		mayToo(t, ctx, owner, "admin-one", "reviews/decide")
		if got := opens(admin); got != "map[email:false reviews:true wholesale:false]" {
			t.Errorf("my-access as a member who decides about reviews: %s", got)
		}
		mayToo(t, ctx, owner, "admin-one")
		if people, _ := run(dev, true, "people"); fmt.Sprint(people["yourPlace"]) != "manager" {
			t.Errorf("a Manager is shown the people as %v", people["yourPlace"])
		}
		// A Manager gives a role by its name, and the Owner the one from before.
		had := fmt.Sprint(theirRoles(t, ctx, owner, "admin-one"))
		if out, _ := run(dev, true, "person-role", "--person", "admin-one", "--role", "marketing"); fmt.Sprint(out["roles"]) != "[Marketing]" || fmt.Sprint(out["was"]) != had {
			t.Errorf("person-role answers %v, and they had %s", out, had)
		}
		if got := opens(admin); got != "map[email:false reviews:false wholesale:false]" {
			t.Errorf("my-access with the role Marketing: %s", got)
		}
		run(owner, true, "person-role", "--person", "admin-one", "--role", strings.Trim(had, "[]"))
		if got := fmt.Sprint(theirRoles(t, ctx, owner, "admin-one")); got != had {
			t.Errorf("afterwards they have the roles %s, and had %s", got, had)
		}
		if _, said := run(admin, false, "person-role", "--person", "developer-one", "--role", "marketing"); !strings.Contains(said, "only the Owner and the Managers of this instance") {
			t.Errorf("person-role as a member says %q", said)
		}
		// Nobody is removed without a look first, which says what it comes to and changes nothing.
		if _, said := run(owner, false, "person-remove", "--person", "admin-one"); !strings.Contains(said, "--check first") {
			t.Errorf("person-remove says %q", said)
		}
		if look, _ := run(owner, true, "person-remove", "--person", "admin-one", "--check"); look["removed"] != false || look["revision"] == nil || look["revision"] == "" || look["signIns"] == nil || look["namedIn"] == nil {
			t.Errorf("a look at a removal says %v", look)
		}
	}
	checkSandbox(t, ctx, public, draftHost, admin, false)
	var previous func(string, int) []byte
	for _, person := range []*livePerson{dev, owner} {
		previous = checkSandbox(t, ctx, public, draftHost, person, true)
		if string(previous("/", 200)) != "storefront fixture" {
			t.Fatal("candidate did not load")
		}
		var cfg struct {
			Storefront struct{ ConnectionState, StoreDomain, StorefrontToken string }
		}
		if json.Unmarshal(previous("/runtime-config.json", 200), &cfg) != nil || cfg.Storefront.ConnectionState != "connected" || cfg.Storefront.StoreDomain != sandboxDomain || cfg.Storefront.StorefrontToken != sandboxToken {
			t.Fatal("sandbox did not resolve its own testing store")
		}
		if person == dev {
			if dev.refresh == "" {
				t.Fatal("developer has no session to end")
			}
			status, _ := post(t, identity, dev.passkey.origin, "/auth/logout", "", map[string]string{"refresh_token": dev.refresh})
			if status != http.StatusNoContent {
				t.Fatalf("logout failed with HTTP %d", status)
			}
			previous("/", 401)
			previous("/runtime-config.json", 401)
			checkSandboxRoleLoss(t, ctx, owner, dev, identity, api, public, draftHost)
		}
	}
	get(draftHost, "/", 404)
	ok("track", "--package", pkg, "--auto", "on")
	ok("track", "--package", pkg, "--auto", "off")
	// Both processes request the same confirmed version. A caller observing
	// a race may retry; no retry may publish a different candidate.
	startPublish := make(chan struct{})
	published := make(chan invocation, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-startPublish
			published <- invoke(owner, "publish", "--package", pkg, "--run", a, "--deployable", "web")
		}()
	}
	close(startPublish)
	successes := 0
	for i := 0; i < 2; i++ {
		r := <-published
		checkOutput(r)
		if r.err == nil {
			successes++
		}
	}
	if successes == 0 {
		t.Fatal("both competing public commands failed to promote the confirmed version")
	}
	first := publish(a, "web")
	siteID := field(first, "siteId")
	if first["hostname"] != host || string(get(host, "/", 200)) != "a" {
		t.Fatal("first publication did not serve A at the selected hostname")
	}

	shop := publish(a, "shop")
	// Promotion removes the candidate. The old browser grant can no longer
	// authorize the page or settings, so both must receive a fresh challenge.
	previous("/", http.StatusUnauthorized)
	previous("/runtime-config.json", http.StatusUnauthorized)
	shopID, shopHost := field(shop, "siteId"), field(shop, "hostname")
	readStore := func(state string) {
		t.Helper()
		var cfg struct {
			Storefront struct{ ConnectionState, StoreDomain, StorefrontToken string }
		}
		if err := json.Unmarshal(get(shopHost, "/runtime-config.json", 200), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Storefront.ConnectionState != state || (state == "connected" && (cfg.Storefront.StoreDomain != domain || cfg.Storefront.StorefrontToken != storefrontToken)) {
			t.Fatalf("expected storefront state %s and matching store", state)
		}
	}
	readStore("unbound")
	requireStoreSetup(t, get(shopHost, "/", 200))
	run(owner, false, "store", "--site", shopID, "--domain", "different-example.myshopify.com", "--api-version", "2026-07")
	if extra := owner.mustRows(t, ctx, "storeById", call(t, "query storeById", map[string]any{"storeId": "different-example"})); len(extra) != 0 {
		t.Fatal("mismatched domain created a store")
	}
	readStore("unbound")
	ok("store", "--site", shopID, "--domain", domain, "--api-version", "2026-07")
	readStore("connected")
	if string(get(shopHost, "/", 200)) != "storefront fixture" {
		t.Fatal("a connected public storefront did not serve its bundle")
	}

	// The Owner sets the settings and the forms and takes an address away, and nobody without the right.
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, []byte(`{"greeting":"hello"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := ok("settings", "--site", siteID, "--file", settings); fmt.Sprint(out["settings"]) != "map[greeting:hello]" {
		t.Fatalf("the settings are %v", out)
	}
	if out := ok("shopper-forms", "--site", siteID, "--state", "on"); out["shopperForms"] != true {
		t.Fatalf("the forms are %v", out)
	}
	if out := ok("shopper-forms", "--site", siteID, "--state", "off"); out["shopperForms"] != false {
		t.Fatalf("the forms are %v", out)
	}
	added := ok("domain-add", "--site", siteID, "--hostname", "www.command.example")
	if out := ok("domain-remove", "--id", field(added, "domainId")); out["status"] != "removing" || out["hostname"] != "www.command.example" {
		t.Fatalf("the removed address is %v", out)
	}
	if _, said := run(admin, false, "settings", "--site", siteID, "--file", settings); strings.Contains(said, "older") {
		t.Fatalf("a refusal is told as an instance that is older: %s", said)
	}
	// That is how an instance answers a call that it does not know (deploycmd.NoReason).
	var unknown *client.QueryError
	if _, err := owner.queries.ExecuteNamed(ctx, "noSuchCall", `builtin noSuchCall(siteId="s")`); !errors.As(err, &unknown) || unknown.Code != "Internal" || unknown.ProtocolCode != "" {
		t.Fatalf("a call that the instance does not know: %v", err)
	}

	advance("b")
	b := start()
	if a == b {
		t.Fatal("new analysis reused the old run")
	}
	ok("confirm", "--package", pkg, "--run", b)
	if string(get(host, "/", 200)) != "a" {
		t.Fatal("staging B changed the serving version")
	}
	publish(b, "web")
	run(owner, false, "publish", "--package", pkg, "--run", a, "--deployable", "web")
	status := ok("status", "--package", pkg, "--run", b, "--deployable", "web")
	if status["siteId"] != siteID || status["hostname"] != host || status["siteStatus"] != "live" || status["runStatus"] != "succeeded" || string(get(host, "/", 200)) != "b" {
		t.Fatal("status and public page disagree after promotion and refused stale retry")
	}

	t.Run("the first sandbox can track source changes without going live", func(t *testing.T) {
		const key = "tracked-private"
		const initial = "initial-store.myshopify.com"
		stage := func(letter string) {
			repo.advance(t, strings.Repeat(letter, 40), map[string]string{
				"memql-package.yaml":  "formatVersion: 1\nname: tracked\ndeployables:\n  - name: web\n    kind: shopify_storefront\n    path: web\n    deployment: {slug: initial-store}\n    binding: {store: initial-store.myshopify.com}\n    testing: {binding: {store: initial-store.myshopify.com}}\n",
				"web/dist/index.html": letter,
			})
		}
		poll := func() {
			t.Helper()
			actor, err := memql.ContextAsInstance(ctx, "system:pipelines:poll")
			if err != nil {
				t.Fatal(err)
			}
			res, err := worker.Engine().Execute(auth.ContextWithInternalOrigin(actor), "builtin packagePollUpstream()")
			if err != nil {
				t.Fatal(err)
			}
			rows := memql.MaterializeRows(res.OutputPayload())
			if len(rows) != 1 || rows[0]["failed"] == nil || fmt.Sprint(rows[0]["failed"]) != "0" {
				t.Fatal("source polling failed")
			}
		}
		stage("c")
		ok("register", "--package", key, "--account", "self", "--repo", repo.repoURL, "--ref", "main", "--credential", credential)
		reviewed := field(ok("analyze", "--package", key), "deploymentId")
		ok("confirm", "--package", key, "--run", reviewed)
		snapshot := func() map[string]any { return ok("status", "--package", key, "--run", reviewed, "--deployable", "web") }
		d := snapshot()
		privateHost, privateID := field(d, "hostname"), field(d, "siteId")
		get(privateHost, "/", 404)
		ok("sandbox-store", "--site", privateID, "--domain", initial, "--api-version", "2026-07")
		ok("track", "--package", key, "--auto", "on")
		before := checkSandbox(t, ctx, public, privateHost, owner, true)
		if string(before("/", 200)) != "c" {
			t.Fatal("missing initial draft")
		}
		poll()
		history := func() []map[string]any {
			return owner.mustRows(t, ctx, "packageDeployments", call(t, "query packageDeployments", map[string]any{"packageId": "v1:deployables:package:" + key}))
		}
		if runs := history(); len(runs) != 1 {
			t.Fatalf("unchanged revision produced %d total runs", len(runs))
		}
		if snapshot()["candidateRef"] != d["candidateRef"] {
			t.Fatal("unchanged private source was unnecessarily staged again")
		}
		stage("d")
		poll()
		if runs := history(); len(runs) != 2 || runs[0]["status"] != "succeeded" || runs[0]["automatic"] != true || runs[0]["sourceVersion"] != strings.Repeat("d", 40) {
			t.Fatal("API did not observe the workbench deployment")
		}
		if ok("status", "--package", key)["latestKnownVersion"] != strings.Repeat("d", 40) {
			t.Fatal("stale package revision on the API node")
		}
		current := snapshot()
		if current["siteStatus"] != "draft" || current["candidateRef"] == d["candidateRef"] {
			t.Fatal("first source-only change did not stage on the private draft")
		}
		before("/", 401)
		after := checkSandbox(t, ctx, public, privateHost, owner, true)
		if string(after("/", 200)) != "d" {
			t.Fatal("wrong new revision")
		}
		if !bytes.Contains(after("/runtime-config.json", 200), []byte(sandboxToken)) {
			t.Fatal("lost sandbox binding")
		}
		get(privateHost, "/", 404)
		poll()
		if len(history()) != 2 || snapshot()["candidateRef"] != current["candidateRef"] {
			t.Fatal("unchanged upstream created another candidate")
		}
	})
	// A person revokes a source credential of their own by the id credential
	// printed. Someone without the repositories capability cannot, nor can a
	// developer who holds it revoke another person's, an unknown id is refused,
	// and no source can be registered with it afterwards.
	t.Run("source credential revocation", func(t *testing.T) {
		retired := field(ok("credential", "--label", "retired"), "credentialId")
		run(admin, false, "credential-revoke", "--id", retired)
		run(dev, false, "credential-revoke", "--id", retired)
		// credential prints the bare id; the confirmation names it in full.
		if r := ok("credential-revoke", "--id", retired); r["status"] != "revoked" || r["credentialId"] != "v1:pipelines:sourceCredential:"+memql.BareShortId(retired) {
			t.Fatalf("revocation of %s was not confirmed: %v", retired, r)
		}
		run(owner, false, "credential-revoke", "--id", "v1:pipelines:sourceCredential:UNKNOWN")
		run(owner, false, "register", "--package", "command-retired-credential", "--account", "self", "--repo", repo.repoURL, "--ref", "main", "--credential", retired)
	})
}
