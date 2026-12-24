package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"nhooyr.io/websocket"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"

	pages "github.com/MemQL/OS/interface/identity"
)

// startAPI starts an API at a web address of this computer and returns the
// address. With a code it refuses every sign-in, with that status and the
// Engine's own answer. Without one it says hello and answers a sign-out.
func startAPI(t *testing.T, status int, code string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/memql/ws" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("the API was asked for %s as %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if code != "" {
			identity.WriteHTTPError(w, r, slog.New(slog.DiscardHandler), status, code, "a test's refusal")
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		conn.Write(r.Context(), websocket.MessageText, []byte(`{"serverHello":{"nodeId":"node-1","version":"v1"}}`))
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var asked memqlv1.MemqlClientMessage
			if err := proto.Unmarshal(data, &asked); err != nil || asked.GetRevokeAllSessions() == nil {
				t.Errorf("the API was sent %v: %v", &asked, err)
				return
			}
			answer, err := protojson.Marshal(&memqlv1.MemqlServerMessage{CorrelateTo: asked.GetMessageId(), Payload: &memqlv1.MemqlServerMessage_RevokeAllSessionsResult{
				RevokeAllSessionsResult: &memqlv1.RevokeAllSessionsResult{Success: true, RevokedCount: 3}}})
			if err != nil {
				t.Error(err)
				return
			}
			conn.Write(context.Background(), websocket.MessageText, answer)
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

// A command that the API lets in works over its connection.
func TestASignOutGoesOverTheConnection(t *testing.T) {
	if ended, err := apiSignOut(startAPI(t, http.StatusOK, ""))(t.Context(), "tok"); err != nil || ended != 3 {
		t.Errorf("ended %d sessions, %v, want 3", ended, err)
	}
}

// The function that comes with a connection ends it.
func TestAConnectionEndsWithItsFunction(t *testing.T) {
	api, end, err := connect(t.Context(), startAPI(t, http.StatusOK, ""), "tok")
	if err != nil {
		t.Fatal(err)
	}
	end()
	select {
	case <-api.Done():
	case <-time.After(5 * time.Second):
		t.Error("the connection is still open")
	}
}

// Somebody whose account the API refuses hears it from each command in the
// words of the pages. Every other failure names the address and what the API
// answered, and one on the API's side is not called a refusal.
func TestEachCommandSaysThatTheAccountIsRefused(t *testing.T) {
	commands := map[string]func(ctx context.Context, endpoint string) error{
		"recovery-key": func(ctx context.Context, endpoint string) error {
			_, err := apiRotateRecoveryKey(endpoint)(ctx, "tok")
			return err
		},
		"passkey-link": func(ctx context.Context, endpoint string) error {
			_, err := apiIssueLink(endpoint)(ctx, "tok")
			return err
		},
		"signout": func(ctx context.Context, endpoint string) error {
			_, err := apiSignOut(endpoint)(ctx, "tok")
			return err
		},
		"ticket": func(ctx context.Context, endpoint string) error {
			_, _, err := apiCaller(ctx, endpoint, "tok")
			return err
		},
	}
	inactive := startAPI(t, http.StatusUnauthorized, "account_not_active")
	ended := startAPI(t, http.StatusUnauthorized, "session_revoked")
	broken := startAPI(t, http.StatusServiceUnavailable, "account_check_unavailable") // no refusal, though the pages have words for it
	const nobody = "ws://127.0.0.1:1"
	reference := regexp.MustCompile(`ERR-[0-9a-f]{32}`)
	for command, call := range commands {
		for endpoint, want := range map[string]string{
			inactive: "the API at " + inactive + " refused the sign-in (account_not_active). " + pages.Refusal("account_not_active"),
			ended:    "could not connect to the API at " + ended + ": the API refused the connection (HTTP 401, session_revoked, REFERENCE)",
			broken:   "could not connect to the API at " + broken + ": the API could not open a connection just now (HTTP 503, account_check_unavailable, REFERENCE); try again",
			nobody:   "could not connect to the API at " + nobody + ": the API cannot be reached: dial tcp 127.0.0.1:1: connect: connection refused",
		} {
			err := call(t.Context(), endpoint)
			if err == nil || reference.ReplaceAllString(err.Error(), "REFERENCE") != want {
				t.Errorf("%s: got %v, want %s", command, err, want)
			}
		}
	}
}
