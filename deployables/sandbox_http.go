package deployables

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
	"github.com/MemQL/OS/deployables/sites"
	"github.com/MemQL/OS/internal/publicerror"
)

const (
	browserCookie = "__Host-memql-sandbox-browser"
	sessionCookie = "__Host-memql-sandbox"
)

type sandboxGate struct {
	signIn string
	// page is the sign-in page's address with no slash at its end, or empty
	// when the setting does not name it.
	page  string
	admit func(ctx context.Context, target sandboxTarget, challenge, secret, replacement string) (time.Time, error)
}

func newSandboxGate(w *app.Wiring) (func(http.ResponseWriter, *http.Request, app.Row) bool, error) {
	p, ok := w.Plugin("sitePreview").(*sitePreview)
	if !ok {
		return nil, errors.New("sandbox provider unavailable")
	}
	gate := sandboxGateFor(os.Getenv("MEMQL_IDENTITY_BASE_URL"))
	gate.admit = p.admit
	return gate.serve, nil
}

// sandboxGateFor reads the sign-in node's address, MEMQL_IDENTITY_BASE_URL.
func sandboxGateFor(setting string) sandboxGate {
	base := strings.TrimRight(strings.TrimSpace(setting), "/")
	if base == "" {
		base = "https://identity." + siteDomain()
	}
	page := strings.TrimSuffix(identity.ShellHomeURL("", setting), "/")
	return sandboxGate{signIn: base + "/auth/webauthn/login/begin", page: page}
}

// navigation is a browser opening an address as a page, not a script, an
// image or a call from a page.
func navigation(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
}

// shopperForm reports whether r is for one of a site's form paths, judged on
// the path as the sites node judges it.
func shopperForm(r *http.Request) bool {
	form, ok := shopper.IsSurfacePath(path.Clean(r.URL.Path))
	return ok && form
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
	// A post to one of the site's forms is admitted as a GET is, by its pass.
	form := r.Method == http.MethodPost && shopperForm(r)
	if r.Method == http.MethodPost && !form {
		if !ready || nonce == "" || r.URL.Path != sites.SandboxEnterPath {
			sandboxFailure(w, r, sandboxDenied)
			return false
		}
		g.enter(w, r, t, t.browserChallenge(nonce))
		return false
	}
	if !form && r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return false
	}
	if token := sandboxCookie(r, sessionCookie); ready && nonce != "" && token != "" {
		if expires, err := g.admit(r.Context(), t, t.browserChallenge(nonce), token, ""); err == nil && time.Now().Before(expires) {
			return true
		} else if tryAgain(err) {
			sites.Unavailable(w, r, "sandbox standing")
			return false
		}
	}
	if form {
		// Without a pass it is refused as any other post is: no challenge, no
		// cookie and no way to sign in.
		sandboxFailure(w, r, sandboxDenied)
		return false
	}
	// Sign-in happens on the identity node. The SDK sends only the challenge
	// to the authorization builtin; neither browser secret enters a URL.
	if nonce == "" {
		nonce = sandboxSecret()
		setSandboxCookie(w, browserCookie, nonce, time.Time{})
	}
	if g.page != "" && navigation(r) {
		// A person's browser goes to sign in. The fragment never reaches a
		// server, so its values stay out of every log.
		challenge := t.browserChallenge(nonce)
		w.Header().Set("Location", g.page+"/sandbox#site="+url.QueryEscape(sandboxAlias(host, challenge))+
			"&host="+url.QueryEscape(host)+"&challenge="+url.QueryEscape(challenge))
		w.WriteHeader(http.StatusFound)
		return false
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
	if tryAgain(err) {
		sites.Unavailable(w, r, "sandbox standing")
		return
	}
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
	id := publicerror.NewID()
	slog.WarnContext(r.Context(), "sandbox entry refused", "error_id", id, "reason", err)
	body, _ := publicerror.Marshal(id)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(body)
}
