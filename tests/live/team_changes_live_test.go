//go:build live

package live

// team_changes_live_test.go -- people come and go: whom a Manager brought in, who is kept, who is
// brought back, who leaves, and what is left of somebody after thirty days.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/secret"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/OS/email"
)

// foretold requires that whoever is about to remove somebody reads that these things go on or end,
// each as "app kind name", and answers the check.
func foretold(t *testing.T, ctx context.Context, by *livePerson, id string, things ...string) map[string]any {
	t.Helper()
	is := by.mustRows(t, ctx, "teamRemoveCheck", call(t, "builtin teamRemoveCheck", fm{"id": id}))[0]
	if is["ok"] != true {
		t.Fatalf("removing %s is refused: %v %v", id, is["code"], is["message"])
	}
	var told []string
	goesOn, _ := is["goesOn"].([]any)
	for _, one := range goesOn {
		one := one.(map[string]any)
		told = append(told, fmt.Sprint(one["app"], " ", one["kind"], " ", one["name"]))
		if says, _ := one["says"].(string); says == "" {
			t.Errorf("nobody reads what becomes of %v", one)
		}
	}
	slices.Sort(told)
	if slices.Sort(things); !slices.Equal(told, things) {
		t.Errorf("before %s is removed one reads of %q, want %q", id, told, things)
	}
	return is
}

// takenOff has somebody removed from the team.
func takenOff(t *testing.T, ctx context.Context, by *livePerson, id string, things ...string) {
	t.Helper()
	is := foretold(t, ctx, by, id, things...)
	if done := by.mustRows(t, ctx, "teamRemove", call(t, "builtin teamRemove", fm{"id": id, "revision": is["revision"]}))[0]; done["ok"] != true {
		t.Fatalf("removing %s: %v", id, done)
	}
}

// onThePage takes a step of a page of the instance's own that needs a touch: it is shown first,
// with a revision where it has one, and then confirmed with the person's passkey.
func (p *livePerson) onThePage(t *testing.T, ctx context.Context, hosted, path string, request fm) (shown map[string]any) {
	t.Helper()
	send := func() (answer map[string]any) {
		t.Helper()
		a := pageRequest{method: http.MethodPost, address: hosted, host: identityHost, path: path, origin: shellOrigin, authorization: "Bearer " + p.token, body: request}.send(t, ctx)
		if a.status != http.StatusOK {
			t.Fatalf("%s: %s", path, said(a))
		}
		mustJSON(t, a.body, &answer)
		return answer
	}
	shown = send()
	request["revision"] = shown["revision"]
	asked := shown
	if asked["challenge"] == nil {
		asked = send()
	}
	options, _ := asked["options"].(map[string]any)
	key, _ := options["publicKey"].(map[string]any)
	request["challenge"] = asked["challenge"]
	p.passkey.origin, p.passkey.rp = shellOrigin, identityHost
	request["credential"] = p.passkey.assert(t, fmt.Sprint(key["challenge"]), p.handle)
	send()
	p.passkey.origin, p.passkey.rp = liveOrigin, ""
	return shown
}

// asksForAKey has the Owner fetch their recovery key.
func asksForAKey(t *testing.T, ctx context.Context, owner *livePerson) string {
	t.Helper()
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
		RequestId: "a recovery key", Request: &memqlv1.IdentityAdminMsg_RotateRecoveryKey{RotateRecoveryKey: &memqlv1.RotateRecoveryKeyRequest{}}}}})
	key := reply.GetIdentityAdminResult().GetRecoveryKey()
	if err != nil || key == "" {
		t.Fatalf("the Owner gets no recovery key: %v", err)
	}
	connectionSecret("recovery key", key)
	return key
}

func namesIn(roles any) (names []string) {
	list, _ := roles.([]any)
	for _, one := range list {
		names = append(names, fmt.Sprint(one.(map[string]any)["name"]))
	}
	return names
}

func TestPeopleComeAndGoLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	t.Cleanup(auth.SetPlacesDecide(true))
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	dsn, files := dbtest.EmptyDatabase(t, "people come and go"), t.TempDir()
	for name, value := range map[string]string{auth.PlacesEnv: "on", "MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": files, "MEMQL_DOMAIN": "example.test", "MEMQL_FLEET": "on",
		"MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin, secret.EnvMasterKey: hex.EncodeToString(master)} {
		t.Setenv(name, value)
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = db.Close() })
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	node, first, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+first)
	_, web, api := startSourceTestNode(t, ctx, "bff")
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	owner := claimOwner(t, ctx, first)
	owner.connect(t, ctx, api)
	const endpoint, bearer, topic = "https://" + liveACSHost, "live-letters-bearer-0123456789abcdefghijk",
		"/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/live/providers/Microsoft.Communication/CommunicationServices/live"
	asks := func(p *livePerson, what string, args fm) map[string]any {
		t.Helper()
		return p.mustRows(t, ctx, what, call(t, "builtin "+what, args))[0]
	}
	asks(owner, "emailSetConnection", fm{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)})
	asks(owner, "emailSetFeedbackReceiver", fm{"accountId": "self", "secret": bearer, "subscription": "live-letters", "topic": topic})
	manager := enrol(t, ctx, first, owner, "developer")
	manager.connect(t, ctx, api)
	people := map[string]*livePerson{}
	for id, by := range map[string]*livePerson{"ana": manager, "ben": manager, "cleo": owner, "dan": owner} {
		people[id] = enrolAs(t, ctx, first, by, id, "user")
		people[id].connect(t, ctx, api)
	}
	// Her name is no part of her id, since the name stays.
	exec(`UPDATE "MemoryNodes" SET payload = payload || '{"displayName": "Kim Example"}' WHERE id = 'v1:identity:user:cleo'`)
	node.Engine().InvalidateCacheForConcept("v1:identity:user")
	hosted := separateOwnerRoles(t, ctx, endpoint)

	// on are the people on the team, for the Owner.
	on := func() (ids []string) {
		t.Helper()
		all, _ := asks(owner, "peopleList", nil)["people"].([]any)
		for _, one := range all {
			if id := fmt.Sprint(one.(map[string]any)["id"]); people[id] != nil {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	}
	is := func(when string, want ...string) {
		t.Helper()
		if got := on(); !slices.Equal(got, want) {
			t.Errorf("%s the team has %v, want %v", when, got, want)
		}
	}
	is("at first", "ana", "ben", "cleo", "dan")
	hasManager := func(want bool) {
		t.Helper()
		if got := asks(owner, "ownerFirstLook", nil)["manager"]; got != want {
			t.Errorf("the team has a Manager: %v, want %v", got, want)
		}
	}
	hasManager(true)
	if ana := asks(people["ana"], "teamMine", nil); ana["place"] != "member" || len(ana["roles"].([]any)) != 1 || fmt.Sprint(ana["passkeys"]) != "1" || ana["offer"] != nil {
		t.Errorf("Ana reads of herself: %v", ana)
	}
	mine := func() map[string]any { t.Helper(); return asks(owner, "teamMine", nil) }
	if is := mine(); is["place"] != "owner" || is["offer"] != nil || !reflect.DeepEqual(is["recoveryKey"], map[string]any{"missing": true}) {
		t.Errorf("the Owner reads of themselves: %v", is)
	}

	// The Owner removes the Manager without a word about the two whom they brought in, and keeps one
	// of them afterwards.
	if kept, err := manager.queries.ExecuteNamed(ctx, "teamKeep", call(t, "builtin teamKeep", fm{"people": []string{"ana"}})); err == nil && kept.Rows()[0]["ok"] != false {
		t.Errorf("a Manager keeps somebody: %v", kept.Rows())
	}
	shown := owner.onThePage(t, ctx, hosted, "/auth/manager", fm{"action": "end", "remove": true})
	if brought, _ := shown["broughtIn"].([]any); len(brought) != 2 {
		t.Errorf("before the Manager is removed the Owner reads of %v", shown["broughtIn"])
	}
	hasManager(false)
	owner.onThePage(t, ctx, hosted, "/auth/manager", fm{"action": "invite", "email": "dan@example.test"})
	if offer, _ := mine()["offer"].(map[string]any); offer["email"] != "dan@example.test" || offer["name"] != "dan" || offer["until"] == "" {
		t.Errorf("of the open invitation the Owner reads %v", offer)
	}
	if a := (pageRequest{method: http.MethodPost, address: hosted, host: identityHost, path: "/auth/manager", origin: shellOrigin, authorization: "Bearer " + owner.token, body: fm{"action": "withdraw"}}).send(t, ctx); a.status != http.StatusOK || mine()["offer"] != nil {
		t.Errorf("the invitation is taken back: %s", said(a))
	}
	leaving := func() (ids []string) {
		t.Helper()
		all, _ := asks(owner, "teamRemoved", nil)["leaving"].([]any)
		for _, one := range all {
			one := one.(map[string]any)
			ids = append(ids, fmt.Sprint(one["id"]))
			at, err := time.Parse(time.RFC3339, fmt.Sprint(one["leavesAt"]))
			if left := time.Until(at); err != nil || left < 167*time.Hour || left > 169*time.Hour || one["mayKeep"] != true || one["broughtInBy"] != "developer" {
				t.Errorf("somebody goes with their Manager like this: %v", one)
			}
		}
		slices.Sort(ids)
		return ids
	}
	if got := leaving(); !slices.Equal(got, []string{"ana", "ben"}) {
		t.Errorf("%v go with their Manager", got)
	}
	if kept := asks(owner, "teamKeep", fm{"people": []string{"ana"}}); kept["ok"] != true {
		t.Errorf("the Owner keeps Ana: %v", kept)
	}
	if got := leaving(); !slices.Equal(got, []string{"ben"}) {
		t.Errorf("%v go with their Manager, and Ana was kept", got)
	}
	goes := func(want int) {
		t.Helper()
		if removed, err := node.Engine().RemoveWhoeverIsDue(ctx); err != nil || removed != want {
			t.Errorf("%d went with their Manager, want %d: %v", removed, want, err)
		}
	}
	goes(0)
	is("within the seven days", "ana", "ben", "cleo", "dan")
	exec(`UPDATE "MemoryNodes" SET payload = jsonb_set(payload, '{leavesAt}', to_jsonb(to_char(now() - interval '1 minute', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')))
		WHERE concept = 'v1:identity:user' AND id = 'v1:identity:user:ben' AND payload->>'leavesAt' <> ''`)
	node.Engine().InvalidateCacheForConcept("v1:identity:user")
	goes(1)
	is("after the seven days", "ana", "cleo", "dan")

	// Somebody is removed and brought back with a role. They have that role again and nothing else:
	// not what they had beside it, and no passkey, sign-in or connection of before.
	mayToo(t, ctx, owner, "dan", "fleet/add")
	takenOff(t, ctx, owner, "dan")
	is("without Dan", "ana", "cleo")
	oldSignIn := func(when string) {
		t.Helper()
		if status, _ := apiCall(t, ctx, web, people["dan"].token, "builtin teamMine()"); status != http.StatusUnauthorized {
			t.Errorf("%s a sign-in of before is answered %d", when, status)
		}
	}
	oldSignIn("without Dan")
	var gone map[string]any
	removed, _ := asks(owner, "teamRemoved", nil)["people"].([]any)
	for _, one := range removed {
		if one := one.(map[string]any); one["id"] == "dan" {
			gone = one
		}
	}
	if done := asks(owner, "teamBringBack", fm{"id": "dan", "roles": []string{"shipped-marketing"}, "revision": gone["revision"]}); done["ok"] != true {
		t.Fatalf("bringing Dan back: %v", done)
	}
	is("with Dan again", "ana", "cleo", "dan")
	oldSignIn("with Dan again")
	dan, held := asks(owner, "teamPerson", fm{"id": "dan"}), 0
	for _, app := range dan["apps"].([]any) {
		permissions, _ := app.(map[string]any)["permissions"].([]any)
		for _, one := range permissions {
			one := one.(map[string]any)
			if one["held"] == true {
				held++
			}
			if one["ticked"] == true {
				t.Errorf("Dan has %v again, beside his role", one["permission"])
			}
		}
	}
	if held == 0 || !slices.Equal(namesIn(dan["roles"]), []string{"Marketing"}) {
		t.Errorf("Dan has the roles %v again, and %d permissions", dan["roles"], held)
	}
	var works int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT DISTINCT ON (id) payload FROM "MemoryNodes" WHERE concept = 'v1:identity:identity' ORDER BY id, "createdAt" DESC) newest
		WHERE payload->>'active' = 'true' AND payload->>'userId' IN ('dan', 'v1:identity:user:dan')`).Scan(&works); err != nil || works != 0 {
		t.Errorf("%d keys of before let Dan in: %v", works, err)
	}
	browser := func(path string, session []*http.Cookie, body any) (shellAnswer, []*http.Cookie) {
		t.Helper()
		a := pageRequest{method: http.MethodPost, address: hosted, host: identityHost, path: path, origin: shellOrigin, cookies: session, body: body}.send(t, ctx)
		return a, (&http.Response{Header: a.header}).Cookies()
	}
	_, asked := browser("/auth/email/request", nil, fm{"email": "dan@example.test", "path": "/"})
	token := ""
	for until := time.Now().Add(12 * time.Second); token == "" && time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		for _, mail := range acs.sent("dan@example.test") {
			if _, link, has := strings.Cut(mail.Text, "#signin="); has {
				token, _, _ = strings.Cut(link, "\n")
			}
		}
	}
	connectionSecret("letter's token", token)
	_, session := browser("/auth/email/complete", asked, fm{"token": token})
	if in, _ := browser("/auth/refresh", session, nil); in.status != http.StatusOK {
		t.Errorf("a letter lets Dan in again: %s", said(in))
	}

	// Somebody leaves by themselves, with things of theirs in the tables of an app.
	mayToo(t, ctx, owner, "cleo", "fleet/add")
	pairMachine(t, ctx, people["cleo"], sites, "desk")
	hers := seedsOf(t, ctx, db, "cleo", files)
	goesOnOfHers := []string{"campaigns automation Paused", "deployables website cleo-site.example.test", "fleet computer 1 computer"}
	foretold(t, ctx, owner, "cleo", goesOnOfHers...)
	// An address of hers is in a setting, and a Manager can change it. It leaves what the setting
	// said earlier, too, when she is erased.
	setting := func(address string) {
		t.Helper()
		saved := asks(owner, "campaignSaveSender", fm{"senderIdentityId": "news", "accountId": "self", "address": address, "fromName": "News", "status": "active"})
		if saved["saved"] != true {
			t.Fatalf("saving a sender: %v", saved)
		}
	}
	setting("cleo@example.test")
	if in := fmt.Sprint(foretold(t, ctx, owner, "cleo", goesOnOfHers...)["namedIn"]); in != "[map[id:News kind:campaigns]]" {
		t.Errorf("before Cleo is removed one reads that her address is in %s", in)
	}
	setting("news@example.test")
	left := people["cleo"].onThePage(t, ctx, hosted, "/auth/leave", fm{})
	if goesOn, _ := left["goesOn"].([]any); len(goesOn) != len(goesOnOfHers) {
		t.Errorf("before Cleo leaves she reads of %v", left["goesOn"])
	}
	is("without Cleo", "ana", "dan")

	// All that is stored of her is there before, so that the look afterwards proves something.
	had := whereNamed(t, ctx, db, "cleo", "cleo@example.test")
	for _, place := range append(hers.goes, hers.stays...) {
		if !slices.Contains(had, place) {
			t.Errorf("before Cleo is erased nothing of her is in %s", place)
		}
	}
	erased := func(want int) {
		t.Helper()
		if erased, err := node.Engine().EraseWhoeverIsDue(ctx); err != nil || erased != want {
			t.Errorf("%d were erased, want %d: %v", erased, want, err)
		}
	}
	erased(0)
	// Thirty-one days go by, for the record of Cleo.
	exec(`WITH old AS (DELETE FROM "MemoryNodes" WHERE id = 'v1:identity:user:cleo' RETURNING *)
		INSERT INTO "MemoryNodes" SELECT (jsonb_populate_record(NULL::"MemoryNodes", to_jsonb(old) || jsonb_build_object('createdAt', "createdAt" - interval '31 days', 'payload', CASE
			WHEN coalesce(payload->>'removedAt', '') = '' THEN payload
			ELSE jsonb_set(payload, '{removedAt}', to_jsonb(to_char(((payload->>'removedAt')::timestamptz - interval '31 days') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'))) END))).* FROM old`)
	node.Engine().InvalidateCacheForConcept("v1:identity:user")
	erased(1)
	for _, place := range whereNamed(t, ctx, db, "cleo", "cleo@example.test") {
		if mayStay(place) == "" {
			t.Errorf("after the thirty days Cleo is still in %s", place)
		}
	}
	if _, err := os.Stat(hers.file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file that Cleo uploaded: %v", err)
	}
	var name string
	if err := db.QueryRowContext(ctx, `SELECT payload->>'displayName' FROM "MemoryNodes" WHERE id = 'v1:identity:user:cleo'`).Scan(&name); err != nil || name != "Kim Example" {
		t.Errorf("of Cleo the name %q is left: %v", name, err)
	}

	// Somebody comes with the Owner's recovery key. The day begins with the letter about it, and
	// when that letter comes back the day is taken back.
	recovery := asksForAKey(t, ctx, owner)
	comes := func() (day string) {
		t.Helper()
		status, body := post(t, hosted, liveOrigin, "/auth/webauthn/register/begin", "Recovery "+recovery, map[string]string{})
		var answer struct{ ErrorCode, OpensAt string }
		if json.Unmarshal(body, &answer) != nil || status != http.StatusForbidden || answer.ErrorCode != "recovery_waits" {
			t.Fatalf("the recovery key is answered %d %q", status, answer.ErrorCode)
		}
		return answer.OpensAt
	}
	acs.mu.Lock()
	before := len(acs.operations)
	acs.mu.Unlock()
	for tries := 0; comes() == ""; tries++ {
		if tries == 5 {
			t.Fatal("the day of the recovery key does not begin")
		}
		time.Sleep(3 * time.Second)
	}
	acs.mu.Lock()
	letters := slices.Clone(acs.operations[before:])
	acs.mu.Unlock()
	if len(letters) == 0 {
		t.Fatal("no letter went out")
	}
	for _, letter := range letters {
		body, _ := json.Marshal([]map[string]any{{"id": "live-bounce", "topic": topic, "eventType": "Microsoft.Communication.EmailDeliveryReportReceived", "eventTime": time.Now().UTC(),
			"data": map[string]any{"sender": "login@example.test", "recipient": "owner@example.test", "messageId": letter, "status": "Bounced", "deliveryAttemptTimeStamp": time.Now().UTC()}}})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+sites+email.FeedbackPath, strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = strings.TrimPrefix(shellOrigin, "https://")
		for header, value := range map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + bearer, "X-Memql-Email-Account": "self",
			"Aeg-Subscription-Name": "live-letters", "Aeg-Event-Type": "Notification"} {
			req.Header.Set(header, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("the report of a bounce is answered %d", resp.StatusCode)
		}
	}
	log := func(p *livePerson) (all string) {
		t.Helper()
		for args := (fm{}); ; {
			page := asks(p, "teamLog", args)
			entries, _ := page["entries"].([]any)
			for _, one := range entries {
				one := one.(map[string]any)
				who := func(of string) any { is, _ := one[of].(map[string]any); return is["name"] }
				all += fmt.Sprintln(who("by"), one["says"], who("about"), one["details"], one["address"], one["from"])
			}
			if page["next"] == nil {
				return all
			}
			args = fm{"after": page["next"]}
		}
	}
	if all := log(owner); !strings.Contains(all, "The letter about a recovery key did not arrive") {
		t.Errorf("the letter came back, and the log says\n%s", all)
	}
	if day := comes(); day != "" {
		t.Errorf("the letter came back, and the key still opens at %s", day)
	}

	// The log has all of it, in words. A Manager reads it without what is the Owner's alone.
	standsAs(t, "ana", "manager")
	people["ana"].signIn(t, ctx, first, "ana")
	people["ana"].connect(t, ctx, api)
	for who, p := range map[string]*livePerson{"the Owner": owner, "the Manager": people["ana"]} {
		all := log(p)
		for _, words := range []string{"Took somebody off the team", "Kept somebody on the team", "Brought somebody back dan", "Kim Example Left the team", "The data of somebody was erased Kim Example", "Signed in"} {
			if !strings.Contains(all, words) {
				t.Errorf("%s does not read %q in\n%s", who, words, all)
			}
		}
		for _, words := range []string{"owner@example.test", "recovery key", "127.0.0.1"} {
			if has := strings.Contains(all, words); has != (p == owner) {
				t.Errorf("%s reads %q: %t, in\n%s", who, words, has, all)
			}
		}
	}
	if _, err := people["dan"].queries.ExecuteNamed(ctx, "teamLog", call(t, "builtin teamLog", nil)); err == nil {
		t.Error("a member reads the log")
	}
}
