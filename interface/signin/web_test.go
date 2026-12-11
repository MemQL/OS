package signin_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"

	"github.com/MemQL/OS/interface/response"
	"github.com/MemQL/OS/interface/signin"
)

func TestBrowserTabsResumeOneSignIn(t *testing.T) {
	policy := signin.Policy{Application: "web", MaxSessions: 1}
	subject := signin.Subject{Application: "web", Account: "account"}
	authority := newTestAuthority()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The fixture cookie stands in for a session ID from server-verified credentials.
		var issued string
		reply := response.Call(r.Context(), logger, func(ctx context.Context) (bool, error) {
			if r.Method == http.MethodPost && r.URL.Path == "/sign-in" {
				id, err := policy.Issue(ctx, authority, subject.Account)
				if err != nil {
					return false, err
				}
				issued = id
				return true, nil
			}
			cookie, err := r.Cookie("session")
			if err != nil {
				return false, err
			}
			if r.Method == http.MethodPost && r.URL.Path == "/sign-out" {
				authority.end(subject, cookie.Value)
				return true, nil
			}
			return true, policy.Resume(ctx, authority, subject.Account, cookie.Value)
		})
		if reply.Failed() {
			w.WriteHeader(http.StatusForbidden)
		} else if issued != "" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: issued, Path: "/", HttpOnly: true})
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()

	browser := func() *cookiejar.Jar {
		t.Helper()
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		return jar
	}
	visit := func(jar *cookiejar.Jar, method, path string, status int) {
		t.Helper()
		tab := &http.Client{Jar: jar, Transport: server.Client().Transport}
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tab.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s %s returned %d, want %d", method, path, res.StatusCode, status)
		}
		if status == http.StatusOK {
			var success struct{ Value bool }
			if err := json.NewDecoder(res.Body).Decode(&success); err != nil || !success.Value {
				t.Fatalf("%s %s had no successful public result: %v", method, path, err)
			}
			return
		}
		var wire map[string]map[string]string
		if err := json.NewDecoder(res.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		failure := wire["error"]
		if len(wire) != 1 || len(failure) != 2 || failure["error_id"] == "" ||
			failure["message"] != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("unexpected public failure: %v", wire)
		}
	}
	first, second := browser(), browser()
	visit(first, http.MethodPost, "/sign-in", http.StatusOK)
	for range 20 {
		visit(first, http.MethodGet, "/records", http.StatusOK)
	}
	server.Client().CloseIdleConnections()
	visit(first, http.MethodGet, "/records", http.StatusOK)
	visit(second, http.MethodPost, "/sign-in", http.StatusForbidden)
	visit(second, http.MethodGet, "/records", http.StatusForbidden)
	visit(first, http.MethodGet, "/records", http.StatusOK)
	visit(first, http.MethodPost, "/sign-out", http.StatusOK)
	// Replay the old cookie after a slot opens, and again after another sign-in.
	visit(first, http.MethodGet, "/records", http.StatusForbidden)
	visit(second, http.MethodPost, "/sign-in", http.StatusOK)
	visit(first, http.MethodGet, "/records", http.StatusForbidden)
	visit(second, http.MethodGet, "/records", http.StatusOK)
}
