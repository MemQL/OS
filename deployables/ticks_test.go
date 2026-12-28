package deployables

// ticks_test.go -- Deployables where places decide: whoever is ticked for a permission does
// what it says, with no right to data and no title, and nobody without it does. The other
// tests of the package ask where places don't decide.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/identity/verifier"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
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
		"its store":              {"store", was, with("binding", map[string]any{"storeId": "s1"})},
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
	for name, permission := range ownersWrites {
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
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	page := func(status string, permissions ...string) *operationPage {
		site := newArchive(status).site
		r := inventoryReader{canRead: true, can: func(part string) bool {
			return ticked(permissions...)(context.Background(), self, auth.VerbExecute, part)
		}, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			if name == "siteById" {
				return []map[string]any{site}, nil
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
		permissions []string
		says        bool
	}{{[]string{"archive"}, true}, {[]string{"archive", "publish"}, false}} {
		if note := noted("archived", c.permissions...); strings.Contains(note, "comes back off") != c.says {
			t.Errorf("with %v the page says %q", c.permissions, note)
		}
	}
	for _, status := range []string{"live", "archived"} {
		if c := offered(status, allBut("archive")...); has(c, "archive") || has(c, "bringBack") {
			t.Error("offered without the permission", status)
		}
	}
}

// Whoever puts a version live hears that custom domains get it too, though they are shown none.
func TestPublishingSaysThatDomainsGetItToo(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for permission, want := range map[string]bool{"publish": true, "domains": false} {
		r := inventoryReader{can: func(part string) bool {
			return ticked(permission)(context.Background(), self, auth.VerbExecute, part)
		}, read: func(context.Context, string, map[string]any) ([]map[string]any, error) { return nil, nil }}
		says, _, ok := r.publishRoutes(member(nil), map[string]any{"id": "v1:deployables:site:web", "accountId": self, "hostname": "web.example.test"})
		if !ok || strings.Contains(says, "every custom domain") != want {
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
