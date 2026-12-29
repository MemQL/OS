//go:build live

package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/sdk/go/client"
)

// The local listener sits behind TLS in deployment. Drive the host-only secure
// cookies explicitly on the loopback HTTP test listener, with no shared jar.
func checkSandbox(t *testing.T, ctx context.Context, public, host string, person *livePerson, allowed bool) func(string, int) []byte {
	t.Helper()
	host = "test--" + strings.TrimPrefix(host, "test--")
	type reply struct {
		code    int
		body    []byte
		cookies []*http.Cookie
		cache   string
		err     error
	}
	do := func(path string, payload []byte, cookies ...*http.Cookie) reply {
		method := http.MethodGet
		if payload != nil {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(ctx, method, "http://"+public+path, bytes.NewReader(payload))
		if err != nil {
			return reply{err: err}
		}
		r.Host = host
		if payload != nil {
			r.Header.Set("Origin", "https://"+host)
			r.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			r.AddCookie(cookie)
		}
		response, err := http.DefaultClient.Do(r)
		if err != nil {
			return reply{err: err}
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		return reply{response.StatusCode, body, response.Cookies(), response.Header.Get("Cache-Control"), err}
	}
	require := func(r reply, status int) {
		t.Helper()
		if r.err != nil || r.code != status || !strings.Contains(r.cache, "no-store") {
			t.Fatalf("%s: sandbox HTTP %d (want %d), cache=%q err=%v", host, r.code, status, r.cache, r.err)
		}
		if bytes.Contains(r.body, []byte(person.token)) {
			t.Fatal("exposed identity token")
		}
		if status == http.StatusUnauthorized {
			var fields map[string]string
			if json.Unmarshal(r.body, &fields) != nil || len(fields) != 5 || fields["hostname"] != host || len(fields["siteId"]) != 64 || strings.Contains(fields["siteId"], ":") || fields["message"] == "" || len(fields["challenge"]) != 64 || !strings.HasSuffix(fields["signIn"], "/auth/webauthn/login/begin") {
				t.Fatal("expected only sandbox sign-in instructions")
			}
		}
	}
	cookie := func(r reply, name string) *http.Cookie {
		t.Helper()
		if len(r.cookies) != 1 {
			t.Fatalf("expected a single %s cookie", name)
		}
		c := r.cookies[0]
		if c.Name != name || !c.HttpOnly || !c.Secure || c.Domain != "" || c.Path != "/" || c.Value == "" || bytes.Contains(r.body, []byte(c.Value)) {
			t.Fatalf("unsafe %s cookie", name)
		}
		return c
	}
	challenge := do("/", nil)
	require(challenge, http.StatusUnauthorized)
	browser := cookie(challenge, "__Host-memql-sandbox-browser")
	cookies := []*http.Cookie{browser}
	read := func(path string, status int) []byte {
		t.Helper()
		r := do(path, nil, cookies...)
		require(r, status)
		for _, c := range cookies {
			if bytes.Contains(r.body, []byte(c.Value)) {
				t.Fatal("exposed sandbox cookie")
			}
		}
		return r.body
	}
	var fields map[string]string
	mustJSON(t, challenge.body, &fields)
	args := map[string]any{"siteId": fields["siteId"], "hostname": host, "challenge": fields["challenge"]}
	const name = "siteSandboxAuthorizeBrowser"
	result, err := person.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
	if !allowed {
		var refusal *client.QueryError
		if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || !engineReference.MatchString(refusal.Reference) || refusal.Message != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("expected safe sandbox permission refusal, got %v", err)
		}
		read("/", http.StatusUnauthorized)
		return read
	}
	if err != nil {
		t.Fatalf("authorize sandbox: %v", err)
	}
	if len(result.Rows()) != 1 {
		t.Fatal("expected one ticket")
	}
	ticket, _ := result.Rows()[0]["ticket"].(string)
	if len(ticket) != 64 {
		t.Fatal("missing ticket")
	}
	payload, _ := json.Marshal(map[string]string{"ticket": ticket})
	const enter = "/_memql/sandbox/enter"
	refused := func(r reply) {
		t.Helper()
		require(r, http.StatusForbidden)
		var failure struct {
			Error struct {
				ID      string `json:"error_id"`
				Message string
			}
		}
		if len(r.cookies) != 0 || json.Unmarshal(r.body, &failure) != nil || !engineReference.MatchString(failure.Error.ID) || failure.Error.Message != "Something went wrong. Contact an administrator with this reference." || bytes.Contains(r.body, []byte(ticket)) {
			t.Fatal("unsafe sandbox exchange refusal")
		}
	}
	another := do("/", nil)
	require(another, http.StatusUnauthorized)
	stranger := cookie(another, "__Host-memql-sandbox-browser")
	var otherFields map[string]string
	mustJSON(t, another.body, &otherFields)
	if otherFields["siteId"] == fields["siteId"] {
		t.Fatal("browser-independent site identifier in challenge")
	}
	for _, invalid := range []map[string]any{
		{"hostname": host, "challenge": fields["challenge"], "siteId": otherFields["siteId"]},
		{"hostname": "test--different.example.test", "challenge": fields["challenge"], "siteId": fields["siteId"]},
	} {
		_, err := person.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, invalid))
		var refusal *client.QueryError
		if !errors.As(err, &refusal) || refusal.Code != "PermissionDenied" || !engineReference.MatchString(refusal.Reference) {
			t.Fatal("expected a safe refusal for the wrong challenge binding")
		}
	}
	refused(do(enter, payload, stranger))

	// A retry racing the original request must not mint a second cookie.
	start := make(chan struct{})
	results := make(chan reply, 2)
	for range 2 {
		go func() { <-start; results <- do(enter, payload, browser) }()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.code != http.StatusNoContent {
		winner, loser = loser, winner
	}
	require(winner, http.StatusNoContent)
	refused(loser)
	session := cookie(winner, "__Host-memql-sandbox")
	if len(winner.body) != 0 || session.Value == ticket || session.Value == browser.Value {
		t.Fatal("sandbox exchange did not rotate secrets")
	}
	refused(do(enter, payload, browser))
	require(do("/", nil, stranger, session), http.StatusUnauthorized)
	cookies = append(cookies, session)
	checkSandboxBrowserWay(t, ctx, public, host, fields["signIn"], func(args map[string]any) (string, error) {
		result, err := person.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args))
		if err != nil {
			return "", err
		}
		if len(result.Rows()) != 1 {
			return "", fmt.Errorf("%d rows", len(result.Rows()))
		}
		ticket, _ := result.Rows()[0]["ticket"].(string)
		return ticket, nil
	})
	return read
}

// short cuts a secret to what a log may show of it.
func short(secret string) string {
	if len(secret) > 6 {
		return secret[:6] + "…"
	}
	return secret
}

// checkSandboxBrowserWay walks the way a person's browser takes: a navigation
// with no pass goes to the sign-in page, which hands the three values to
// siteSandboxAuthorizeBrowser through authorize; the page on the sandbox's own
// address then exchanges the ticket, and the site opens. It returns the site's
// page.
//
// The gate finds the page from the node's own MEMQL_IDENTITY_BASE_URL. Nodes
// this process starts read the setting it has; when it has none, the node may
// have none either, and then answers the navigation with today's 401, whose
// values the walk takes instead.
func checkSandboxBrowserWay(t *testing.T, ctx context.Context, public, host, signIn string, authorize func(args map[string]any) (string, error)) []byte {
	t.Helper()
	page := strings.TrimSuffix(identity.ShellHomeURL("", strings.TrimSuffix(signIn, "/auth/webauthn/login/begin")), "/")
	named := strings.TrimSpace(os.Getenv("MEMQL_IDENTITY_BASE_URL")) != ""
	send := func(method, path string, payload []byte, navigate bool, cookies ...*http.Cookie) (*http.Response, []byte) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, "http://"+public+path, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = host
		if navigate {
			r.Header.Set("Sec-Fetch-Mode", "navigate")
			r.Header.Set("Sec-Fetch-Dest", "document")
		}
		if payload != nil {
			r.Header.Set("Origin", "https://"+host)
			r.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := noRedirect.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		return response, body
	}

	sent, body := send(http.MethodGet, "/", nil, true)
	location := sent.Header.Get("Location")
	values, err := sandboxWayIn(sent.StatusCode, location, body, page, named)
	if err != nil {
		t.Fatalf("%s: %v", host, err)
	}
	if sent.Header.Get("Cache-Control") != "private, no-store" || sent.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("%s: a navigation with no pass: Cache-Control %q, Referrer-Policy %q", host, sent.Header.Get("Cache-Control"), sent.Header.Get("Referrer-Policy"))
	}
	if len(sent.Cookies()) != 1 || sent.Cookies()[0].Name != "__Host-memql-sandbox-browser" || !sent.Cookies()[0].HttpOnly || !sent.Cookies()[0].Secure {
		t.Fatal("the navigation did not set the browser cookie")
	}
	browser := sent.Cookies()[0]
	if values.Get("host") != host || len(values.Get("site")) != 64 || len(values.Get("challenge")) != 64 || strings.Contains(location, browser.Value) {
		t.Fatalf("%s: the values are not the sandbox's site, host and challenge", host)
	}
	if sent.StatusCode == http.StatusFound {
		if len(body) != 0 {
			t.Fatalf("%s: the 302 has a body", host)
		}
		t.Logf("%s: a navigation with no pass is 302 to %s/sandbox#site=%s&host=%s&challenge=%s", host, page, short(values.Get("site")), host, short(values.Get("challenge")))
	} else {
		t.Logf("%s: the node names no sign-in page; a navigation with no pass is 401 with site %s and challenge %s", host, short(values.Get("site")), short(values.Get("challenge")))
	}

	const name = "siteSandboxAuthorizeBrowser"
	ticket, err := authorize(map[string]any{"siteId": values.Get("site"), "hostname": values.Get("host"), "challenge": values.Get("challenge")})
	if err != nil {
		t.Fatalf("authorize the browser from the page's address: %v", err)
	}
	if len(ticket) != 64 {
		t.Fatal("no ticket for the page's values")
	}
	t.Logf("%s: the three values given to %s return a ticket %s", host, name, short(ticket))

	for path, media := range map[string]string{"/_memql/sandbox/enter": "text/html; charset=utf-8", "/_memql/sandbox/enter.js": "text/javascript; charset=utf-8"} {
		answer, body := send(http.MethodGet, path, nil, path == "/_memql/sandbox/enter")
		if answer.StatusCode != http.StatusOK || answer.Header.Get("Content-Type") != media || answer.Header.Get("Cache-Control") != "no-store" || len(answer.Cookies()) != 0 || len(body) == 0 {
			t.Fatalf("%s%s: %d %q", host, path, answer.StatusCode, answer.Header.Get("Content-Type"))
		}
		if path == "/_memql/sandbox/enter" && !bytes.Contains(body, []byte(`<script src="/_memql/sandbox/enter.js"></script>`)) {
			t.Fatal("the page does not load its script")
		}
		t.Logf("%s: GET %s is 200 %s, no-store, with no cookie", host, path, media)
	}

	payload, _ := json.Marshal(map[string]string{"ticket": ticket})
	entered, body := send(http.MethodPost, "/_memql/sandbox/enter", payload, false, browser)
	if entered.StatusCode != http.StatusNoContent || len(body) != 0 || len(entered.Cookies()) != 1 || entered.Cookies()[0].Name != "__Host-memql-sandbox" {
		t.Fatalf("%s: the POST with the ticket: %d", host, entered.StatusCode)
	}
	pass := entered.Cookies()[0]
	t.Logf("%s: the POST with the ticket is 204 and sets a pass %s", host, short(pass.Value))

	opened, site := send(http.MethodGet, "/", nil, true, browser, pass)
	if opened.StatusCode != http.StatusOK {
		t.Fatalf("%s: the site did not open with the pass: %d", host, opened.StatusCode)
	}
	t.Logf("%s: with the pass the site opens: GET / is 200", host)
	return site
}

// Start a separate sign-in so a rejected request cannot be explained by
// the preceding logout. Change the stored role through the normal API.
func checkSandboxRoleLoss(t *testing.T, ctx context.Context, owner, developer *livePerson, identity, api, public, host string) {
	t.Helper()
	developer.signIn(t, ctx, identity, "second-session")
	developer.connect(t, ctx, api)
	user := developer.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	stands := "developer"
	if auth.PlacesDecide() {
		stands = "viewer" // whatever they are
	}
	if len(user) != 1 || user[0]["role"] != stands {
		t.Fatal("expected signed-in developer")
	}
	uid, _ := user[0]["id"].(string)
	read := checkSandbox(t, ctx, public, host, developer, true)
	read("/", http.StatusOK)
	if auth.PlacesDecide() {
		standsAs(t, uid, "member")
		time.Sleep(2100 * time.Millisecond) // what somebody may do is kept for two seconds
		read("/", http.StatusUnauthorized)
		read("/runtime-config.json", http.StatusUnauthorized)
		return
	}
	reply, err := owner.conn.Dispatcher().SendAndWait(ctx, &memqlv1.MemqlClientMessage{
		Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: &memqlv1.IdentityAdminMsg{
			RequestId: "sandbox-role-change",
			Request:   &memqlv1.IdentityAdminMsg_SetUserRole{SetUserRole: &memqlv1.SetUserRoleRequest{UserId: uid, Role: "admin"}},
		}},
	})
	if err != nil || !reply.GetIdentityAdminResult().GetOk() {
		t.Fatalf("role change failed: %v", err)
	}
	read("/", http.StatusUnauthorized)
	read("/runtime-config.json", http.StatusUnauthorized)
}
