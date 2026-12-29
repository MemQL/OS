//go:build live

package live

// site_settings_live_test.go -- the cases of site_settings_cases_test.go, live.
//
// `make test-live` starts a fresh PostgreSQL and the sign-in and API nodes
// built here, and runs this file against them from outside: every person is
// claimed or enrolled over the sign-in node's HTTP routes with a software
// passkey, and every read and change goes through the engine's Go SDK.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/sdk/go/client"
	"github.com/MemQL/OS/interface/response"
)

const (
	liveOrigin   = "https://identity.test"
	liveRedirect = "http://127.0.0.1:7421/callback"
	liveClient   = "example-client"
)

var engineReference = regexp.MustCompile(`^ERR-[0-9a-f]{32}$`)

func TestSiteSettingsCasesLive(t *testing.T) {
	signIn, api, apiLog := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM"), os.Getenv("LIVE_API_LOG")
	if signIn == "" || api == "" || apiLog == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// The owner claims the instance; the owner then brings in the other two.
	people := map[string]*livePerson{"owner": instanceOwner(t, ctx, signIn)}
	people["owner"].connect(t, ctx, api)
	for _, role := range []string{"developer", "admin"} {
		people[role] = enrol(t, ctx, signIn, people["owner"], role)
		people[role].connect(t, ctx, api)
	}
	for role, p := range people {
		rows := p.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
		if len(rows) != 1 || rows[0]["role"] != role {
			t.Fatalf("%s reads itself as %v", role, rows)
		}
		p.id, _ = rows[0]["id"].(string)
	}

	t.Run("account brand kits", func(t *testing.T) {
		verifyBrandKits(t, ctx, people["owner"], people["developer"], people["admin"])
	})
	t.Run("brand assets", func(t *testing.T) {
		verifyBrandAssets(t, ctx, people["owner"], people["developer"], people["admin"])
	})
	t.Run("brand outputs", func(t *testing.T) {
		verifyBrandOutputs(t, ctx, people["owner"], people["developer"], people["admin"])
	})

	// Each site, created by its own creator in the instance's own account.
	run := fmt.Sprintf("%d", time.Now().UnixNano()%1e9)
	siteID := map[string]string{}
	for site, creator := range caseSites {
		siteID[site] = site + "-" + run
		people[creator].mustRows(t, ctx, "createSite", call(t, "mutation createSite", map[string]any{
			"siteId": siteID[site], "accountId": "self", "hostname": siteID[site] + ".example.test", "bundleRef": "blob://sites/" + siteID[site] + "/pending/"}))
		if _, err := people[creator].update(ctx, siteID[site], startSettings, false); err != nil {
			t.Fatalf("%s gives %s its starting settings: %v", creator, site, err)
		}
	}
	want := map[string]map[string]string{}
	for site := range caseSites {
		want[site] = startSettings
	}
	readBack := func(when string) {
		t.Helper()
		for reader, p := range people {
			for site, creator := range caseSites {
				rows := p.mustRows(t, ctx, "siteById", call(t, "query siteById", map[string]any{"siteId": siteID[site]}))
				if len(rows) != 1 {
					t.Fatalf("%s: %s reads %d rows of %s", when, reader, len(rows), site)
				}
				got := map[string]string{}
				settings, _ := rows[0]["sandboxSettings"].(map[string]any)
				for k, v := range settings {
					got[k], _ = v.(string)
				}
				if !maps.Equal(got, want[site]) {
					t.Errorf("%s: %s reads %s with settings %v, want %v", when, reader, site, got, want[site])
				}
				if owner, _ := rows[0]["ownerUserId"].(string); !sameUser(owner, people[creator].id) {
					t.Errorf("%s: %s reads %s owned by %q, want its creator %q", when, reader, site, owner, people[creator].id)
				}
				if rows[0]["accountId"] != "self" && !strings.HasSuffix(fmt.Sprint(rows[0]["accountId"]), ":self") {
					t.Errorf("%s: %s reads %s in account %v", when, reader, site, rows[0]["accountId"])
				}
			}
		}
	}
	readBack("before the cases")

	for i, c := range siteCases {
		when := fmt.Sprintf("case %d (%s on %s)", i+1, c.caller, c.site)
		if c.direct {
			when = fmt.Sprintf("case %d (%s on %s, direct write)", i+1, c.caller, c.site)
		}
		_, err := people[c.caller].update(ctx, siteID[c.site], c.send, c.direct)
		if c.refused == "" {
			if err != nil {
				t.Fatalf("%s: refused: %v", when, err)
			}
			want[c.site] = c.send
			t.Logf("%s: accepted", when)
		} else {
			var refused *client.QueryError
			if !errors.As(err, &refused) {
				t.Fatalf("%s: want a refusal by the %s, got %v", when, c.refused, err)
			}
			if refused.Message != "Something went wrong. Contact an administrator with this reference." || !engineReference.MatchString(refused.Reference) {
				t.Errorf("%s: public answer %q with reference %q", when, refused.Message, refused.Reference)
			}
			if c.refused == "capability" && (refused.Code != "PermissionDenied" || refused.ProtocolCode != "capability_not_held") {
				t.Errorf("%s: code %s %s", when, refused.Code, refused.ProtocolCode)
			}
			if c.refused == "settings key" && refused.Code != "InvalidArgument" {
				t.Errorf("%s: invalid settings key returned %s", when, refused.Code)
			}
			// The reference travels through the reply wrapper as the SDK typed it.
			reply := response.Call(ctx, nil, func(context.Context) (any, error) {
				return nil, response.WithEngineReference(err, refused.Reference)
			})
			wire, _ := json.Marshal(reply)
			if !strings.Contains(string(wire), refused.Reference) {
				t.Errorf("%s: the reply %s does not carry %s", when, wire, refused.Reference)
			}
			// The private entry: one line of the API node's log under the reference.
			lines := linesWith(t, apiLog, refused.Reference)
			needle := "app:deployables/preview"
			if c.refused == "settings key" {
				for k := range c.send {
					needle = k
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], needle) {
				t.Errorf("%s: the API node's log under %s does not name %q once:\n%s", when, refused.Reference, needle, strings.Join(lines, "\n"))
			}
			t.Logf("%s: refused %s %s, reference %s\n  private: %s", when, refused.Code, refused.ProtocolCode, refused.Reference, strings.Join(lines, "\n  private: "))
		}
		if !maps.Equal(c.after, want[c.site]) {
			t.Fatalf("%s: the case's own after %v disagrees with %v", when, c.after, want[c.site])
		}
		readBack("after " + when)
	}
	t.Run("public site versions", func(t *testing.T) { verifyLiveSiteVersions(t, ctx, people["owner"], "sample-"+run) })
	t.Run("public storefront binding", func(t *testing.T) { verifyStorefrontSite(t, ctx, people["owner"], "shop-"+run) })
}

func sameUser(a, b string) bool {
	bare := func(s string) string { return s[strings.LastIndex(s, ":")+1:] }
	return a != "" && bare(a) == bare(b)
}

func linesWith(t *testing.T, path, s string) []string {
	t.Helper()
	// The node writes the line before it answers, to a file this test reads.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, s) {
			out = append(out, line)
		}
	}
	return out
}

// livePerson is one signed-in person: their passkey, their token and their stream.
type livePerson struct {
	id      string
	passkey *passkey
	handle  string
	token   string
	refresh string
	queries *client.QueryClient
	conn    *client.Connection
}

func (p *livePerson) connect(t *testing.T, ctx context.Context, api string) {
	t.Helper()
	conn, err := client.Connect(ctx, client.ConnectConfig{Endpoint: api, Token: p.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	p.conn, p.queries = conn, client.NewQueryClient(conn.Dispatcher())
}

func (p *livePerson) mustRows(t *testing.T, ctx context.Context, name, call string) []client.Row {
	t.Helper()
	result, err := p.queries.ExecuteNamed(ctx, name, call)
	if err != nil {
		t.Fatalf("%s: %v", call, err)
	}
	return result.Rows()
}

// call renders a named call with the engine's renderer, which encodes every
// value, so nothing here quotes a value by hand.
func call(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	text, err := parser.RenderCall(name, args)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// update sends settings through the named mutation, or as a direct write of
// the row, which reaches the site's guard with no named operation in front of
// it.
func (p *livePerson) update(ctx context.Context, site string, settings map[string]string, direct bool) (*client.Result, error) {
	if direct {
		payload, err := json.Marshal(map[string]any{"sandboxSettings": settings})
		if err != nil {
			return nil, err
		}
		return p.queries.ExecuteNamed(ctx, "insert", fmt.Sprintf("insert(%s, id=%s, payload=%s)",
			parser.QuoteString("v1:deployables:site"), parser.QuoteString(site), payload))
	}
	text, err := parser.RenderCall("mutation updateSiteSandboxSettings", map[string]any{"siteId": site, "settings": settings})
	if err != nil {
		return nil, err
	}
	return p.queries.ExecuteNamed(ctx, "updateSiteSandboxSettings", text)
}

func claimOwner(t *testing.T, ctx context.Context, signIn string) *livePerson {
	t.Helper()
	return claimOwnerAt(t, ctx, signIn, liveOrigin, "owner@example.test")
}

func claimOwnerAt(t *testing.T, ctx context.Context, signIn, origin, email string) *livePerson {
	t.Helper()
	var claim struct {
		BootstrapToken string `json:"bootstrapToken"`
	}
	// The self account is written by a start-up automation just after the
	// nodes are ready; a claim before it is answered bootstrap_incomplete.
	deadline := time.Now().Add(time.Minute)
	for {
		status, body := post(t, signIn, origin, "/setup", "", map[string]string{
			"domain": strings.TrimPrefix(origin, "https://identity."), "brandName": "Example Organization", "ownerEmail": email,
			"ownerFirstName": "Instance", "ownerLastName": "Owner",
		})
		if status == http.StatusOK {
			mustJSON(t, body, &claim)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("POST /setup: %d %s", status, body)
		}
		time.Sleep(time.Second)
	}
	p := &livePerson{passkey: newPasskey(t, origin)}
	for attempt := 1; ; attempt++ {
		status, body := p.register(t, signIn, "Bootstrap "+claim.BootstrapToken)
		if status == http.StatusOK {
			break
		}
		if attempt == 5 || !strings.Contains(string(body), "bootstrap_incomplete") {
			t.Fatalf("the claim: %d %s", status, body)
		}
		time.Sleep(time.Second)
	}
	p.signIn(t, ctx, signIn, "owner")
	return p
}

func enrol(t *testing.T, ctx context.Context, signIn string, owner *livePerson, role string) *livePerson {
	t.Helper()
	id := role + "-one"
	createsUser(t, ctx, owner, id, role, role+"@example.test", role)
	p := &livePerson{passkey: newPasskey(t, owner.passkey.origin)}
	if status, body := p.register(t, signIn, "Enrolment "+enrolmentCode(t, ctx, owner, id)); status != http.StatusOK {
		t.Fatalf("the enrolment of %s: %d %s", role, status, body)
	}
	p.signIn(t, ctx, signIn, role)
	return p
}

// createsUser has the owner write down somebody new. Where places decide nobody has a title: a
// Developer and an Admin are Managers there, and everybody else is a member whose role opens nothing. No
// call names a Manager yet, so that is written into their record.
func createsUser(t *testing.T, ctx context.Context, owner *livePerson, id, name, address, role string) {
	t.Helper()
	manager := auth.PlacesDecide() && slices.Contains([]string{"developer", "admin"}, role)
	if auth.PlacesDecide() {
		role = "viewer"
	}
	person := map[string]any{"userId": id, "displayName": name, "primaryEmail": address, "role": role}
	if roles := aNewcomersRoles(t, ctx, owner); roles != nil {
		person["roleIds"] = roles
	}
	owner.mustRows(t, ctx, "createUser", call(t, "mutation createUser", person))
	if manager {
		standsAs(t, id, "manager")
	}
}

// standsAs writes into somebody's record where they stand, as no call does yet.
func standsAs(t *testing.T, id, place string) {
	t.Helper()
	id = strings.TrimPrefix(id, userKind+":")
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	done, err := db.ExecContext(t.Context(), `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance)
		SELECT DISTINCT ON (id) id, now(), "createdBy", concept, type, schema, payload || jsonb_build_object('place', $3::text), provenance FROM "`+theRecords+`"
		WHERE concept = $1 AND id = $2 ORDER BY id, "createdAt" DESC`, userKind, userKind+":"+id, place)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := done.RowsAffected(); n != 1 {
		t.Fatalf("%d records of %s", n, id)
	}
}

// enrolmentCode is the code of a link that the owner asks for and that adds a
// passkey for the person with the id. The link opens the web app's page for that,
// which reads the code behind the #, where a browser keeps it to itself.
func enrolmentCode(t *testing.T, ctx context.Context, owner *livePerson, id string) string {
	t.Helper()
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
		Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "enrol-" + id,
			Request:   &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: id}},
		}},
	})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("the enrolment link of %s: %v %s", id, err, reply.GetIdentityAdminResult().GetErrorMessage())
	}
	page, behind, _ := strings.Cut(reply.GetIdentityAdminResult().GetEnrolmentUrl(), "#")
	held, _ := url.ParseQuery(behind)
	if want := strings.Replace(owner.passkey.origin, "//identity.", "//os.", 1) + "/identity/enroll"; page != want || held.Get("code") == "" {
		t.Fatalf("the enrolment link of %s does not open %s with a code behind the #", id, want)
	}
	return held.Get("code")
}

// giveRole gives a person a role in the instance's own account. A user who is
// only added to the account's group becomes a viewer there, which also ends the
// tokens they have. Where places decide nobody has a role, and they stand where createsUser put them.
func giveRole(t *testing.T, ctx context.Context, owner *livePerson, id, role string) {
	t.Helper()
	if auth.PlacesDecide() {
		return
	}
	giveRoleIn(t, ctx, owner, "self", id, role)
}

// eachWay runs a test against an instance where places decide and against one where roles do. It is
// for one whose people do the same in both.
func eachWay(t *testing.T, test func(*testing.T)) {
	t.Helper()
	for _, way := range []struct {
		name, setting string
		places        bool
	}{{"where places decide", "on", true}, {"where roles decide", "off", false}} {
		if only := os.Getenv("LIVE_WAY"); only != "" && only != way.setting {
			continue
		}
		t.Run(way.name, func(t *testing.T) {
			t.Setenv(auth.PlacesEnv, way.setting)
			t.Cleanup(auth.SetPlacesDecide(way.places))
			test(t)
		})
	}
}

// mayToo has the Owner say what a member may do: these permissions, with those that they need, and
// nothing else.
func mayToo(t *testing.T, ctx context.Context, owner *livePerson, id string, permissions ...string) {
	t.Helper()
	is := owner.mustRows(t, ctx, "personPermissions", call(t, "builtin personPermissions", map[string]any{"userId": id}))[0]
	args := map[string]any{"userId": id, "permissions": withNeeds(t, append([]string{}, permissions...)), "revision": is["rolesRevision"]}
	if done := owner.mustRows(t, ctx, "personPermissionsSet", call(t, "builtin personPermissionsSet", args))[0]; done["ok"] != true {
		t.Fatalf("%v for %s: %v", permissions, id, done)
	}
}

// helps enrols somebody who helps to run the instance and does not decide everything: a Developer,
// and where places decide a member with these permissions.
func helps(t *testing.T, ctx context.Context, signIn string, owner *livePerson, permissions ...string) *livePerson {
	t.Helper()
	if !auth.PlacesDecide() {
		return enrol(t, ctx, signIn, owner, "developer")
	}
	p := enrolAs(t, ctx, signIn, owner, "developer-one", "user")
	mayToo(t, ctx, owner, "developer-one", permissions...)
	return p
}

// hasNoPlace writes down that somebody was taken out of the organization.
func hasNoPlace(t *testing.T, id string) {
	t.Helper()
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(os.Getenv("MEMQL_DATABASE_DSN"))))
	defer db.Close()
	fields, _ := json.Marshal(fm{"accountId": accountKind + ":self", "groupId": groupKind + ":acct-self", "userId": userKind + ":" + id, "status": "removed", "removedAt": aTime, "origin": "added", "ownerUserId": ""})
	if _, err := db.ExecContext(t.Context(), `INSERT INTO "`+theRecords+`" (id, "createdAt", "createdBy", concept, type, schema, payload, provenance)
		VALUES ($1, now(), 'system:sample', $2, 'object', '{}', $3, '{"kind":"system","name":"sample"}')`, membershipKind+":acct-self-"+id, membershipKind, string(fields)); err != nil {
		t.Fatal(err)
	}
}

// joins puts somebody into the instance's own organization. Where places decide they are there from
// the start, and these permissions are ticked for them.
func joins(t *testing.T, ctx context.Context, owner *livePerson, id string, permissions ...string) {
	t.Helper()
	if auth.PlacesDecide() {
		mayToo(t, ctx, owner, id, permissions...)
		return
	}
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": id}))
}

// leaves takes somebody out of the organization again. Where places decide their account is closed.
func leaves(t *testing.T, ctx context.Context, owner *livePerson, id string) {
	t.Helper()
	if auth.PlacesDecide() {
		suspend(t, ctx, owner, id, true)
		return
	}
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", map[string]any{"groupId": "acct-self", "userId": id}))
}

// giveRoleIn gives a person a role in one account.
func giveRoleIn(t *testing.T, ctx context.Context, owner *livePerson, account, id, role string) {
	t.Helper()
	access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", map[string]any{"accountId": account}))[0]
	owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", map[string]any{"accountId": account,
		"operation": "members", "role": role, "userIds": []string{id}, "revision": access["revision"]}))
}

// register enrols the person's passkey under the authorization given.
func (p *livePerson) register(t *testing.T, signIn, authorization string) (int, []byte) {
	t.Helper()
	if p.handle == "" {
		status, body := post(t, signIn, p.passkey.origin, "/auth/webauthn/register/begin", authorization, map[string]string{})
		if status != http.StatusOK {
			return status, body
		}
		var begin struct {
			ChallengeId     string `json:"challengeId"`
			CreationOptions struct {
				PublicKey struct {
					Challenge string `json:"challenge"`
					User      struct {
						ID string `json:"id"`
					} `json:"user"`
				} `json:"publicKey"`
			} `json:"creationOptions"`
		}
		mustJSON(t, body, &begin)
		handle, err := base64.RawURLEncoding.DecodeString(begin.CreationOptions.PublicKey.User.ID)
		if err != nil {
			t.Fatal(err)
		}
		p.handle = string(handle)
		p.passkey.pending = map[string]any{"challengeId": begin.ChallengeId, "credential": p.passkey.create(t, begin.CreationOptions.PublicKey.Challenge)}
	}
	return post(t, signIn, p.passkey.origin, "/auth/webauthn/register/finish", authorization, p.passkey.pending)
}

// signIn signs the person in as a client does: the passkey, an auth code on
// the client's callback, and the code redeemed with the PKCE verifier.
func (p *livePerson) signIn(t *testing.T, ctx context.Context, signIn, state string) {
	t.Helper()
	secret := make([]byte, 32)
	rand.Read(secret)
	verifier := base64.RawURLEncoding.EncodeToString(secret)
	challenge := sha256.Sum256([]byte(verifier))
	status, body := post(t, signIn, p.passkey.origin, "/auth/webauthn/login/begin", "", map[string]string{
		"clientId": liveClient, "redirectUri": liveRedirect, "state": state,
		"codeChallenge": base64.RawURLEncoding.EncodeToString(challenge[:]), "codeChallengeMethod": "S256",
	})
	var begin struct {
		ChallengeId    string `json:"challengeId"`
		RequestOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		} `json:"requestOptions"`
	}
	if status != http.StatusOK {
		t.Fatalf("login begin: %d %s", status, body)
	}
	mustJSON(t, body, &begin)
	status, body = post(t, signIn, p.passkey.origin, "/auth/webauthn/login/finish", "", map[string]any{
		"challengeId": begin.ChallengeId, "credential": p.passkey.assert(t, begin.RequestOptions.PublicKey.Challenge, p.handle),
	})
	var finish struct {
		Success    bool   `json:"success"`
		RedirectTo string `json:"redirectTo"`
	}
	mustJSON(t, body, &finish)
	if status != http.StatusOK || !finish.Success {
		t.Fatalf("login finish: %d %s", status, body)
	}
	callback, err := url.Parse(finish.RedirectTo)
	if err != nil {
		t.Fatal(err)
	}
	connectionSecret("person's code", callback.Query().Get("code"))
	connectionSecret("person's code verifier", verifier)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {callback.Query().Get("code")},
		"client_id": {liveClient}, "redirect_uri": {liveRedirect}, "code_verifier": {verifier}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+signIn+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, body = send(t, p.passkey.origin, req)
	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	mustJSON(t, body, &tokens)
	if status != http.StatusOK || tokens.AccessToken == "" {
		t.Fatalf("the token endpoint: %d %s", status, body)
	}
	p.token, p.refresh = tokens.AccessToken, tokens.RefreshToken
	connectionSecret("person's access token", p.token)
	connectionSecret("person's refresh token", p.refresh)
}

func post(t *testing.T, address, origin, path, authorization string, body any) (int, []byte) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, "http://"+address+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return send(t, origin, req)
}

// send dresses the request as the TLS-terminating proxy in front of the
// sign-in node forwards it: under the public host, arrived over https.
func send(t *testing.T, origin string, req *http.Request) (int, []byte) {
	t.Helper()
	req.Host = strings.TrimPrefix(origin, "https://")
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

func mustJSON(t *testing.T, raw []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
}

// passkey is a software authenticator: an ES256 key pair that answers a
// WebAuthn creation and an assertion as a browser's authenticator would.
type passkey struct {
	origin       string
	rp           string // the relying party's id, when it is not the origin's host
	key          *ecdsa.PrivateKey
	credentialID []byte
	signCount    uint32
	pending      map[string]any
}

func newPasskey(t *testing.T, origin string) *passkey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	rand.Read(id)
	return &passkey{key: key, credentialID: id, origin: origin}
}

// Flags: user present and verified, backup eligible and backed up; 0x40 adds
// the attested credential of a creation.
const passkeyFlags = 0x01 | 0x04 | 0x08 | 0x10

func (p *passkey) authenticatorData(flags byte, attested []byte) []byte {
	id := p.rp
	if id == "" {
		id = strings.TrimPrefix(p.origin, "https://")
	}
	rp := sha256.Sum256([]byte(id))
	data := append(rp[:], flags)
	data = binary.BigEndian.AppendUint32(data, p.signCount)
	return append(data, attested...)
}

func (p *passkey) clientData(kind, challenge string) []byte {
	data, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": p.origin, "crossOrigin": false})
	return data
}

func (p *passkey) credential(response map[string]any) map[string]any {
	id := base64.RawURLEncoding.EncodeToString(p.credentialID)
	return map[string]any{"id": id, "rawId": id, "type": "public-key", "clientExtensionResults": map[string]any{}, "response": response}
}

func (p *passkey) create(t *testing.T, challenge string) map[string]any {
	t.Helper()
	enc, err := cbor.CTAP2EncOptions().EncMode()
	if err != nil {
		t.Fatal(err)
	}
	x, y := make([]byte, 32), make([]byte, 32)
	p.key.PublicKey.X.FillBytes(x)
	p.key.PublicKey.Y.FillBytes(y)
	coseKey, _ := enc.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	attested := make([]byte, 16)
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(p.credentialID)))
	attested = append(append(attested, p.credentialID...), coseKey...)
	attestation, _ := enc.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": p.authenticatorData(passkeyFlags|0x40, attested)})
	return p.credential(map[string]any{
		"clientDataJSON":    base64.RawURLEncoding.EncodeToString(p.clientData("webauthn.create", challenge)),
		"attestationObject": base64.RawURLEncoding.EncodeToString(attestation),
		"transports":        []string{"internal"},
	})
}

func (p *passkey) assert(t *testing.T, challenge, handle string) map[string]any {
	t.Helper()
	p.signCount++
	data := p.authenticatorData(passkeyFlags, nil)
	clientData := p.clientData("webauthn.get", challenge)
	hash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return p.credential(map[string]any{
		"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData),
		"authenticatorData": base64.RawURLEncoding.EncodeToString(data),
		"signature":         base64.RawURLEncoding.EncodeToString(signature),
		"userHandle":        base64.RawURLEncoding.EncodeToString([]byte(handle)),
	})
}
