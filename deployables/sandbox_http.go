package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/interface/response"
)

const (
	browserCookie = "__Host-memql-sandbox-browser"
	sessionCookie = "__Host-memql-sandbox"
)

type sandboxGate struct {
	signIn string
	admit  func(ctx context.Context, target sandboxTarget, challenge, secret, replacement string) (time.Time, error)
}

func newSandboxGate(w *app.Wiring) (func(http.ResponseWriter, *http.Request, app.Row) bool, error) {
	p, ok := w.Plugin("sitePreview").(*sitePreview)
	if !ok {
		return nil, errors.New("sandbox provider unavailable")
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("MEMQL_IDENTITY_BASE_URL")), "/")
	if base == "" {
		base = "https://identity." + siteDomain()
	}
	gate := sandboxGate{signIn: base + "/auth/webauthn/login/begin", admit: p.admit}
	return gate.serve, nil
}

func sandboxCookie(r *http.Request, name string) string {
	values := r.CookiesNamed(name)
	if len(values) != 1 || !validSandboxSecret(values[0].Value) {
		return ""
	}
	return values[0].Value
}

func setSandboxCookie(w http.ResponseWriter, name, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Path: "/", Expires: expires})
}

func (g sandboxGate) serve(w http.ResponseWriter, r *http.Request, row app.Row) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host, err := memql.CanonicalHostname(host)
	t, ready := sandboxTargetFor(row)
	if err != nil || t.host == "" || host != t.host {
		http.NotFound(w, r)
		return false
	}

	nonce := sandboxCookie(r, browserCookie)
	if r.Method == http.MethodPost {
		if !ready || nonce == "" || r.URL.Path != sites.SandboxEnterPath {
			sandboxFailure(w, r, sandboxDenied)
			return false
		}
		g.enter(w, r, t, t.browserChallenge(nonce))
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	if token := sandboxCookie(r, sessionCookie); ready && nonce != "" && token != "" {
		if expires, err := g.admit(r.Context(), t, t.browserChallenge(nonce), token, ""); err == nil && time.Now().Before(expires) {
			return true
		}
	}
	// Sign-in happens on the identity node. The SDK sends only the challenge
	// to the authorization builtin; neither browser secret enters a URL.
	if nonce == "" {
		nonce = sandboxSecret()
		setSandboxCookie(w, browserCookie, nonce, time.Time{})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	if r.Method == http.MethodGet {
		challenge := t.browserChallenge(nonce)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"message": "Sign in with an authorized account to access this sandbox.",
			"signIn":  g.signIn, "hostname": host, "siteId": sandboxAlias(host, challenge), "challenge": challenge,
		})
	}
	return false
}

func (g sandboxGate) enter(w http.ResponseWriter, r *http.Request, t sandboxTarget, challenge string) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "https://"+t.host {
		sandboxFailure(w, r, sandboxDenied)
		return
	}
	var request struct {
		Ticket string `json:"ticket"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || !validSandboxSecret(request.Ticket) {
		sandboxFailure(w, r, sandboxDenied)
		return
	}
	replacement := sandboxSecret()
	expires, err := g.admit(r.Context(), t, challenge, request.Ticket, replacement)
	if err != nil || !time.Now().Before(expires) {
		sandboxFailure(w, r, err)
		return
	}
	setSandboxCookie(w, sessionCookie, replacement, expires)
	w.WriteHeader(http.StatusNoContent)
}

func sandboxFailure(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		err = sandboxDenied
	}
	reply := response.Call(r.Context(), nil, func(ctx context.Context) (struct{}, error) {
		response.Logger(ctx).Warn("sandbox entry refused", "reason", err)
		return struct{}{}, err
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(reply)
}
