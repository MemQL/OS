//go:build live

package live

// before_live_test.go -- an instance of the version before comes to this one, goes back and comes
// again. The programs of that version are built by scripts/before.sh, and what they ask of the mail
// service and of GitHub the test answers. While they run roles decide. Nothing that is stored is
// changed by the coming and the going: with this version people have what their place says, and with
// the one before what their roles say.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/filestore"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity/pat"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/uptrace/bun/driver/pgdriver"
)

// comes is the instance that comes from the version before.
type comes struct {
	ctx     context.Context
	db      *sql.DB
	letters *endToEndACS
	source  *sourceUpstream
	people  map[string]*livePerson // by their id
	outside string                 // where the programs of the version before ask for the internet

	// The addresses of the nodes that run now.
	signIn, api, apiHTTP, public string
	nodes                        map[string]*app.Node // of this version, by their kind
}

func TestAnInstanceFromTheVersionBeforeLive(t *testing.T) {
	if os.Getenv("LIVE_BEFORE") == "" {
		t.Fatal("LIVE_BEFORE names no folder with the programs of the version before: run make test-before")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	dsn := dbtest.EmptyDatabase(t, "from the version before")
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test", "MEMQL_FLEET": "on",
		"MEMQL_GENERATED_CHANGES": "on", "MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin, "MEMQL_SHOPPER_FORM_RATE_PER_MINUTE": "1000"} {
		t.Setenv(name, value)
	}
	aMasterKey(t)
	near := http.DefaultTransport
	http.DefaultTransport = onlyTheStores{near}
	t.Cleanup(func() { http.DefaultTransport = near })
	w := &comes{ctx: ctx, people: map[string]*livePerson{}, source: sourceFixture(t)}
	letters, connect := sendsMail(t)
	w.letters = letters
	w.answersOutside(t)
	w.db = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { w.db.Close() })
	w.changes(t, "a")

	var had map[string]map[string]bool // what each of them could do by their roles
	var invitation, asAdmin, badge, assistant, personal string
	ok := t.Run("the version before", func(t *testing.T) {
		w.before(t, false)
		w.fills(t, connect)
		invitation = w.invites(t, "ivy@example.test", "user", "member")
		asAdmin = w.invites(t, "titled@example.test", "admin", "admin")
		badge, assistant, personal = w.credentials(t, "dev-one")
		had = w.asks(t, "second-one", "next", "former", "dev-one", "admin-one", "user-one", "viewer-one", "lead-one", "granted-one", "denied-one", "grouped-one")
		if !had["dev-one"]["updateSiteStoreBinding"] || !had["granted-one"]["campaignSaveAudience"] || !had["grouped-one"]["campaignSaveAudience"] || had["denied-one"]["deployableInventory"] || !had["second-one"]["fleetSettings"] {
			t.Fatalf("the roles gave %v", had)
		}
	})
	if !ok {
		return
	}
	cameOver := []string{"admin-one", "denied-one", "dev-one", "former", "granted-one", "grouped-one", "lead-one", "next", "user-one", "viewer-one"}
	elsewhere := []string{"client-head", "client-one"}
	ok = t.Run("this version", func(t *testing.T) {
		w.now(t)
		// What somebody was signed in with goes on, and gives what their place says.
		dev := *w.people["dev-one"]
		dev.connect(t, ctx, w.api)
		if got := w.does(t, &dev); len(got) == 0 || got["updateSiteStoreBinding"] {
			t.Errorf("signed in from before, a former Developer does %v", got)
		}
		w.byBadge(t, badge)
		w.opensNothing(t, personal)
		w.assistantOf(t, assistant, "campaigns", false)

		w.signsIn(t, "")
		second := w.people["second-one"]
		w.cameOver(t, second, cameOver, elsewhere)
		for _, id := range []string{"next", "admin-one", "client-one"} {
			if rows, err := w.people[id].queries.ExecuteNamed(ctx, "ownerFirstLook", "builtin ownerFirstLook()"); err == nil {
				t.Errorf("%s is told who came over: %v", id, rows.Rows())
			}
		}

		// Everybody but the Owner is as somebody who was let in just now, and whoever is not on the
		// team is as somebody without a place.
		enrolled := enrolAs(t, ctx, w.signIn, second, "fresh-one", "user")
		enrolled.connect(t, ctx, w.api)
		w.people["fresh-one"] = enrolled
		fresh := w.does(t, enrolled)
		for id, does := range w.asks(t, cameOver...) {
			if !maps.Equal(does, fresh) {
				t.Errorf("%s does %v, and somebody new %v", id, does, fresh)
			}
		}
		nobody := w.does(t, w.people["gone-one"])
		for id, does := range w.asks(t, elsewhere...) {
			if !maps.Equal(does, nobody) {
				t.Errorf("%s does %v, and whoever was taken out %v", id, does, nobody)
			}
		}
		if want := map[string]bool{"interfaceVersionList": true, "myApps": true, "peopleList": true, "workMine": true}; !maps.Equal(fresh, want) {
			t.Errorf("somebody new does %v, want %v", fresh, want)
		}
		if want := map[string]bool{}; !maps.Equal(nobody, want) {
			t.Errorf("whoever was taken out does %v, want %v", nobody, want)
		}
		owns := w.does(t, second)
		for _, c := range ownerCalls {
			if c.answers != 0 && c.name != "peopleGroupRename" && !owns[c.name] {
				t.Errorf("the Owner is refused %s", c.name)
			}
		}

		// An invitation that names no role is over, whatever else it names. The Owner invites them
		// again with one, and they come in as a member, not as somebody who came over.
		for as, code := range map[string]string{"a member": invitation, "an Admin": asAdmin} {
			if answer := fromSignIn(t, ctx, http.MethodPost, "/invitation/accept", map[string]string{"code": code}); answer.status != http.StatusNotFound || !strings.Contains(string(answer.body), "invitation_over") {
				t.Errorf("an invitation as %s is answered %s", as, said(answer))
			}
		}
		invitation = w.invites(t, "ivy@example.test", "viewer", "member")
		w.accepts(t, invitation, "ivy@example.test")
		w.goesOn(t)
		w.publishesAgain(t)

		// The Owner gives one of them a role, one a permission, and has another as a Manager.
		givesRoles(t, ctx, second, "denied-one", newcomer)
		mayToo(t, ctx, second, "user-one", "campaigns/write")
		standsAs(t, "admin-one", "manager")
		w.cameOver(t, second, without(cameOver, "denied-one", "user-one", "admin-one", "dev-one"), elsewhere)
		w.signsIn(t, "user-one")
		if does := w.does(t, w.people["user-one"]); !does["campaignSaveAudience"] {
			t.Errorf("with a permission they do %v", does)
		}
		tick := fm{"userId": "client-head", "permissions": withNeeds(t, []string{"campaigns/write"})}
		for what, args := range map[string]fm{"personPermissionsCheck": tick, "personPermissionsSet": with(tick, fm{"revision": "none"})} {
			if row := w.one(t, second, "builtin "+what, args); row["ok"] == true || row["code"] == nil || row["code"] == "" || row["code"] == "roles_look_again" {
				t.Errorf("a tick for somebody who is not on the team: %s is answered %v", what, row)
			}
		}
		suspend(t, ctx, second, "viewer-one", true)
		suspend(t, ctx, second, "client-one", true)
		w.cameOver(t, second, without(cameOver, "denied-one", "user-one", "admin-one", "dev-one", "viewer-one"), []string{"client-head"})
		suspend(t, ctx, second, "viewer-one", false)
		delete(w.people, "client-one")
	})
	if !ok {
		return
	}
	ok = t.Run("nodes of both at the same moment", func(t *testing.T) {
		w.now(t)
		w.signsIn(t, "")
		newer := w.api
		w.startsBefore(t, "bff", false)
		older := w.api
		at := func(id, api string) map[string]bool {
			t.Helper()
			p := *w.people[id]
			p.connect(t, ctx, api)
			return w.does(t, &p)
		}
		// Each node goes by what it knows, whoever asks.
		if old, now := at("granted-one", older), at("granted-one", newer); !maps.Equal(old, had["granted-one"]) || now["campaignSaveAudience"] {
			t.Errorf("a former role: the node before answers %v, and this one %v", old, now)
		}
		if old, now := at("user-one", older), at("user-one", newer); old["campaignSaveAudience"] || !now["campaignSaveAudience"] {
			t.Errorf("a permission: the node before answers %v, and this one %v", old, now)
		}
		// What is written at the older one stays, and gives nobody more or less afterwards. The
		// nodes of this version run in this process, where places decide all the while.
		second := *w.people["second-one"]
		second.connect(t, ctx, older)
		second.mustRows(t, ctx, "createUser", call(t, "mutation createUser", fm{"userId": "mixed-one", "displayName": "Mixed", "primaryEmail": "mixed@example.test", "role": "developer"}))
		giveRoleIn(t, ctx, &second, "self", "user-one", "admin")
		giveRoleIn(t, ctx, &second, "self", "admin-one", "member")
		second.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", fm{"groupId": "acct-self", "userId": "grouped-one"}))
		if now := at("grouped-one", newer); len(now) > 0 {
			t.Errorf("taken out at the node before, at this one they do %v", now)
		}
	})
	if !ok {
		return
	}
	cameOver = append(without(cameOver, "denied-one", "user-one", "admin-one", "dev-one", "grouped-one"), "mixed-one")
	ok = t.Run("this version alone again", func(t *testing.T) {
		w.now(t)
		w.signsIn(t, "")
		w.cameOver(t, w.people["second-one"], cameOver, []string{"client-head"})
		if does := w.does(t, w.people["user-one"]); !does["campaignSaveAudience"] || does["deployableInventory"] != w.does(t, w.people["next"])["deployableInventory"] {
			t.Errorf("with a permission, and a role from the node before, they do %v", does)
		}
		if does := w.does(t, w.people["admin-one"]); !does["workAccount"] || !does["campaignSaveAudience"] {
			t.Errorf("the Manager does %v", does)
		}
		if does := w.does(t, w.people["grouped-one"]); len(does) > 0 {
			t.Errorf("taken out at the node before, they do %v", does)
		}
	})
	if !ok {
		return
	}
	ok = t.Run("the version before again", func(t *testing.T) {
		w.before(t, true)
		w.signsIn(t, "")
		for id, does := range w.asks(t, "second-one", "next", "former", "dev-one", "viewer-one", "lead-one", "granted-one", "denied-one") {
			if !maps.Equal(does, had[id]) {
				t.Errorf("%s does %v, and did %v", id, does, had[id])
			}
		}
		w.serves(t, "b")
		// Somebody is edited, and the instance handed on, as that version does it.
		second := w.people["second-one"]
		giveRoleIn(t, ctx, second, "self", "admin-one", "admin")
		second.mustRows(t, ctx, "setUserDisplayName", call(t, "mutation setUserDisplayName", fm{"userId": "admin-one", "displayName": "Edited"}))
		handOn(t, ctx, w.signIn, "instance", "Instance Owner", second, w.people["lead-one"], "lead-one@example.test", "", w.letter("lead-one@example.test"))
		w.signsIn(t, "lead-one")
		if !w.does(t, w.people["lead-one"])["fleetSettings"] {
			t.Error("whoever the instance was handed to does not own it")
		}
	})
	if !ok {
		return
	}
	ok = t.Run("this version while roles decide", func(t *testing.T) {
		discoverytest.RolesDecide(t)
		w.now(t)
		w.connects(t, w.fresh(t, "lead-one"))
	})
	if !ok {
		return
	}
	t.Run("this version once more", func(t *testing.T) {
		w.now(t)
		w.signsIn(t, "")
		lead := w.people["lead-one"]
		// What the Owner connected while roles decided is built by itself without a pause.
		mayToo(t, ctx, lead, "dev-one")
		before := w.guide(t, lead)
		w.changes(t, "c")
		w.looks(t)
		if row, after := w.one(t, lead, "query packageById", fm{"packageId": "guide"}), w.guide(t, lead); row["connectionEnded"] != nil && row["connectionEnded"] != "" || after["candidateRef"] == before["candidateRef"] {
			t.Errorf("connected by the Owner, the website is %v, and its repository %v", after, row)
		}
		w.cameOver(t, lead, append(without(cameOver, "lead-one"), "second-one"), []string{"client-head"})
		does := w.does(t, w.people["admin-one"])
		if !does["workAccount"] || !does["campaignSaveAudience"] {
			t.Errorf("whoever was a Manager and was edited does %v", does)
		}
		if does := w.does(t, w.people["second-one"]); does["campaignSaveAudience"] || does["fleetSettings"] {
			t.Errorf("whoever handed the instance on does %v", does)
		}
		// Whoever hands it on here comes from no other time.
		handOver(t, ctx, w.signIn, lead, w.people["fresh-one"], "fresh-one@example.test", "", w.letter("fresh-one@example.test"))
		w.signsIn(t, "fresh-one")
		w.cameOver(t, w.people["fresh-one"], append(without(cameOver, "lead-one"), "second-one"), []string{"client-head"})
		// The trail may end before the people do.
		if _, err := w.db.ExecContext(ctx, `DELETE FROM "MemoryNodes" WHERE concept = 'v1:identity:auditEvent'`); err != nil {
			t.Fatal(err)
		}
		w.cameOver(t, w.people["fresh-one"], append(without(cameOver, "lead-one"), "second-one"), []string{"client-head"})
	})
}

func without(all []string, those ...string) []string {
	return slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(those, id) })
}

// answersOutside answers for the internet what the programs of the version before ask of it, as
// this process does for its own nodes.
func (w *comes) answersOutside(t *testing.T) {
	t.Helper()
	door := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked, err := http.NewRequestWithContext(r.Context(), r.Method, r.Header.Get("X-Live-Outside")+r.URL.RequestURI(), r.Body)
		if err != nil {
			http.Error(rw, "", http.StatusBadRequest)
			return
		}
		asked.Header = r.Header.Clone()
		asked.Header.Del("X-Live-Outside")
		answer, err := http.DefaultTransport.RoundTrip(asked)
		if err != nil {
			http.Error(rw, "", http.StatusBadGateway)
			return
		}
		defer answer.Body.Close()
		maps.Copy(rw.Header(), answer.Header)
		rw.WriteHeader(answer.StatusCode)
		_, _ = io.Copy(rw, answer.Body)
	}))
	t.Cleanup(door.Close)
	w.outside = strings.TrimPrefix(door.URL, "http://")
}

// startsBefore starts a node of the version before, until the test t ends, and has the people ask
// it. hosted is a sign-in node that sends letters.
func (w *comes) startsBefore(t *testing.T, kind string, hosted bool) {
	t.Helper()
	program := map[string]string{"identity": "os-identity", "bff": "os-bff"}[kind]
	if program == "" {
		program = "os-node"
	}
	served, stream := sourceAddress(t), sourceAddress(t)
	log, err := os.Create(filepath.Join(t.TempDir(), kind+".log"))
	if err != nil {
		t.Fatal(err)
	}
	node := exec.Command(filepath.Join(os.Getenv("LIVE_BEFORE"), program))
	node.Env = append(os.Environ(), "LIVE_OUTSIDE="+w.outside, "MEMQL_NODE_TYPE="+kind, fmt.Sprintf("MEMQL_NODE_ID=before-%s-%v", kind, hosted),
		"MEMQL_SERVER_ADDRESS="+served, "MEMQL_GRPC_ADDRESS="+stream, "MEMQL_NODE_SERVICE_ADDRESS="+sourceAddress(t))
	node.Stdout, node.Stderr = log, log
	if err := node.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- node.Wait() }()
	t.Cleanup(func() {
		_ = node.Process.Signal(os.Interrupt)
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			_ = node.Process.Kill()
			t.Errorf("the %s node of the version before did not end", kind)
		}
		if t.Failed() {
			text, _ := os.ReadFile(log.Name())
			for line := range strings.Lines(string(text)) {
				if strings.Contains(line, `"level":"ERROR"`) && !strings.Contains(line, "context canceled") || strings.Contains(line, "panic") {
					t.Logf("%s: %.600s", kind, line)
				}
			}
		}
	})
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		if res, err := http.Get("http://" + served + "/readyz"); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			text, _ := os.ReadFile(log.Name())
			t.Fatalf("the %s node of the version before is not ready: %.3000s", kind, text)
		}
	}
	w.runs(t, kind, served, stream)
}

// runs notes where a node answers.
func (w *comes) runs(t *testing.T, kind, served, stream string) {
	t.Helper()
	switch kind {
	case "identity":
		w.signIn = served
		t.Setenv("LIVE_SIGNIN_HTTP", served)
		t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+served)
	case "workbench":
		t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+served)
	case "bff":
		w.api, w.apiHTTP = stream, served
		t.Setenv("LIVE_API_HTTP", served)
	case "sites":
		w.public = served
	}
}

// before starts the version before, whose people have what their roles say. claimed says that the
// instance has its owners already.
func (w *comes) before(t *testing.T, claimed bool) {
	t.Helper()
	discoverytest.RolesDecide(t)
	if !claimed {
		w.startsBefore(t, "identity", false)
	} else {
		w.sendsLetters(t)
		w.startsBefore(t, "identity", true)
	}
	for _, kind := range []string{"workbench", "bff", "sites"} {
		w.startsBefore(t, kind, claimed)
	}
}

// now starts this version.
func (w *comes) now(t *testing.T) {
	t.Helper()
	w.sendsLetters(t)
	w.nodes = map[string]*app.Node{}
	for _, kind := range []string{"identity", "workbench", "bff", "sites"} {
		node, served, stream := startSourceTestNode(t, w.ctx, kind)
		w.nodes[kind] = node
		w.runs(t, kind, served, stream)
	}
}

// sendsLetters sets what a sign-in node reads that sends letters of its own.
func (w *comes) sendsLetters(t *testing.T) {
	t.Helper()
	ownersApart(t, "https://"+liveACSHost, func() error { return nil })
}

// letter waits for the next letter to an address.
func (w *comes) letter(address string) func() string {
	had := len(w.letters.sent(address))
	return func() string {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if sent := w.letters.sent(address); len(sent) > had {
				return sent[len(sent)-1].Text
			}
		}
		return ""
	}
}

// signsIn signs one person in anew, or everybody who can.
func (w *comes) signsIn(t *testing.T, only string) {
	t.Helper()
	for id, p := range w.people {
		if only == "" || id == only {
			p.signIn(t, w.ctx, w.signIn, "before")
			p.connect(t, w.ctx, w.api)
		}
	}
}

// does says which of the owner's calls answer somebody.
func (w *comes) does(t *testing.T, p *livePerson) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, c := range ownerCalls {
		if c.answers == 0 || c.name == "peopleGroupRename" { // where places decide nobody has anything by a group
			continue
		}
		args := c.args
		if c.name == "campaignSaveAudience" { // a list of their own, as nobody else's may be theirs to change
			args = with(args, fm{"audienceId": "letters-" + p.id, "name": "Letters of " + p.id})
		}
		result, err := p.queries.ExecuteNamed(w.ctx, c.name, call(t, c.kind+" "+c.name, args))
		var refused *client.QueryError
		if err != nil && (!errors.As(err, &refused) || refused.Code != "PermissionDenied" && refused.Code != "Internal") {
			t.Fatalf("%s for %s: %v", c.name, p.id, err)
		}
		if err == nil && (c.kind != "query" || len(result.Rows()) > 0) {
			out[c.name] = true
		}
	}
	return out
}

func (w *comes) asks(t *testing.T, who ...string) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, id := range who {
		if w.people[id] == nil {
			t.Fatalf("there is no %s", id)
		}
		out[id] = w.does(t, w.people[id])
	}
	return out
}

// one is the one row that a call answers.
func (w *comes) one(t *testing.T, p *livePerson, name string, args fm) fm {
	t.Helper()
	rows := p.mustRows(t, w.ctx, strings.Fields(name)[1], call(t, name, args))
	if len(rows) != 1 {
		t.Fatalf("%s: %d rows", name, len(rows))
	}
	return rows[0]
}

// cameOver requires that the Owner is told of these people by their names.
func (w *comes) cameOver(t *testing.T, owner *livePerson, members, elsewhere []string) {
	t.Helper()
	told := w.one(t, owner, "builtin ownerFirstLook", nil)
	for list, want := range map[string][]string{"members": members, "elsewhere": elsewhere} {
		var got, expected []string
		for _, one := range told[list].([]any) {
			said := one.(map[string]any)
			if said["name"] == "" || !strings.Contains(fmt.Sprint(said["email"]), "@") {
				t.Errorf("%s names nobody: %v", list, said)
			}
			got = append(got, fmt.Sprint(said["id"]))
		}
		for _, id := range want {
			if p := w.people[id]; p != nil {
				id = p.id
			}
			expected = append(expected, id)
		}
		slices.Sort(got)
		slices.Sort(expected)
		if !slices.Equal(got, expected) {
			t.Errorf("%s are %v, want %v", list, got, expected)
		}
	}
	if told["more"] != false {
		t.Errorf("more is %v", told["more"])
	}
}

// changes makes a new version of the repository that the website guide comes from.
func (w *comes) changes(t *testing.T, version string) {
	t.Helper()
	w.source.advance(t, strings.Repeat(version, 40), map[string]string{
		"memql-package.yaml": "formatVersion: 1\nname: guide\ndeployables: [{name: guide, kind: static, path: ., deployment: {slug: guide}}]", "dist/index.html": "guide " + version,
	})
}

const (
	shopHost  = "shop.example.test"
	guideHost = "guide.example.test"
	joiner    = "joiner@example.test"
)

// fills gives the instance what one has that people have worked with: two owners, of whom nobody
// is the one who set it up, people by every kind of right, a client's company, a running series of
// letters and a website that is built by itself.
func (w *comes) fills(t *testing.T, connect func(ctx context.Context, api string, owner *livePerson)) {
	t.Helper()
	ctx := w.ctx
	first := claimOwner(t, ctx, w.signIn)
	first.connect(t, ctx, w.api)
	first.id = memql.BareShortId(fmt.Sprint(w.one(t, first, "query currentUser", nil)["id"]))
	w.people["former"] = first
	connect(ctx, w.api, first)

	stored, err := filestore.OpenDir(os.Getenv("MEMQL_FILE_STORAGE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := sites.UploadBundle(ctx, stored, "shop", map[string][]byte{"index.html": []byte("shop")})
	if err != nil {
		t.Fatal(err)
	}
	w.one(t, first, "mutation createSite", fm{"siteId": "shop", "hostname": shopHost, "accountId": "self", "kind": "shopify_storefront", "bundleRef": bundle, "status": "live"})
	w.one(t, first, "mutation createStore", fm{"storeId": "alpha", "domain": "sample.myshopify.com"})
	w.one(t, first, "mutation updateSiteStoreBinding", fm{"siteId": "shop", "storeId": "alpha"})
	w.one(t, first, "mutation updateSiteShopperForms", fm{"siteId": "shop", "shopperForms": true})

	made := w.one(t, first, "builtin roleCreate", fm{"slug": "lead", "name": "Lead", "rank": 150, "grants": []any{fm{"verb": "read", "resource": "data"}, fm{"verb": "read", "resource": "app:campaigns"}, fm{"verb": "read", "resource": "app:deployables"}}})
	if made["ok"] != true {
		t.Fatalf("a role of its own: %v", made)
	}
	for id, role := range map[string]string{"second-one": "developer", "dev-one": "developer", "admin-one": "admin", "user-one": "user", "viewer-one": "viewer", "lead-one": "lead",
		"granted-one": "viewer", "denied-one": "user", "grouped-one": "user", "gone-one": "user", "away-one": "user", "client-one": "viewer", "client-head": "viewer"} {
		w.people[id] = enrolAs(t, ctx, w.signIn, first, id, role)
		w.people[id].id = id
	}
	for id, role := range map[string]string{"second-one": "developer", "dev-one": "developer", "admin-one": "admin", "user-one": "member", "granted-one": "member", "denied-one": "member", "grouped-one": "member", "gone-one": "member"} {
		giveRoleIn(t, ctx, first, "self", id, role)
	}
	rights := func(kind, id, effect string, of map[string]string) {
		for resource, verb := range of {
			if done := w.one(t, first, "builtin grantSet", fm{"subjectKind": kind, "subjectId": id, "verb": verb, "resourceType": resource, "effect": effect}); done["ok"] != true {
				t.Fatalf("a right for %s: %v", id, done)
			}
		}
	}
	writes := map[string]string{"app:campaigns": "read", "app:campaigns/manage": "execute", "data": "create"}
	rights("user", "granted-one", "allow", writes)
	rights("user", "denied-one", "deny", map[string]string{"app:deployables": "read"})
	group := fmt.Sprint(w.one(t, first, "builtin groupCreate", fm{"name": "Letters", "accountId": "self"})["groupId"])
	w.one(t, first, "builtin groupMemberAdd", fm{"groupId": group, "userId": "grouped-one"})
	rights("group", group, "allow", writes)

	w.one(t, first, "mutation createClientAccount", fm{"accountId": "client-co", "name": "Client Company"})
	// The group of a new account is there a moment after it.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		_, err := first.queries.ExecuteNamed(ctx, "accountlessPlace", call(t, "builtin accountlessPlace", fm{"userId": "client-head", "accountId": "client-co", "role": "member"}))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a place at the client's: %v", err)
		}
	}
	w.one(t, first, "builtin accountlessPlace", fm{"userId": "client-one", "accountId": "client-co", "role": "member"})
	revision := func(account string) any {
		return w.one(t, first, "builtin accountAccess", fm{"accountId": account})["revision"]
	}
	w.one(t, first, "builtin accountAccessUpdate", fm{"accountId": "client-co", "operation": "transfer", "userId": "client-head", "revision": revision("client-co")})
	w.one(t, first, "builtin accountAccessUpdate", fm{"accountId": "self", "operation": "members", "remove": true, "userIds": []any{"gone-one"}, "revision": revision("self")})

	w.startsASeries(t, first)

	// The organization goes to somebody of the team, and then the instance to them too, who has the
	// one before them back on the team later. Then the organization goes to somebody new.
	w.apart(t)
	next := &livePerson{passkey: newPasskey(t, liveOrigin)}
	w.people["next"] = next
	second := w.people["second-one"]
	handOn(t, ctx, w.signIn, "organization", "Organization Owner", first, second, "second-one@example.test", "", w.letter("second-one@example.test"))
	handOn(t, ctx, w.signIn, "instance", "Instance Owner", first, second, "second-one@example.test", "", w.letter("second-one@example.test"))
	w.fresh(t, "second-one")
	giveRoleIn(t, ctx, second, "self", first.id, "member")
	handOn(t, ctx, w.signIn, "organization", "Organization Owner", second, next, "next@example.test", "Next Owner", w.letter("next@example.test"))
	suspend(t, ctx, w.fresh(t, "second-one"), "away-one", true)
	delete(w.people, "away-one")
	w.signsIn(t, "")
	next.id = memql.BareShortId(fmt.Sprint(w.one(t, next, "query currentUser", nil)["id"]))
	w.addsARepository(t)
}

// fresh is one person signed in anew.
func (w *comes) fresh(t *testing.T, id string) *livePerson {
	t.Helper()
	w.signsIn(t, id)
	return w.people[id]
}

// apart gives the owner the two roles with the program of the version before, and has one more
// sign-in node of it, which sends letters.
func (w *comes) apart(t *testing.T) {
	t.Helper()
	ownersApart(t, "https://"+liveACSHost, func() error {
		cmd := exec.CommandContext(w.ctx, filepath.Join(os.Getenv("LIVE_BEFORE"), "os-identity"), "owner-roles", "separate")
		cmd.Env = append(os.Environ(), "LIVE_OUTSIDE="+w.outside)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w\n%s", err, out)
		}
		return nil
	})
	w.startsBefore(t, "identity", true)
}

// startsASeries has somebody join a list, whose letters go on after a while.
func (w *comes) startsASeries(t *testing.T, owner *livePerson) {
	t.Helper()
	nl := newsletterLive{binary: "bin/os-deploy", api: w.api, owner: owner, people: []*livePerson{owner}}
	deploy := func(args ...string) map[string]any {
		t.Helper()
		out, said, err := nl.osDeploy(t, w.ctx, owner, args...)
		if err != nil {
			t.Fatalf("os-deploy %s: %v: %s", strings.Join(args, " "), err, said)
		}
		return out
	}
	deploy("email-link-key")
	deploy("email-links", "--account", "self", "--site", "shop", "--hostname", shopHost)
	ids := map[string]string{}
	items, _ := deploy("email-apply", "--account", "self", "--dir", files(t, map[string]string{
		"senders.json":           `[{"slug": "news", "address": "news@example.test", "fromName": "News"}]`,
		"audiences.json":         `[{"slug": "news", "name": "News", "confirmation": "none"}]`,
		"templates/welcome.json": `{"name": "Welcome", "subject": "Welcome", "status": "ready"}`,
		"templates/welcome.txt":  "Welcome. Leave the list: {{unsubscribeUrl}}",
		"templates/more.json":    `{"name": "More", "subject": "One more thing", "status": "ready"}`,
		"templates/more.txt":     "One more thing. Leave the list: {{unsubscribeUrl}}",
		"journeys/welcome.json": `{"name": "Welcome", "trigger": {"kind": "joined", "audience": "news"}, "steps": [
			{"id": "welcome", "kind": "send", "template": "welcome", "sender": "news"},
			{"id": "wait", "kind": "wait", "minutes": 5},
			{"id": "more", "kind": "send", "template": "more", "sender": "news"}]}`,
	}))["items"].([]any)
	for _, item := range items {
		one := item.(map[string]any)
		ids[fmt.Sprint(one["kind"], " ", one["slug"])] = fmt.Sprint(one["id"])
	}
	consent := filepath.Join(files(t, map[string]string{"consent.txt": "Yes, email me news and offers. I can unsubscribe anytime.\n"}), "consent.txt")
	bound, said, err := nl.bind(t, w.ctx, owner, "shop", ids["audience news"], consent)
	if err != nil {
		t.Fatalf("newsletter: %v: %s", err, said)
	}
	deploy("email-journey", "--id", ids["journey welcome"], "--state", "on", "--short-waits")
	form := url.Values{"email": {joiner}, "consent": {"yes"}, "consentRevision": {fmt.Sprint(bound["revision"])}}.Encode()
	if got := askSite(t, w.ctx, w.public, shopHost, http.MethodPost, "/_memql/forms/campaigns/subscribe", form,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://" + shopHost}); got.code != http.StatusSeeOther {
		t.Fatalf("joining the list answers %d", got.code)
	}
	// The schedule of the version before sends the first letter.
	for deadline := time.Now().Add(150 * time.Second); subjectsOf(w.letters.sent(joiner)) != "Welcome"; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("whoever joined has the letters %q", subjectsOf(w.letters.sent(joiner)))
		}
	}
}

// goesOn requires that the series goes on with this version, once.
func (w *comes) goesOn(t *testing.T) {
	t.Helper()
	if _, err := w.db.ExecContext(w.ctx, `UPDATE "MemoryNodes" SET payload = payload || jsonb_build_object('nextAt', $1::text) WHERE concept = 'v1:campaigns:journeyEnrollment'`, time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	schedule := auth.ContextWithInternalOrigin(auth.ContextWithSystemActor(w.ctx, "email-journeys-schedule"))
	for range 3 {
		if _, err := w.nodes["sites"].Engine().Execute(schedule, "builtin campaignJourneySweep()"); err != nil {
			t.Fatal(err)
		}
	}
	if got := subjectsOf(w.letters.sent(joiner)); got != "Welcome, One more thing" {
		t.Errorf("whoever joined before has the letters %q", got)
	}
}

func (w *comes) guide(t *testing.T, owner *livePerson) fm {
	t.Helper()
	return w.one(t, owner, "query sitesForPackage", fm{"packageId": "guide"})
}

func (w *comes) serves(t *testing.T, version string) {
	t.Helper()
	if got := askSite(t, w.ctx, w.public, guideHost, http.MethodGet, "/", "", nil); got.code != http.StatusOK || string(got.body) != "guide "+version {
		t.Errorf("the website answers %d %q, want version %s", got.code, got.body, version)
	}
}

// addsARepository has a Developer add one, publish its website and have it built by itself.
func (w *comes) addsARepository(t *testing.T) {
	t.Helper()
	dev := w.people["dev-one"]
	credential := w.one(t, dev, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": w.source.token, "label": "Theirs"})["credentialId"]
	w.one(t, dev, "mutation createPackage", fm{"packageId": "guide", "accountId": "self", "name": "guide", "sourceKind": "repo", "repoUrl": w.source.repoURL, "repoRef": "main", "credentialId": credential})
	run := w.one(t, dev, "builtin packageDeploy", fm{"packageId": "guide"})
	if built := w.one(t, dev, "builtin packageDeploy", fm{"packageId": "guide", "deploymentId": run["deploymentId"], "confirm": true}); built["status"] != "succeeded" {
		t.Fatalf("the first build is %v", built["status"])
	}
	w.publishes(t, dev)
	w.one(t, dev, "mutation updateSiteStatus", fm{"siteId": w.guide(t, w.people["second-one"])["id"], "status": "live"})
	w.one(t, dev, "builtin packageSetAutoDeploy", fm{"packageId": "guide", "autoDeploy": true})
	w.serves(t, "a")
}

func (w *comes) publishes(t *testing.T, p *livePerson) {
	t.Helper()
	site := w.guide(t, w.people["second-one"])
	w.one(t, p, "mutation promoteSiteCandidate", fm{"siteId": site["id"], "candidateRef": site["candidateRef"]})
}

// looks has the schedule look at the repositories once.
func (w *comes) looks(t *testing.T) {
	t.Helper()
	instance, err := memql.ContextAsInstance(w.ctx, "system:pipelines:poll")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.nodes["bff"].Engine().Execute(auth.ContextWithInternalOrigin(instance), "builtin packagePollUpstream()"); err != nil {
		t.Fatal(err)
	}
}

// connects has somebody connect the repository with a connection of their own.
func (w *comes) connects(t *testing.T, p *livePerson) {
	t.Helper()
	w.one(t, p, "builtin sourceCredentialCreate", fm{"host": "github.com", "token": w.source.token, "label": "Theirs"})
	site := memql.BareShortId(fmt.Sprint(w.guide(t, p)["id"]))
	if _, err := p.changes(t, w.ctx, "deployableSection", "deployableChange", fm{"accountId": "self", "siteId": site, "section": "sourceConnection"}, "setConnection.1", nil); err != nil {
		t.Fatalf("connecting it: %v", err)
	}
}

// publishesAgain requires that the website of somebody who has nothing open stays as it is, that the
// Owner has one letter about it, and that what changed meanwhile is built once that person may
// connect repositories and build.
func (w *comes) publishesAgain(t *testing.T) {
	t.Helper()
	second := w.people["second-one"]
	source := func() fm { return w.one(t, second, "query packageById", fm{"packageId": "guide"}) }
	before := w.guide(t, second)
	w.changes(t, "b")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		w.looks(t)
		if told := source()["connectionToldAt"]; told != nil && told != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("nobody was told of the repository %v", source())
		}
	}
	w.looks(t)
	if row := source(); row["connectionEnded"] != "person" || w.guide(t, second)["candidateRef"] != before["candidateRef"] {
		t.Errorf("while its person has nothing open the repository reads %v", row)
	}
	w.serves(t, "a")
	for id := range w.people {
		var about []sentMail
		for _, one := range w.letters.sent(id + "@example.test") {
			if one.Subject == "example/sample needs another GitHub connection" {
				about = append(about, one)
			}
		}
		if want := map[bool]int{true: 1}[id == "second-one"]; len(about) != want {
			t.Errorf("%s has %d letters about the repository, want %d", id, len(about), want)
		}
	}
	mayToo(t, w.ctx, second, "dev-one", "pipelines/connect", "deployables/build")
	w.looks(t)
	if after := w.guide(t, second); after["candidateRef"] == before["candidateRef"] {
		t.Errorf("with the permissions the website is still %v, and its repository %v", after, source())
	}
	w.publishes(t, second)
	w.serves(t, "b")
}

// invites has the Instance Owner invite an address with these titles, and with a role where places
// decide, and answers the code of the link.
func (w *comes) invites(t *testing.T, address, role, place string) string {
	t.Helper()
	roles := aNewcomersRoles(t, w.ctx, w.people["second-one"])
	reply, err := w.people["second-one"].conn.Dispatcher().SendAndWait(w.ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
		RequestId: "invite-" + address, Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{
			Email: address, Role: role, TtlSeconds: 3600, AccountId: "self", AccountRole: place, RoleIds: roles}}}}})
	link, parses := url.Parse(reply.GetIdentityAdminResult().GetInvitationUrl())
	if err != nil || parses != nil || link.Query().Get("code") == "" {
		t.Fatalf("inviting is refused: %v %s", err, reply.GetIdentityAdminResult().GetErrorMessage())
	}
	connectionSecret("invitation", link.Query().Get("code"))
	return link.Query().Get("code")
}

// accepts has whoever was invited come in, as a member with nothing open.
func (w *comes) accepts(t *testing.T, code, address string) {
	t.Helper()
	var accepted struct{ EnrolmentCode, Email string }
	fromPage(t, w.ctx, "/invitation/accept", map[string]string{"code": code}, &accepted)
	if accepted.Email != address || accepted.EnrolmentCode == "" {
		t.Fatalf("the invitation of %q lets nobody in", accepted.Email)
	}
	p := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if status, body := p.register(t, w.signIn, "Enrolment "+accepted.EnrolmentCode); status != http.StatusOK {
		t.Fatalf("whoever accepted adds their passkey: %d %s", status, body)
	}
	w.people["ivy"] = p
	w.fresh(t, "ivy")
	p.id = memql.BareShortId(fmt.Sprint(w.one(t, p, "query currentUser", nil)["id"]))
	if does, fresh := w.does(t, p), w.does(t, w.people["fresh-one"]); !maps.Equal(does, fresh) {
		t.Errorf("whoever was invited does %v, and somebody new %v", does, fresh)
	}
}

// credentials are what somebody has beside their passkey: a badge, an assistant and a token.
func (w *comes) credentials(t *testing.T, id string) (badge, assistant, personal string) {
	t.Helper()
	p := w.people[id]
	reply, err := p.conn.Dispatcher().SendAndWait(w.ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_CreateBadge{CreateBadge: &memqlv1.CreateBadgeMsg{RequestId: "badge", BadgeId: "answers-badge", Label: "Badge"}}})
	if err != nil || !reply.GetCreateBadgeResult().GetSuccess() {
		t.Fatalf("a badge: %v %v", reply.GetCreateBadgeResult(), err)
	}
	badge = (&answering{ctx: w.ctx, signIn: w.signIn}).badgeAt(t, w.people["admin-one"])
	assistant, _ = connectAssistant(t, w.ctx, p)
	personal, hash, err := pat.Mint()
	if err != nil {
		t.Fatal(err)
	}
	connectionSecret("personal token", personal)
	w.one(t, p, "mutation createPATIdentity", fm{"identityId": id + "-token", "userId": id, "label": "Laptop", "keyHash": hash})
	w.byBadge(t, badge)
	w.opensNothing(t, personal)
	w.assistantOf(t, assistant, "campaigns", true)
	return badge, assistant, personal
}

// assistantOf requires that a connection with an agent provider still opens the door, and shows an
// app or does not.
func (w *comes) assistantOf(t *testing.T, access, app string, shown bool) {
	t.Helper()
	var told toldApps
	if code := openDoor(t, w.ctx, access).ask(t, w.ctx, "list_apps", nil, &told); code != "" {
		t.Fatalf("the door answers %s", code)
	}
	if names := told.names(); slices.Contains(names, app) != shown || len(names) == 0 {
		t.Errorf("the connection shows %v, want %s: %v", names, app, shown)
	}
}

// byBadge requires that what somebody got for their badge says who they are, and that it opens no
// app for them, as none of either version does at the terminal of somebody else.
func (w *comes) byBadge(t *testing.T, token string) {
	t.Helper()
	asks := func(query string) (answered bool, body string) {
		t.Helper()
		status, said := apiCall(t, w.ctx, w.apiHTTP, token, query)
		return status == http.StatusOK && !strings.Contains(string(said), `"errors"`), string(said)
	}
	if answered, body := asks(call(t, "query currentUser", nil)); !answered || !strings.Contains(body, "dev-one") {
		t.Errorf("their badge says who they are with %s", body)
	}
	if answered, body := asks(call(t, "builtin deployableInventory", fm{"accountId": "self"})); answered || !strings.Contains(body, "capability_not_held") {
		t.Errorf("with their badge the websites are read with %s", body)
	}
}

// opensNothing requires that no node takes a token that somebody made for themselves, as none of
// either version does.
func (w *comes) opensNothing(t *testing.T, token string) {
	t.Helper()
	for _, node := range []string{w.apiHTTP, w.signIn, w.public} {
		if status, body := apiCall(t, w.ctx, node, token, call(t, "query currentUser", nil)); status == http.StatusOK {
			t.Errorf("a token that somebody made for themselves is answered %s", body)
		}
	}
}
