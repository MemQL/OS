//go:build live

package live

// owner_roles_live_test.go -- an instance that already has its owner gets the
// two owner roles, and its owner hands the organization to somebody else by
// email. Every app answers each owner as its permissions say. Nobody else's
// access changes, and a visitor's form keeps reaching the organization. A
// developer who takes the organization over keeps what they had.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
)

// owners says which owners a call answers.
type owners int

const (
	both         owners = 1 << iota // one person with both roles
	instance                        // the Instance Owner, once somebody else owns the organization
	organization                    // that Organization Owner
	member                          // the Instance Owner again, made a Member by the Organization Owner
)

// sampleGroup names a group of the organization, whose id the test adds. Whoever
// calls gives it a name of their own.
var sampleGroup = map[string]any{}

// ownerCalls are what an owner does in each app: a look, and a change where
// one call makes it. The Organization Owner here is new to the instance, so a
// Viewer of it: they see the sites and the screens and choose the people.
var ownerCalls = []struct {
	app, kind, name string
	args            map[string]any
	answers         owners
}{
	{"branding", "builtin", "brandKitList", map[string]any{"accountId": "self"}, both | member},
	{"branding", "builtin", "brandKitCreate", map[string]any{"accountId": "self", "name": "Harbor",
		"light": map[string]any{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"},
		"dark":  map[string]any{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}}, both | member},
	{"campaigns", "builtin", "campaignSendingReadiness", map[string]any{"accountId": "self"}, both | member},
	{"campaigns", "builtin", "campaignSaveAudience", map[string]any{"audienceId": "letters", "accountId": "self", "name": "Letters"}, both | member},
	{"commerceapp", "builtin", "commerceStatistics", map[string]any{"accountId": "self", "siteId": "shop", "period": "week", "placement": "production"}, both | member},
	{"deployables", "builtin", "deployableInventory", map[string]any{"accountId": "self"}, both | organization | member},
	{"deployables", "query", "siteById", map[string]any{"siteId": "shop"}, both | organization | member},
	{"deployables", "mutation", "updateSiteStoreBinding", map[string]any{"siteId": "shop", "storeId": "alpha"}, both | member},
	{"discovery", "builtin", "myApps", nil, both | instance | organization | member},
	{"email", "builtin", "emailClearFeedbackReceiver", nil, both | instance | member},
	{"fleet", "builtin", "fleetMachines", nil, both | member},
	{"fleet", "builtin", "fleetPairCode", nil, both | member},
	{"fleet", "builtin", "fleetSettings", nil, both | member},
	{"interface", "builtin", "interfaceVersionList", map[string]any{"accountId": "self", "screen": "identity/sign-in"}, both | instance | organization | member},
	{"interface", "builtin", "interfaceAppearanceSet", map[string]any{"accountId": "self", "look": "paper", "draw": "plain"}, both | instance | member},
	{"people", "builtin", "peopleList", nil, both | organization | member},
	{"people", "builtin", "peopleGroupRename", sampleGroup, both | organization},
	{"pipelines", "builtin", "listPlatformRepositories", nil, both | instance | member},
	{"pipelines", "builtin", "sourceCredentialCreate", map[string]any{"label": "Sample", "host": "github.com", "token": "test-only-source-token"}, both | instance | member},
	{"wholesale", "builtin", "wholesaleSetSettings", map[string]any{"storeId": "alpha", "siteId": "shop", "applicationsOpen": true}, both | member},
	{"wholesale", "query", "wholesaleSettingsById", map[string]any{"settingsId": "alpha"}, both | member},
	{"wholesale", "builtin", "wholesaleSetTeam", map[string]any{"storeId": "alpha", "email": ""}, both | member},
	{"wholesale", "query", "wholesaleTeamById", map[string]any{"teamId": "alpha"}, both | member},
	{"work", "builtin", "workMine", nil, both | organization | member},
	{"work", "builtin", "workAccount", nil, both | organization},
	// Only the server writes Work's record: nobody's own call does.
	{"work", "mutation", "workRunClose", map[string]any{"runId": "alpha", "status": "succeeded"}, 0},
}

func TestOwnerRolesLive(t *testing.T) {
	apps, _ := filepath.Glob("*/memql.toml")
	for _, file := range apps {
		asked := false
		for _, c := range ownerCalls {
			asked = asked || c.app == filepath.Dir(file)
		}
		if !asked {
			t.Errorf("no owner is asked about %s", filepath.Dir(file))
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	// The mail service of the instance, which holds the last letter.
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	m := signInMailbox{&fakeACS{key: key, next: http.DefaultTransport}, make(chan string, 1)}
	http.DefaultTransport = m
	t.Cleanup(func() { http.DefaultTransport = m.next })
	const endpoint = "https://" + liveACSHost

	// An instance claimed the older way, with a shop that takes applications.
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "the two owner roles"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS", shellOrigin)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, build, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	_, public, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	files, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	const host = "shop.example.test"
	bundle, err := sites.UploadBundle(ctx, files, "shop", map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, name string
		args       map[string]any
	}{
		{"builtin", "emailSetConnection", map[string]any{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)}},
		{"mutation", "createSite", map[string]any{"siteId": "shop", "hostname": host, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"}},
		{"mutation", "createStore", map[string]any{"storeId": "alpha", "domain": "sample.myshopify.com"}},
		{"mutation", "updateSiteStoreBinding", map[string]any{"siteId": "shop", "storeId": "alpha"}},
		{"mutation", "updateSiteShopperForms", map[string]any{"siteId": "shop", "shopperForms": true}},
	} {
		owner.mustRows(t, ctx, c.name, call(t, c.kind+" "+c.name, c.args))
	}
	sampleGroup["id"] = owner.mustRows(t, ctx, "groupCreate", call(t, "builtin groupCreate", map[string]any{"name": "Sample", "accountId": "self"}))[0]["groupId"]
	var readers []string
	mayReadSales := func(p *livePerson) {
		t.Helper()
		p.id = strings.TrimPrefix(fmt.Sprint(p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]), "v1:identity:user:")
		readers = append(readers, fmt.Sprintf("%x", sha256.Sum256([]byte("self/"+p.id))))
		t.Setenv("MEMQL_COMMERCE_READERS_SHA256", strings.Join(readers, ","))
	}
	mayReadSales(owner)

	// refusals makes every call as one person. Two refusals of the Instance
	// Owner, for a site they may not see, reach the caller as an internal
	// error.
	refusals := func(name string, p *livePerson) map[string]error {
		t.Helper()
		out := map[string]error{}
		sampleGroup["name"] = "Sample of " + name
		for _, c := range ownerCalls {
			result, err := p.queries.ExecuteNamed(ctx, c.name, call(t, c.kind+" "+c.name, c.args))
			var refused *client.QueryError
			if err != nil && (!errors.As(err, &refused) || refused.Code != "PermissionDenied" && refused.Code != "Internal") {
				t.Fatalf("%s for %s: %v", c.name, name, err)
			}
			if err == nil && c.kind == "query" && len(result.Rows()) == 0 {
				err = errors.New("no rows")
			}
			out[c.name] = err
		}
		return out
	}
	asks := func(who owners, name string, p *livePerson) {
		t.Helper()
		got := refusals(name, p)
		for _, c := range ownerCalls {
			if want := c.answers&who != 0; (got[c.name] == nil) != want {
				t.Errorf("%s: %s answered %s: %v, want %v (%v)", c.app, c.name, name, got[c.name] == nil, want, got[c.name])
			}
		}
	}
	applies := func(who string) {
		t.Helper()
		form := url.Values{"companyName": {"Example Co"}, "applicantName": {"Ada Example"}, "applicantEmail": {who + "@example.test"}}
		a := askSite(t, ctx, public, host, http.MethodPost, "/_memql/forms/wholesale/application", form.Encode(),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + host})
		if a.code != http.StatusSeeOther || a.header.Get("Location") != "/wholesale/thank-you" {
			t.Errorf("a visitor's application answered %d to %q", a.code, a.header.Get("Location"))
		}
	}

	// Everybody else keeps what they may do before the roles are separate.
	others, before := map[string]*livePerson{}, map[string]map[string]error{}
	for _, role := range []string{"developer", "admin", "user", "viewer"} {
		p := enrol(t, ctx, identity, owner, role)
		p.connect(t, ctx, api)
		mayReadSales(p)
		others[role], before[role] = p, refusals("the "+role, p)
	}

	hosted := separateOwnerRoles(t, ctx, endpoint)
	again := func(p *livePerson) {
		t.Helper()
		p.signIn(t, ctx, hosted, "owners")
		p.connect(t, ctx, api)
	}
	again(owner)
	asks(both, "one person with both roles", owner)
	applies("before")

	hands := func(from, to *livePerson, email, name string) {
		t.Helper()
		handOrganizationOver(t, ctx, hosted, from, to, email, name, func() string {
			select {
			case letter := <-m.mail:
				return letter
			case <-time.After(12 * time.Second):
				return ""
			}
		})
		again(to)
	}
	next := &livePerson{passkey: newPasskey(t, liveOrigin)}
	hands(owner, next, "next@example.test", "Next Owner")
	mayReadSales(next)
	again(owner)
	asks(instance, "the Instance Owner", owner)
	asks(organization, "the Organization Owner", next)
	for role, p := range others {
		again(p)
		for name, err := range refusals("the "+role, p) {
			if was := before[role][name]; (err == nil) != (was == nil) {
				t.Errorf("%s answers the %s %v, and %v before the roles were separate", name, role, err, was)
			}
		}
	}
	applies("during")

	// A role in the organization opens it to the Instance Owner again.
	gives := func(p *livePerson, role string) {
		t.Helper()
		access := p.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", map[string]any{"accountId": "self"}))
		p.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", map[string]any{
			"accountId": "self", "operation": "members", "role": role, "userIds": []string{owner.id}, "revision": access[0]["revision"]}))
	}
	gives(next, "member")
	asks(member, "the Instance Owner as a Member", owner)
	applies("after")

	// The developer takes the organization over: they keep what they had,
	// have what its owner has, and give roles in it.
	developer := others["developer"]
	hands(next, developer, "developer@example.test", "")
	got := refusals("the developer as Organization Owner", developer)
	for _, c := range ownerCalls {
		if want := before["developer"][c.name] == nil || c.answers&organization != 0; (got[c.name] == nil) != want {
			t.Errorf("%s: %s answered the developer as Organization Owner %v, want %v (%v)", c.app, c.name, got[c.name] == nil, want, got[c.name])
		}
	}
	gives(developer, "admin")
}

// separateOwnerRoles gives the instance's owner both roles by the command, and
// starts a sign-in node to take over that sends its own letters through the
// mail service at endpoint and has no claim mailbox. It answers that node's
// address.
func separateOwnerRoles(t *testing.T, ctx context.Context, endpoint string) string {
	t.Helper()
	for name, value := range map[string]string{
		"MEMQL_NODE_TYPE":                            "identity",
		"MEMQL_DEPLOY_PROVIDER":                      "kubernetes",
		"MEMQL_IDENTITY_MX_VALIDATION_ENABLED":       "false",
		"MEMQL_IDENTITY_BOOTSTRAP_REGISTRATION_MODE": "invite_only",
		"MEMQL_IDENTITY_BROWSER_PROVIDER":            "email",
		"MEMQL_IDENTITY_BROWSER_ORIGIN":              shellOrigin,
		"MEMQL_IDENTITY_BROWSER_FROM":                "login@example.test",
		"MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT":        endpoint,
	} {
		t.Setenv(name, value)
	}
	if out, err := exec.CommandContext(ctx, "bin/os-identity", "owner-roles", "separate").CombinedOutput(); err != nil {
		t.Fatalf("owner-roles separate: %v\n%s", err, out)
	}
	t.Setenv("MEMQL_IDENTITY_FIRST_OWNER", "invitation")
	_, hosted, _ := startSourceTestNode(t, ctx, "identity")
	return hosted
}

// confirms takes one step of Settings · Ownership at the sign-in node at
// hosted: it is asked for, then confirmed with the person's passkey.
func (p *livePerson) confirms(t *testing.T, ctx context.Context, hosted string, request map[string]any) {
	t.Helper()
	send := func() []byte {
		t.Helper()
		page := pageRequest{method: http.MethodPost, address: hosted, host: identityHost, path: "/auth/ownership", origin: shellOrigin, body: request}
		if p.token != "" {
			page.authorization = "Bearer " + p.token
		}
		a := page.send(t, ctx)
		if a.status != http.StatusOK {
			t.Fatalf("%s: %s", request["action"], said(a))
		}
		return a.body
	}
	var asked struct {
		Challenge string
		Create    bool
		Options   struct {
			PublicKey struct {
				Challenge string
				User      struct{ ID string }
			}
		}
	}
	mustJSON(t, send(), &asked)
	request["challenge"] = asked.Challenge
	p.passkey.origin, p.passkey.rp = shellOrigin, identityHost
	if key := asked.Options.PublicKey; asked.Create {
		handle, err := base64.RawURLEncoding.DecodeString(key.User.ID)
		if err != nil {
			t.Fatal(err)
		}
		p.handle = string(handle)
		request["credential"] = p.passkey.create(t, key.Challenge)
	} else {
		request["credential"] = p.passkey.assert(t, key.Challenge, p.handle)
	}
	send()
	p.passkey.origin, p.passkey.rp = liveOrigin, ""
}

// handOrganizationOver has from invite to, by their email, to own the
// organization, and to accept. letter waits for the invitation; "" is none.
func handOrganizationOver(t *testing.T, ctx context.Context, hosted string, from, to *livePerson, email, name string, letter func() string) {
	t.Helper()
	from.confirms(t, ctx, hosted, map[string]any{"action": "invite", "scope": "organization", "email": email})
	text := letter()
	if text == "" {
		t.Fatal("no invitation arrived")
	}
	_, link, _ := strings.Cut(text, shellOrigin+"/identity/setup#handoff=")
	proof, _, _ := strings.Cut(link, "\n")
	if !strings.Contains(text, "You are invited to become Organization Owner on "+strings.TrimPrefix(shellOrigin, "https://")+".") || len(proof) != 43 {
		t.Fatal("the letter is not an invitation")
	}
	to.confirms(t, ctx, hosted, map[string]any{"action": "accept", "proof": proof, "name": name})
}
