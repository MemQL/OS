//go:build live

package live

// ticks_live_test.go -- what a tick opens, on an instance where places decide. For each
// permission that the team can be given there is a member who has it, with what it needs, and
// nothing else. They get through each call of that permission. A member with every other tick of
// the team does not, nor does one with nothing ticked. A Manager gets through but for money, and
// one for whom the Owner has ticked the money gets that too.
//
// Somebody gets through who gets all that the Owner gets of the same call, field by field, but
// for the few things in allowed. The calls stand in ticks_table_live_test.go, by hand. How each
// is asked, and about which records, is what answers_live_test.go has for the same call, and so
// are the stand-ins for GitHub, the mail service and the stores.

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/deployables/packages"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/pgdriver"
)

// use is one use of a call, as answers.txt names it, and whose record it is asked about.
type use struct{ text, whose string }

func about(whose string, texts ...string) (out []use) {
	for _, text := range texts {
		out = append(out, use{text, whose})
	}
	return out
}

func TestATickIsEnoughLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	w := newTicking(t, ctx)
	theTeams := everyTick(t, enough)

	manager, trusted := w.becomesManager(t), w.becomesManager(t)
	w.managers = []*livePerson{manager, trusted}
	w.ticks(t, trusted, slices.DeleteFunc(slices.Clone(theTeams), func(p string) bool { return registered(t, p).Money != auth.IsMoney }))
	nothing, everyOther, members := w.comesIn(t), w.comesIn(t), map[string]*livePerson{}
	for _, name := range inOrder(enough) {
		members[name] = w.withTicks(t, strings.Split(name, " + ")...)
	}
	// Whoever is asked about a repository of their own has one.
	w.furnishesTicks(t, slices.Concat([]*livePerson{w.owner, manager, nothing, everyOther, members["pipelines/connect"], members["deployables/build + pipelines/connect"], members["deployables/see + pipelines/connect"], members["deployables/see"]}, slices.Collect(maps.Values(members)), []*livePerson{trusted}), 8)

	some := regexp.MustCompile(os.Getenv("TICKS_WHAT")) // a pattern that has it ask only some of them
	asked, reasons := 0, map[string]bool{}
	refused := func(name, text, who string, got got) {
		t.Helper()
		if !refusesThem.MatchString(got.no) {
			t.Errorf("%s: %s, asked by %s: %s %v", name, text, who, got.no, got.facts)
		}
		reasons[got.no] = true
	}
	for _, name := range inOrder(enough) {
		if !some.MatchString(name) {
			continue
		}
		permissions := strings.Split(name, " + ")
		money := slices.ContainsFunc(permissions, func(p string) bool { return registered(t, p).Money == auth.IsMoney })
		began, owners := time.Now(), map[string]got{}
		for _, one := range enough[name] {
			asked++
			is := w.gets(t, w.owner, one, nil)
			owners[one.text] = is
			if is.no != "" {
				t.Errorf("%s: %s, asked by the Owner: %s", name, one.text, is.no)
				continue
			}
			if says, listed := writesNothing[one.text]; is.wrote == (listed || w.onlyReads(one)) {
				t.Errorf("%s: %s, asked by the Owner, writes something: %v, and the table has it otherwise %s: %v", name, one.text, is.wrote, says, is.facts)
			}
			part := moneyIn[one.text]
			if part != "" && !is.tells(part) {
				t.Errorf("%s: %s tells the Owner no %s: %v", name, one.text, part, is.facts)
			}
			asks := map[string]*livePerson{"member": members[name], "Manager": manager}
			if money {
				asks[withMoney] = trusted
			}
			for who, p := range asks {
				w.money, w.counts = money && who != "Manager", who == "member"
				got := w.gets(t, p, one, &is)
				w.money, w.counts = false, false
				if own := theirOwn[one.text]; own != "" && !got.all[own] {
					t.Errorf("%s: %s, asked by the %s with it, has no %q: %v", name, one.text, who, own, got.facts)
				}
				if part != "" && got.tells(part) && (who == "Manager" || !money) {
					t.Errorf("%s: %s tells the %s %s, which is money", name, one.text, who, part)
				}
				if who == "Manager" && money && part == "" {
					refused(name, one.text, "the Manager, and it is money", got)
					continue
				}
				if got.no != "" {
					t.Errorf("%s: %s, asked by the %s with it: %q. They get %v, and the Owner %v", name, one.text, who, got.no, got.facts, is.facts)
				}
			}
			refused(name, one.text, "a member with nothing", w.gets(t, nothing, one, &is))
		}
		for _, without := range permissions {
			ticked := slices.DeleteFunc(slices.Clone(theTeams), func(p string) bool { return p == without || needs(t, p, without) })
			w.ticks(t, everyOther, ticked)
			for _, one := range enough[name] {
				if other := eitherOf[one.text]; other != "" {
					w.ticks(t, everyOther, withNeeds(t, other))
					if got := w.gets(t, everyOther, one, nil); got.no != "" {
						t.Errorf("%s: %s, asked by a member with %s: %s %v", name, one.text, other, got.no, got.facts)
					}
					w.ticks(t, everyOther, slices.DeleteFunc(slices.Clone(ticked), func(p string) bool { return p == other || needs(t, p, other) }))
				}
				is := owners[one.text]
				part := moneyIn[one.text]
				w.money = part != "" && without == "commerce/sales" // it is what they lack
				got := w.gets(t, everyOther, one, &is)
				w.money = false
				if part != "" && without == "commerce/sales" && got.tells(part) {
					t.Errorf("%s: %s tells somebody without %s of %s", name, one.text, without, part)
				}
				if eitherOf[one.text] != "" {
					w.ticks(t, everyOther, ticked)
				}
				if partly[one.text][without] != "" && strings.HasPrefix(got.no, lessThan) {
					continue
				}
				refused(name, one.text, "a member with every other tick than "+without, got)
			}
		}
		// What one of them has used up is no longer there for the others, and they are refused for
		// nothing.
		for _, one := range enough[name] {
			if is := owners[one.text]; is.no == "" {
				if last := w.gets(t, w.owner, one, &is); last.no != "" {
					t.Errorf("%s: %s, asked by the Owner once more: %s %v, and at first %v", name, one.text, last.no, last.facts, is.facts)
				}
			}
		}
		t.Logf("%s: %d calls in %v", name, len(enough[name]), time.Since(began).Round(time.Millisecond))
	}
	for name, part := range map[string][2]string{"reviews/decide": {"waitingReviews", "hideReviews"}, "wholesale/see": {"applications", "approve"}} {
		if some.MatchString(name) {
			w.leavesThePageToThem(t, name, members[name], part[0], part[1])
		}
	}
	if some.String() == "" {
		w.showsWhatWasDone(t, map[string]*livePerson{"the Owner": w.owner, "a Manager": manager}, everyOther)
	}
	if asked == 0 {
		t.Errorf("no permission here is called %q", some)
	}
	for _, one := range allowed {
		for _, part := range one.parts {
			if w.answersThem[one.call] && !w.used[one.call+": "+part] && some.String() == "" {
				t.Errorf("no member lacks %q of %s any more: take it out of allowed", part, one.call)
			}
		}
	}
	t.Logf("%d calls. Refused by: %q", asked, inOrder(reasons))
}

// leavesThePageToThem asks as the agent provider of somebody who has only a part of a website's
// page. The part is theirs alone, and the rest of the website is no more their agent
// provider's than it is theirs.
func (w *ticking) leavesThePageToThem(t *testing.T, name string, p *livePerson, part, change string) {
	t.Helper()
	// One is connected with a passkey, and they came in by a letter.
	p.passkey = newPasskey(t, w.owner.passkey.origin)
	if status, _ := p.register(t, w.signIn, "Bearer "+p.token); status != http.StatusOK {
		t.Fatalf("%s: adding a passkey is answered %d", name, status)
	}
	door := openDoor(t, w.ctx, w.hasAnAssistant(t, p).token)
	var apps toldApps
	door.tell(t, w.ctx, "list_apps", nil, &apps)
	if listed, _ := apps.has("deployables"); !listed {
		t.Errorf("%s: their agent provider is told of the apps %v", name, apps.names())
	}
	of := fm{"app": "deployables", "record": w.fills("{v1:deployables:site}", &held{whose: aDevelopers})}
	var app toldApp
	door.tell(t, w.ctx, "describe_app", of, &app)
	if len(app.Reads) != 1 || app.Reads[0].Task != "deployableInventory.list" || len(app.Actions) > 0 {
		t.Errorf("%s: their agent provider is offered %v and %v of the website", name, app.Reads, app.Actions)
	}
	var without toldApp
	door.tell(t, w.ctx, "describe_app", fm{"app": "deployables"}, &without)
	if len(without.Reads) != 1 || len(without.Actions) > 0 {
		t.Errorf("%s: with no website named their agent provider is told of %v and %v", name, without.Reads, without.Actions)
	}
	if code := door.ask(t, w.ctx, "read_data", fm{"app": "deployables", "task": "deployableInventory.list"}, nil); code != "" {
		t.Errorf("%s: their agent provider asks for the list: %q", name, code)
	}
	for _, one := range []struct {
		tool  string
		more  fm
		codes []string
	}{
		{"read_data", fm{"task": "deployableSection.read", "inputs": fm{"section": part}}, []string{"not_offered"}},
		{"run_action", fm{"task": "deployableChange." + change, "request": "Do it.", "surface": "chat"}, []string{"not_offered", "needs_confirmation"}},
		{"read_data", fm{"task": "deployableDetails.read"}, []string{"not_allowed"}},
	} {
		if code := door.ask(t, w.ctx, one.tool, with(of, one.more), nil); !slices.Contains(one.codes, code) {
			t.Errorf("%s: their agent provider asks for %v: %q", name, one.more, code)
		}
	}
}

// showsWhatWasDone asks for everybody's work: the Owner and the Manager see what was done and for
// whom, and not what was asked for. Nobody else sees any of it.
func (w *ticking) showsWhatWasDone(t *testing.T, leads map[string]*livePerson, member *livePerson) {
	t.Helper()
	for who, p := range leads {
		rows := w.does(t, p, "builtin workAccount", nil)
		all, _ := json.Marshal(rows)
		if records, _ := rows[0]["records"].([]any); len(records) == 0 || !strings.Contains(string(all), `"actions":[{`) || strings.Contains(string(all), "statement") {
			t.Errorf("%s sees of everybody's work %.600s", who, all)
		}
	}
	if says := w.asks(member, "workAccount", "builtin workAccount()"); says.body != "" {
		t.Errorf("a member sees everybody's work: %.300s", says.body)
	}
}

// onlyReads says whether a call is one that changes nothing for anybody.
func (w *ticking) onlyReads(one use) bool {
	name, _, _ := strings.Cut(one.text, ", ")
	return w.callNamed(name).FunctionKind == "query" || slices.Contains(readers, name) && !strings.Contains(one.text, ": ")
}

// Every use that a client can make of a call of the apps stands in the table, or in one of the
// lists of what is not there, with the reason. This needs no instance.
func TestEveryUseHasItsPermission(t *testing.T) {
	functions := discoverytest.Instance(t, auth.RoleOwner, false, "").Functions().Snapshot()
	everyTick(t, enough)
	stands, uses := map[string]bool{}, map[string]bool{}
	for name, all := range enough {
		for _, permission := range strings.Split(name, " + ") {
			registered(t, permission)
		}
		for _, one := range all {
			if stands[one.text] && moneyIn[one.text] == "" {
				t.Errorf("%s stands twice in the table", one.text)
			}
			stands[one.text] = true
		}
	}
	for text := range askedHere {
		uses[text] = true
	}
	left, out := map[string]bool{}, map[string]string{}
	for reason, texts := range notHere {
		for _, text := range texts {
			if out[text] != "" || reason == "" {
				t.Errorf("%s is left out twice, or without a reason", text)
			}
			out[text] = reason
		}
	}
	w := &answering{}
	for _, key := range inOrder(functions) {
		fn := functions[key]
		name := fn.Name[strings.LastIndex(fn.Name, ".")+1:]
		if !fn.Enabled || fn.ServerOnly {
			continue
		}
		app, _, _ := strings.Cut(strings.TrimPrefix(fn.Origin, "unified:"), "/")
		for _, way := range w.asksOf(fn) {
			text := name
			if way.what != "" {
				text += ", " + way.what
			}
			uses[text] = true
			reason := cmp.Or(out[text], out[name])
			if left[text], left[name] = true, true; stands[text] == (reason != "") {
				t.Errorf("%s, of %s: in the table %v, left out because %q. It has to be one of the two", text, app, stands[text], reason)
			}
		}
	}
	for text := range out {
		if !left[text] {
			t.Errorf("%s is left out, and is no use of a call", text)
		}
	}
	for text := range stands {
		if !uses[text] {
			t.Errorf("the table has %s, and nobody can ask that", text)
		}
	}
	known := func(list, text string) {
		t.Helper()
		if !stands[text] {
			t.Errorf("%s has %s, which is not in the table", list, text)
		}
	}
	for text := range writesNothing {
		known("writesNothing", text)
	}
	for text := range moneyIn {
		known("moneyIn", text)
	}
	for text := range partly {
		known("partly", text)
	}
	once := map[string]bool{}
	for _, one := range allowed {
		known("allowed", one.call)
		if one.why == "" || len(one.parts) == 0 {
			t.Errorf("allowed has %s without a reason, or nothing of it", one.call)
		}
		for _, part := range one.parts {
			if once[one.call+": "+part] {
				t.Errorf("allowed has %q of %s twice", part, one.call)
			}
			once[one.call+": "+part] = true
		}
	}
	for text := range theirOwn {
		known("theirOwn", text)
	}
	for text, permission := range eitherOf {
		known("eitherOf", text)
		registered(t, permission)
	}
}

// goesOn has every call that an app says goes on after its answer, and no other. This needs no
// instance.
func TestWhatGoesOnAfterItsAnswerIsNamed(t *testing.T) {
	e := discoverytest.Instance(t, auth.RoleOwner, false, "")
	lasts := map[string]bool{}
	for _, plugin := range memql.RegisteredPlugins() {
		provider, err := plugin.Factory(pluginsNeed(e))
		if err != nil {
			t.Fatalf("%s: %v", plugin.Name, err)
		}
		if provider == nil {
			t.Errorf("%s is not there, so what of it goes on is not known", plugin.Name)
			continue
		}
		for _, c := range provider.Capabilities() {
			if c.Outlasts {
				lasts["integration."+provider.IntegrationName()+"."+c.Name] = true
			}
		}
	}
	want, named := map[string]bool{}, map[string]bool{}
	for _, f := range e.Functions().Snapshot() {
		if lasts[f.Executor] {
			want[f.Name] = true
		}
	}
	for call := range goesOn {
		name, _, _ := strings.Cut(call, ", ")
		named[name] = true
	}
	if len(want) == 0 || !maps.Equal(named, want) {
		t.Errorf("goesOn names %v, and the apps say %v", slices.Sorted(maps.Keys(named)), slices.Sorted(maps.Keys(want)))
	}
}

// pluginsNeed is what an app is made with where nothing of it runs.
func pluginsNeed(e *memql.MemQLEngine) memql.PluginContext {
	none := func(context.Context, string) (string, error) { return "", nil }
	return memql.PluginContext{Logger: e.Logger, Concepts: e.Concepts(), InvalidateConcept: e.InvalidateCacheForConcept, Engine: e,
		BunDB: func() *bun.DB { return nil }, DirectBunDB: func() *bun.DB { return nil }, GateDB: func() *sql.DB { return new(sql.DB) },
		ResolvePartitionFromContext: e.ResolvePartitionFromContext, ResolveVariable: none, ResolveSystemVariable: none, ResolveSecret: none, ResolveSystemSecret: none,
		AdmitSourceRow: memql.AdmitSourceRow}
}

// registered is a permission as its app declares it.
func registered(t *testing.T, name string) auth.Permission {
	t.Helper()
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if app.App+"/"+p.ID == name {
				return p
			}
		}
	}
	t.Fatalf("no app declares %s", name)
	return auth.Permission{}
}

// needs says whether one permission needs the other, itself or by what it needs.
func needs(t *testing.T, name, other string) bool {
	t.Helper()
	app, _, _ := strings.Cut(name, "/")
	need := registered(t, name).Needs
	return need != "" && (app+"/"+need == other || needs(t, app+"/"+need, other))
}

// everyTick are the permissions for the team, each of which has its calls here.
func everyTick(t *testing.T, calls map[string][]use) (all []string) {
	t.Helper()
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if p.For == auth.ForTeam {
				all = append(all, app.App+"/"+p.ID)
			}
		}
	}
	for _, name := range all {
		if len(calls[name]) == 0 {
			t.Errorf("%s has no call here: add those that it is enough for", name)
		}
	}
	return all
}

// ticking is an instance where places decide. hosted is its sign-in node that sends letters,
// confirms what the Owner was last told to confirm a newsletter with, used which of the
// allowed differences there were, and answersThem which calls answer some member. money says that
// the money in a call counts for whoever is asked, and counts that it is the member with the
// permission, for whom both are noted.
type ticking struct {
	*answering
	hosted, confirms string
	money, counts    bool
	managers         []*livePerson
	used             map[string]bool
	answersThem      map[string]bool
}

// newTicking starts an instance where places decide, with its Owner. Its parts are those of
// newAnswering, but for what only an instance without places has: a second owner, roles, groups
// and client companies.
func newTicking(t *testing.T, ctx context.Context) *ticking {
	t.Helper()
	w := &ticking{used: map[string]bool{}, answersThem: map[string]bool{}, answering: &answering{ctx: ctx, filed: time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond), people: map[string]*livePerson{}, alsoCalled: map[string][]string{}, missing: map[string]bool{}, records: map[string]map[string]*held{}, all: map[string]*held{}, groups: map[string]string{"self": "acct-self"}, screens: map[string]string{}, looks: map[string]string{}, revisions: map[string]any{}, byWord: map[string]*held{}, letters: make(chan string, 1000), home: "self",
		why: &reasons{t: t, by: map[string]string{}, read: map[string]int64{}}}}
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
	t.Cleanup(func() { http.DefaultTransport = outside })
	w.mailKey, w.files = base64.StdEncoding.EncodeToString(key), t.TempDir()
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dbtest.EmptyDatabase(t, "what a tick opens"), "MEMQL_FILE_STORAGE_DIR": w.files, "MEMQL_DOMAIN": "example.test",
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
	w.signIn, _ = start("identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+w.signIn)
	build, _ := start("workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	w.web, w.api = start("bff")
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
	w.hosted = sendsLetters(t, ctx, signInMailbox{&fakeACS{key: key}, w.letters}, w.owner, w.api)
	t.Setenv("MEMQL_DEPLOY_PROVIDER", "") // the sign-in node with letters alone has one
	w.does(t, w.owner, "builtin campaignLinkKey", nil)
	return w
}

// comesIn is somebody new: a member with nothing ticked.
func (w *ticking) comesIn(t *testing.T) *livePerson {
	t.Helper()
	return w.signsIn(t, w.invites(t))
}

// withMoney is what the test calls the Manager for whom the Owner has ticked the money.
const withMoney = "Manager with the money"

// becomesManager is somebody new who is a Manager. No call names one yet, so the server writes it
// into their record here.
func (w *ticking) becomesManager(t *testing.T) *livePerson {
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
func (w *ticking) invites(t *testing.T) string {
	t.Helper()
	w.words++
	address := fmt.Sprintf("member%d@example.test", w.words)
	says := w.tells(w.owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
		Email: address, Role: "viewer", TtlSeconds: 3600, AccountId: "self", AccountRole: "member"}}})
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
func (w *ticking) signsIn(t *testing.T, address string) *livePerson {
	t.Helper()
	p := comesByTheLetter(t, w.ctx, signInMailbox{mail: w.letters}, w.hosted, address)
	p.connect(t, w.ctx, w.api)
	p.id = memql.BareShortId(fmt.Sprint(w.does(t, p, "query currentUser", nil)[0]["id"]))
	return p
}

// withTicks is a member who has these ticks and what they need.
func (w *ticking) withTicks(t *testing.T, permissions ...string) *livePerson {
	t.Helper()
	p := w.comesIn(t)
	w.ticks(t, p, withNeeds(t, permissions...))
	return p
}

// withNeeds are permissions with those that they need.
func withNeeds(t *testing.T, permissions ...string) []string {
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
func (w *ticking) ticks(t *testing.T, p *livePerson, permissions []string) {
	t.Helper()
	w.does(t, w.owner, "builtin personPermissionsSet", fm{"userId": p.id, "permissions": permissions})
}

// furnishesTicks puts into the instance what everybody is asked about: records of three people
// of the team, of the Owner and of nobody, and a machine, a request and a connection to GitHub
// of each who is asked. The first few of them have repositories of their own too, with a website and
// with an analysis that waits.
func (w *ticking) furnishesTicks(t *testing.T, askers []*livePerson, withSources int) {
	t.Helper()
	// A connection to GitHub works while whoever it is of may connect one.
	w.people[theInstOwners], w.people[theOrgOwners], w.people[aDevelopers] = w.owner, w.withTicks(t, "pipelines/connect"), w.withTicks(t, "pipelines/connect")
	w.people[aMembers] = enrolAs(t, w.ctx, w.signIn, w.owner, lentTo, "viewer")
	w.people[aMembers].id = lentTo
	w.ticks(t, w.people[aMembers], []string{"pipelines/see", "pipelines/connect"})
	made := w.does(t, w.owner, "builtin brandKitCreate", fm{"accountId": "self", "name": "Harbor", "light": lightKit, "dark": darkKit, "offered": true})[0]
	w.does(t, w.owner, "builtin brandAssetUpload", fm{"accountId": "self", "kitId": made["kitId"], "expectedRevision": made["revision"], "kind": "logo", "mode": "light", "content": aLogo, "description": "Logo"})
	made = w.does(t, w.owner, "builtin interfaceVersionGenerate", fm{"accountId": "self", "screen": "os/home", "count": 2})[0]
	for _, version := range made["versions"].([]any) {
		id := fmt.Sprint(version.(map[string]any)["id"])
		record := sha256.Sum256([]byte(strings.Join([]string{"interfaceVersion", accountKind + ":self", "os/home", id}, "\x00")))
		w.screens["self"], w.looks[hex.EncodeToString(record[:16])] = id, id
	}
	w.machine = pairMachine(t, w.ctx, w.owner, w.sites, "studio")
	for _, file := range []string{"deployables/reviews.sql", "deployables/health/audience.sql", "deployables/health/schema.sql"} {
		tables, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		w.runs(t, string(tables))
	}
	gatedDesk(t, w.ctx, w.db, w.owner, "self", deskHost)
	w.pass = w.givesAPass(t)
	time.Sleep(time.Until(w.still))
	w.makeRecords(t, []string{aDevelopers, aMembers, theOrgOwners, theInstOwners, theOrgs})
	w.does(t, w.owner, "builtin fleetModelUse", fm{"size": "small", "model": aModel, "chosen": true})
	var own, sources []*held
	for i, p := range askers {
		if w.people[p.id] != nil {
			continue
		}
		w.people[p.id] = p
		own = append(own, w.holds(p.id, credentialKind, ""), w.filled(w.holds(p.id, grantKind, ""))) // for the organization's website
		if i >= withSources {
			w.addsMachine(t, p.id, queue.Actor{Account: "self", Person: p.id})
			continue
		}
		own = append(own, w.holds(p.id, siteKind, ""), w.holds(p.id, deploymentKind, ""), w.holds(p.id, deploymentKind, "analysis that waits"))
		sources = append(sources, w.holds(p.id, packageKind, ""), w.holds(p.id, packageKind, waiting))
	}
	for _, p := range askers[:withSources] {
		run := w.records["analysis that waits"][p.id]
		w.filled(run)
		maps.Copy(run.fields, fm{"packageId": packageKind + ":" + w.records[waiting][p.id].id, "status": "awaiting_confirm", "finishedAt": nil, "deployables": []any{},
			"snapshotArtifactId": "blob://packages/snapshots/" + packageKind + ":" + w.records[waiting][p.id].id + "/" + aCommit + ".tar.gz"})
	}
	// A website whose two stores nobody has connected yet, with a source and a build that name
	// them, and an email that no series sends.
	site, source, build := w.holds(aDevelopers, siteKind, storeless), w.holds(aDevelopers, packageKind, "source of the "+storeless), w.holds(aDevelopers, deploymentKind, "build of the "+storeless)
	w.filled(site)
	w.filled(build)
	w.filled(source).fields["autoDeploy"] = false // a store for trying is registered from a build by hand
	delete(site.fields, "binding")
	delete(site.fields, "previewBinding")
	site.fields["packageId"] = packageKind + ":" + source.id
	name := site.fields["packageDeployableName"]
	maps.Copy(build.fields, fm{"packageId": packageKind + ":" + source.id, "automatic": false,
		"deployables": []any{fm{"siteId": siteKind + ":" + site.id, "name": name, "bundleRef": site.fields["bundleRef"], "candidateRef": site.fields["candidateRef"]}},
		"report": fm{"ok": true, "sourceVersion": aCommit, "deployables": []any{fm{"name": name, "kind": "shopify_storefront", "binding": fm{"store": newStore},
			"testing": fm{"binding": fm{"store": newTestStore}}}}}})
	tried, shelf, code, analysis := w.waitsWithAStore(t)
	own, sources = append(own, tried, shelf, analysis), append(sources, code)
	code, analysis = w.waitsForAWebsite(t)
	own, sources = append(own, analysis), append(sources, code)
	// The website of a developer has an address of its own, which everybody sees who sees the website.
	address := w.filled(w.holds(theOrgs, "v1:deployables:customDomain", "address of a developer's website"))
	address.fields["siteId"] = siteKind + ":" + w.records[siteKind][aDevelopers].id
	own = append(own, address)
	// Two websites in the archive, one of which was live.
	for name, was := range map[string]string{putAway: "disabled", putAwayLive: "live"} {
		shelved := w.holds(aDevelopers, siteKind, name)
		w.filled(shelved)
		for _, field := range []string{"binding", "previewBinding", "packageId", "packageDeployableName"} {
			delete(shelved.fields, field)
		}
		maps.Copy(shelved.fields, fm{"status": "archived", "archivedFrom": was})
		own = append(own, shelved)
	}
	email := w.holds(aDevelopers, "v1:campaigns:template", unsent)
	w.filled(email)
	email.fields["status"] = "draft"
	own = append(own, site, build, email)
	sources = append(sources, source)
	w.stores(t, append(own, sources...))
	for _, p := range askers[:withSources] {
		w.makesTheRest(t, []string{p.id})
	}
	// Each machine is lent to everybody and to one person, so that there is something to change.
	for _, p := range slices.CompactFunc(slices.Clone(askers), func(a, b *livePerson) bool { return a == b }) {
		one := w.records[aMachine][p.id].id
		var payload []byte
		if err := w.db.QueryRowContext(w.ctx, `SELECT payload FROM fleet_machine WHERE id = $1`, one).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		var machine queue.StoredMachine
		mustJSON(t, payload, &machine)
		machine.Share = queue.Share{Everyone: true, People: []string{w.people[aDevelopers].id}}
		payload, _ = json.Marshal(machine)
		w.runs(t, `UPDATE fleet_machine SET payload = $2 WHERE id = $1`, one, string(payload))
	}
	w.findsItsOwn(t)
	w.writesDown(t)
}

// waitsWithAStore is a website with a store to try it with, an archived one of the same source,
// that source, whose manifest names the store, and an analysis of it which waits to be confirmed.
func (w *ticking) waitsWithAStore(t *testing.T) (site, shelved, source, run *held) {
	t.Helper()
	site, source, run = w.holds(aDevelopers, siteKind, triedInAStore), w.holds(aDevelopers, packageKind, "source of the "+triedInAStore), w.holds(aDevelopers, deploymentKind, "analysis of the "+triedInAStore)
	shelved = w.holds(aDevelopers, siteKind, "archived website beside the "+triedInAStore)
	w.filled(site)
	w.filled(shelved)
	w.filled(run)
	files := map[string]string{"web/dist/index.html": "To try", "docs/dist/index.html": "Not built", "memql-package.yaml": fmt.Sprintf("formatVersion: 1\nname: sample\ndeployables: [{name: docs, path: docs, kind: static}, {name: shop, path: web, kind: shopify_storefront, testing: {binding: {store: %v}}}]",
		w.filled(w.of("store for trying", aDevelopers)).fields["domain"])}
	maps.Copy(site.fields, fm{"packageId": packageKind + ":" + source.id, "packageDeployableName": "shop"})
	maps.Copy(shelved.fields, fm{"packageId": packageKind + ":" + source.id, "packageDeployableName": "docs", "kind": "static", "status": "archived"})
	w.waitsWith(t, source, run, files)
	return site, shelved, source, run
}

// waitsForAWebsite is a source with one app that has no website yet, and an analysis of it which
// waits to be confirmed.
func (w *ticking) waitsForAWebsite(t *testing.T) (source, run *held) {
	t.Helper()
	source, run = w.holds(aDevelopers, packageKind, notPlaced), w.holds(aDevelopers, deploymentKind, "analysis of the "+notPlaced)
	w.filled(run)
	w.waitsWith(t, source, run, map[string]string{"dist/index.html": "New", "memql-package.yaml": "formatVersion: 1\nname: sample\ndeployables: [{name: fresh, path: ., kind: static}]"})
	return source, run
}

// waitsWith has the run wait to be confirmed, with these files of its source.
func (w *ticking) waitsWith(t *testing.T, source, run *held, files map[string]string) {
	t.Helper()
	from, tree := &sourceUpstream{commits: map[string][]byte{}}, fstest.MapFS{}
	from.advance(t, aCommit, files)
	for name, content := range files {
		tree[name] = &fstest.MapFile{Data: []byte(content)}
	}
	report, err := packages.Analyze(tree, packages.Options{SourceVersion: aCommit})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := "packages/snapshots/" + packageKind + ":" + source.id + "/" + aCommit + ".tar.gz"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(w.files, snapshot)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.files, snapshot), from.commits[aCommit], 0o644); err != nil {
		t.Fatal(err)
	}
	maps.Copy(run.fields, fm{"packageId": packageKind + ":" + source.id, "status": "awaiting_confirm", "finishedAt": nil, "deployables": []any{}, "snapshotArtifactId": "blob://" + snapshot, "report": report})
}

// got is what somebody gets who asks: what the answer comes to, all that it tells, and whether
// something was written, or why it is no.
type got struct {
	no    string
	facts []fact
	all   map[string]bool
	wrote bool
}

func (g got) tells(what string) bool {
	return slices.ContainsFunc(inOrder(g.all), func(one string) bool { return strings.Contains(one, what) })
}

// lessThan begins what somebody lacks who is answered, and not all that the Owner is.
const lessThan = "less than the Owner: "

// gets has somebody ask one thing, and has everything stand as before. What the Owner gets of
// the same is what it is measured by.
func (w *ticking) gets(t *testing.T, p *livePerson, one use, owners *got) got {
	t.Helper()
	w.people[theirs] = p
	for _, kind := range []string{credentialKind, grantKind, aMachine, aRequested, siteKind, packageKind, deploymentKind, waiting} {
		if delete(w.records[kind], theirs); w.records[kind][p.id] != nil {
			w.records[kind][theirs] = w.records[kind][p.id]
		}
	}
	at, noted := w.marks(t), w.versionsNoted(t)
	answer := w.answers(t, p, one)
	for _, missing := range inOrder(w.missing) {
		t.Errorf("%s names %s, and there is none", one.text, missing)
	}
	clear(w.missing)
	changes := w.written(t, at)
	if w.waitsForVersions(t, one, noted, changes) {
		changes = w.written(t, at)
	}
	is := got{facts: w.comesTo(t, answer, slices.DeleteFunc(slices.Clone(changes), func(c change) bool { return c.what == "session_account" })), all: map[string]bool{}}
	w.saysWho(t, one, at)
	staysInItsApp(t, one, changes)
	w.putBack(t, at, changes)
	for i, f := range is.facts {
		if other := w.people[f.Whose]; f.Whose == p.id || other == p && one.whose == theirs {
			is.facts[i].Whose = theirs
		} else if other != nil && other.id == f.Whose {
			is.facts[i].Whose = "somebody else's"
		}
		f = is.facts[i]
		is.all[strings.TrimSpace(f.Does+" "+f.Whose)] = true
		for field := range strings.SplitSeq(f.With, ", ") {
			if field != "" {
				is.all[f.Does+" "+f.Whose+": "+field] = true
			}
		}
		does, _, _ := strings.Cut(f.Does, " ")
		is.wrote = is.wrote || slices.Contains([]string{"changes", "makes", "ends"}, does) && f.Does != "ends the connection"
		if why, refused := strings.CutPrefix(f.Does, refuses); refused {
			is.no = why
		} else if code, says := strings.CutPrefix(f.Does, "says "); says && code != "yes" {
			is.no = code
		} else if f.Does == "gets nothing" || f.Does == "counts none" || f.Does == "ends the connection" {
			is.no = f.Does
		}
	}
	if answer.body != "" {
		var body any
		mustJSON(t, []byte(answer.body), &body)
		tellsOf("", body, is.all)
	}
	if is.no == "" && owners != nil {
		if lacks := w.lacks(p, one, is, *owners); len(lacks) > 0 {
			is.no = lessThan + strings.Join(lacks, "; ")
		}
	}
	if is.no != "" && is.wrote {
		is.no += ", and it was written"
	}
	return is
}

// staysInItsApp looks at what is written by the calls that go on after their answer: nothing but
// what goesOn names.
func staysInItsApp(t *testing.T, one use, changes []change) {
	t.Helper()
	call, what, _ := strings.Cut(one.text, ", ")
	section, _, _ := strings.Cut(what, ", ")
	section, _, _ = strings.Cut(section, ":")
	own := slices.Concat(goesOn[call], goesOn[call+", "+section])
	if len(own) == 0 {
		return
	}
	for _, c := range changes {
		// A node clears that table of what is over, whoever asks what meanwhile.
		if c.what != "fleet_throttle" && !slices.ContainsFunc(own, func(begins string) bool { return strings.HasPrefix(c.what, begins) }) {
			t.Errorf("%s writes a %s, which is not of its app", one.text, c.what)
		}
	}
}

// saysWho looks at who is on record for a website, its addresses, a store, a secret and a look: whoever
// asked, also where the instance wrote it for them.
func (w *ticking) saysWho(t *testing.T, one use, after int64) {
	t.Helper()
	rows, err := w.db.QueryContext(w.ctx, `SELECT now->>'concept', now->>'createdBy' FROM written WHERE seq > $1 AND now->>'createdBy' LIKE 'system:%'
		AND now->>'concept' IN ('v1:deployables:site', 'v1:deployables:package', 'v1:deployables:customDomain', 'v1:deployables:store', 'v1:platform:globalSecret',
			'v1:branding:brandKit', 'v1:branding:brandKitVersion', 'v1:branding:brandDefault')
		AND NOT (now->>'concept' = 'v1:deployables:package' AND now->>'createdBy' = 'system:app:deployables:version')`, after) // the automation that notes which version is live
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, by string
		if err := rows.Scan(&kind, &by); err != nil {
			t.Fatal(err)
		}
		t.Errorf("%s: a %s is on record for %s", one.text, kind, by)
	}
}

// versionsNoted is how many changes of a website the automation notePackageVersionOnSiteChange has
// taken up. The node that does notes that before it looks at the source.
func (w *ticking) versionsNoted(t *testing.T) (count int) {
	t.Helper()
	if err := w.db.QueryRowContext(w.ctx, `SELECT count(*) FROM automation_execution_claims WHERE automation_name LIKE '%notePackageVersionOnSiteChange'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// waitsForVersions waits until that automation has taken up each of these changes of a website that
// has a source, and says whether there were any. It hears of them a moment after they are written,
// and what it writes would otherwise come in the middle of the next question.
func (w *ticking) waitsForVersions(t *testing.T, one use, noted int, changes []change) bool {
	t.Helper()
	of := 0
	for _, c := range changes {
		if source, _ := c.is["packageId"].(string); c.what == siteKind && source != "" && w.all[siteKind+":"+memql.BareShortId(c.id)] != nil { // it hears of no new one
			of++
		}
	}
	for until := time.Now().Add(10 * time.Second); w.versionsNoted(t) < noted+of; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			t.Errorf("%s: %d changes of a website, and the automation took up %d", one.text, of, w.versionsNoted(t)-noted)
			break
		}
	}
	return of > 0
}

// lacks is in what an answer is otherwise than the Owner's, but for what is allowed.
func (w *ticking) lacks(p *livePerson, one use, is, owners got) []string {
	var out, tells []string
	if w.counts {
		w.answersThem[one.text] = true
	}
	found := func(what string) {
		may := slices.ContainsFunc(allowed, func(may allowance) bool {
			return may.call == one.text && slices.Contains(may.parts, what) && !(may.memberOnly && (slices.Contains(w.managers, p) || p == w.owner))
		})
		if part := moneyIn[one.text]; may && !(w.money && strings.Contains(what, part)) {
			if w.counts {
				w.used[one.text+": "+what] = true
			}
		} else if strings.Contains(what, "tells ") {
			tells = append(tells, what)
		} else {
			out = append(out, what)
		}
	}
	for _, what := range inOrder(owners.all) {
		if !is.all[what] && what != "is answered" {
			found(what)
		}
	}
	for _, what := range inOrder(is.all) {
		// Of somebody or something else more can be there, as the Owner's own is not another's. And
		// where something is not told, there is nothing instead of it.
		if !owners.all[what] && !strings.HasPrefix(what, "names ") && !strings.HasPrefix(what, "shows ") && what != "is answered" && !toldNothing.MatchString(what) {
			found("it has " + what)
		}
	}
	return append(out, tells...)
}

var toldNothing = regexp.MustCompile(`^tells .* (null|none|empty|false|0)$`)

// tellsOf is all that an answer tells, by where it stands: of a word that word, of a number
// whether it is one, and of any other text that there is one, since most of those are different
// each time.
func tellsOf(at string, value any, is map[string]bool) {
	says := func(what string) { is["tells "+at+" "+what] = true }
	switch value := value.(type) {
	case nil:
		says("null")
	case bool:
		says(fmt.Sprint(value))
	case float64:
		says(map[bool]string{true: "a number", false: "0"}[value != 0])
	case string:
		switch {
		case value == "":
			says("empty")
		case aWord.MatchString(value):
			says(value)
		default:
			says("a text")
		}
	case []any:
		if len(value) == 0 {
			says("none")
		}
		for _, one := range value {
			tellsOf(at+"[]", one, is)
		}
	case map[string]any:
		for name, one := range value {
			if aHeldWord.MatchString(name) || aLongID.MatchString(name) || strings.Contains(name, "@") {
				name = "…"
			}
			tellsOf(strings.TrimPrefix(at+"."+name, "."), one, is)
		}
	}
}

// answers has somebody ask it.
func (w *ticking) answers(t *testing.T, p *livePerson, one use) answered {
	t.Helper()
	name, what, _ := strings.Cut(one.text, ", ")
	fn := w.callNamed(name)
	if own, here := askedHere[one.text]; here {
		args := maps.Clone(own.args)
		if args["confirm"] == "what it is" { // what the newsletter would be says what confirms it
			delete(args, "confirm")
			var plan struct {
				Data []map[string]struct{ Payload struct{ Confirm string } }
			}
			if answer := w.asks(p, name, w.statement(t, p, fn, ask{args: args}, one.whose)); answer.body != "" {
				mustJSON(t, []byte(answer.body), &plan)
			}
			for _, one := range plan.Data {
				for _, is := range one {
					w.confirms = cmp.Or(is.Payload.Confirm, w.confirms)
				}
			}
			args["confirm"] = w.confirms
		}
		return w.asks(p, name, w.statement(t, p, fn, ask{args: args, page: own.page}, one.whose))
	}
	ways := w.asksOf(fn)
	at := slices.IndexFunc(ways, func(way ask) bool {
		return way.what == what && (way.about == nil || one.whose == "" || slices.Contains(way.about, one.whose))
	})
	if at < 0 {
		t.Fatalf("answers_calls_live_test.go does not ask %q about %s", one.text, one.whose)
	}
	return w.asks(p, name, w.statement(t, p, fn, ways[at], one.whose))
}
