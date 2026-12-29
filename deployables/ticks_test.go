package deployables

// ticks_test.go -- Deployables where places decide: whoever is ticked for a permission does
// what it says, with no right to data and no title, and nobody without it does. The other
// tests of the package ask where places don't decide.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

var websitePermissions = []string{"build", "publish", "domains", "access", "store", "archive"}

// ticked answers a question about a right as the Engine does of a member for whom these
// permissions of Deployables are ticked: each needs see, and nothing else is held.
func ticked(permissions ...string) asks {
	standing := auth.Standing{Place: auth.PlaceMember, Ticks: []string{"deployables/see"}}
	for _, p := range permissions {
		standing.Ticks = append(standing.Ticks, "deployables/"+p)
	}
	return func(_ context.Context, account, verb, resource string) bool {
		return memql.BareShortId(account) == "self" && standing.Holds(verb, resource)
	}
}

func allBut(permission string) []string {
	return slices.DeleteFunc(slices.Clone(websitePermissions), func(p string) bool { return p == permission })
}

func unreadRight(ctx context.Context, _, _, _ string) bool {
	auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
	return false
}

func member(claims map[string]any) context.Context {
	all := map[string]any{"sub": "member-1"}
	for k, v := range claims {
		all[k] = v
	}
	return auth.ContextWithAccess(auth.ContextWithClaims(context.Background(), all), &auth.AccessContext{UserId: "member-1", Role: auth.RoleMember})
}

// A change to a website asks the one permission that says so, and a new one asks to build.
func TestEachChangeOfAWebsiteTakesItsPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	was := map[string]any{"accountId": self, "status": "live", "bundleRef": "b1"}
	with := func(name string, value any) map[string]any {
		row := map[string]any{"accountId": self, "status": "live", "bundleRef": "b1"}
		row[name] = value
		return row
	}
	archived := map[string]any{"accountId": self, "status": "archived", "archivedFrom": "live", "bundleRef": "b1"}
	for what, c := range map[string]struct {
		permission string
		prior, row map[string]any
	}{
		"a new draft":            {"build", nil, map[string]any{"accountId": self, "status": "draft"}},
		"a version to try":       {"build", was, with("candidateRef", "c1")},
		"taking it offline":      {"publish", was, with("status", "disabled")},
		"its settings":           {"publish", was, with("settings", map[string]any{"a": "b"})},
		"its settings per store": {"store", was, with("storeSettings", map[string]any{"s1": map[string]any{"a": "b"}})},
		"its store":              {"store", was, with("binding", map[string]any{"storeId": "s1"})},
		"another version live":   {"publish", was, with("bundleRef", "b2")},
		"archiving it":           {"archive", was, archived},
		"bringing it back, off":  {"archive", archived, map[string]any{"accountId": self, "status": "disabled", "archivedFrom": "live", "bundleRef": "b1"}},
		"bringing a draft back":  {"archive", archived, map[string]any{"accountId": self, "status": "draft", "archivedFrom": "live", "bundleRef": "b1"}},
		"what it was in archive": {"archive", was, with("archivedFrom", "draft")},
	} {
		holds := func(permissions ...string) func(string, string) bool {
			return func(account, resource string) bool {
				return ticked(permissions...)(context.Background(), account, auth.VerbExecute, resource)
			}
		}
		if err := checkSiteWrite(c.prior, c.row, holds(c.permission)); err != nil {
			t.Errorf("%s with %s alone: %v", what, c.permission, err)
		}
		if err := checkSiteWrite(c.prior, c.row, holds(allBut(c.permission)...)); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s with all but %s: %v", what, c.permission, err)
		}
	}
	// Live is what publish is for, also out of the archive.
	live := map[string]any{"accountId": self, "status": "live", "archivedFrom": "live", "bundleRef": "b1"}
	for _, permissions := range [][]string{{"archive"}, {"publish"}} {
		if err := checkSiteWrite(archived, live, func(account, resource string) bool {
			return ticked(permissions...)(context.Background(), account, auth.VerbExecute, resource)
		}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("out of the archive to live with %v: %v", permissions, err)
		}
	}
}

// What the page changes in the instance's name is asked for once, there.
func TestThePageAsksBeforeTheInstanceWrites(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	page := &operationPage{account: self}
	pairs := map[string]string{
		"mutation updateSiteSettings":     "publish",
		"mutation updateSiteShopperForms": "publish",
		"mutation updateSiteBundle":       "publish",
		"mutation removeCustomDomain":     "domains",
	}
	if !maps.Equal(ownersWrites, pairs) {
		t.Errorf("the instance writes %v", ownersWrites)
	}
	for name, permission := range pairs {
		asked := 0
		counting := func(may asks) *publisher {
			return &publisher{capable: func(ctx context.Context, account, verb, resource string) bool {
				asked++
				return may(ctx, account, verb, resource)
			}}
		}
		ctx, err := page.writer(member(nil), counting(ticked(permission)), name)
		if err != nil || asked != 1 {
			t.Fatalf("%s with %s: %v after %d questions", name, permission, err, asked)
		}
		if ac, _ := auth.AccessFromContext(ctx); ac == nil || !ac.Synthetic || auth.ActorFromContext(ctx) != "member-1" {
			t.Errorf("%s: the instance's %v, on record for %q", name, whose(ctx), auth.ActorFromContext(ctx))
		}
		if _, err := page.writer(member(nil), counting(ticked(allBut(permission)...)), name); !errors.Is(err, inventoryDenied) {
			t.Errorf("%s with all but %s: %v", name, permission, err)
		}
		if _, err := (&operationPage{account: "v1:accounts:account:other"}).writer(member(nil), counting(ticked(permission)), name); !errors.Is(err, inventoryDenied) {
			t.Errorf("%s in another account: %v", name, err)
		}
	}
	ctx, err := page.writer(member(nil), &publisher{}, "mutation setSiteStatus")
	if ac, _ := auth.AccessFromContext(ctx); err != nil || ac == nil || ac.Synthetic {
		t.Errorf("a write that states its own right is the person's: %v", err)
	}
}

// asked is a call that a stand-in was given, and whose it was.
type askedOf struct {
	op        string
	args      map[string]any
	synthetic bool
	by        string // who is on record for it
}

func whose(ctx context.Context) bool {
	ac, _ := auth.AccessFromContext(ctx)
	return ac != nil && ac.Synthetic
}

func TestDomainsTakeTheirPermission(t *testing.T) {
	t.Setenv("MEMQL_DOMAIN", "memql.example.net")
	t.Cleanup(auth.SetPlacesDecide(true))
	world := func(may asks) (*customDomains, *[]askedOf) {
		f := &pluginFake{site: map[string]any{"id": "v1:deployables:site:s1", "accountId": self}, domains: []map[string]any{{"id": "v1:deployables:customDomain:d0", "siteId": "v1:deployables:site:s1", "accountId": self, "hostname": "www.example.org", "token": "t0", "status": "pending_dns"}}}
		calls := &[]askedOf{}
		c := newTestDomains(f)
		c.asker = may
		c.call = func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*calls = append(*calls, askedOf{op, args, whose(ctx), auth.ActorFromContext(ctx)})
			return f.call(ctx, op, args)
		}
		return c, calls
	}
	add := map[string]any{"siteId": "s1", "hostname": "www.example.com"}
	guide := map[string]any{"domainId": "v1:deployables:customDomain:d0"}
	c, calls := world(ticked("domains"))
	if _, err := c.add(member(nil), add, 0); err != nil {
		t.Fatal(err)
	}
	for _, call := range *calls {
		if call.synthetic == (call.op == "query siteById") {
			t.Errorf("%s: the instance's %v", call.op, call.synthetic)
		}
		if call.by != "member-1" {
			t.Errorf("%s is on record for %q", call.op, call.by)
		}
	}
	if _, err := c.guidance(member(nil), guide, 0); err != nil {
		t.Errorf("the guidance: %v", err)
	}
	c, calls = world(ticked(allBut("domains")...))
	if _, err := c.add(member(nil), add, 0); !errors.Is(err, memql.ErrCapabilityNotHeld) || len(*calls) != 1 {
		t.Errorf("with all the others: %v after %v", err, *calls)
	}
	none := map[string]any{"domainId": "none"}
	_, missing := c.guidance(member(nil), none, 0)
	if _, err := c.guidance(member(nil), guide, 0); err == nil || missing == nil || strings.ReplaceAll(err.Error(), guide["domainId"].(string), "none") != missing.Error() {
		t.Errorf("one they may not see answers %v, and one that is not there %v", err, missing)
	}
	c, _ = world(unreadRight)
	if _, err := c.guidance(member(nil), guide, 0); !discoverytest.TriesAgain(err) {
		t.Errorf("a right that could not be read: %v", err)
	}
	for what, op := range map[string]string{"the right": "", "the website": "query siteById", "its addresses": "query customDomainsForSite"} {
		may := ticked("domains")
		if op == "" {
			may = unreadRight
		}
		c, calls := world(may)
		read := c.call
		c.call = func(ctx context.Context, asked string, args map[string]any) ([]map[string]any, error) {
			if asked == op {
				auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
				return nil, nil
			}
			return read(ctx, asked, args)
		}
		ctx, heard := auth.ContextWithReadFailures(member(nil))
		if _, err := c.add(ctx, add, 0); !discoverytest.TriesAgain(err) || heard.Err() == nil || slices.ContainsFunc(*calls, func(c askedOf) bool { return strings.HasPrefix(c.op, "mutation") }) {
			t.Errorf("adding when %s could not be read: %v, %v", what, err, *calls)
		}
	}
}

// A web address is removed for whoever has the permission, in a session of their own, and the
// instance writes it. Where places don't decide it is the caller's own change.
func TestAWebAddressIsRemovedWithItsPermission(t *testing.T) {
	discoverytest.RolesDecide(t)
	const id = CustomDomainConcept + ":d0"
	world := func(may asks, account string) (*customDomains, *[]askedOf) {
		calls := &[]askedOf{}
		return &customDomains{asker: may, call: func(ctx context.Context, op string, args map[string]any) ([]map[string]any, error) {
			*calls = append(*calls, askedOf{op, args, whose(ctx), auth.ActorFromContext(ctx)})
			row := map[string]any{"id": id, "accountId": account, "hostname": "www.example.org", "status": "live", "createdAt": "2026-01-02T03:04:05Z"}
			if op == "mutation removeCustomDomain" { // which answers with the record as it is stored
				row = map[string]any{"id": id, "payload": map[string]any{"accountId": account, "hostname": "www.example.org", "status": "removing"}}
			}
			if args["domainId"] != id {
				return nil, nil
			}
			return []map[string]any{row}, nil
		}}, calls
	}
	args := map[string]any{"domainId": id}
	removed := map[string]any{"domainId": id, "hostname": "www.example.org", "status": "removing"}
	wrote := func(calls []askedOf) (n int) {
		for _, c := range calls {
			if strings.HasPrefix(c.op, "mutation ") {
				n++
			}
		}
		return n
	}

	c, calls := world(nil, self)
	nodes, err := c.remove(member(map[string]any{"class": "app_session"}), args, 0)
	if err != nil || !maps.Equal(resultOf(t, nodes), removed) || len(*calls) != 1 || (*calls)[0].op != "mutation removeCustomDomain" || (*calls)[0].synthetic {
		t.Errorf("without places: %v after %v", err, *calls)
	}

	t.Cleanup(auth.SetPlacesDecide(true))
	c, calls = world(ticked("domains"), self)
	nodes, err = c.remove(member(nil), args, 0)
	if err != nil || !maps.Equal(resultOf(t, nodes), removed) || wrote(*calls) != 1 {
		t.Fatalf("with it: %v after %v", err, *calls)
	}
	for _, call := range *calls {
		if call.synthetic == strings.HasPrefix(call.op, "query ") || call.by != "member-1" {
			t.Errorf("%s: the instance's %v, on record for %q", call.op, call.synthetic, call.by)
		}
	}
	_, missing := c.remove(member(nil), map[string]any{"domainId": "none"}, 0)
	for who, no := range map[string]struct {
		may     asks
		account string
		claims  map[string]any
		is      func(error) bool
	}{
		"all the others":  {ticked(allBut("domains")...), self, nil, func(err error) bool { return errors.Is(err, memql.ErrCapabilityNotHeld) }},
		"another account": {ticked("domains"), "v1:accounts:account:other", nil, func(err error) bool { return errors.Is(err, memql.ErrCapabilityNotHeld) }},
		"an access token": {ticked("domains"), self, map[string]any{"pat_id": "pat-1"}, auth.IsPersonSessionRequired},
		"a program":       {ticked("domains"), self, map[string]any{"class": "app_session"}, auth.IsPersonSessionRequired},
		"a failed read":   {unreadRight, self, nil, discoverytest.TriesAgain},
	} {
		c, calls := world(no.may, no.account)
		if _, err := c.remove(member(no.claims), args, 0); err == nil || !no.is(err) || wrote(*calls) != 0 {
			t.Errorf("%s: %v after %v", who, err, *calls)
		}
	}
	if !errors.Is(missing, memql.ErrInvalidArgument) {
		t.Errorf("one that is not there: %v", missing)
	}
}

type integrationHandler = func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error)

// siteCalls answers for one website, and keeps what was asked.
type siteCalls struct {
	memql.IntegrationEngineAccess
	site  map[string]any
	asked []askedOf
}

func (s *siteCalls) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	s.asked = append(s.asked, askedOf{op: call, synthetic: whose(ctx), by: auth.ActorFromContext(ctx)})
	if s.site == nil {
		return memql.NewResultWithOutput([]map[string]any{}), nil
	}
	return memql.NewResultWithOutput([]map[string]any{s.site}), nil
}

// The settings and the forms of a website are set by a call of their own for whoever may put
// websites live, in a session of their own, and the instance writes them. Where places don't
// decide it is the caller's own change.
func TestTheSettingsOfAWebsiteAreSetWithThePermission(t *testing.T) {
	const id = sites.SiteConcept + ":web"
	for name, c := range map[string]struct {
		call func(*publisher) integrationHandler
		args map[string]any
		none map[string]any
	}{
		"mutation updateSiteSettings":     {func(p *publisher) integrationHandler { return p.setSettings }, map[string]any{"siteId": id, "settings": map[string]any{"greeting": "hello"}}, map[string]any{"siteId": id}},
		"mutation updateSiteShopperForms": {func(p *publisher) integrationHandler { return p.setShopperForms }, map[string]any{"siteId": id, "shopperForms": true}, map[string]any{"siteId": id}},
	} {
		asks := func(may asks, account string, claims, args map[string]any) (*siteCalls, error) {
			e := &siteCalls{site: map[string]any{"id": id, "accountId": account, "createdAt": "2026-01-02T03:04:05Z"}}
			nodes, err := c.call(&publisher{engine: e, capable: may})(member(claims), args, 0)
			if err == nil && resultOf(t, nodes)["siteId"] != id {
				t.Errorf("%s answers %s", name, nodes[0].Payload)
			}
			return e, err
		}
		writes := func(e *siteCalls) []askedOf {
			return slices.DeleteFunc(slices.Clone(e.asked), func(a askedOf) bool { return !strings.HasPrefix(a.op, "mutation ") })
		}
		func() {
			t.Cleanup(auth.SetPlacesDecide(false))
			e, err := asks(nil, self, map[string]any{"class": "app_session"}, c.args)
			if err != nil || len(e.asked) != 1 || !strings.HasPrefix(e.asked[0].op, name) || e.asked[0].synthetic {
				t.Errorf("%s without places: %v after %v", name, err, e.asked)
			}
		}()
		undo := auth.SetPlacesDecide(true)
		e, err := asks(ticked("publish"), self, nil, c.args)
		if wrote := writes(e); err != nil || len(wrote) != 1 || !strings.HasPrefix(wrote[0].op, name) || !wrote[0].synthetic || wrote[0].by != "member-1" {
			t.Errorf("%s with it: %v after %v", name, err, e.asked)
		}
		for who, no := range map[string]struct {
			may     func(context.Context, string, string, string) bool
			account string
			claims  map[string]any
			args    map[string]any
			is      func(error) bool
		}{
			"all the others":  {ticked(allBut("publish")...), self, nil, c.args, func(err error) bool { return strings.HasSuffix(err.Error(), `"Put live"`) }},
			"another account": {ticked("publish"), "v1:accounts:account:other", nil, c.args, func(err error) bool { return errors.Is(err, memql.ErrCapabilityNotHeld) }},
			"an access token": {ticked("publish"), self, map[string]any{"pat_id": "pat-1"}, c.args, auth.IsPersonSessionRequired},
			"a program":       {ticked("publish"), self, map[string]any{"class": "app_session"}, c.args, auth.IsPersonSessionRequired},
			"a failed read":   {unreadRight, self, nil, c.args, discoverytest.TriesAgain},
			"nothing to set":  {ticked("publish"), self, nil, c.none, func(err error) bool { return errors.Is(err, memql.ErrInvalidArgument) }},
		} {
			if e, err := asks(no.may, no.account, no.claims, no.args); err == nil || !no.is(err) || len(writes(e)) != 0 {
				t.Errorf("%s by %s: %v after %v", name, who, err, e.asked)
			}
		}
		undo()
	}
}

// The guard asks before anything about the row, and only where places decide.
func TestAGuardAsksForDomainsFirst(t *testing.T) {
	for _, places := range []bool{false, true} {
		restore := auth.SetPlacesDecide(places)
		w := &memql.GuardedWrite{Prior: map[string]any{"accountId": self, "hostname": "a.example.org"}}
		if err := guardCustomDomain(member(nil), w); err == nil || strings.Contains(err.Error(), "Web addresses") != places || errors.Is(err, memql.ErrCapabilityNotHeld) != places {
			t.Errorf("places %v: %v", places, err)
		}
		restore()
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	was := map[string]any{"accountId": self, "siteId": "s1", "hostname": "a.example.org", "token": "t0", "status": "live"}
	for _, c := range []struct {
		permission, account string
		want                error
	}{{"domains", self, nil}, {"publish", self, memql.ErrCapabilityNotHeld}, {"domains", "v1:accounts:account:other", memql.ErrCapabilityNotHeld}} {
		prior, row := maps.Clone(was), maps.Clone(was)
		prior["accountId"], row["accountId"], row["status"] = c.account, c.account, "removing"
		w := discoverytest.Write(&memql.GuardedWrite{Prior: prior}, row, func(account, verb, resource string) bool {
			return ticked(c.permission)(context.Background(), account, verb, resource)
		})
		if err := guardCustomDomain(member(nil), w); !errors.Is(err, c.want) {
			t.Errorf("with %s in self, an address of %s is taken down: %v", c.permission, c.account, err)
		}
	}
}

func TestTheSandboxAsksForItsPerson(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	synctest.Test(t, func(t *testing.T) {
		standing, unread, reads := auth.Standing{Place: auth.PlaceMember, Ticks: []string{"deployables/see", "deployables/build"}}, error(nil), 0
		p := &sitePreview{standing: func(_ context.Context, person string) (auth.Standing, error) {
			if reads++; person != "member-1" {
				t.Errorf("asked about %q", person)
			}
			return standing, unread
		}}
		ask := func() error { return p.checkBuilds(context.Background(), "v1:identity:user:member-1", "self") }
		for range 3 {
			if err := ask(); err != nil {
				t.Fatal("with build alone", err)
			}
		}
		if reads != 1 {
			t.Errorf("%d reads for one page", reads)
		}
		standing.Ticks = []string{"deployables/see", "deployables/publish", "deployables/domains", "deployables/access", "deployables/store", "deployables/archive"}
		time.Sleep(2 * time.Second)
		if err := ask(); !errors.Is(err, sandboxDenied) {
			t.Errorf("two seconds after build was taken away: %v", err)
		}
		time.Sleep(2 * time.Second)
		unread = errors.New("the database is unreachable")
		if err := ask(); errors.Is(err, sandboxDenied) || !discoverytest.TriesAgain(err) || !tryAgain(err) {
			t.Errorf("a standing that could not be read: %v", err)
		}
		standing.Ticks, unread = []string{"deployables/see", "deployables/build"}, nil
		if err := ask(); err != nil {
			t.Errorf("a failed read was kept: %v", err)
		}
		if err := p.checkBuilds(context.Background(), "member-1", "other"); !errors.Is(err, sandboxDenied) {
			t.Errorf("the sandbox of another account: %v", err)
		}
	})
}

func TestAnUnreadStandingAtTheSandboxIsNoSignIn(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	gate := sandboxGate{signIn: "https://identity.example.test/auth/webauthn/login/begin", admit: func(context.Context, sandboxTarget, string, string, string) (time.Time, error) {
		return time.Time{}, discovery.NotRead(errors.New("private reason"))
	}}
	r := httptest.NewRequest("GET", "https://"+sandboxHost+"/", nil)
	r.Header.Set("Cookie", browserCookie+"="+sandboxSecret()+"; "+sessionCookie+"="+sandboxSecret())
	rr := httptest.NewRecorder()
	if gate.serve(rr, r, sandboxRow()) || rr.Code != 503 || strings.Contains(rr.Body.String(), "private reason") {
		t.Errorf("answered %d", rr.Code)
	}
}

// The ticket is asked for in the person's name, with places as without.
func TestATicketForTheSandboxTakesBuild(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", discoverytest.Row{Kind: "v1:identity:authSession", ID: "s1", Fields: map[string]any{"userId": theOwner, "expiresAt": time.Now().Add(time.Hour)}})
	for permission, want := range map[string]error{"build": nil, "publish": sandboxDenied} {
		p := &sitePreview{engine: engine, identity: &identity.Store{Engine: engine, Logger: engine.Logger}, standing: func(context.Context, string) (auth.Standing, error) {
			return auth.Standing{Place: auth.PlaceMember, Ticks: []string{"deployables/see", "deployables/" + permission}}, nil
		}}
		target, _ := sandboxTargetFor(sandboxRow())
		if err := p.check(t.Context(), verifier.SessionCredential{UserId: theOwner, SessionId: "s1"}, target); !errors.Is(err, want) {
			t.Errorf("with %s: %v", permission, err)
		}
	}
}

func TestImportedVisitsAndPlacingGoByTheirPermissions(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	reader := func(permissions ...string) inventoryReader {
		may := ticked(permissions...)
		return inventoryReader{pipelineReader: true, canRead: true, preview: discovery.Permitted(context.Background(), may, self, "deployables/build"), can: func(part string) bool {
			return may(context.Background(), self, auth.VerbExecute, part) || part == "app:pipelines/repositories" && slices.Contains(permissions, "connect")
		}}
	}
	if !reader().seesHistory() {
		t.Error("see does not show the visits that were imported")
	}
	if (inventoryReader{owner: true, can: func(string) bool { return false }}).seesHistory() {
		t.Error("owning an account shows them without the permission")
	}
	for missing, permissions := range map[string][]string{"": {"build", "connect"}, "Build and try": {"connect", "publish"}, "Connect a repository": websitePermissions} {
		err := reader(permissions...).placing()
		if missing == "" && err != nil || missing != "" && (err == nil || !strings.Contains(err.Error(), missing)) {
			t.Errorf("placing with %v: %v, want %q", permissions, err, missing)
		}
	}
}

func TestAccessCodesTakeAccessAlone(t *testing.T) {
	t.Setenv("MEMQL_SITE_ACCESS", "[{}]")
	t.Cleanup(auth.SetPlacesDecide(true))
	for permission, want := range map[string]bool{"access": true, "publish": false} {
		p := accessPublisher(ticked(permission))
		r := inventoryReader{canRead: true, can: func(part string) bool { return p.capable(context.Background(), self, auth.VerbExecute, part) }}
		for _, role := range []auth.Role{auth.RoleMember, auth.RoleManager} {
			ctx := auth.ContextWithAccess(member(nil), &auth.AccessContext{UserId: "member-1", Role: role})
			a := r.accessControls(ctx, p, nil, self, "member-1")
			if (a != nil && a.edit != nil) != want {
				t.Errorf("%s with %s: %v", role, permission, a != nil)
			}
		}
	}
}

// archiveWorld keeps one website, and what was asked of it.
type archiveWorld struct {
	memql.IntegrationEngineAccess
	site  map[string]any
	calls []askedOf
	fail  error
}

func (w *archiveWorld) Execute(ctx context.Context, statement string) (*memql.ExecuteResult, error) {
	kind, rest, _ := strings.Cut(statement, " ")
	node, err := parser.ParseExpression(rest)
	if err != nil {
		return nil, err
	}
	call := node.(*parser.FunctionCallExpr)
	w.calls = append(w.calls, askedOf{call.Name, call.Args, whose(ctx), auth.ActorFromContext(ctx)})
	if kind == "query" {
		if w.fail != nil {
			auth.NoteReadFailure(ctx, w.fail)
			return memql.NewResultWithOutput([]map[string]any{}), nil
		}
		if call.Name == "siteArchivedFrom" && !auth.OriginFromContext(ctx).IsInternal() {
			return nil, memql.ErrCapabilityNotHeld
		}
		row := map[string]any{}
		for k, v := range w.site {
			if (k == "archivedFrom") == (call.Name == "siteArchivedFrom") || k == "id" {
				row[k] = v
			}
		}
		return memql.NewResultWithOutput([]map[string]any{row}), nil
	}
	if !memql.HasRowVersionFence(ctx, sites.SiteConcept, "web") {
		return nil, errors.New("no fence")
	}
	switch call.Name {
	case "archiveSite":
		w.site["status"], w.site["archivedFrom"] = "archived", call.Args["archivedFrom"]
	case "restoreSite":
		w.site["status"] = call.Args["status"]
	default:
		return nil, errors.New("unexpected " + call.Name)
	}
	return nil, nil
}

func (w *archiveWorld) writes() (n int) {
	for _, c := range w.calls {
		if c.op == "archiveSite" || c.op == "restoreSite" {
			n++
		}
	}
	return n
}

func newArchive(status string) *archiveWorld {
	return &archiveWorld{site: map[string]any{"id": sites.SiteConcept + ":web", "accountId": self, "status": status, "createdAt": "2026-12-24T10:00:00Z", "bundleRef": "b1"}}
}

func TestArchivingAndBringingBack(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	args := map[string]any{"siteId": "web"}
	for _, c := range []struct {
		was     string
		back    []string // who brings it back
		is      string
		staysOf bool
	}{
		{"live", []string{"archive"}, "disabled", true},
		{"live", []string{"archive", "publish"}, "live", false},
		{"disabled", []string{"archive"}, "disabled", false},
		{"draft", []string{"archive"}, "draft", false},
	} {
		w := newArchive(c.was)
		p := &publisher{engine: w, capable: ticked("archive")}
		for range 2 { // the second changes nothing
			if _, err := p.archive(member(nil), args, 0); err != nil || w.site["status"] != "archived" || w.site["archivedFrom"] != c.was || w.writes() != 1 {
				t.Fatalf("archiving one that is %s: %v, %v", c.was, err, w.site)
			}
		}
		p.capable = ticked(c.back...)
		nodes, err := p.restore(member(nil), args, 0)
		if err != nil {
			t.Fatal(err)
		}
		var said map[string]any
		if err := json.Unmarshal(nodes[0].Payload, &said); err != nil {
			t.Fatal(err)
		}
		if w.site["status"] != c.is || said["status"] != c.is || (said["message"] == siteStaysOff) != c.staysOf || w.site["bundleRef"] != "b1" {
			t.Errorf("%s, brought back with %v: %v, %v", c.was, c.back, w.site, said)
		}
		if _, err := p.restore(member(nil), args, 0); err != nil || w.writes() != 2 {
			t.Errorf("bringing back what is back: %v after %d writes", err, w.writes())
		}
	}
	// One that was archived before that was kept comes back off.
	w := newArchive("archived")
	if _, err := (&publisher{engine: w, capable: ticked("archive", "publish")}).restore(member(nil), args, 0); err != nil || w.site["status"] != "disabled" {
		t.Errorf("one of which nobody knows: %v, %v", err, w.site["status"])
	}
	for what, ask := range map[string]func(*publisher, context.Context) error{
		"archive": func(p *publisher, ctx context.Context) error { _, err := p.archive(ctx, args, 0); return err },
		"restore": func(p *publisher, ctx context.Context) error { _, err := p.restore(ctx, args, 0); return err },
	} {
		w := newArchive(map[string]string{"archive": "live", "restore": "archived"}[what])
		if err := ask(&publisher{engine: w, capable: ticked(allBut("archive")...)}, member(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), `"Archive"`) {
			t.Errorf("%s with all the others: %v", what, err)
		}
		if err := ask(&publisher{engine: w, capable: unreadRight}, member(nil)); !discoverytest.TriesAgain(err) {
			t.Errorf("%s when the right could not be read: %v", what, err)
		}
		if err := ask(&publisher{engine: w, capable: ticked("archive", "publish")}, through(member(nil), "member-1")); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s by an assistant: %v", what, err)
		}
		w.fail = errors.New("the database is unreachable")
		if err := ask(&publisher{engine: w, capable: ticked("archive")}, member(nil)); !discoverytest.TriesAgain(err) {
			t.Errorf("%s when the website could not be read: %v", what, err)
		}
		if w.writes() != 0 {
			t.Errorf("%s wrote %d times", what, w.writes())
		}
	}
}

// The page offers it to whoever has the permission, and says what bringing back comes to.
func TestThePageOffersTheArchive(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	was := "" // what it was before it was archived, where that is known
	page := func(status string, permissions ...string) *operationPage {
		site := newArchive(status).site
		r := inventoryReader{canRead: true, can: func(part string) bool {
			return ticked(permissions...)(context.Background(), self, auth.VerbExecute, part)
		}, read: func(ctx context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case name == "siteById":
				return []map[string]any{site}, nil
			case name == "siteArchivedFrom" && auth.OriginFromContext(ctx).IsInternal():
				return []map[string]any{{"id": site["id"], "archivedFrom": was}}, nil
			}
			return nil, nil
		}}
		v, err := r.section(member(nil), self, map[string]any{"siteId": "web", "section": "release"})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	offered := func(status string, permissions ...string) map[string]operation {
		return page(status, permissions...).changes
	}
	noted := func(status string, permissions ...string) string {
		for _, r := range page(status, permissions...).Records {
			if r.ID == "bringBack" {
				return r.Note
			}
		}
		return ""
	}
	has := func(changes map[string]operation, name string) bool { _, ok := changes[name]; return ok }
	if off := offered("live", "archive"); has(off, "archive") || has(off, "bringBack") {
		t.Error("offered where places don't decide")
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	if c := offered("live", "archive"); c["archive"].name != "builtin siteArchive" || has(c, "bringBack") {
		t.Error("a live website is not offered to be archived alone")
	}
	if c := offered("archived", "archive"); c["bringBack"].name != "builtin siteRestore" || has(c, "archive") {
		t.Error("an archived one is not offered to be brought back alone")
	}
	for _, c := range []struct {
		was         string
		permissions []string
		says        bool
	}{
		{"live", []string{"archive"}, true},
		{"live", []string{"archive", "publish"}, false},
		{"disabled", []string{"archive"}, false},
		{"draft", []string{"archive", "publish"}, false},
		{"", []string{"archive"}, true},
		{"", []string{"archive", "publish"}, true},
	} {
		was = c.was
		if note := noted("archived", c.permissions...); note == "" || strings.Contains(note, "comes back off") != c.says {
			t.Errorf("one that was %q: with %v the page says %q", c.was, c.permissions, note)
		}
	}
	for _, status := range []string{"live", "archived"} {
		if c := offered(status, allBut("archive")...); has(c, "archive") || has(c, "bringBack") {
			t.Error("offered without the permission", status)
		}
	}
}

// Whoever puts a version live is told each address that gets it, once.
func TestPublishingNamesEachAddressOnce(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, permission := range []string{"publish", "domains"} {
		r := inventoryReader{can: func(part string) bool {
			return ticked(permission)(context.Background(), self, auth.VerbExecute, part)
		}, read: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return []map[string]any{{"id": "v1:deployables:customDomain:d", "siteId": "v1:deployables:site:web", "accountId": self, "hostname": "www.example.org", "status": "live"}}, nil
		}}
		says, _, ok := r.publishRoutes(member(nil), map[string]any{"id": "v1:deployables:site:web", "accountId": self, "hostname": "web.example.test"})
		if !ok || says != "web.example.test, www.example.org" {
			t.Errorf("with %s: %q", permission, says)
		}
	}
}

// An archived website is served nowhere.
func TestAnArchivedWebsiteHasNoSandbox(t *testing.T) {
	row := app.Row{ID: sandboxRow().ID, Fields: sandboxRow().Fields}
	row.Fields["status"] = "archived"
	if _, ready := sandboxTargetFor(row); ready {
		t.Error("its sandbox is ready")
	}
}

func accessPublisher(may asks) *publisher {
	return &publisher{capable: may, reviewDB: func() *sql.DB { return new(sql.DB) }}
}

// storeRows answers for one website and its store. Only the instance is given the store, so a read
// that a build makes as its person finds none: they may lack the permission that shows it.
type storeRows struct {
	memql.IntegrationEngineAccess
	site, store map[string]any
}

func (s storeRows) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	switch {
	case strings.HasPrefix(call, "query siteById"):
		return memql.NewResultWithOutput([]map[string]any{s.site}), nil
	case strings.HasPrefix(call, "query storeByDomain") && whose(ctx) && strings.Contains(call, siteText(s.store, "domain")):
		return memql.NewResultWithOutput([]map[string]any{s.store}), nil
	}
	return memql.NewResultWithOutput([]map[string]any{}), nil
}

// A build tries a website with the store that it has already. So that takes no permission for
// stores, and another store does.
func TestABuildKeepsTheTestingStore(t *testing.T) {
	const domain = "demo.myshopify.com"
	testing := &packages.ManifestTesting{Binding: &packages.ManifestBinding{Store: domain}}
	build, both := ticked("build"), ticked("build", "store")
	for what, c := range map[string]struct {
		may              asks
		has, account     string // the store the sandbox has, and whose the named one is
		reviewed, places bool
		refused, noted   bool
		sets             string
	}{
		"confirmed, with build alone":              {build, "demo", self, true, true, false, false, ""},
		"confirmed, and another store is named":    {both, "other", self, true, true, true, false, ""},
		"confirmed, and it is another account's":   {both, "demo", "v1:accounts:account:other", true, true, true, false, ""},
		"by a command, with build alone":           {build, "demo", self, false, true, false, false, ""},
		"by a command, another one, with build":    {build, "other", self, false, true, false, true, ""},
		"by a command, another one, with both":     {both, "other", self, false, true, false, false, "demo"},
		"by a command, a first one, with build":    {build, "", self, false, true, false, true, ""},
		"confirmed, where places don't decide":     {build, "demo", self, true, false, true, false, ""},
		"by a command, where places don't decide":  {build, "demo", self, false, false, false, true, ""},
		"by a command, a stranger's, with it all":  {both, "other", "v1:accounts:account:other", false, true, false, true, ""},
		"by a command, the same one, a stranger's": {both, "demo", "v1:accounts:account:other", false, true, false, true, ""},
	} {
		undo := auth.SetPlacesDecide(c.places)
		store := map[string]any{"id": "v1:deployables:store:demo", "accountId": c.account, "domain": domain}
		s := &siteStage{account: self, reviewed: c.reviewed, prior: map[string]any{"previewBinding": map[string]any{"storeId": c.has}}, plan: packages.DeployableReport{Name: "web", Kind: packages.KindStorefront, Testing: testing}}
		p := &publisher{engine: storeRows{store: store}, capable: c.may}
		err := p.bindStores(member(nil), s)
		if (err != nil) != c.refused || (s.note != "") != c.noted || err == nil && siteText(s.previewBinding, "storeId") != c.sets {
			t.Errorf("%s: %v, noted %q, sets %v", what, err, s.note, s.previewBinding)
		}
		if strings.Contains(s.note, "demo") || err != nil && strings.Contains(err.Error(), "demo") {
			t.Errorf("%s names the store: %q, %v", what, s.note, err)
		}
		undo()
	}
	// A website that starts with a store gets it from whoever may connect one.
	t.Cleanup(auth.SetPlacesDecide(true))
	for permission, want := range map[string]string{"build": "", "store": "demo"} {
		s := &siteStage{account: self, placeServingStore: true, plan: packages.DeployableReport{Name: "web", Kind: packages.KindStorefront, Binding: testing.Binding}}
		p := &publisher{engine: storeRows{store: map[string]any{"id": "v1:deployables:store:demo", "accountId": self, "domain": domain}}, capable: ticked(permission)}
		if err := p.bindStores(member(nil), s); err != nil || siteText(s.binding, "storeId") != want || (s.note == "") != (want != "") {
			t.Errorf("a new website with %s: %v, %v, %q", permission, err, s.binding, s.note)
		}
	}
	// What an earlier build could not say of its store is settled by the store it has now.
	outcome := map[string]any{"name": "web", "hostname": "web.example.test", "siteId": "s", "candidateRef": "x", "refusal": map[string]any{"code": "deployable_store_unknown", "scope": "web"}}
	site := map[string]any{"id": "s", "accountId": self, "packageId": "p", "hostname": "web.example.test", "packageDeployableName": "web", "candidateRef": "x", "kind": packages.KindStorefront, "previewBinding": map[string]any{"storeId": "demo"}, "status": "draft"}
	for account, want := range map[string]bool{self: true, "v1:accounts:account:other": false} {
		p := &publisher{capable: build, engine: storeRows{site: site, store: map[string]any{"id": "demo", "accountId": account, "domain": domain, "storefrontTokenRef": "SHOPIFY_DEMO_STOREFRONT_TOKEN"}}}
		if p.resolvedStore(member(nil), "p", self, packages.DeployableReport{Name: "web", Kind: packages.KindStorefront, Testing: testing}, outcome) != want {
			t.Errorf("with a store of %s it is settled: %v", account, !want)
		}
	}
}

// The page offers the build with the store that the sandbox has, and names it to nobody who may
// not connect one.
func TestThePageOffersABuildWithATestingStore(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	t.Cleanup(auth.SetPlacesDecide(true))
	const pkg, when = "v1:deployables:package:sample", "2026-12-26T16:00:00Z"
	for what, c := range map[string]struct {
		permission, account, named string
		offered                    bool
	}{
		"with build":                  {"build", self, "demo.myshopify.com", true},
		"without it":                  {"store", self, "demo.myshopify.com", false},
		"with a stranger's store":     {"build", "v1:accounts:account:other", "demo.myshopify.com", false},
		"when another store is named": {"build", self, "new.myshopify.com", false},
	} {
		site := map[string]any{"id": "v1:deployables:site:shop", "packageId": pkg, "accountId": self, "kind": "shopify_storefront", "packageDeployableName": "shop", "createdAt": when, "hostname": "shop.apps.example", "status": "live", "previewBinding": map[string]any{"storeId": "demo"}}
		item := map[string]any{"name": "shop", "kind": "shopify_storefront", "testing": map[string]any{"binding": map[string]any{"store": c.named}}}
		r := inventoryReader{canRead: true, can: func(part string) bool {
			return ticked(c.permission)(context.Background(), self, auth.VerbExecute, part)
		}, read: func(ctx context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			switch name {
			case "siteById":
				return []map[string]any{site}, nil
			case "packageById":
				return []map[string]any{{"id": pkg, "accountId": self, "createdAt": when}}, nil
			case "packageDeploymentById":
				return []map[string]any{{"id": "v1:deployables:packageDeployment:next", "accountId": self, "packageId": pkg, "createdAt": when, "status": "awaiting_confirm", "sourceVersion": "abc", "report": map[string]any{"ok": true, "deployables": []any{item}}}}, nil
			case "storeById":
				if whose(ctx) {
					return []map[string]any{{"id": "v1:deployables:store:demo", "accountId": c.account, "domain": "demo.myshopify.com"}}, nil
				}
			}
			return nil, nil
		}}
		v, err := r.section(member(nil), self, map[string]any{"siteId": "shop", "section": "history", "selection": "next"})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := v.changes["build"]; ok != c.offered {
			t.Errorf("%s the build is offered: %v", what, ok)
		}
		if said, _ := json.Marshal(v); strings.Contains(string(said), "myshopify.com") {
			t.Errorf("%s the page names a store: %s", what, said)
		}
	}
}

// anArchive are the websites of one repository, of which docs is in the archive.
func anArchive() (web, docs map[string]any) {
	row := func(name, status string) map[string]any {
		return map[string]any{"id": "v1:deployables:site:" + name, "packageId": "v1:deployables:package:p1", "packageDeployableName": name, "kind": packages.KindStatic, "accountId": self, "hostname": name + ".apps.example", "status": status, "createdAt": "2026-12-27T10:00:00Z"}
	}
	return row("web", "live"), row("docs", "archived")
}

// An archived website stops no build of the others from its repository. A run leaves it out and
// says so, whether places decide or not.
func TestARunLeavesArchivedWebsitesOut(t *testing.T) {
	const pkg = "v1:deployables:package:p1"
	web, docs := anArchive()
	docs["accountId"], docs["kind"] = "v1:accounts:account:closed", packages.KindSPA // whatever it was
	plans := []packages.DeployableReport{{Name: "docs", Kind: packages.KindStatic}, {Name: "web", Kind: packages.KindStatic}}
	for _, places := range []bool{false, true} {
		undo := auth.SetPlacesDecide(places)
		prepare := func(automatic bool, placements map[string]any, rows ...map[string]any) ([]siteStage, error) {
			return prepareStages(pkg, self, "apps.example", automatic, plans, placements, rows, func(account, _ string) bool { return account == self })
		}
		for _, automatic := range []bool{false, true} {
			stages, err := prepare(automatic, nil, web, docs)
			if err != nil || len(stages) != 2 || !stages[0].skip || stages[1].skip {
				t.Fatalf("places %v, automatic %v: %v, %+v", places, automatic, err, stages)
			}
			w := &writtenDown{}
			p := &publisher{engine: w, capable: func(_ context.Context, account, _, _ string) bool { return account == self }, active: func(context.Context, string) error { return nil }}
			stages[1].ref = "blob://sites/web/v1/"
			out, err := p.stageAll(t.Context(), pipelines.Run{PackageID: pkg, AccountID: self, Automatic: automatic}, stages)
			if err != nil || len(w.calls) != 1 || strings.Contains(w.calls[0], "docs") || len(out) != 2 {
				t.Fatalf("places %v: %v, %v after %q", places, err, out, w.calls)
			}
			note, _ := out[0]["refusal"].(packages.Problem)
			if note.Code != "deployable_archived" || note.Scope != "docs" || !strings.Contains(note.Message, "archived") || note.Fatal || out[0]["candidateRef"] != nil || out[0]["siteId"] != nil || out[1]["refusal"] != nil {
				t.Errorf("places %v: the run says %v", places, out)
			}
		}
		web["status"] = "archived"
		if _, err := prepare(false, nil, web, docs); err == nil {
			t.Errorf("places %v: a run of archived websites alone", places)
		}
		web["status"] = "live"
		if _, err := prepare(false, map[string]any{"web": map[string]any{"skip": true}}, web, docs); err == nil {
			t.Errorf("places %v: a run with nothing to stage", places)
		}
		if _, err := prepare(false, map[string]any{"docs": map[string]any{"reviewedSite": reviewedSite(docs)}}, web, docs); err == nil {
			t.Errorf("places %v: an archived website was reviewed to be staged", places)
		}
		// What a failed run says of each of them.
		stages, _ := prepare(false, map[string]any{"web": map[string]any{"reviewedSite": reviewedSite(web)}}, web, docs)
		if len(stages) == 2 {
			stages[1].ref = "blob://sites/web/v1/"
			left := []map[string]any{{"name": "docs", "refusal": packages.Problem{Code: "deployable_archived"}}}
			if out := failedStages(left, stages, self, false); len(out) != 2 || out[1]["refusal"].(packages.Problem).Code != "stage_unconfirmed" {
				t.Errorf("places %v: a failed run says %v", places, out)
			}
		}
		undo()
	}
}

// losesIt is an engine that takes the permission away with the write that it is given.
type losesIt struct {
	writtenDown
	gone bool
}

func (w *losesIt) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	w.gone = true
	return w.writtenDown.Execute(ctx, call)
}

// A build goes on after the page has its answer. A write that has begun is finished, and once the
// permission is gone the run stages nothing more.
func TestARunStagesNothingMoreOnceThePermissionIsGone(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	stage := func(name string) siteStage {
		return siteStage{siteID: "v1:deployables:site:" + name, ref: "blob://sites/" + name + "/v1/", account: self, reviewed: true,
			prior: map[string]any{"id": "v1:deployables:site:" + name}, plan: packages.DeployableReport{Name: name, Kind: packages.KindStatic}}
	}
	for _, during := range []bool{true, false} { // it is gone when the builds are done, or after the first write
		w := &losesIt{gone: during}
		may := ticked("build")
		p := &publisher{engine: w, capable: func(ctx context.Context, account, verb, resource string) bool {
			return !w.gone && may(ctx, account, verb, resource)
		}}
		out, err := p.stageAll(member(nil), pipelines.Run{PackageID: "v1:deployables:package:p1", AccountID: self}, []siteStage{stage("docs"), stage("web")})
		staged := map[bool]int{true: 0, false: 1}[during]
		if !errors.Is(err, memql.ErrCapabilityNotHeld) || len(w.calls) != staged {
			t.Fatalf("gone during the builds %v: %v, after %q", during, err, w.calls)
		}
		for _, call := range w.calls {
			if !strings.HasPrefix(call, "mutation setSiteCandidate(") || !strings.Contains(call, "site:docs") {
				t.Errorf("the run wrote %s", call)
			}
		}
		if !during && (len(out) != 2 || out[0]["candidateRef"] == nil || out[1]["candidateRef"] != nil) {
			t.Errorf("the run says %v", out)
		}
	}
}

// archivedMeanwhile refuses to stage a website that was archived during the build, as its row's
// guard does, and shows it as archived from then on.
type archivedMeanwhile struct {
	writtenDown
	shelved []string
	unread  bool
}

func (w *archivedMeanwhile) Execute(ctx context.Context, call string) (*memql.ExecuteResult, error) {
	if strings.HasPrefix(call, "query ") && w.unread {
		return nil, errors.New("the database is unreachable")
	}
	answer, err := w.writtenDown.Execute(ctx, call)
	for _, name := range w.shelved {
		if strings.HasPrefix(call, "mutation ") && strings.Contains(call, "site:"+name) {
			return nil, errors.New("site status changed during deployment")
		}
	}
	return answer, err
}

// A website that is archived while a run is under way is left out like one that was archived before,
// and the others go on.
func TestAWebsiteArchivedDuringARunIsLeftOut(t *testing.T) {
	stage := func(name string) siteStage {
		return siteStage{siteID: "v1:deployables:site:" + name, ref: "blob://sites/" + name + "/v1/", account: self, reviewed: true,
			prior: map[string]any{"id": "v1:deployables:site:" + name, "status": "live"}, plan: packages.DeployableReport{Name: name, Kind: packages.KindStatic}}
	}
	run := func(w *archivedMeanwhile) ([]map[string]any, error) {
		for _, name := range []string{"docs", "web"} {
			status := "live"
			if slices.Contains(w.shelved, name) {
				status = "archived"
			}
			w.sites = append(w.sites, map[string]any{"id": "v1:deployables:site:" + name, "status": status})
		}
		p := &publisher{engine: w, capable: func(context.Context, string, string, string) bool { return true }}
		return p.stageAll(t.Context(), pipelines.Run{PackageID: "v1:deployables:package:p1", AccountID: self}, []siteStage{stage("docs"), stage("web")})
	}
	code := func(outcome map[string]any) string {
		note, _ := outcome["refusal"].(packages.Problem)
		return note.Code
	}
	out, err := run(&archivedMeanwhile{shelved: []string{"docs"}})
	if err != nil || len(out) != 2 || code(out[0]) != "deployable_archived" || out[0]["siteId"] != nil || out[1]["candidateRef"] != "blob://sites/web/v1/" {
		t.Errorf("one of two is archived: %v, %v", out, err)
	}
	if out, err = run(&archivedMeanwhile{shelved: []string{"docs", "web"}}); err == nil || len(out) != 2 || code(out[0]) != "deployable_archived" || code(out[1]) != "deployable_archived" {
		t.Errorf("both are archived: %v, %v", out, err)
	}
	// Where that can't be read it is no yes.
	if out, err = run(&archivedMeanwhile{shelved: []string{"docs"}, unread: true}); err == nil || len(out) != 2 || code(out[0]) != "stage_unconfirmed" || code(out[1]) != "stage_not_attempted" {
		t.Errorf("nobody knows whether it is archived: %v, %v", out, err)
	}
}

// The next automatic build goes on while the website stays in the archive. Once it is back, one
// is confirmed first, since nobody approved it for that website.
func TestALeftOutWebsiteDoesNotStopTheNextBuild(t *testing.T) {
	_, docs := anArchive()
	p := &publisher{engine: &writtenDown{sites: []map[string]any{docs}}}
	outcome := map[string]any{"name": "docs", "refusal": map[string]any{"code": "deployable_archived", "scope": "docs"}}
	settled := func(code string) bool {
		outcome["refusal"].(map[string]any)["code"] = code
		return p.resolved(t.Context(), "v1:deployables:package:p1", self, packages.DeployableReport{Name: "docs", Kind: packages.KindStatic}, outcome)
	}
	if !settled("deployable_archived") {
		t.Error("it stops the next build")
	}
	if settled("deployable_skipped") {
		t.Error("one that somebody left out is settled")
	}
	docs["status"] = "live"
	if settled("deployable_archived") {
		t.Error("it is back, and the next build goes there by itself")
	}
}

// The page offers the build of the others and says what is left out. A website that is no longer
// in the repository doesn't count.
func TestThePageBuildsBesideAnArchivedWebsite(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	t.Cleanup(auth.SetPlacesDecide(true))
	const pkg, commit = "v1:deployables:package:p1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	web, docs := anArchive()
	_, gone := anArchive()
	gone["id"], gone["packageDeployableName"], gone["hostname"] = "v1:deployables:site:gone", "gone", "gone.apps.example"
	spec := func(name string) any { return map[string]any{"name": name, "kind": "static", "output": "dist"} }
	run := map[string]any{"id": "v1:deployables:packageDeployment:run", "createdAt": "2026-12-27T11:00:00Z", "packageId": pkg, "accountId": self, "status": "awaiting_confirm", "sourceVersion": commit,
		"report": map[string]any{"ok": true, "sourceVersion": commit, "deployables": []any{spec("docs"), spec("web")}}}
	rows := []map[string]any{web, docs, gone}
	r := inventoryReader{canRead: true, can: func(part string) bool {
		return ticked("build")(context.Background(), self, auth.VerbExecute, part)
	}, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
		return map[string][]map[string]any{"siteById": {web}, "packageById": {{"id": pkg, "accountId": self, "createdAt": "2026-12-27T09:00:00Z"}}, "packageDeploymentById": {run}, "sitesForPackage": rows}[name], nil
	}}
	page := func() (*operationPage, string) {
		t.Helper()
		v, err := r.section(member(nil), self, map[string]any{"siteId": "web", "section": "history", "selection": "run"})
		if err != nil {
			t.Fatal(err)
		}
		said, _ := json.Marshal(v)
		return v, string(said)
	}
	first, said := page()
	places, _ := first.changes["build"].fields["placements"].(map[string]any)
	if len(places) != 2 || places["docs"].(map[string]any)["skip"] != true || len(places["docs"].(map[string]any)) != 1 || places["web"].(map[string]any)["reviewedSite"] != reviewedSite(web) {
		t.Fatalf("the build places %v", places)
	}
	if !strings.Contains(said, "docs is archived and is left out") || strings.Contains(said, "gone") {
		t.Errorf("the page says %s", said)
	}
	docs["createdAt"] = "2026-12-27T12:00:00Z"
	if next, _ := page(); next.Revision == first.Revision {
		t.Error("the page stands though the archived website changed")
	}
	web["status"] = "archived"
	if v, _ := page(); len(v.changes["build"].fields) != 0 {
		t.Error("a build of archived websites alone")
	}
	web["status"], gone["status"] = "live", "live"
	if v, _ := page(); len(v.changes["build"].fields) != 0 {
		t.Error("a build beside a website of which the manifest says nothing")
	}
	gone["status"] = "archived"
	// Afterwards it says what became of each, also when the archived one is back.
	version := "v" + strings.Repeat("1", 64)
	web["candidateRef"] = "blob://sites/web/" + version + "/"
	run["status"] = "succeeded"
	run["deployables"] = []any{map[string]any{"name": "docs", "refusal": map[string]any{"code": "deployable_archived"}},
		map[string]any{"name": "web", "siteId": web["id"], "hostname": web["hostname"], "version": version, "candidateRef": web["candidateRef"]}}
	for _, status := range []string{"archived", "disabled"} {
		docs["status"] = status
		if _, said := page(); !strings.Contains(said, "1 of 1 sandboxes match") || !strings.Contains(said, "It was archived, so it was left out.") {
			t.Errorf("when docs is %s the run says %s", status, said)
		}
	}
}

// The settings per store go by the permission for stores, in what is offered too. The Owner's own
// way there is offered where places don't decide.
func TestSettingsPerStoreAreOfferedWithThePermissionForStores(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, c := range []struct {
		ticks []string
		told  bool
	}{{[]string{"deployables/see", "deployables/store"}, true}, {[]string{"deployables/see", "deployables/publish"}, false}} {
		e := discoverytest.Instance(t, auth.RoleMember, false, "", discoverytest.OnTheTeam(discoverytest.Person, auth.PlaceMember, c.ticks...)...)
		r := discovery.Request{Engine: e, Facts: websiteFacts{storefront: true, sections: []string{"stores"}}, Session: memql.DiscoverySession{Account: memql.PersonAccount{AccountID: "self", Primary: true}}}
		ctx := discoverytest.CallIn(auth.RoleMember, "self", nil)
		if told := storeSettingsAllowed(ctx, r); told != c.told {
			t.Errorf("with %v: offered %t", c.ticks, told)
		}
		if storeOverridesAllowed(ctx, r) {
			t.Errorf("with %v: the other way is offered too", c.ticks)
		}
		// The catalogue asks this first.
		if _, ok := e.DiscoverableFunction(ctx, "siteStoreSettingsSet"); ok != c.told {
			t.Errorf("with %v: it can be found: %t", c.ticks, ok)
		}
	}
}

// Whoever brings a website back is told of the permission by the name that the Owner ticks.
func TestWhoTurnsAWebsiteOnIsSaidByThePermission(t *testing.T) {
	if !strings.HasSuffix(discovery.NotPermitted("deployables/publish").Error(), `"Put live"`) || !strings.Contains(siteStaysOff, `"Put live"`) {
		t.Errorf("%q names no permission", siteStaysOff)
	}
}
