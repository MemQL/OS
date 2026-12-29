//go:build live

package live

// answers_world_live_test.go -- the instance that everybody is asked about in
// answers_live_test.go: its nodes, its two owners, the people whose records are there, and
// two client companies, one open and one closed.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	signin "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/uptrace/bun/driver/pgdriver"
)

// Whose a record is, as the answers have it. Where nothing else is said, it is one of the
// organization. A record that names nobody is its account's, or nobody's in no account.
const (
	theirs         = "theirs"
	aDevelopers    = "another Developer's"
	aMembers       = "a Member's"
	theOrgOwners   = "the Organization Owner's"
	theInstOwners  = "the Instance Owner's"
	theOrgs        = "the organization's"
	nobodys        = "nobody's"
	theirsUnplaced = "theirs in no account"
	aClientOwners  = "a client's owner's"
	aClientPersons = "a client's person's"
	aClients       = "a client's"
	aClosedOwners  = "a closed client's owner's"
	aClosedPersons = "a closed client's person's"
	aClosedClients = "a closed client's"
)

// Three who are on the instance and nowhere in the organization, and of whom no record is made.
const (
	aStrays  = "somebody's who has no place"
	aLeavers = "somebody's who wants to be deleted"
	aKeptOut = "somebody's who is kept out"
)

// sortsHere are all of them, in the order in which the file names them.
func sortsHere() []string { return slices.DeleteFunc(slices.Clone(everySort), notHereToday) }

// notHereToday are those of the closed client company, which there is only where roles decide.
func notHereToday(whose string) bool {
	return auth.PlacesDecide() && slices.Contains([]string{aClosedOwners, aClosedPersons, aClosedClients}, whose)
}

var everySort = []string{theirs, theirsUnplaced, aDevelopers, aMembers, theOrgOwners, theInstOwners, theOrgs, nobodys, aClientPersons, aClients, aClosedPersons, aClosedClients}

const (
	openClient   = "openclient"
	closedClient = "closedclient"

	aCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// whoseIsIt is what the file calls it. Where places decide nobody is a Developer, and there is no
// second owner.
func whoseIsIt(whose string) string {
	if auth.PlacesDecide() {
		for was, is := range map[string]string{aDevelopers: "another member's", aMembers: "a member's", theOrgOwners: "a Manager's", theInstOwners: "the Owner's"} {
			whose = strings.Replace(whose, strings.TrimSuffix(was, "'s"), strings.TrimSuffix(is, "'s"), 1)
		}
	}
	return whose
}

// answering is the instance.
type answering struct {
	ctx         context.Context
	db          *sql.DB
	nodes       []*app.Node
	signIn      string // the addresses of its nodes
	web, api    string
	sites       string
	loses       []string // see asker
	posted      letterbox
	sums        sums
	letters     chan string
	hosted      string                 // the address of the one that signs people in by a letter, where places decide
	owner, heir *livePerson            // the Instance Owner and the Organization Owner
	people      map[string]*livePerson // by whose records are theirs
	alsoCalled  map[string][]string    // the names and addresses that do not have a person's id in them
	kinds       []*nodes.Concept
	calls       []*memql.Function
	apps        map[string][]string         // the records that each offers something for
	records     map[string]map[string]*held // by kind and whose
	all         map[string]*held            // by kind and id
	byWord      map[string]*held
	groups      map[string]string // by the account they are in
	screens     map[string]string // a look of a screen, by the account it is of
	looks       map[string]string // what the apps call each look, by the id of its record
	machine     string            // the one that was paired, of which the others are copies
	pass        string            // the one that was given for the closed part of a website
	mailKey     string            // of the mail service
	files       string            // where the websites' files are
	filed       time.Time         // up to when the job that files records under accounts has seen them
	missing     map[string]bool   // what a question names, and nobody has made
	home        string            // the account of whoever is asked
	chosen      string            // the one that their session is in, where they have chosen one
	words       int
	why         *reasons
	revisions   map[string]any  // of pages, as the Instance Owner reads them
	telling     map[string]bool // what the nodes did before anybody came
	still       time.Time       // from when on nothing begins by itself
	upTo        int64           // what was last written down
}

func newAnswering(t *testing.T, ctx context.Context) *answering {
	t.Helper()
	w := &answering{ctx: ctx, filed: time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond), people: map[string]*livePerson{}, alsoCalled: map[string][]string{}, missing: map[string]bool{}, records: map[string]map[string]*held{}, all: map[string]*held{}, groups: map[string]string{}, screens: map[string]string{}, looks: map[string]string{}, revisions: map[string]any{}, byWord: map[string]*held{}, letters: make(chan string, 1000), home: "self",
		why: &reasons{t: t, by: map[string]string{}, read: map[string]int64{}}}
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	// Beside the nodes there is a mail service, a repository and the stores, and nobody else.
	outside := http.DefaultTransport
	http.DefaultTransport = onlyTheStores{outside}
	sourceFixture(t).advance(t, aCommit, map[string]string{"dist/index.html": "Hello",
		"memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: docs, kind: static, path: .}]"})
	http.DefaultTransport = signInMailbox{&fakeACS{key: key, next: publicSource{http.DefaultTransport}}, w.letters}
	t.Cleanup(func() { http.DefaultTransport = outside })
	const endpoint = "https://" + liveACSHost
	w.mailKey, w.files = base64.StdEncoding.EncodeToString(key), t.TempDir()

	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "who gets what"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", w.files)
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_ASSISTANT_DOOR_URL", "https://"+apiHost+"/mcp")
	t.Setenv("MEMQL_NODE_RECONCILE_GRACE_SECONDS", "3600") // or a node notes down after a while that another has stopped
	for _, part := range []string{"MEMQL_FLEET", "MEMQL_GENERATED_CHANGES", "MEMQL_PRODUCT_REVIEWS", "MEMQL_REVIEW_LINKS", "MEMQL_REVIEW_EXPORT", "MEMQL_REVIEW_ERASE", "MEMQL_PUBLIC_REQUEST_HEALTH", "MEMQL_CONSENTED_AUDIENCE"} {
		t.Setenv(part, "on")
	}
	gatedPackage(t, "self")
	t.Setenv("MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS", shellOrigin)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	start := func(kind string) (web, api string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		n, web, api := startSourceTestNode(t, ctx, kind)
		w.nodes = append(w.nodes, n)
		return web, api
	}
	identity, _ := start("identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	build, _ := start("workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	w.web, w.api = start("bff")
	w.sites, _ = start("sites")
	w.owner = claimOwner(t, ctx, identity)
	w.owner.connect(t, ctx, w.api)
	w.db = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	t.Cleanup(func() { w.db.Close() })
	w.kinds = slices.DeleteFunc(slices.Collect(maps.Values(nodes.All())), func(c *nodes.Concept) bool {
		return strings.HasPrefix(c.Name, "v1:gatefixture:") // of a package that a website here is made from
	})
	slices.SortFunc(w.kinds, func(a, b *nodes.Concept) int { return strings.Compare(a.Name, b.Name) })
	w.stopsTheClocks(t)
	w.filesNothing(t)
	// Half a minute after its start an instance writes down who is in no account. They act in the
	// organization's until they are given a place, and whoever comes later acts in none. Nobody
	// comes that early, so here it is written down at once that there is nobody.
	w.runs(t, `UPDATE account_required_state SET listed_at = now()`)
	w.telling = beingTold()
	w.does(t, w.owner, "builtin emailSetConnection", fm{"endpoint": endpoint, "accessKey": w.mailKey})
	w.does(t, w.owner, "builtin campaignLinkKey", nil)

	// What the program does that is run as "owner-roles separate". So this test needs none that is built.
	ownersApart(t, endpoint, func() error {
		return w.nodes[0].Engine().SeparateOwnership(ctx, func(ctx context.Context, tx *sql.Tx) error {
			return signin.RecordClaimOrigin(ctx, tx, shellOrigin)
		})
	})
	w.signIn, _ = start("identity")
	t.Setenv("LIVE_SIGNIN_HTTP", w.signIn)
	t.Setenv("LIVE_API_HTTP", w.web)
	w.again(t, w.owner)
	w.heir = &livePerson{passkey: newPasskey(t, liveOrigin)}
	w.handsOver(t, w.owner, w.heir, "heir@example.test", "Second")
	w.again(t, w.owner)
	for _, one := range []struct {
		p    *livePerson
		name string // unlike the one of their role, which stands on many pages
	}{{w.owner, "ownstheinstance"}, {w.heir, "ownstheorganization"}} {
		one.p.id = memql.BareShortId(fmt.Sprint(w.does(t, one.p, "query currentUser", nil)[0]["id"]))
		w.does(t, w.owner, "builtin setUserDisplayName", fm{"userId": one.p.id, "displayName": one.name})
	}
	w.alsoCalled[w.owner.id], w.alsoCalled[w.heir.id] = []string{"owner@example.test", "ownstheinstance"}, []string{"heir@example.test", "ownstheorganization"}
	// Two roles that somebody made, beside those that every instance has.
	reads := []any{fm{"verb": "read", "resource": "data"}}
	for _, role := range []fm{{"slug": "helper", "name": "Helper", "rank": 10, "grants": reads}, {"slug": "foreman", "name": "Foreman", "rank": 250, "grants": reads}} {
		w.does(t, w.owner, "builtin roleCreate", role)
	}
	w.people[theInstOwners], w.people[theOrgOwners] = w.owner, w.heir
	w.people[aDevelopers] = w.joins(t, "seconddev", "developer", "developer")
	w.people[aMembers] = w.joins(t, "somemember", "user", "member")
	w.people[aStrays], w.people[aLeavers], w.people[aKeptOut] = w.joins(t, "stray", "viewer", ""), w.joins(t, "leaver", "viewer", ""), w.joins(t, "keptout", "viewer", "")
	w.does(t, w.people[aLeavers], "mutation scheduleMyAccountDeletion", nil)
	if got := w.sends(t, w.owner, fm{"identityAdmin": fm{"setUserSuspended": fm{"userId": "keptout", "suspended": true}}}); got.refused != "" {
		t.Fatal(got.refused)
	}
	for _, client := range []struct{ account, owner, owners, person, persons string }{
		{openClient, "clientowner", aClientOwners, "clientperson", aClientPersons}, {closedClient, "closedowner", aClosedOwners, "closedperson", aClosedPersons},
	} {
		w.does(t, w.owner, "mutation createClientAccount", fm{"accountId": client.account, "name": "The " + client.account})
		w.furnishesAccount(t, client.account)
		w.groups[client.account] = w.makesAGroup(t, client.account)
		owner := w.joinsClient(t, client.account, client.owner, "developer")
		w.people[client.owners], w.people[client.persons] = owner, w.joinsClient(t, client.account, client.person, "member")
		w.changesPlaces(t, w.owner, client.account, fm{"operation": "groupMembers", "groupId": w.groups[client.account], "userIds": []any{client.person}})
		// Whoever made it hands it on, and has no place in it from then on.
		w.changesPlaces(t, w.owner, client.account, fm{"operation": "transfer", "userId": client.owner})
		w.changesPlaces(t, owner, client.account, fm{"operation": "members", "remove": true, "userIds": []any{w.owner.id}})
	}
	w.findsTheCalls(t)
	return w
}

// findsTheCalls learns what a client can call, and for which records each app offers something.
func (w *answering) findsTheCalls(t *testing.T) {
	t.Helper()
	w.calls = nil
	for _, fn := range w.nodes[0].Engine().Functions().Snapshot() {
		if fn.Enabled && !fn.ServerOnly {
			w.calls = append(w.calls, fn)
		}
	}
	w.apps = map[string][]string{}
	for _, app := range w.does(t, w.owner, "builtin myApps", nil)[0]["apps"].([]any) {
		id := fmt.Sprint(app.(map[string]any)["id"])
		is := w.does(t, w.owner, "builtin appForMe", fm{"app": id})[0]["app"].(map[string]any)
		several, _ := is["recordTypes"].([]any)
		if one, _ := is["recordType"].(string); len(several) == 0 && one != "" {
			several = []any{one}
		}
		w.apps[id] = nil
		for _, record := range several {
			if inAnApp[id+" "+fmt.Sprint(record)] == "" {
				t.Errorf("%s offers something for one %s: add to inAnApp which kind of record that is", id, record)
			}
			w.apps[id] = append(w.apps[id], fmt.Sprint(record))
		}
	}
	slices.SortFunc(w.calls, func(a, b *memql.Function) int { return strings.Compare(a.Origin+" "+a.Name, b.Origin+" "+b.Name) })
}

// accountOf is the account in which a record of the sort stands.
func (w *answering) accountOf(whose string) string {
	switch whose {
	case theirs:
		return w.home
	case nobodys, theirsUnplaced:
		return ""
	case aClientOwners, aClientPersons, aClients:
		return openClient
	case aClosedOwners, aClosedPersons, aClosedClients:
		return closedClient
	}
	return "self"
}

// does has a person make a call that has to work, and says what it answered once the nodes have
// done what it started.
func (w *answering) does(t *testing.T, p *livePerson, name string, args fm) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, row := range p.mustRows(t, w.ctx, strings.Fields(name)[1], call(t, name, args)) {
		if row["ok"] == false {
			t.Fatal(name, row)
		}
		rows = append(rows, row)
	}
	w.settles(t)
	return rows
}

// again signs somebody in anew, and connects them.
func (w *answering) again(t *testing.T, p *livePerson) {
	t.Helper()
	p.signIn(t, w.ctx, w.signIn, "answers")
	p.connect(t, w.ctx, w.api)
}

// handsOver has one person give the organization to another, by a letter.
func (w *answering) handsOver(t *testing.T, from, to *livePerson, email, name string) {
	t.Helper()
	handOver(t, w.ctx, w.signIn, from, to, email, name, func() string {
		select {
		case letter := <-w.letters:
			return letter
		case <-time.After(12 * time.Second):
			return ""
		}
	})
	w.again(t, to)
}

// joins makes a person with a role on the instance and a place in the organization.
func (w *answering) joins(t *testing.T, id, role, place string) *livePerson {
	t.Helper()
	p := enrolAs(t, w.ctx, w.signIn, w.owner, id, role)
	p.id = id
	w.settles(t) // whoever helps run the instance is given a place by it, which counts once somebody there confirms it
	if place != "" {
		giveRole(t, w.ctx, w.heir, id, place)
	}
	w.again(t, p)
	return p
}

// changesPlaces changes who is what in an account.
func (w *answering) changesPlaces(t *testing.T, by *livePerson, account string, change fm) {
	t.Helper()
	change["accountId"], change["revision"] = account, w.does(t, by, "builtin accountAccess", fm{"accountId": account})[0]["revision"]
	w.does(t, by, "builtin accountAccessUpdate", change)
}

// joinsClient makes a person of a client company, with a place there and none in the
// organization.
func (w *answering) joinsClient(t *testing.T, account, id, place string) *livePerson {
	t.Helper()
	p := w.joins(t, id, "viewer", "")
	w.does(t, w.owner, "builtin accountlessPlace", fm{"userId": id, "accountId": account, "role": place})
	return p
}

// publicSource is the repository of sourceFixture as everybody may read it, with a key of its
// own or with none.
type publicSource struct{ next http.RoundTripper }

func (o publicSource) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.github.com" && r.Header.Get("Authorization") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+aSourceToken)
	}
	return o.next.RoundTrip(r)
}

// onlyTheStores is the internet as the nodes find it: a store says that it is there, and
// nobody else answers.
type onlyTheStores struct{ next http.RoundTripper }

func (o onlyTheStores) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return o.next.RoundTrip(r)
	}
	if strings.HasSuffix(host, ".myshopify.com") {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"data":{"shop":{"name":"Example"}}}`)), Request: r}, nil
	}
	return nil, fmt.Errorf("%s: nobody answers there in this test", host)
}
