//go:build live

package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/database/dbtest"
	identitystore "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/secret"
	"github.com/MemQL/Engine/core/id"
)

// Keep the synthetic link in memory. Check the signature against the
// connection the owner installed through the normal API.
type signInMailbox struct {
	*fakeACS
	mail chan string
}

func (m signInMailbox) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != liveACSHost || r.Header.Get("Operation-Id") == "" {
		return m.fakeACS.RoundTrip(r)
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	var letter struct{ Content struct{ PlainText string } }
	if err != nil || !m.signed(r, body) || json.Unmarshal(body, &letter) != nil {
		return fakeAnswer(r, 400, ""), nil
	}
	m.mail <- letter.Content.PlainText
	return fakeAnswer(r, 202, "{}"), nil
}

func TestBrowserEmailLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	const origin = "https://os.test"
	const endpoint = "https://" + liveACSHost
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "browser email"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	master, key := make([]byte, 32), make([]byte, 32)
	rand.Read(master)
	rand.Read(key)
	t.Setenv(secret.EnvMasterKey, hex.EncodeToString(master))
	m := signInMailbox{&fakeACS{key: key, next: http.DefaultTransport}, make(chan string, 1)}
	http.DefaultTransport = m
	t.Cleanup(func() { http.DefaultTransport = m.next })
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, build, _ := startSourceTestNode(t, ctx, "workbench")
	t.Setenv("MEMQL_DEPLOYABLES_BUILD_URL", "http://"+build)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	cmd := exec.CommandContext(ctx, "bin/os-deploy", "email-connection", "--endpoint", endpoint)
	cmd.Env = []string{"MEMQL_ENDPOINT=" + api, "MEMQL_ACCESS_TOKEN=" + owner.token, "MEMQL_ACS_ACCESS_KEY=" + base64.StdEncoding.EncodeToString(key)}
	if err := cmd.Run(); err != nil {
		t.Fatal("connection failed")
	}
	// The local provider allows only passkeys. Start a hosted identity
	// replica against the claimed fixture and its stored mail connection.
	t.Setenv("MEMQL_DEPLOY_PROVIDER", "kubernetes")
	t.Setenv("MEMQL_IDENTITY_MX_VALIDATION_ENABLED", "false")
	t.Setenv("MEMQL_IDENTITY_CORS_ALLOWED_ORIGINS", origin)
	t.Setenv("MEMQL_IDENTITY_BROWSER_PROVIDER", "email")
	t.Setenv("MEMQL_IDENTITY_BROWSER_ORIGIN", origin)
	t.Setenv("MEMQL_IDENTITY_BROWSER_FROM", "login@example.test")
	t.Setenv("MEMQL_IDENTITY_BROWSER_ACS_ENDPOINT", endpoint)
	n, identity, _ := startSourceTestNode(t, ctx, "identity")
	// Leave the fixture owner passkey-only. The reader has no passkey.
	store := &identitystore.Store{Engine: n.Engine(), Logger: slog.Default()}
	if err := store.CreateUserOnFirstLogin(auth.ContextWithInternalOrigin(identitystore.ContextWithSystemCredentialActor(ctx)), "v1:identity:user:"+id.NewShortId(), "Reader", "reader@example.test", "reader", false, identitystore.UserProfileSeed{}); err != nil {
		t.Fatal(err)
	}
	send := func(op string, args map[string]string, cookie *http.Cookie, want int) []*http.Cookie {
		t.Helper()
		payload, _ := json.Marshal(args)
		req, err := http.NewRequestWithContext(ctx, "POST", "http://"+identity+"/auth/email/"+op, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s status %d", op, resp.StatusCode)
		}
		return resp.Cookies()
	}
	cookies := send("request", map[string]string{"email": "reader@example.test", "path": "/deployables"}, nil, 204)
	if len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("browser binding")
	}
	select {
	case msg := <-m.mail:
		_, link, ok := strings.Cut(msg, origin+"/deployables#signin=")
		token, _, _ := strings.Cut(link, "\n")
		if !ok || len(token) != 43 {
			t.Fatal("unexpected letter")
		}
		args := map[string]string{"token": token}
		send("complete", args, nil, 401)
		if len(send("complete", args, cookies[0], 204)) < 2 {
			t.Fatal("missing session")
		}
		send("complete", args, cookies[0], 401)
	case <-time.After(12 * time.Second):
		t.Fatal("no delivery")
	}
}
