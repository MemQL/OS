//go:build live

package live

// master_key_live_test.go -- an instance gets a new master key while it runs.
//
// Everything its apps seal is stored first: a mail connection, the secret of the
// delivery reports, the key of the unsubscribe links and the one before it, the
// receipts of mails, the tokens of a repository and of a store, an application
// with a sealed field, and a reminder that waits in a table of its app's own.
// The nodes get the new key beside the old one, and then in front of it, one
// after the other. An owner starts the replacement on its page, and the apps are
// used while it runs. At its end the old key opens nothing in the database: the
// instance says so, and the test finds the same without it
// (sealed_values_live_test.go). So it is again after rows have come back from a
// backup. Then the nodes hold the new key alone, and every app still works with
// what it had stored. How each app is used is in sealing_apps_live_test.go.
//
// The sign-in node and the two API nodes run in processes of their own, because
// all of a process has the same two keys. The sites node runs in this one. No
// workbench runs, so no schedule fires: the test makes the passes of the
// schedules on the sites node, when it wants them.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/masterkey"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/OS/internal/deploycmd"
)

func TestMasterKeyLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 14*time.Minute)
	defer cancel()
	first, second := newMasterKey(t), newMasterKey(t)
	var name string
	at := time.Now()
	step := func(next string) {
		if name != "" {
			t.Logf("%6.1f s  %s", time.Since(at).Seconds(), name)
		}
		name, at = next, time.Now()
	}
	defer step("")

	step("an instance under its first key")
	m := newKeyedInstance(t, ctx, twoKeys{seals: first})
	step("every app stores what it seals")
	m.storesInEveryApp()
	backup := openedBy(t, ctx, m.db, first) // the rows as they are now

	step("every node gets the second key, one after the other")
	m.restarts(twoKeys{seals: first, opens: second})
	step("the two change places, one node after the other")
	m.restarts(twoKeys{seals: second, opens: first})
	m.stands("ready", twoKeys{seals: second, opens: first})

	step("each key opens all that was stored under it")
	under := openedBy(t, ctx, m.db, first)
	m.hasAll(under, first)
	m.hasAll(openedBy(t, ctx, m.db, second), second)

	step("an owner starts the replacement on its page, and nobody else")
	m.onlyAnOwnerStarts()
	var ticket string
	m.cutsARotationShort(func() { ticket = m.starts() })
	step("while it runs, the apps are used")
	m.everyAppIsUsed()
	m.rotationGoesOn(first)
	assistant := m.connectsAnAssistant()
	step("it comes to its end")
	done := m.comesToItsEnd(ticket)
	step("the old key opens nothing any more, and the new one everything")
	notOpened(t, ctx, m.db, first, "the old key")
	m.lostNothing(under, second)
	step("every app works with what was sealed again")
	m.everyAppIsUsed()
	step("the owner and their assistant are told what stood under the old key")
	m.namesAll(done, under)
	m.toldTheSame(ticket, assistant)

	step("rows come back from a backup, and an owner looks again")
	m.comesBack(backup, first)
	m.comesToItsEnd(m.starts())
	notOpened(t, ctx, m.db, first, "the old key")
	m.lostNothing(under, second)
	m.checkSays(0)

	step("every node holds the new key alone")
	m.restarts(twoKeys{seals: second})
	m.stands("one_key", twoKeys{seals: second})
	step("every app works with what it had stored")
	m.everythingStoredIsOfUse()
	m.namesAll(m.asks(ticket), under)
	nothingLogged(t, nodeLogPaths(t)...)
	nothingSealedLogged(t, nodeLogPaths(t), first, second)
}

// newMasterKey makes up a key of an instance. No log may hold it.
func newMasterKey(t *testing.T) string {
	t.Helper()
	return newSecret(t, "master key")
}

// newSecret makes up a secret of 64 characters. No log may hold it.
func newSecret(t *testing.T, what string) string {
	t.Helper()
	made := make([]byte, 32)
	if _, err := rand.Read(made); err != nil {
		t.Fatal(err)
	}
	connectionSecret(what, hex.EncodeToString(made))
	return hex.EncodeToString(made)
}

// twoKeys are what a node holds: the key that it seals with, which opens too,
// and one that only opens, or none.
type twoKeys struct{ seals, opens string }

func (k twoKeys) settings() map[string]string {
	return map[string]string{secret.EnvMasterKey: k.seals, secret.EnvSecondMasterKey: k.opens}
}

// markOf is what a key goes by: twelve characters that say nothing of it. The
// instance finds them in the same way.
func markOf(t *testing.T, key string) string {
	t.Helper()
	if key == "" {
		return ""
	}
	raw, err := hex.DecodeString(key)
	if err != nil {
		t.Fatal("this is no master key")
	}
	mark := hmac.New(sha256.New, raw)
	mark.Write([]byte("memql master key mark"))
	return hex.EncodeToString(mark.Sum(nil))[:12]
}

// keyedInstance is an instance whose nodes the test gives their keys: a sign-in
// node, two API nodes and a sites node. It has one storefront, with a
// newsletter and a form for applications, and uses every app that seals
// something.
type keyedInstance struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	first string // the key that its nodes had at the beginning
	out   *standIns
	sites *hereNode
	apis  [2]*processNode
	login *processNode

	owner [2]*livePerson // at each API node
	admin *livePerson    // who is no owner

	stored     []sealedText
	number     int // of what was stored last
	repository repositoryToken
	site       string // the storefront
	storeToken string // the one stored last, and so the next two
	reports    string
	revision   string // of the newsletter's form
	mails      []keptMail
	signs      int // which of its keys, counted from 1, the instance signs links with
	opens      int // the first of them whose links still open
	taxes      map[string]string
	reminder   *lateReminder
}

const (
	keyedPackage = "key-sample"
	keyedHost    = "key-shop.example.test"
	keyedStore   = "keystore"
	keyedSeller  = "news@example.test"
	keyedReports = "key-reports"
	keyedTopic   = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
	keyedLinkKey = "EMAIL_LINK_KEY"
)

// sealedText is something that an app has stored: the key that its node sealed it
// with, the record, and a text that is in it.
type sealedText struct{ key, record, holds string }

// repositoryToken is a token that opens a repository, and the record it is in.
type repositoryToken struct{ label, token, credential string }

// keptMail is a mail that went out: to whom, the link in it that ends it, which
// of the instance's link keys signed that, and under which operation the mail
// service took it, and when.
type keptMail struct {
	to, link, operation string
	signedBy            int
	at                  time.Time
}

func newKeyedInstance(t *testing.T, ctx context.Context, keys twoKeys) *keyedInstance {
	t.Helper()
	dsn, files := dbtest.EmptyDatabase(t, "a new master key"), t.TempDir()
	m := &keyedInstance{t: t, ctx: ctx, first: keys.seals, out: newStandIns(t), db: sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn))), taxes: map[string]string{}}
	t.Cleanup(func() {
		m.db.Close()
		if t.Failed() {
			whatWentWrong(t)
		}
	})
	m.login = newProcessNode(t, "identity", "sign-in", m.out)
	m.apis = [2]*processNode{newProcessNode(t, "bff", "api-a", m.out), newProcessNode(t, "bff", "api-b", m.out)}
	m.sites = newHereNode(t, "sites", "sites")
	for name, value := range map[string]string{
		"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": files, "MEMQL_DOMAIN": "example.test",
		"MEMQL_IDENTITY_VERIFIER_BASE_URL": "http://" + m.login.http,
		// Nobody has to sign in twice in this test.
		"MEMQL_IDENTITY_ACCESS_TOKEN_TTL_SECONDS": "3600",
		"MEMQL_ASSISTANT_DOOR_URL":                "https://" + apiHost + "/mcp",
		"MEMQL_SHOPPER_FORM_RATE_PER_MINUTE":      "1000",
		"MEMQL_PRODUCT_REVIEWS":                   "on", "MEMQL_REVIEW_LINKS": "on", "MEMQL_REVIEW_INVITATIONS": "on",
		// Where the helpers of the assistant's tests find the instance.
		"LIVE_SIGNIN_HTTP": m.login.http, "LIVE_API_HTTP": m.apis[0].http,
	} {
		t.Setenv(name, value)
	}
	// The sign-in node makes the tables, and gives every other node its token. The
	// first API node is there before the other two look for one to connect to.
	// Nodes that are not connected do not tell each other what they have stored.
	m.login.start(t, ctx, keys.settings())
	m.apis[0].start(t, ctx, keys.settings())
	m.apis[1].begin(t, ctx, keys.settings())
	m.sites.start(t, ctx, keys.settings())
	m.apis[1].ready(t, ctx)
	owner := claimOwner(t, ctx, m.login.http)
	for one, api := range m.apis {
		there := *owner
		there.connect(t, ctx, api.stream)
		m.owner[one] = &there
	}
	m.admin = enrol(t, ctx, m.login.http, m.owner[0], "admin")
	for _, node := range []restartable{m.login, m.apis[0], m.apis[1], m.sites} {
		m.names(node.is().id, keys)
	}
	m.stands("one_key", keys)
	return m
}

// restarts gives every node these keys, one after the other, as an operator does:
// they go on when the instance names the node with its keys (MASTER_KEY.md in the
// Engine). After each of them every app is used.
func (m *keyedInstance) restarts(keys twoKeys) {
	m.t.Helper()
	// So one API node is new while the other is still old for as long as can be.
	for _, node := range []restartable{m.login, m.apis[0], m.sites, m.apis[1]} {
		one := slices.IndexFunc(m.apis[:], func(api *processNode) bool { return api.is() == node.is() })
		if one >= 0 {
			m.owner[one].conn.Close() // which the node would wait for
		}
		node.stop(m.t)
		node.start(m.t, m.ctx, keys.settings())
		if one >= 0 {
			m.owner[one].connect(m.t, m.ctx, m.apis[one].stream)
		}
		m.names(node.is().id, keys)
		m.everyAppIsUsed()
	}
}

// status asks the program of a node where replacing the key stands, as an
// operator does.
func (m *keyedInstance) status() (is masterkey.Status) {
	m.t.Helper()
	printed, status := m.apis[0].run(m.t, m.ctx, "master-key", "status")
	if err := json.Unmarshal(printed, &is); err != nil || status != 0 {
		m.t.Fatalf("master-key status ended with %d: %v", status, err)
	}
	return is
}

// names waits until the instance names a node with these keys. A node says them
// when it starts, and then once a minute.
func (m *keyedInstance) names(node string, keys twoKeys) {
	m.t.Helper()
	seals, opens := markOf(m.t, keys.seals), markOf(m.t, keys.opens)
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		is := m.status()
		if slices.ContainsFunc(is.Nodes, func(n masterkey.NodeKeys) bool { return n.ID == node && n.Seals == seals && n.Opens == opens && n.Says }) {
			return
		}
		if time.Now().After(deadline) {
			m.t.Fatalf("the instance does not name %s with the keys %s and %q, but %+v", node, seals, opens, is.Nodes)
		}
	}
}

// stands fails unless replacing the key has come to a state, with every node in
// service holding these keys.
func (m *keyedInstance) stands(state string, keys twoKeys) {
	m.t.Helper()
	seals, opens := markOf(m.t, keys.seals), markOf(m.t, keys.opens)
	is := m.status()
	if is.State != state || opens != "" && (is.From != opens || is.To != seals) {
		m.t.Fatalf("the state is %s, from the key %s to %s, held by %v; want %s, from %s to %s", is.State, is.From, is.To, is.HeldBy, state, opens, seals)
	}
	if len(is.Nodes) != 4 || slices.ContainsFunc(is.Nodes, func(n masterkey.NodeKeys) bool { return n.Seals != seals || n.Opens != opens || !n.Says }) {
		m.t.Fatalf("the nodes in service are %+v, want four with the keys %s and %q", is.Nodes, seals, opens)
	}
}

// through has the owner call the instance through one of its API nodes, as the
// operator's program does.
func (m *keyedInstance) through(api int) deploycmd.Call {
	return func(ctx context.Context, operation string, args map[string]any) ([]map[string]any, error) {
		_, name, _ := strings.Cut(operation, " ")
		text, err := parser.RenderCall(operation, args)
		if err != nil {
			return nil, errors.New("the call could not be written")
		}
		answer, err := m.owner[api].queries.ExecuteNamed(ctx, name, text)
		if err != nil {
			return nil, err
		}
		return answer.Rows(), nil
	}
}

// did is what an operation answered. One that failed ends the test, and nothing
// is shown of what it was given.
func (m *keyedInstance) did(what string) func(map[string]any, error) map[string]any {
	return func(answer map[string]any, err error) map[string]any {
		m.t.Helper()
		if err != nil {
			m.t.Fatalf("%s: %s", what, hushed(err.Error()))
		}
		return answer
	}
}

// keeps notes what a node has stored, and with which key it has sealed it.
func (m *keyedInstance) keeps(node restartable, record, holds string) {
	m.stored = append(m.stored, sealedText{node.is().given[secret.EnvMasterKey], record, holds})
}

// hasAll fails unless everything that was stored under a key is among the values
// that the test has opened with it.
func (m *keyedInstance) hasAll(values []opened, key string) {
	m.t.Helper()
	var missing []string
	looked := 0
	for _, kept := range m.stored {
		if kept.key != key {
			continue
		}
		looked++
		if !slices.ContainsFunc(values, func(o opened) bool { return o.record() == kept.record && strings.Contains(o.plain, kept.holds) }) {
			missing = append(missing, kept.record)
		}
	}
	if looked == 0 || len(missing) > 0 {
		m.t.Fatalf("of %d things stored under the key %s the test does not find %v; it finds\n%s", looked, markOf(m.t, key), missing, placesOf(values))
	}
	m.t.Logf("the test finds all %d things that were stored under the key %s", looked, markOf(m.t, key))
}

// changes changes the test's own database by hand.
func (m *keyedInstance) changes(statement string, args ...any) {
	m.t.Helper()
	if _, err := m.db.ExecContext(m.ctx, statement, args...); err != nil {
		m.t.Fatal(err)
	}
}

// touches has a person touch their passkey on the page of the master key.
func (m *keyedInstance) touches(p *livePerson) shellAnswer {
	m.t.Helper()
	var begun struct {
		ChallengeID    string
		RequestOptions struct{ PublicKey struct{ Challenge string } }
	}
	fromPage(m.t, m.ctx, "/auth/webauthn/login/begin", fm{"purpose": "master-key"}, &begun)
	return fromSignIn(m.t, m.ctx, http.MethodPost, "/auth/webauthn/login/finish", fm{"challengeId": begun.ChallengeID,
		"credential": p.passkey.assert(m.t, begun.RequestOptions.PublicKey.Challenge, p.handle)})
}

// onlyAnOwnerStarts opens the page, and has everybody else try who must not start
// anything on it.
func (m *keyedInstance) onlyAnOwnerStarts() {
	m.t.Helper()
	page := fromSignIn(m.t, m.ctx, http.MethodGet, "/master-key", nil)
	if page.status != http.StatusOK {
		m.t.Fatalf("the page to replace the key on: %s", said(page))
	}
	filesOf(m.t, m.ctx, page.body)
	// Who is no owner is not told so: they are answered as somebody is whose passkey
	// nobody knows here.
	stranger := said(m.touches(&livePerson{passkey: newPasskey(m.t, liveOrigin), handle: m.admin.handle}))
	if got := said(m.touches(m.admin)); got != stranger || !strings.Contains(got, `"assertion_rejected"`) {
		m.t.Errorf("an admin's touch is answered %s, and a passkey that nobody knows %s", got, stranger)
	}
	// Nor does it start for an owner who is signed in, and has not touched their
	// passkey on this page.
	for what, ticket := range map[string]string{
		"no ticket": "", "a ticket that somebody made up": newSecret(m.t, "ticket"),
		"a ticket of another page": touch(m.t, m.ctx, m.owner[0], map[string]string{"purpose": "connections"}).Ticket,
	} {
		answer := pageRequest{method: http.MethodPost, address: m.login.http, host: identityHost, path: "/master-key/start", origin: liveOrigin,
			authorization: "Bearer " + m.owner[0].token, body: fm{"ticket": ticket}}.send(m.t, m.ctx)
		if answer.status == http.StatusOK || !strings.Contains(said(answer), `"invalid_ticket"`) {
			m.t.Errorf("a start with %s is answered %s", what, said(answer))
		}
	}
	if is := m.status(); is.State != "ready" || is.StartedAt != nil {
		m.t.Fatalf("nobody who may has started it, and the state is %s", is.State)
	}
}

// starts has the owner touch their passkey on the page and press its button. It
// returns the ticket that the page goes on to ask with.
func (m *keyedInstance) starts() (ticket string) {
	m.t.Helper()
	var touched, began struct {
		MasterKey    masterkey.Status
		Ticket       string
		NothingBegan *struct{}
	}
	if answer := m.touches(m.owner[0]); answer.status != http.StatusOK || json.Unmarshal(answer.body, &touched) != nil || touched.Ticket == "" {
		m.t.Fatalf("the owner's touch: %s", said(answer))
	}
	connectionSecret("ticket", touched.Ticket)
	fromPage(m.t, m.ctx, "/master-key/start", fm{"ticket": touched.Ticket}, &began)
	if began.NothingBegan != nil || began.MasterKey.State != "running" {
		m.t.Fatalf("the owner started it from the state %s, and it is %s", touched.MasterKey.State, began.MasterKey.State)
	}
	return touched.Ticket
}

// asks is where it stands, as the page asks.
func (m *keyedInstance) asks(ticket string) masterkey.Status {
	m.t.Helper()
	var answer struct{ MasterKey masterkey.Status }
	fromPage(m.t, m.ctx, "/master-key/state", fm{"ticket": ticket}, &answer)
	return answer.MasterKey
}

// cutsARotationShort has the owner replace the key of the links, and cuts that
// short. It takes two writes: the key in use becomes the previous one, and a new
// one takes its place. What do does happens between the two, and the second one
// then fails.
func (m *keyedInstance) cutsARotationShort(do func()) {
	m.t.Helper()
	const gate = 7340001 // a lock of the test's own
	hold, err := m.db.Conn(m.ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	defer hold.Close()
	if _, err := hold.ExecContext(m.ctx, `SELECT pg_advisory_lock($1)`, gate); err != nil {
		m.t.Fatal(err)
	}
	m.changes(fmt.Sprintf(`CREATE FUNCTION cut_short() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		PERFORM pg_advisory_xact_lock(%d);
		RAISE EXCEPTION 'the test cuts this short'; END $$`, gate))
	m.changes(`CREATE TRIGGER cut_short BEFORE INSERT ON "MemoryNodes" FOR EACH ROW WHEN (NEW.payload->>'name' = '` + keyedLinkKey + `') EXECUTE FUNCTION cut_short()`)
	rotated := make(chan error, 1)
	go func() {
		_, err := deploycmd.EmailLinkKey(m.ctx, m.through(0), true)
		rotated <- err
	}()
	for waits := false; !waits; time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-rotated:
			m.t.Fatalf("the rotation ended before anything could happen in it: %v", err)
		default:
		}
		if err := m.db.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = $1 AND NOT granted)`, gate).Scan(&waits); err != nil {
			m.t.Fatal(err)
		}
	}
	do()
	if _, err := hold.ExecContext(m.ctx, `SELECT pg_advisory_unlock($1)`, gate); err != nil {
		m.t.Fatal(err)
	}
	if err := <-rotated; err == nil {
		m.t.Fatal("the rotation went through, and was to be cut short")
	}
	// From here on the trigger lets everything through. To drop it would lock the
	// table, which the replacement is at.
	m.changes(`CREATE OR REPLACE FUNCTION cut_short() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`)
	m.opens = m.signs // the key in use is the previous one as well
}

// rotationGoesOn has the owner replace the key of the links once more, when the
// replacement has been at both of its records, of which the app reads the latest
// versions. They held one and the same sealed value under the old key. The app has
// to find that they do so under the new one, and that it had come no further than
// its first write. Otherwise it drops the key that the links in everybody's
// mailbox are signed with.
func (m *keyedInstance) rotationGoesOn(old string) {
	m.t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
		left := openedIn(m.t, m.ctx, m.db, old, `"MemoryNodes"`, `SELECT DISTINCT ON (id) row_to_json(r)::text FROM "MemoryNodes" r WHERE payload->>'name' LIKE $1 ORDER BY id, "createdAt" DESC`, keyedLinkKey+"%")
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			m.t.Fatalf("two minutes after the start the old key still opens\n%s", placesOf(left))
		}
	}
	if done := m.did("the rotation, once more")(deploycmd.EmailLinkKey(m.ctx, m.through(1), true)); done["status"] != "rotated" || done["dropped"] != nil {
		m.t.Fatalf("the rotation that was cut short goes on with the status %v, and drops a key: %v", done["status"], done["dropped"] != nil)
	}
	m.signs++
	m.keeps(m.apis[1], keyedLinkKey, "")
	m.linksOpen()
}

// comesToItsEnd waits until the replacement is done.
//
// By design that takes minutes. A value of the old key can be on its way for two
// of them, so the pass that ends the work begins two minutes after the start and
// after the last such value was found, and nobody works in between. Here no node
// has sealed with the old key since the start, so nothing is on its way. The test
// writes into the replacement's own row that a pass under way began two minutes
// after everything that it can find, and that the rest after one is over. So the
// time never keeps a pass from being the last one: what it has found has to. The
// test changes no other row by hand.
func (m *keyedInstance) comesToItsEnd(ticket string) masterkey.Status {
	m.t.Helper()
	for deadline := time.Now().Add(5 * time.Minute); ; {
		is := m.asks(ticket)
		if is.State == "done" {
			// The first pass finds something. Only a later one can find that nothing is left.
			if is.Pass < 2 {
				m.t.Errorf("it came to its end in pass %d, and none has looked at what that one left", is.Pass)
			}
			return is
		}
		// Something can hold it for a while: a row that an app has in its hands.
		if is.State != "running" && is.State != "held" || time.Now().After(deadline) {
			m.t.Fatalf("the state is %s, held by %v, in pass %d, with %d values sealed again", is.State, is.HeldBy, is.Pass, is.SealedAgain)
		}
		for range 20 { // so often, because a pass over so small an instance takes less than a second
			m.changes(`UPDATE master_key_replacement SET pass_started_at = clock_timestamp() + interval '3 minutes'
				WHERE finished_at IS NULL AND position_table IS NOT NULL AND pass_started_at < clock_timestamp() + interval '2 minutes'`)
			m.changes(`UPDATE master_key_replacement SET lease_until = clock_timestamp()
				WHERE finished_at IS NULL AND position_table IS NULL AND lease_until > clock_timestamp()`)
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// connectsAnAssistant has the owner connect an assistant, and opens its door.
func (m *keyedInstance) connectsAnAssistant() *doorClient {
	m.t.Helper()
	access, _ := connectAssistant(m.t, m.ctx, m.owner[0])
	return openDoor(m.t, m.ctx, access)
}

// toldTheSame fails unless the owner's assistant is told what the page says,
// where it is told anything.
func (m *keyedInstance) toldTheSame(ticket string, assistant *doorClient) {
	m.t.Helper()
	var page struct{ MasterKey map[string]any }
	fromPage(m.t, m.ctx, "/master-key/state", fm{"ticket": ticket}, &page)
	var told struct {
		Rows []struct{ Fields map[string]any }
	}
	assistant.tell(m.t, m.ctx, "read_data", fm{"app": "cluster", "task": "masterKeyReplacement.read"}, &told)
	if len(told.Rows) != 1 || told.Rows[0].Fields["state"] != "done" {
		m.t.Fatalf("the assistant is told %+v, want that it is done", told.Rows)
	}
	for field, value := range told.Rows[0].Fields {
		if !reflect.DeepEqual(value, page.MasterKey[field]) {
			m.t.Errorf("the assistant is told %v as %s, and the page says %v", value, field, page.MasterKey[field])
		}
	}
}

// namesAll fails unless the instance names every credential that the test has
// found under the old key, and counts every other record and row.
func (m *keyedInstance) namesAll(is masterkey.Status, under []opened) {
	m.t.Helper()
	var named []masterkey.Credential
	counted := map[string]int64{}
	seen := map[[2]string]bool{}
	for _, value := range under {
		if strings.HasPrefix(value.table, "_timescaledb_") {
			continue // a part of a table that is there as a whole too
		}
		kind, record := value.table, value.json
		if concept, _ := value.row["concept"].(string); concept != "" {
			kind, record = concept, fmt.Sprint(value.row["id"])
		}
		if seen[[2]string{kind, record}] {
			continue // another version of it
		}
		seen[[2]string{kind, record}] = true
		if kind == "v1:platform:globalSecret" || kind == "v1:pipelines:sourceCredential" {
			named = append(named, masterkey.Credential{Kind: kind, Name: value.record()})
		} else {
			counted[kind]++
		}
	}
	slices.SortFunc(named, func(a, b masterkey.Credential) int { return strings.Compare(a.Kind+a.Name, b.Kind+b.Name) })
	slices.SortFunc(is.Credentials, func(a, b masterkey.Credential) int { return strings.Compare(a.Kind+a.Name, b.Kind+b.Name) })
	told := map[string]int64{}
	for _, one := range is.Counted {
		told[one.Kind] = one.Records
	}
	if !slices.Equal(is.Credentials, named) || !reflect.DeepEqual(told, counted) {
		m.t.Fatalf("the instance names %v and counts %v; under the old key stood %v and %v", is.Credentials, told, named, counted)
	}
}

// lostNothing fails unless a key opens each of these values where it stood, and
// it says what it said.
func (m *keyedInstance) lostNothing(values []opened, key string) {
	m.t.Helper()
	now := map[string]bool{}
	for _, value := range openedBy(m.t, m.ctx, m.db, key) {
		now[value.place()] = true
	}
	var lost []opened
	for _, value := range values {
		if !now[value.place()] {
			lost = append(lost, value)
		}
	}
	if len(lost) > 0 {
		m.t.Fatalf("the new key does not open %d of the %d values that stood under the old one:\n%s", len(lost), len(values), placesOf(lost))
	}
}

// comesBack writes rows of a backup over those that are there, and fails unless
// the old key opens what is in them again. The instance's own command says so
// too.
func (m *keyedInstance) comesBack(backup []opened, old string) {
	m.t.Helper()
	tables := map[string]bool{}
	for _, row := range backup {
		if strings.HasPrefix(row.table, "_timescaledb_") {
			continue // a part of a table that is there as a whole too
		}
		over := `(id, "createdAt") DO UPDATE SET payload = excluded.payload`
		if row.table == "deployables_review_invitations" {
			over = `(account_id, site_id, store_id, line_digest) DO UPDATE SET envelope = excluded.envelope`
		}
		m.changes(`INSERT INTO `+row.table+` SELECT * FROM jsonb_populate_record(NULL::`+row.table+`, $1::jsonb) ON CONFLICT `+over, row.json)
		tables[row.table] = true
	}
	if again := openedBy(m.t, m.ctx, m.db, old); len(again) != len(backup) {
		m.t.Fatalf("of the %d values of the backup the old key opens %d", len(backup), len(again))
	}
	m.checkSays(1, tables)
}

// checkSays runs the instance's own look for what the second key still opens. It
// fails unless that ends with a status, and names these tables.
func (m *keyedInstance) checkSays(want int, tables ...map[string]bool) {
	m.t.Helper()
	printed, status := m.apis[0].run(m.t, m.ctx, "master-key", "check")
	if status != want {
		m.t.Fatalf("master-key check ended with %d, want %d: %s", status, want, printed)
	}
	for _, all := range tables {
		for table := range all {
			if !bytes.Contains(printed, []byte("  "+table+": ")) {
				m.t.Fatalf("master-key check does not name %s: %s", table, printed)
			}
		}
	}
}
