//go:build live

package live

// answers_places_live_test.go -- who is asked in answers_live_test.go where places decide, and the
// instance they are asked about: the Owner, Managers, members with ticks and without, the agent
// providers of some of them, and one client company that is somebody's from before.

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
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	signin "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	commerce "github.com/MemQL/OS/commerceapp"
	"github.com/uptrace/bun/driver/pgdriver"
)

// aMemberIs is what the file calls a member with nothing ticked, whom everybody else on the team
// is like but for what is ticked.
const aMemberIs = "a member"

// ofTheTeam are the permissions that can be ticked for a member, as the apps declare them.
func ofTheTeam() (out []string) {
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if p.For == auth.ForTeam {
				out = append(out, app.App+"/"+p.ID)
			}
		}
	}
	return out
}

// ofMoney are those of them that are money.
func ofMoney() []string {
	return slices.DeleteFunc(ofTheTeam(), func(name string) bool { return permission(name).Money != auth.IsMoney })
}

// permission is one as its app declares it, and the zero one where no app does.
func permission(name string) auth.Permission {
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if app.App+"/"+p.ID == name {
				return p
			}
		}
	}
	return auth.Permission{}
}

// overlapping are two permissions that open some of the same records.
var overlapping = []string{"deployables/build", "pipelines/connect"}

// ofTheProgram are the roles that come with it. Both of them open the websites.
var ofTheProgram = []string{"Developer", "Marketing"}

// losing is what somebody has who loses it: some to see, some to change, and the money.
var losing = []string{"campaigns/people", "campaigns/send", "commerce/sales", "deployables/build", "fleet/lend", "wholesale/decide"}

// askersByPlace are all who are asked where places decide, in the order in which the file names
// them: for each permission of the team there is a member who has it, with what it needs, so a new
// one brings its own.
func askersByPlace() []asker {
	member := func(ticks ...string) func(*testing.T, *answering) *livePerson {
		return func(t *testing.T, w *answering) *livePerson { return w.asksWithTicks(t, ticks...) }
	}
	manager := func(ticks ...string) func(*testing.T, *answering) *livePerson {
		return func(t *testing.T, w *answering) *livePerson {
			p := w.hasAPasskey(t, w.becomesManager(t))
			if len(ticks) > 0 {
				w.ticks(t, p, ticks)
			}
			return p
		}
	}
	out := []asker{
		{name: "Owner", money: true, comes: func(_ *testing.T, w *answering) *livePerson { return w.owner }},
		{name: "Manager", comes: manager()},
		{name: "Manager with the money", like: "Manager", money: true, comes: manager(ofMoney()...)},
		{name: aMemberIs, comes: member()},
	}
	for _, name := range ofTheTeam() {
		out = append(out, asker{name: name, like: aMemberIs, money: permission(name).Money == auth.IsMoney, comes: member(name)})
	}
	badge := func(of func(*testing.T, *answering) *livePerson) func(*testing.T, *answering) *livePerson {
		return func(t *testing.T, w *answering) *livePerson { return w.showsTheBadgeOf(t, of(t, w)) }
	}
	provider := func(of func(*testing.T, *answering) *livePerson) func(*testing.T, *answering) *livePerson {
		return func(t *testing.T, w *answering) *livePerson { return w.hasAnAssistant(t, of(t, w)) }
	}
	return append(out,
		asker{name: "a member with " + strings.Join(overlapping, " and "), like: aMemberIs, comes: member(overlapping...)},
		asker{name: "a member with the roles " + strings.Join(ofTheProgram, " and "), like: aMemberIs, comes: func(t *testing.T, w *answering) *livePerson {
			p := w.comesIn(t)
			givesRoles(t, w.ctx, w.owner, p.id, ofTheProgram...)
			return w.hasAPasskey(t, p)
		}},
		asker{name: "a member with older titles", like: aMemberIs, comes: func(t *testing.T, w *answering) *livePerson { return w.hasOlderTitles(t) }},
		asker{name: "a removed member", outside: true, stray: true, comes: func(t *testing.T, w *answering) *livePerson {
			p := w.asksWithTicks(t)
			w.isInTheOrganization(t, p, fm{"status": "removed", "removedAt": aTime})
			return p
		}},
		asker{name: "somebody of a client's alone", outside: true, stray: true, comes: func(t *testing.T, w *answering) *livePerson {
			p := w.asksWithTicks(t)
			w.isInTheOrganization(t, p, fm{"status": "removed", "removedAt": aTime})
			w.writes(t, membershipKind, "acct-"+openClient+"-"+p.id, fm{"accountId": accountKind + ":" + openClient, "groupId": groupKind + ":acct-" + openClient, "userId": userKind + ":" + p.id,
				"organizationRole": "admin", "status": "active", "origin": "added", "addedBy": w.owner.id, "ownerUserId": ""})
			return p
		}},
		asker{name: "a member who loses ticks while connected", like: aMemberIs, loses: losing, comes: member(losing...)},
		asker{name: "a suspended member", shut: true, comes: member(losing...)},
		asker{name: "a badge of the Owner", like: aMemberIs, comes: badge(func(_ *testing.T, w *answering) *livePerson { return w.owner })},
		asker{name: "a badge of a Manager", like: "a badge of the Owner", comes: badge(manager(ofMoney()...))},
		asker{name: "a badge of a member with campaigns/write", like: "a badge of the Owner", comes: badge(member("campaigns/write"))},
		asker{name: "a badge of a member with commerce/sales", like: "a badge of the Owner", comes: badge(member("commerce/sales"))},
		asker{name: "an agent provider of the Owner", assistant: true, money: true, comes: provider(func(_ *testing.T, w *answering) *livePerson { return w.owner })},
		asker{name: "an agent provider of a Manager", assistant: true, comes: provider(manager())},
		asker{name: "an agent provider of a member with campaigns/write", assistant: true, comes: provider(member("campaigns/write"))},
		asker{name: "an agent provider of a member", assistant: true, comes: provider(member())},
		asker{name: "a visitor", comes: func(*testing.T, *answering) *livePerson { return nil }}, // who has not signed in
	)
}

// asksWithTicks is a member with these ticks and a passkey.
func (w *answering) asksWithTicks(t *testing.T, ticks ...string) *livePerson {
	t.Helper()
	if len(ticks) == 0 {
		return w.hasAPasskey(t, w.comesIn(t))
	}
	return w.hasAPasskey(t, w.withTicks(t, ticks...))
}

// hasAPasskey adds a passkey for somebody who came in by a letter, and signs them in with it.
func (w *answering) hasAPasskey(t *testing.T, p *livePerson) *livePerson {
	t.Helper()
	p.passkey = newPasskey(t, w.owner.passkey.origin)
	if status, _ := p.register(t, w.signIn, "Bearer "+p.token); status != http.StatusOK {
		t.Fatalf("adding a passkey is answered %d", status)
	}
	w.again(t, p)
	return p
}

// hasOlderTitles is a member of whom the store still says what gave somebody a lot while roles
// decided: a Developer of the instance, an Admin of the organization, in a group with every app,
// with a right by name, and on the list of who reads the sales.
func (w *answering) hasOlderTitles(t *testing.T) *livePerson {
	t.Helper()
	p := w.asksWithTicks(t)
	w.says(t, userKind, p.id, fm{"role": "developer"})
	w.isInTheOrganization(t, p, fm{"organizationRole": "admin", "allowedApps": []any{"app:campaigns", "app:deployables"}})
	var rights []*held
	for _, right := range []struct{ verb, resource string }{{"read", "app:campaigns"}, {"execute", "app:campaigns/send"}, {"read", "app:deployables"}, {"execute", "app:deployables/sales"}, {"create", "data"}} {
		w.words++
		rights = append(rights, &held{kind: "v1:rbac:grant", id: fmt.Sprint("oldright", w.words), whose: theInstOwners, word: fmt.Sprint("oldright", w.words),
			fields: fm{"subjectKind": "user", "subjectId": p.id, "verb": right.verb, "resourceType": right.resource, "effect": "allow", "active": true}})
	}
	w.stores(t, rights)
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", fmt.Sprintf("%x", sha256.Sum256([]byte("self/"+p.id))))
	w.again(t, p)
	return p
}

// says has the store say this of a record beside what it says already.
func (w *answering) says(t *testing.T, kind, id string, more fm) {
	t.Helper()
	var payload []byte
	if err := w.db.QueryRowContext(w.ctx, `SELECT payload FROM "`+theRecords+`" WHERE concept = $1 AND id = $2 ORDER BY "createdAt" DESC LIMIT 1`, kind, kind+":"+id).Scan(&payload); err != nil {
		t.Fatal(kind, id, err)
	}
	var fields fm
	mustJSON(t, payload, &fields)
	maps.Copy(fields, more)
	w.writes(t, kind, id, fields)
}

// writes has the store hold this as the newest version of a record.
func (w *answering) writes(t *testing.T, kind, id string, fields fm) {
	t.Helper()
	text, _ := json.Marshal(fields)
	w.runs(t, `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance) VALUES ($1, now(), 'system:sample', $2, 'object', '{}', $3, '{"kind":"system","name":"sample"}')`, kind+":"+id, kind, string(text))
	w.readsAgain(t, []change{{what: kind, id: id}})
}

// isInTheOrganization writes down the place of somebody in the group of the organization, as it
// is kept from the time in which roles decided.
func (w *answering) isInTheOrganization(t *testing.T, p *livePerson, more fm) {
	t.Helper()
	w.writes(t, membershipKind, "acct-self-"+p.id, with(fm{"accountId": accountKind + ":self", "groupId": groupKind + ":acct-self", "userId": userKind + ":" + p.id,
		"status": "active", "origin": "added", "addedBy": w.owner.id, "ownerUserId": ""}, more))
}

// showsTheBadgeOf has somebody show their badge at the terminal of a member.
func (w *answering) showsTheBadgeOf(t *testing.T, p *livePerson) *livePerson {
	t.Helper()
	terminal := w.asksWithTicks(t)
	reply, err := p.conn.Dispatcher().SendAndWait(w.ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_CreateBadge{CreateBadge: &memqlv1.CreateBadgeMsg{RequestId: "badge", BadgeId: "answers-badge", Label: "Badge"}}})
	if err != nil || !reply.GetCreateBadgeResult().GetSuccess() {
		t.Fatalf("a badge: %v %v", reply.GetCreateBadgeResult(), err)
	}
	return &livePerson{id: p.id, token: w.badgeAt(t, terminal)}
}

// inThePlaces is the instance that everybody is asked about where places decide. Beside the Owner
// there are a Manager and two members whose records are there, and three of whom there are none.
func inThePlaces(t *testing.T, ctx context.Context) *answering {
	t.Helper()
	w := byPlaces(t, ctx, "who gets what", false)
	t.Setenv("MEMQL_COMMERCE_DIR", t.TempDir())
	// What the program does that is run as "owner-roles separate", which opens the owners' page.
	ownersApart(t, "https://"+liveACSHost, func() error {
		return w.nodes[0].Engine().SeparateOwnership(ctx, func(ctx context.Context, tx *sql.Tx) error {
			return signin.RecordClaimOrigin(ctx, tx, shellOrigin)
		})
	})
	t.Setenv("MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS", shellOrigin)
	n, address, _ := startSourceTestNode(t, ctx, "identity")
	w.nodes, w.signIn = append(w.nodes, n), address
	t.Setenv("MEMQL_DEPLOY_PROVIDER", "")
	t.Setenv("LIVE_SIGNIN_HTTP", w.signIn)
	w.again(t, w.owner)
	w.people[theInstOwners] = w.owner
	for _, one := range []struct {
		whose, id string
		ticks     []string
	}{
		{theOrgOwners, "secondmanager", nil},
		// A connection to GitHub works while whoever it is of may connect one.
		{aDevelopers, "seconddev", []string{"pipelines/see", "pipelines/connect"}}, {aMembers, lentTo, []string{"pipelines/see", "pipelines/connect"}},
		{aStrays, "stray", nil}, {aLeavers, "leaver", nil}, {aKeptOut, "keptout", nil},
		{aClientOwners, "clientowner", nil}, {aClientPersons, "clientperson", nil},
	} {
		p := enrolAs(t, ctx, w.signIn, w.owner, one.id, "viewer")
		p.id = one.id
		p.connect(t, ctx, w.api)
		if one.whose == theOrgOwners {
			w.says(t, userKind, p.id, fm{"place": "manager"})
			w.again(t, p)
		}
		if one.ticks != nil {
			w.ticks(t, p, one.ticks)
		}
		switch one.whose {
		case aStrays:
			w.isInTheOrganization(t, p, fm{"status": "removed", "removedAt": aTime})
		case aClientOwners, aClientPersons: // in the client company alone, as furnishesFromBefore writes it
			w.says(t, userKind, p.id, fm{"place": nil})
		}
		w.people[one.whose] = p
	}
	w.does(t, w.owner, "builtin setUserDisplayName", fm{"userId": w.owner.id, "displayName": "ownstheinstance"})
	w.alsoCalled[w.owner.id] = []string{"owner@example.test", "ownstheinstance"}
	w.does(t, w.people[aLeavers], "mutation scheduleMyAccountDeletion", nil)
	if got := w.sends(t, w.owner, fm{"identityAdmin": fm{"setUserSuspended": fm{"userId": "keptout", "suspended": true}}}); got.refused != "" {
		t.Fatal(got.refused)
	}
	w.findsTheCalls(t)
	return w
}

// furnishesFromBefore puts there what the instance has kept from the time in which roles decided:
// a client company with its people, a group in it and one in the organization, and two roles that
// somebody made.
func (w *answering) furnishesFromBefore(t *testing.T) {
	t.Helper()
	w.writes(t, accountKind, openClient, fm{"name": "The " + openClient, "status": "active", "domainStatus": "unverified", "ownerUserId": userKind + ":clientowner"})
	w.writes(t, groupKind, "acct-"+openClient, fm{"accountId": accountKind + ":" + openClient, "name": "The " + openClient, "kind": "account", "status": "active", "ownerUserId": ""})
	in := func(group, account, person string, more fm) {
		w.writes(t, membershipKind, group+"-"+person, with(fm{"accountId": accountKind + ":" + account, "groupId": groupKind + ":" + group, "userId": userKind + ":" + person, "status": "active", "origin": "added", "addedBy": w.owner.id, "ownerUserId": ""}, more))
	}
	in("acct-"+openClient, openClient, "clientowner", fm{"organizationRole": "admin"})
	in("acct-"+openClient, openClient, "clientperson", fm{"organizationRole": "member"})
	for _, account := range []string{"self", openClient} {
		group := "group" + account
		w.writes(t, groupKind, group, fm{"accountId": accountKind + ":" + account, "name": "A group", "description": "", "kind": "custom", "status": "active", "ownerUserId": ""})
		w.groups[account] = group
	}
	in(w.groups["self"], "self", lentTo, nil)
	in(w.groups[openClient], openClient, "clientperson", nil)
	for _, role := range []fm{{"slug": "helper", "name": "Helper", "rank": 10}, {"slug": "foreman", "name": "Foreman", "rank": 250}} {
		w.writes(t, roleKind, fmt.Sprint(role["slug"]), with(role, fm{"active": true, "system": false}))
	}
}

// sells has every store say what it has sold, each a sum of its own.
func (w *answering) sells(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	var stores []commerce.Store
	for _, kind := range []string{storeKind, "store for trying"} {
		for _, whose := range slices.Sorted(maps.Keys(w.records[kind])) {
			store, account := w.records[kind][whose], w.accountOf(whose)
			if account == "" {
				continue
			}
			domain, _ := w.filled(store).fields["domain"].(string)
			trying, _ := store.fields["isDevelopment"].(bool)
			stores = append(stores, commerce.Store{Account: account, ID: store.id, Binding: commerce.Binding{Domain: domain, Development: trying}})
		}
	}
	sales := theSales(len(stores))
	for i, store := range stores {
		if err := commerce.Publish(os.Getenv("MEMQL_COMMERCE_DIR"), store, commerce.Dataset{Currency: "USD", Zone: "America/Denver", Since: now.AddDate(0, 0, -55), AsOf: now, Events: []commerce.Event{
			{At: now.Add(-time.Hour), Order: true}, {At: now.Add(-time.Hour), Total: sales[i], Gross: sales[i], Units: 1, Product: "Item"}}}); err != nil {
			t.Fatal(err)
		}
	}
	w.sums = sumsOf(sales)
}

// byPlaces starts an instance where places decide, with its Owner. Its parts are those of
// newAnswering, but for what only an instance without places has: a second owner, roles, groups
// and client companies.
func byPlaces(t *testing.T, ctx context.Context, what string, withImage bool) *answering {
	t.Helper()
	w := &answering{ctx: ctx, filed: time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond), people: map[string]*livePerson{}, alsoCalled: map[string][]string{}, missing: map[string]bool{}, records: map[string]map[string]*held{}, all: map[string]*held{}, groups: map[string]string{"self": "acct-self"}, screens: map[string]string{}, looks: map[string]string{}, revisions: map[string]any{}, byWord: map[string]*held{}, letters: make(chan string, 1000), home: "self",
		why: &reasons{t: t, by: map[string]string{}, read: map[string]int64{}}}
	// The setting is read once in a process, and other tests here have nodes without places.
	t.Setenv(auth.PlacesEnv, "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	outside := http.DefaultTransport
	http.DefaultTransport = onlyTheStores{outside}
	sourceFixture(t).advance(t, aCommit, map[string]string{"dist/index.html": "Hello",
		"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: docs, kind: static, path: .}]"})
	http.DefaultTransport = signInMailbox{&fakeACS{key: key, next: publicSource{http.DefaultTransport}}, w.letters}
	http.DefaultTransport = readLetters{http.DefaultTransport, &w.posted}
	t.Cleanup(func() { http.DefaultTransport = outside })
	w.mailKey, w.files = base64.StdEncoding.EncodeToString(key), t.TempDir()
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, what), "MEMQL_FILE_STORAGE_DIR": w.files, "MEMQL_DOMAIN": "example.test",
		"MEMQL_ASSISTANT_DOOR_URL": "https://" + apiHost + "/mcp", "MEMQL_NODE_RECONCILE_GRACE_SECONDS": "3600", "MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin,
		"MEMQL_IDENTITY_PASSKEY_REGISTER_PER_HOUR": "1000", "MEMQL_IDENTITY_RATE_LIMIT_PER_IP_PER_HOUR": "1000", "MEMQL_IDENTITY_ACCESS_TOKEN_TTL_SECONDS": "3600", secret.EnvMasterKey: hex.EncodeToString(master)} {
		t.Setenv(name, value)
	}
	for _, part := range []string{"MEMQL_FLEET", "MEMQL_GENERATED_CHANGES", "MEMQL_PRODUCT_REVIEWS", "MEMQL_REVIEW_LINKS", "MEMQL_REVIEW_EXPORT", "MEMQL_REVIEW_ERASE", "MEMQL_PUBLIC_REQUEST_HEALTH", "MEMQL_CONSENTED_AUDIENCE"} {
		t.Setenv(part, "on")
	}
	gatedPackage(t, "self")
	start := func(kind string) (web, api string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		n, web, api := startSourceTestNode(t, ctx, kind)
		w.nodes = append(w.nodes, n)
		return web, api
	}
	t.Setenv("MEMQL_WORKSTATION_IMAGE", "")
	w.signIn, _ = start("identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+w.signIn)
	build, _ := start("workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	// The ordinary answer matrices exercise the unconfigured instance.
	// Check the effects of each grant on an instance with a signed image.
	if withImage {
		_, key, _ := workstationTestImage(t)
		workstationSigner(t, key)
		w.web, w.api = start("bff")
		workstationSigner(t, key)
	} else {
		w.web, w.api = start("bff")
	}
	w.sites, _ = start("sites")
	t.Setenv("LIVE_SIGNIN_HTTP", w.signIn)
	t.Setenv("LIVE_API_HTTP", w.web)
	w.db = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	t.Cleanup(func() { w.db.Close() })
	w.owner = claimOwner(t, ctx, w.signIn)
	w.owner.connect(t, ctx, w.api)
	w.kinds = slices.DeleteFunc(slices.Collect(maps.Values(nodes.All())), func(c *nodes.Concept) bool { return strings.HasPrefix(c.Name, "v1:gatefixture:") })
	slices.SortFunc(w.kinds, func(a, b *nodes.Concept) int { return strings.Compare(a.Name, b.Name) })
	w.stopsTheClocks(t)
	w.filesNothing(t)
	w.telling = beingTold()
	for _, fn := range w.nodes[0].Engine().Functions().Snapshot() {
		if fn.Enabled && !fn.ServerOnly {
			w.calls = append(w.calls, fn)
		}
	}
	w.owner.id = memql.BareShortId(fmt.Sprint(w.does(t, w.owner, "query currentUser", nil)[0]["id"]))
	w.does(t, w.owner, "builtin emailSetConnection", fm{"endpoint": "https://" + liveACSHost, "accessKey": w.mailKey})
	w.hosted = startsLetters(t, ctx)
	t.Setenv("MEMQL_DEPLOY_PROVIDER", "") // the sign-in node with letters alone has one
	w.does(t, w.owner, "builtin campaignLinkKey", nil)
	return w
}

// comesIn is somebody new: a member with nothing ticked.
func (w *answering) comesIn(t *testing.T) *livePerson {
	t.Helper()
	return w.signsIn(t, w.invites(t))
}

// withMoney is what the test calls the Manager for whom the Owner has ticked the money.
const withMoney = "Manager with the money"

// becomesManager is somebody new who is a Manager. No call names one yet, so the server writes it
// into their record here.
func (w *answering) becomesManager(t *testing.T) *livePerson {
	t.Helper()
	address := w.invites(t)
	p := w.signsIn(t, address)
	inside := auth.ContextWithToken(auth.ContextWithInternalOrigin(auth.ContextWithAccess(w.ctx, auth.SystemActor("ticks-live-test"))), &auth.TokenInfo{Subject: "ticks-live-test"})
	if _, err := w.nodes[0].Engine().Execute(inside, fmt.Sprintf(`mutation updateUser(userId: %s, payload: {place: "manager"})`, parser.QuoteString(userKind+":"+p.id))); err != nil {
		t.Fatal(err)
	}
	return w.signsIn(t, address) // a change of what somebody is ends their session
}

// invites has the Owner invite somebody, who takes the link. It returns their address.
func (w *answering) invites(t *testing.T) string {
	t.Helper()
	w.words++
	address := fmt.Sprintf("member%d@example.test", w.words)
	says := w.tells(w.owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
		Email: address, Role: "viewer", TtlSeconds: 3600, AccountId: "self", AccountRole: "member", RoleIds: aNewcomersRoles(t, w.ctx, w.owner)}}})
	link, err := url.Parse(says.GetInvitationUrl())
	if err != nil || !says.GetOk() || link.Query().Get("code") == "" {
		t.Fatalf("inviting %s: %s %v", address, says.GetErrorMessage(), err)
	}
	connectionSecret("invitation", link.Query().Get("code"))
	var accepted struct{ EnrolmentCode string }
	fromPage(t, w.ctx, "/invitation/accept", map[string]string{"code": link.Query().Get("code")}, &accepted)
	connectionSecret("enrolment", accepted.EnrolmentCode)
	return address
}

// signsIn signs somebody in by a letter. Until the first one nobody knows that the address is
// theirs, and much is closed to them.
func (w *answering) signsIn(t *testing.T, address string) *livePerson {
	t.Helper()
	p := comesByTheLetter(t, w.ctx, signInMailbox{mail: w.letters}, w.hosted, address)
	p.connect(t, w.ctx, w.api)
	p.id = memql.BareShortId(fmt.Sprint(w.does(t, p, "query currentUser", nil)[0]["id"]))
	return p
}

// withTicks is a member who has these ticks and what they need.
func (w *answering) withTicks(t *testing.T, permissions ...string) *livePerson {
	t.Helper()
	p := w.comesIn(t)
	w.ticks(t, p, withNeeds(t, permissions))
	return p
}

// withNeeds are these permissions and what each needs.
func withNeeds(t *testing.T, permissions []string) []string {
	t.Helper()
	all := slices.Clone(permissions)
	for i := 0; i < len(all); i++ {
		app, _, _ := strings.Cut(all[i], "/")
		if need := registered(t, all[i]).Needs; need != "" && !slices.Contains(all, app+"/"+need) {
			all = append(all, app+"/"+need)
		}
	}
	return all
}

// ticks has the Owner say what somebody may do: these and nothing else.
func (w *answering) ticks(t *testing.T, p *livePerson, permissions []string) {
	t.Helper()
	is := w.does(t, w.owner, "builtin personPermissions", fm{"userId": p.id})[0]
	w.does(t, w.owner, "builtin personPermissionsSet", fm{"userId": p.id, "permissions": permissions, "revision": is["rolesRevision"]})
}

// letterbox holds what was sent as an email and not read yet, whole as the mail provider got it.
type letterbox struct {
	sync.Mutex
	letters []string
}

// opens is what has come since the last time.
func (l *letterbox) opens() string {
	l.Lock()
	defer l.Unlock()
	letters := strings.Join(l.letters, "\n")
	l.letters = nil
	return letters
}

// readLetters keeps each letter in the box on its way to the mail provider.
type readLetters struct {
	next http.RoundTripper
	box  *letterbox
}

func (r readLetters) RoundTrip(q *http.Request) (*http.Response, error) {
	if q.URL.Host == liveACSHost && q.Body != nil {
		body, err := io.ReadAll(q.Body)
		q.Body.Close()
		if err != nil {
			return nil, err
		}
		q = q.Clone(q.Context())
		q.Body = io.NopCloser(bytes.NewReader(body))
		r.box.Lock()
		r.box.letters = append(r.box.letters, string(body))
		r.box.Unlock()
	}
	return r.next.RoundTrip(q)
}
