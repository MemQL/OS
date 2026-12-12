//go:build live

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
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
	return read
}

// Start a separate sign-in so a rejected request cannot be explained by
// the preceding logout. Change the stored role through the normal API.
func checkSandboxRoleLoss(t *testing.T, ctx context.Context, owner, developer *livePerson, identity, api, public, host string) {
	t.Helper()
	developer.signIn(t, ctx, identity, "second-session")
	developer.connect(t, ctx, api)
	user := developer.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(user) != 1 || user[0]["role"] != "developer" {
		t.Fatal("expected signed-in developer")
	}
	uid, _ := user[0]["id"].(string)
	read := checkSandbox(t, ctx, public, host, developer, true)
	read("/", http.StatusOK)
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
