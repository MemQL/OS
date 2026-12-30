//go:build live

package live

// lost_passkey_live_test.go -- somebody removes a passkey that they no longer have, and the
// Instance Owner removes one of somebody else's. Then the Instance Owner loses their only
// passkey and comes back in with their recovery key. The day that the key waits passes when the
// test says so: it moves back the times that are stored of the key and of the passkeys.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/uptrace/bun/driver/pgdriver"
)

// passkeysPage is what the page at /passkeys gets from the sign-in node.
type passkeysPage struct {
	Ticket           string
	AnybodysPasskeys bool
	Passkeys         []struct {
		ID, Person string
		Touched    bool
	}
}

// touchedAt is what a sign-in node answers when somebody touched their passkey, for a page or
// for a program that signs them in.
func touchedAt(t *testing.T, ctx context.Context, node string, p *livePerson, asked fm) shellAnswer {
	t.Helper()
	page := pageRequest{method: http.MethodPost, address: node, host: identityHost, path: "/auth/webauthn/login/begin", origin: liveOrigin, body: asked}
	var begun struct {
		ChallengeID    string
		RequestOptions struct{ PublicKey struct{ Challenge string } }
	}
	if answer := page.send(t, ctx); answer.status != http.StatusOK || json.Unmarshal(answer.body, &begun) != nil {
		t.Fatalf("%s: %s", page.path, said(answer))
	}
	page.path, page.body = "/auth/webauthn/login/finish", fm{"challengeId": begun.ChallengeID,
		"credential": p.passkey.assert(t, begun.RequestOptions.PublicKey.Challenge, p.handle)}
	return page.send(t, ctx)
}

func TestLostPasskeyLive(t *testing.T) { eachWay(t, testLostPasskeyLive) }

func testLostPasskeyLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	key, master := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(master)
	acs := &endToEndACS{key: key, next: http.DefaultTransport}
	http.DefaultTransport = acs
	t.Cleanup(func() { http.DefaultTransport = acs.next })
	dsn := dbtest.EmptyDatabase(t, "a lost passkey")
	for name, value := range map[string]string{"MEMQL_DATABASE_DSN": dsn, "MEMQL_FILE_STORAGE_DIR": t.TempDir(), "MEMQL_DOMAIN": "example.test",
		"MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS": shellOrigin, secret.EnvMasterKey: hex.EncodeToString(master)} {
		t.Setenv(name, value)
	}
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	t.Cleanup(func() { _ = db.Close() })

	// An instance with two owners and two sign-in nodes, one of which sends emails.
	_, first, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+first)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, first)
	owner.connect(t, ctx, api)
	const endpoint = "https://" + liveACSHost
	owner.mustRows(t, ctx, "emailSetConnection", call(t, "builtin emailSetConnection", fm{"endpoint": endpoint, "accessKey": base64.StdEncoding.EncodeToString(key)}))
	developer := enrol(t, ctx, first, owner, "developer")
	second := separateOwnerRoles(t, ctx, endpoint)
	nodes := []string{first, second}
	// letter waits for one to an address with these words in it, and gives its text.
	letter := func(address, words string) string {
		t.Helper()
		for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			for _, mail := range acs.sent(address) {
				if strings.Contains(mail.Subject+"\n"+mail.Text, words) {
					return mail.Text
				}
			}
		}
		t.Fatalf("no letter to %s says %q", address, words)
		return ""
	}
	// comesIn signs somebody in with their passkey, and connects them.
	comesIn := func(p *livePerson, node string) {
		t.Helper()
		p.signIn(t, ctx, node, "live")
		p.connect(t, ctx, api)
	}
	comesIn(owner, second)
	next := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if auth.PlacesDecide() { // where there is one Owner, a member is there beside them
		next = enrolAs(t, ctx, second, owner, "next-one", "user")
	} else {
		handOver(t, ctx, second, owner, next, "next@example.test", "Next Owner", func() string { return letter("next@example.test", "You are invited") })
	}
	comesIn(next, second)
	comesIn(owner, second)

	// isOver requires that nothing of somebody's opens anything more, at any node: neither their
	// passkey, nor what renews their sign-in, nor the sign-in itself.
	isOver := func(what string, p *livePerson) {
		t.Helper()
		for _, node := range nodes {
			if a := touchedAt(t, ctx, node, p, fm{"clientId": liveClient, "redirectUri": liveRedirect, "state": "live", "codeChallenge": strings.Repeat("c", 43),
				"codeChallengeMethod": "S256"}); a.status != http.StatusUnauthorized || !strings.Contains(string(a.body), `"assertion_rejected"`) {
				t.Errorf("%s: the passkey is answered %s", what, said(a))
			}
			form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {p.refresh}, "client_id": {liveClient}}
			renewal, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+node+"/oauth/token", strings.NewReader(form.Encode()))
			renewal.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if status, _ := send(t, liveOrigin, renewal); status == http.StatusOK {
				t.Errorf("%s: the sign-in made with it is renewed", what)
			}
		}
		if conn, err := client.Connect(ctx, client.ConnectConfig{Endpoint: api, Token: p.token}); err == nil {
			conn.Close()
			t.Errorf("%s: the sign-in made with it still connects", what)
		}
	}

	// 1. Somebody has two passkeys. With the one that they still have they remove the other.
	page := func(a shellAnswer) (shown passkeysPage) {
		t.Helper()
		if a.status != http.StatusOK || json.Unmarshal(a.body, &shown) != nil {
			t.Fatalf("the page of the passkeys: %s", said(a))
		}
		connectionSecret("ticket", shown.Ticket)
		return shown
	}
	asks := func(node, path string, body fm) shellAnswer {
		t.Helper()
		return pageRequest{method: http.MethodPost, address: node, host: identityHost, path: path, origin: liveOrigin, body: body}.send(t, ctx)
	}
	kept := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if status, _ := kept.register(t, second, "Bearer "+developer.token); status != http.StatusOK {
		t.Fatalf("somebody signed in adds another passkey: %d", status)
	}
	comesIn(kept, first)
	shown := page(touchedAt(t, ctx, first, kept, fm{"purpose": "passkeys"}))
	if len(shown.Passkeys) != 2 || shown.AnybodysPasskeys {
		t.Fatalf("a developer with two passkeys sees %d, and anybody's: %v", len(shown.Passkeys), shown.AnybodysPasskeys)
	}
	lost := shown.Passkeys[0]
	if lost.Touched {
		lost = shown.Passkeys[1]
	}
	if left := page(asks(first, "/passkeys/remove", fm{"ticket": shown.Ticket, "passkeyId": lost.ID})); len(left.Passkeys) != 1 || !left.Passkeys[0].Touched {
		t.Errorf("after one is removed %d are left", len(left.Passkeys))
	}
	isOver("a passkey that its person removed", developer)
	comesIn(kept, second)

	// The Instance Owner removes one of somebody else's, and nobody besides does.
	const theirs = "developer@example.test"
	if a := asks(second, "/passkeys/find", fm{"ticket": page(touchedAt(t, ctx, second, next, fm{"purpose": "passkeys"})).Ticket, "address": theirs}); a.status != http.StatusForbidden {
		t.Errorf("the Organization Owner looks for the passkeys of somebody else: %s", said(a))
	}
	shown = page(touchedAt(t, ctx, second, owner, fm{"purpose": "passkeys"}))
	found := page(asks(second, "/passkeys/find", fm{"ticket": shown.Ticket, "address": theirs}))
	if len(found.Passkeys) != 1 || found.Passkeys[0].Person == "" {
		t.Fatalf("the Instance Owner finds %d passkeys of the developer", len(found.Passkeys))
	}
	if left := page(asks(second, "/passkeys/remove", fm{"ticket": shown.Ticket, "address": theirs, "passkeyId": found.Passkeys[0].ID})); len(left.Passkeys) != 0 {
		t.Errorf("after the last one is removed %d are left", len(left.Passkeys))
	}
	isOver("a passkey that the Instance Owner removed", kept)

	// 2. The Instance Owner reads that they have no recovery key, until they fetch one.
	who := func(p *livePerson) any {
		t.Helper()
		return p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"]
	}
	instanceOwner := who(owner)
	news := func(p *livePerson) map[string]any {
		t.Helper()
		said, _ := p.mustRows(t, ctx, "myAccounts", call(t, "builtin myAccounts", nil))[0]["recoveryKey"].(map[string]any)
		return said
	}
	hasNone := func(p *livePerson) {
		t.Helper()
		if got := news(p); !reflect.DeepEqual(got, fm{"missing": true}) {
			t.Errorf("an Instance Owner who has no recovery key reads %v", got)
		}
	}
	fetches := func(p *livePerson) (string, error) {
		reply, err := p.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "a recovery key", Request: &memqlv1.IdentityAdminMsg_RotateRecoveryKey{RotateRecoveryKey: &memqlv1.RotateRecoveryKeyRequest{}}}}})
		return reply.GetIdentityAdminResult().GetRecoveryKey(), err
	}
	hasNone(owner)
	recovery, err := fetches(owner)
	if err != nil || recovery == "" {
		t.Fatalf("the Instance Owner gets no recovery key: %v", err)
	}
	connectionSecret("recovery key", recovery)
	if got := news(owner); got != nil {
		t.Errorf("an Instance Owner who has just fetched a recovery key reads %v", got)
	}

	// They come in by email once, which verifies their address, and turn those emails off again.
	signsInWith := func(policy string) {
		t.Helper()
		reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_SetSignInPolicy{
			SetSignInPolicy: &memqlv1.SetSignInPolicyMsg{RequestId: "sign in with " + policy, Policy: policy}}})
		if err != nil || !reply.GetSetSignInPolicyResult().GetSuccess() {
			t.Fatalf("the Instance Owner signs in with %s: %v %v", policy, reply.GetSetSignInPolicyResult(), err)
		}
	}
	signsInWith("any")
	browser := func(path string, session []*http.Cookie, body any) (shellAnswer, []*http.Cookie) {
		t.Helper()
		a := pageRequest{method: http.MethodPost, address: second, host: identityHost, path: path, origin: shellOrigin, cookies: session, body: body}.send(t, ctx)
		return a, (&http.Response{Header: a.header}).Cookies()
	}
	_, asked := browser("/auth/email/request", nil, fm{"email": "owner@example.test", "path": "/"})
	_, link, _ := strings.Cut(letter("owner@example.test", "#signin="), "#signin=")
	token, _, _ := strings.Cut(link, "\n")
	connectionSecret("letter's token", token)
	_, session := browser("/auth/email/complete", asked, fm{"token": token})
	renewed, session := browser("/auth/refresh", session, nil)
	if renewed.status != http.StatusOK {
		t.Fatalf("the letter signs the Instance Owner in: %s", said(renewed))
	}
	signsInWith("passkey_only")

	// Their passkey is on record, so the key opens nothing for a day, which is one and the same
	// at each node. Both owners hear of it.
	waits := func(node string) (opens, calledOff time.Time) {
		t.Helper()
		// Where places decide the day begins once the letter about it is out.
		for until := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			status, body := post(t, node, liveOrigin, "/auth/webauthn/register/begin", "Recovery "+recovery, map[string]string{})
			var answer struct {
				ErrorCode, OpensAt, CalledOffAt string
				LetterOwed                      bool
			}
			if json.Unmarshal(body, &answer) != nil || status != http.StatusForbidden || answer.ErrorCode != "recovery_waits" {
				t.Fatalf("the recovery key is answered %d %q", status, answer.ErrorCode)
			}
			if answer.LetterOwed && auth.PlacesDecide() && time.Now().Before(until) {
				continue
			}
			opens, err := time.Parse(time.RFC3339, answer.OpensAt)
			if err != nil {
				t.Fatalf("the recovery key opens at %q, its letter is owed: %t", answer.OpensAt, answer.LetterOwed)
			}
			if answer.CalledOffAt != "" {
				if calledOff, err = time.Parse(time.RFC3339, answer.CalledOffAt); err != nil {
					t.Fatal(err)
				}
			}
			return opens, calledOff
		}
	}
	opens, _ := waits(second)
	if left := time.Until(opens); left < 23*time.Hour+55*time.Minute || left > 24*time.Hour+time.Minute {
		t.Errorf("the key opens in %s", left)
	}
	if again, calledOff := waits(first); !again.Equal(opens) || !calledOff.IsZero() {
		t.Errorf("the key opens at %s at one node and at %s at the other, called off at %s", opens, again, calledOff)
	}
	letter("owner@example.test", "Somebody used your recovery key\n")
	if !auth.PlacesDecide() {
		letter("next@example.test", "Somebody used the recovery key of the Instance Owner\n")
	}
	for own, p := range map[bool]*livePerson{true: owner, false: next} {
		got := news(p)
		if auth.PlacesDecide() && p == next {
			if got != nil {
				t.Errorf("while the key waits a member reads %v", got)
			}
			continue
		}
		at, _ := got["opensAt"].(string)
		if told, err := time.Parse(time.RFC3339, at); err != nil || told.Sub(opens).Abs() > time.Second || got["own"] != own || got["owns"] != "instance" {
			t.Errorf("while the key waits an owner reads %v; it is their own: %v", got, own)
		}
	}

	// A sign-in with the passkey calls it off. Whoever brings the key again waits another day.
	comesIn(owner, first)
	if got := news(next); got != nil {
		t.Errorf("after it was called off the Organization Owner reads %v", got)
	}
	if again, calledOff := waits(second); again.Before(opens) || calledOff.IsZero() {
		t.Errorf("after it was called off, at %s, the key opens at %s and not a day later", calledOff, again)
	}
	passes := func(span time.Duration) {
		t.Helper()
		for _, at := range []string{"askedAt", "opensAt", "lastUsedAt"} {
			if _, err := db.ExecContext(ctx, `UPDATE "MemoryNodes" SET payload = jsonb_set(payload, ARRAY['credentials', $1], to_jsonb(to_char(
				((payload->'credentials'->>$1)::timestamptz - make_interval(secs => $2)) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')))
				WHERE concept = 'v1:identity:identity' AND payload->'credentials'->>$1 <> ''`, at, span.Seconds()); err != nil {
				t.Fatal(err)
			}
		}
	}
	passes(23*time.Hour + 55*time.Minute)
	waits(first)
	passes(6 * time.Minute)

	// The day is over, and nobody came in. The key adds a passkey, and all from before is over:
	// the lost passkey, and every sign-in, by email too.
	back := &livePerson{passkey: newPasskey(t, liveOrigin)}
	if status, body := back.register(t, first, "Recovery "+recovery); status != http.StatusOK {
		t.Fatalf("after its day the recovery key is answered %d %s", status, body)
	}
	isOver("the lost passkey", owner)
	if a, _ := browser("/auth/refresh", session, nil); a.status == http.StatusOK {
		t.Error("the sign-in by email goes on after the recovery")
	}
	if another, err := fetches(owner); err == nil && another != "" {
		t.Error("a connection from before the recovery still changes who can sign in")
	}
	if status, body := post(t, second, liveOrigin, "/auth/webauthn/register/begin", "Recovery "+recovery, map[string]string{}); status != http.StatusConflict ||
		!strings.Contains(string(body), `"recovery_already_redeemed"`) {
		t.Errorf("a recovery key that was used is answered %d", status)
	}
	comesIn(back, second)
	if got := who(back); got != instanceOwner {
		t.Errorf("the recovery key signs %v in, and not the Instance Owner", got)
	}
	hasNone(back)

	var steps string
	if err := db.QueryRowContext(ctx, `SELECT string_agg(payload->>'action', ' ' ORDER BY "createdAt") FROM "MemoryNodes" WHERE concept = 'v1:identity:auditEvent'
		AND payload->>'action' IN ('passkey_removed', 'recovery_key_rotated', 'recovery_key_asked', 'recovery_key_called_off', 'recovery_key_used')`).Scan(&steps); err != nil {
		t.Fatal(err)
	}
	if want := "passkey_removed passkey_removed recovery_key_rotated recovery_key_asked recovery_key_called_off recovery_key_asked recovery_key_used"; steps != want {
		t.Errorf("the audit log has %s, want %s", steps, want)
	}
	nothingLogged(t, nodeLogPaths(t)...)
}
