package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/identity"
	identityhttp "github.com/MemQL/Engine/component/identity/http"
	"github.com/MemQL/Engine/component/identity/web"
	"github.com/MemQL/Engine/component/identity/webauthn"

	pages "github.com/MemQL/OS/interface/identity"
)

// fakeIdentity answers the identity service's sign-in, token and session
// routes. Requests are decoded strictly into the engine's own request types,
// answers use its response types, every passkey is verified by an engine
// ceremony, and the engine's own handler draws the sign-in page. Only storage
// is in memory.
type fakeIdentity struct {
	URL     string
	address string // where it listens

	// Switches, set through newFakeIdentity's configure functions.
	failToken   bool   // /oauth/token answers 400 invalid_grant
	tamperState bool   // login/finish redirects with another state
	namesItself bool   // its answers have an iss, as with assistants on
	role        string // of whoever signs in
	name, email string // theirs, as the token has them
	signedOut   bool   // /auth/standing says that the sign-in has ended
	// instead answers a route in the service's place, by "METHOD /path".
	instead map[string]http.HandlerFunc

	begun, tokens      atomic.Int32
	saves              atomic.Int32 // the test's save function counts here
	savesAtLoginFinish atomic.Int32

	ceremony *webauthn.Ceremony
	mu       sync.Mutex
	rows     map[string]*webauthn.Row
	grants   map[string]webauthn.OAuthContext
	redeemed []string        // the codes that were exchanged for a session
	verified []string        // the verifiers they came with
	sessions map[string]bool // each session's refresh token, true while it stands
}

func newFakeIdentity(t *testing.T, configure ...func(*fakeIdentity)) *fakeIdentity {
	t.Helper()
	f := &fakeIdentity{role: "owner", name: exampleName, email: exampleEmail, instead: map[string]http.HandlerFunc{}, rows: map[string]*webauthn.Row{},
		grants: map[string]webauthn.OAuthContext{}, sessions: map[string]bool{}}
	srv := httptest.NewUnstartedServer(nil)
	f.address = srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(f.address)
	f.URL = "http://localhost:" + port
	var err error
	if f.ceremony, err = webauthn.New(webauthn.Config{BaseURL: f.URL}); err != nil {
		t.Fatal(err)
	}
	for _, c := range configure {
		c(f)
	}
	routes := f.routes()
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := f.instead[r.Method+" "+r.URL.Path]; h != nil {
			h(w, r)
			return
		}
		routes.ServeHTTP(w, r)
	})
	srv.Start()
	t.Cleanup(srv.Close)
	return f
}

// atARealName gives the test sign-in node an address such as an instance's.
func atARealName(t *testing.T) func(*fakeIdentity) { return named(t, engineOrigin) }

// named gives the test sign-in node the address that its settings have.
func named(t *testing.T, address string) func(*fakeIdentity) {
	return func(f *fakeIdentity) {
		var err error
		f.URL = address
		if f.ceremony, err = webauthn.New(webauthn.Config{BaseURL: f.URL}); err != nil {
			t.Fatal(err)
		}
	}
}

// RoundTrip takes a request for the address in f.URL to where f listens, so
// that no test needs this machine to know that name, or a certificate for it.
// Capitals are the same name. It reaches no other address.
func (f *fakeIdentity) RoundTrip(r *http.Request) (*http.Response, error) {
	if to := r.URL.Scheme + "://" + r.URL.Host; !strings.EqualFold(to, f.URL) {
		return nil, errors.New("a test's request for " + to)
	}
	r = r.Clone(r.Context())
	r.Host, r.URL.Scheme, r.URL.Host = r.URL.Host, "http", f.address
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(r)
}

func (f *fakeIdentity) client() Identity {
	return Identity{Origin: f.URL, HTTP: &http.Client{Timeout: 10 * time.Second, Transport: f}}
}

// signer signs in at f with the passkey at keyPath. It has no browser: a test
// that comes to one fails.
func (f *fakeIdentity) signer(t *testing.T, keyPath string) signer {
	return signer{id: f.client(), keyPath: keyPath, notes: io.Discard, browser: browser{
		listen: func(string, string) (net.Listener, error) {
			t.Error("the tool turned to the browser")
			return nil, errors.New("there is no browser here")
		},
	}}
}

// standing says how many sessions f opened, and how many of them stand.
func (f *fakeIdentity) standing() (opened, standing int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, stands := range f.sessions {
		if stands {
			standing++
		}
	}
	return len(f.sessions), standing
}

const exampleName, exampleEmail = "Example Owner", "owner@example.test"

// accessToken is an access token such as the service's: its claims can be read.
func accessToken(role string) string { return tokenOf(role, exampleName, exampleEmail) }

func tokenOf(role, name, email string) string {
	claims := identity.AccessTokenClaims{Role: role, Name: name, Email: email, SessionId: "s1"}
	claims.Subject = "u1"
	written, _ := json.Marshal(claims)
	return b64url.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + b64url.EncodeToString(written) + "." + b64url.EncodeToString([]byte("a signature"))
}

// token is the access token that f gives.
func (f *fakeIdentity) token() string { return tokenOf(f.role, f.name, f.email) }

// tok is the access token of an owner.
var tok = accessToken("owner")

// countSaves is a save function that only counts.
func (f *fakeIdentity) countSaves(*Passkey) error {
	f.saves.Add(1)
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// The engine's two error shapes: writeJSONError and writeCodedError.
func codeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": code, "message": "Something went wrong.", "errorId": "ref-1"})
}

func codedError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"success": false, "error": "Something went wrong.", "errorCode": code, "errorId": "ref-1"})
}

func decodeStrict(r *http.Request, v any) bool {
	if typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || typ != "application/json" || r.URL.RawQuery != "" {
		return false
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (f *fakeIdentity) routes() http.Handler {
	mux := http.NewServeMux()
	clients := []identity.RegisteredClient{{ClientId: operatorClient, RedirectURIs: []string{operatorRedirect}, Name: "MemQL owner tool"}}
	if f.namesItself {
		clients = append(clients, identity.RegisteredClient{ClientId: "https://assistant.example/client.json",
			RedirectURIs: []string{"https://assistant.example/callback"}, Name: "Helper", Assistant: "helper"})
	}
	(&web.Server{Logger: slog.New(slog.DiscardHandler), Cfg: identity.Config{
		BaseURL: f.URL, BrandName: "Example", AssistantDoorURL: "https://api.example.test/mcp", RegisteredClients: clients,
	}}).Mount(mux)
	mux.HandleFunc("POST /auth/webauthn/login/begin", func(w http.ResponseWriter, r *http.Request) {
		f.begun.Add(1)
		var in identityhttp.WebAuthnLoginBeginRequest
		if !decodeStrict(r, &in) || in.ClientId != operatorClient || in.RedirectURI != operatorRedirect || in.CodeChallengeMethod != "S256" ||
			len(in.State) < 16 || len(in.CodeChallenge) != 43 || in.FirstParty {
			codedError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		lc, err := f.ceremony.BeginLogin(webauthn.OAuthContext{ClientId: in.ClientId, RedirectURI: in.RedirectURI, State: in.State, CodeChallenge: in.CodeChallenge, CodeChallengeMethod: in.CodeChallengeMethod})
		if err != nil {
			codedError(w, http.StatusInternalServerError, "internal_error")
			return
		}
		writeJSON(w, http.StatusOK, identityhttp.WebAuthnLoginBeginResponse{Success: true, ChallengeId: lc.ChallengeId, ExpiresAt: lc.ExpiresAt.Format(time.RFC3339), RelyingPartyId: f.ceremony.RPID(), RequestOptions: lc.Options})
	})
	mux.HandleFunc("POST /auth/webauthn/login/finish", func(w http.ResponseWriter, r *http.Request) {
		var in identityhttp.WebAuthnLoginFinishRequest
		if !decodeStrict(r, &in) {
			codedError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		f.savesAtLoginFinish.Store(f.saves.Load())
		got, err := f.ceremony.FinishLogin(in.ChallengeId, bytes.NewReader(in.Credential), func(id string) (*webauthn.Row, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			row, ok := f.rows[id]
			if !ok {
				return nil, nil
			}
			copied := *row
			return &copied, nil
		})
		if err != nil {
			codedError(w, http.StatusUnauthorized, "assertion_rejected")
			return
		}
		f.mu.Lock()
		f.rows[got.Row.CredentialId].SignCount = got.SignCount
		code := fmt.Sprintf("code-%d", len(f.grants)+1)
		f.grants[code] = got.OAuth
		f.mu.Unlock()
		state := got.OAuth.State
		if f.tamperState {
			state = "another-state-entirely"
		}
		answer := url.Values{"code": {code}, "state": {state}}
		if f.namesItself {
			answer.Set("iss", f.URL)
		}
		writeJSON(w, http.StatusOK, identityhttp.WebAuthnLoginFinishResponse{Success: true, RedirectTo: got.OAuth.RedirectURI + "?" + answer.Encode()})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		f.tokens.Add(1)
		if typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || typ != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
			codeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		code := r.PostForm.Get("code")
		f.mu.Lock()
		grant, ok := f.grants[code]
		delete(f.grants, code)
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if f.failToken || !ok || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("client_id") != grant.ClientId ||
			r.PostForm.Get("redirect_uri") != grant.RedirectURI || base64.RawURLEncoding.EncodeToString(sum[:]) != grant.CodeChallenge {
			codeError(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		f.mu.Lock()
		f.redeemed, f.verified = append(f.redeemed, code), append(f.verified, r.PostForm.Get("code_verifier"))
		refresh := fmt.Sprintf("refresh-%d", len(f.sessions)+1)
		f.sessions[refresh] = true
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"access_token": f.token(), "token_type": "Bearer", "expires_in": 3600, "refresh_token": refresh, "scope": "openid"})
	})
	// Like the engine's, it says nothing of a token that no session has.
	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RefreshToken string `json:"refresh_token"`
		}
		if !decodeStrict(r, &in) {
			codeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.sessions[in.RefreshToken] {
			f.sessions[in.RefreshToken] = false
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /auth/standing", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer "+f.token():
			codedError(w, http.StatusUnauthorized, "invalid_token")
		case f.signedOut:
			writeJSON(w, http.StatusOK, map[string]any{"signedOut": true})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"signedOut": false, "revision": strings.Repeat("0", 64)})
		}
	})
	return mux
}

// registered enrolls a fresh passkey for the fake's owner.
func registered(t *testing.T, f *fakeIdentity) *Passkey {
	t.Helper()
	p, row := enrolled(t, f.ceremony, f.URL)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[row.CredentialId] = row
	return p
}

func keyIn(t *testing.T) string {
	return filepath.Join(t.TempDir(), "key.json")
}

// brokenKey is a passkey file that no sign-in can use.
func brokenKey(t *testing.T) string {
	t.Helper()
	keyPath := keyIn(t)
	if err := os.WriteFile(keyPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return keyPath
}

// savedPasskey is the owner's passkey, registered and saved in a file.
func savedPasskey(t *testing.T, f *fakeIdentity) string {
	t.Helper()
	keyPath := keyIn(t)
	if err := registered(t, f).Save(keyPath); err != nil {
		t.Fatal(err)
	}
	return keyPath
}

func TestSignInAgainstTheEngine(t *testing.T) {
	f := newFakeIdentity(t)
	p := registered(t, f)
	mine, err := f.client().SignIn(context.Background(), p, f.countSaves)
	if err != nil || mine.access != tok || mine.refresh != "refresh-1" {
		t.Fatalf("SignIn = %+v, %v", mine, err)
	}
	if p.SignCount != 1 {
		t.Errorf("sign count %d, want 1", p.SignCount)
	}
	if f.savesAtLoginFinish.Load() != 1 {
		t.Errorf("the raised sign count was not saved before the sign-in finished (saves then: %d)", f.savesAtLoginFinish.Load())
	}
}

func TestSignInChecksStateAndPKCE(t *testing.T) {
	f := newFakeIdentity(t, func(f *fakeIdentity) { f.tamperState = true })
	p := registered(t, f)
	if _, err := f.client().SignIn(context.Background(), p, f.countSaves); err == nil {
		t.Fatal("accepted a sign-in answer with another state")
	}
	if f.tokens.Load() != 0 {
		t.Error("redeemed a code whose state did not match")
	}
}

func TestSignInErrorsCarryOnlyStatusAndCode(t *testing.T) {
	refusing := newFakeIdentity(t, func(f *fakeIdentity) { f.failToken = true })
	known := newFakeIdentity(t)
	for name, c := range map[string]struct {
		f    *fakeIdentity
		p    *Passkey
		want []string
	}{
		"a passkey the service does not know": {known, newPasskey(t, known.URL), []string{"401", "assertion_rejected"}},
		"a code the service does not redeem":  {refusing, registered(t, refusing), []string{"400", "invalid_grant"}},
	} {
		_, err := c.f.client().SignIn(context.Background(), c.p, c.f.countSaves)
		if err == nil {
			t.Errorf("%s: reported success", name)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the error %q does not say %s", name, err, want)
			}
		}
		for _, kept := range []string{"Something went wrong", "ref-1", "code-1"} {
			if strings.Contains(err.Error(), kept) {
				t.Errorf("%s: the error %q repeats %q", name, err, kept)
			}
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Neither a proxy's page nor an answer without a code is repeated.
func TestSignInErrorsRepeatNoOtherAnswer(t *testing.T) {
	for _, answer := range []string{"<html>no upstream at 192.0.2.1</html>", `{"error":"Something went wrong, ref-1"}`} {
		id := Identity{Origin: engineOrigin, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(answer))}, nil
		})}}
		_, err := id.SignIn(context.Background(), newPasskey(t, engineOrigin), func(*Passkey) error { return nil })
		if err == nil || err.Error() != "/auth/webauthn/login/begin: HTTP 502" {
			t.Errorf("got %v, want the path and the status alone", err)
		}
	}
}

// maySignOut is how an error goes on when the sign-in may have opened a session
// that the tool cannot end.
const maySignOut = "; the sign-in may have opened a session that nobody can use, and memql-owner signout ends it, with all your others"

// A session that the tool could not use, or could not end, is none for it. The
// service may have opened it even so.
func TestASessionHasBothItsTokens(t *testing.T) {
	for _, answer := range []string{`{}`, `{"access_token":"tok"}`, `{"refresh_token":"refresh-1"}`} {
		f := newFakeIdentity(t, func(f *fakeIdentity) {
			f.instead["POST /oauth/token"] = func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, answer) }
		})
		if _, err := f.client().SignIn(t.Context(), registered(t, f), f.countSaves); err == nil || err.Error() != "/oauth/token: the answer is missing a token"+maySignOut {
			t.Errorf("%s: got %v", answer, err)
		}
	}
}

// The service opens the session before it answers. When its answer is lost,
// nobody has that session's tokens and the tool cannot end it, so the person
// hears what can. They hear nothing of the kind when there is no session: the
// service refused the code, or nobody was reached.
func TestALostAnswerMayLeaveASession(t *testing.T) {
	nobody := roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = "127.0.0.1:1"
		return http.DefaultTransport.RoundTrip(r)
	})
	for name, tc := range map[string]struct {
		cause     string // what the error says first, as a regular expression
		goesOn    bool   // the error goes on to say what may be left
		sessions  int    // that stand at the service afterwards
		configure func(*fakeIdentity)
		way       http.RoundTripper // in place of the one to the service
		// spoils runs when the service has done its work, in place of its answer.
		spoils func(w http.ResponseWriter, r *http.Request, answer []byte)
	}{
		"no answer": {cause: `EOF`, goesOn: true, sessions: 1, spoils: func(http.ResponseWriter, *http.Request, []byte) { panic(http.ErrAbortHandler) }},
		"half of it": {cause: `unexpected EOF`, goesOn: true, sessions: 1, spoils: func(w http.ResponseWriter, _ *http.Request, answer []byte) {
			w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
			w.Write(answer[:len(answer)/2])
		}},
		"half of it, as if that were all": {cause: `the answer was not the expected JSON`, goesOn: true, sessions: 1, spoils: func(w http.ResponseWriter, _ *http.Request, answer []byte) {
			w.Write(answer[:len(answer)/2])
		}},
		"an empty one": {cause: `HTTP 204`, goesOn: true, sessions: 1, spoils: func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.WriteHeader(http.StatusNoContent)
		}},
		"a connection that breaks": {cause: `read tcp .*: connection reset by peer`, goesOn: true, sessions: 1, spoils: func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				conn.(*net.TCPConn).SetLinger(0)
				conn.Close()
			}
		}},
		"a proxy's that waited no longer": {cause: `HTTP 504`, goesOn: true, sessions: 1, spoils: func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			http.Error(w, "<p>no answer from 192.0.2.1</p>", http.StatusGatewayTimeout)
		}},
		"one that is too late": {cause: `.*(deadline exceeded|request canceled).*`, goesOn: true, sessions: 1, spoils: func(_ http.ResponseWriter, r *http.Request, _ []byte) {
			<-r.Context().Done()
		}},
		"the service's own failure": {cause: `HTTP 500 \(internal_error\)`, goesOn: true, configure: func(f *fakeIdentity) {
			f.instead["POST /oauth/token"] = func(w http.ResponseWriter, _ *http.Request) {
				codeError(w, http.StatusInternalServerError, "internal_error")
			}
		}},
		"a refusal":    {cause: `HTTP 400 \(invalid_grant\)`, configure: func(f *fakeIdentity) { f.failToken = true }},
		"nobody there": {cause: `dial tcp 127\.0\.0\.1:1: connect: connection refused`, way: nobody},
	} {
		opened := make(chan struct{})
		f := newFakeIdentity(t, func(f *fakeIdentity) {
			if tc.configure != nil {
				tc.configure(f)
			}
			if tc.spoils != nil {
				f.instead["POST /oauth/token"] = func(w http.ResponseWriter, r *http.Request) {
					answer := httptest.NewRecorder()
					f.routes().ServeHTTP(answer, r)
					close(opened)
					tc.spoils(w, r, answer.Body.Bytes())
				}
			}
		})
		verifier, challenge := pkce()
		f.grants["code-1"] = webauthn.OAuthContext{ClientId: operatorClient, RedirectURI: operatorRedirect, CodeChallenge: challenge}
		id := f.client()
		id.HTTP.Timeout = time.Second
		if tc.way != nil {
			id.HTTP.Transport = tc.way
		}
		_, err := id.redeem(t.Context(), "code-1", verifier)
		cause, goesOn := strings.CutSuffix(fmt.Sprint(err), maySignOut)
		if goesOn != tc.goesOn || !regexp.MustCompile(`^/oauth/token: `+tc.cause+`$`).MatchString(cause) {
			t.Errorf("%s: got %v", name, err)
		}
		if tc.spoils != nil {
			<-opened
		}
		if _, standing := f.standing(); standing != tc.sessions {
			t.Errorf("%s: %d sessions stand, want %d", name, standing, tc.sessions)
		}
	}
}

// Somebody whose account the service refuses hears it in the words of the
// pages. The rest of the answer stays out.
func TestASignInSaysThatTheAccountIsRefused(t *testing.T) {
	for _, code := range []string{"account_suspended", "account_not_active", "account_check_unavailable"} {
		id := Identity{Origin: engineOrigin, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			answer := `{"success":false,"error":"Something went wrong.","errorCode":"` + code + `","errorId":"ref-1"}`
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(answer))}, nil
		})}}
		_, err := id.SignIn(context.Background(), newPasskey(t, engineOrigin), func(*Passkey) error { return nil })
		if want := "/auth/webauthn/login/begin: HTTP 403 (" + code + "). " + pages.Refusal(code); err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

// The service refuses a counter that did not rise, so the second check passes
// only because the first one saved it.
func TestCheckSignsInWithTheSavedPasskey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := savedPasskey(t, f)
	for range 2 {
		var out bytes.Buffer
		if err := check(context.Background(), f.signer(t, keyPath), &out); err != nil || out.String() != "Signed in as the owner.\n" {
			t.Fatalf("check printed %q, %v", out.String(), err)
		}
	}
}

func TestSignInFailureKeepsTheKey(t *testing.T) {
	f := newFakeIdentity(t, func(f *fakeIdentity) { f.failToken = true })
	keyPath := savedPasskey(t, f)
	if err := check(context.Background(), f.signer(t, keyPath), io.Discard); err == nil {
		t.Fatal("a refused sign-in reported success")
	}
	p, err := LoadPasskey(keyPath)
	if err != nil {
		t.Fatalf("the key was not kept: %v", err)
	}
	if p.SignCount != 1 {
		t.Errorf("saved sign count %d, want 1 after the assertion", p.SignCount)
	}
}

func TestAPasskeySignsInOnlyAtItsOwnAddress(t *testing.T) {
	f, keyPath := newFakeIdentity(t), keyIn(t)
	if err := newPasskey(t, engineOrigin).Save(keyPath); err != nil {
		t.Fatal(err)
	}
	err := check(context.Background(), f.signer(t, keyPath), io.Discard)
	if err == nil || !strings.Contains(err.Error(), engineOrigin) || !strings.Contains(err.Error(), f.URL) {
		t.Errorf("got %v, want an error naming both addresses", err)
	}
	if f.begun.Load() != 0 {
		t.Error("began a sign-in with another address's passkey")
	}
}

// Which passkey signs in is decided by what is there. One that is saved is
// used, and the browser is asked only when none is, or when the person says so.
func TestTheBrowserIsAskedWithoutASavedPasskeyOrWithTouch(t *testing.T) {
	elsewhere := func(t *testing.T, _ *fakeIdentity) string {
		keyPath := keyIn(t)
		if err := newPasskey(t, engineOrigin).Save(keyPath); err != nil {
			t.Fatal(err)
		}
		return keyPath
	}
	for name, tc := range map[string]struct {
		saved          func(*testing.T, *fakeIdentity) string // makes the file
		touch, browser bool
	}{
		"a saved passkey":                      {saved: savedPasskey},
		"none":                                 {browser: true},
		"a saved passkey, and the choice":      {saved: savedPasskey, touch: true, browser: true},
		"none, and the choice":                 {touch: true, browser: true},
		"a file it cannot use, and the choice": {saved: func(t *testing.T, _ *fakeIdentity) string { return brokenKey(t) }, touch: true, browser: true},
		"another instance's, and the choice":   {saved: elsewhere, touch: true, browser: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIdentity(t)
			keyPath := keyIn(t)
			var before []byte
			if tc.saved != nil {
				keyPath = tc.saved(t, f)
				var err error
				if before, err = os.ReadFile(keyPath); err != nil {
					t.Fatal(err)
				}
			}
			who := f.signer(t, keyPath)
			d := newDesk(t, f)
			if tc.browser {
				who.browser = d.sits(func(p *signInPage) { p.sends(p.touches()) })
			}
			who.touch = tc.touch
			var out strings.Builder
			if err := check(t.Context(), who, &out); err != nil || out.String() != "Signed in as the owner.\n" {
				t.Fatalf("check printed %q, %v", out.String(), err)
			}
			if tc.browser {
				d.isDone()
			}
			if tc.saved == nil {
				if _, err := os.Stat(keyPath); err == nil {
					t.Error("the sign-in left a passkey file behind")
				}
				return
			}
			// Each use of a saved passkey raises the counter in its file.
			after, err := os.ReadFile(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			if used := !bytes.Equal(before, after); used == tc.browser {
				t.Errorf("the saved passkey was used: %v", used)
			}
		})
	}
}

// A saved passkey that does not work is an error, and the person hears how to
// sign in without it. The tool never turns to the browser by itself: the test's
// signer has none.
func TestASavedPasskeyThatDoesNotWorkIsSaid(t *testing.T) {
	const instead = "; with -touch you sign in with a passkey your browser holds"
	f := newFakeIdentity(t)
	unknown, elsewhere, broken := keyIn(t), keyIn(t), brokenKey(t)
	if err := errors.Join(newPasskey(t, f.URL).Save(unknown), newPasskey(t, engineOrigin).Save(elsewhere)); err != nil {
		t.Fatal(err)
	}
	refuses := func(path string, status int, code string) *fakeIdentity {
		return newFakeIdentity(t, func(f *fakeIdentity) {
			f.instead["POST "+path] = func(w http.ResponseWriter, _ *http.Request) { codedError(w, status, code) }
		})
	}
	const login = "/auth/webauthn/login/finish"
	counter, inactive := refuses(login, http.StatusForbidden, "sign_count_regression"), refuses(login, http.StatusForbidden, "account_not_active")
	busy, unregistered := refuses(login, http.StatusServiceUnavailable, "challenge_unavailable"), refuses("/oauth/token", http.StatusUnauthorized, "invalid_client")
	counterKey, inactiveKey, busyKey, unregisteredKey := savedPasskey(t, counter), savedPasskey(t, inactive), savedPasskey(t, busy), savedPasskey(t, unregistered)
	const finish = login + ": "
	for name, tc := range map[string]struct {
		f       *fakeIdentity
		keyPath string
		want    string
	}{
		"one the instance does not know": {f, unknown,
			"the instance refused the passkey saved at " + unknown + ": " + finish + "HTTP 401 (assertion_rejected)" + instead},
		"one that was used elsewhere too": {counter, counterKey,
			"the instance refused the passkey saved at " + counterKey + ": " + finish + "HTTP 403 (sign_count_regression)" + instead},
		"another instance's": {f, elsewhere, "the passkey at " + elsewhere + " is for " + engineOrigin + ", not " + f.URL + instead},
		"no passkey file":    {f, broken, broken + " is not a passkey file this tool can use" + instead},
		// These are not about the passkey, so another one changes nothing.
		"an account that is switched off": {inactive, inactiveKey, finish + "HTTP 403 (account_not_active). " + pages.Refusal("account_not_active")},
		"an instance that cannot tell":    {busy, busyKey, finish + "HTTP 503 (challenge_unavailable)"},
		"a tool the instance refuses":     {unregistered, unregisteredKey, "/oauth/token: HTTP 401 (invalid_client)"},
	} {
		if err := check(t.Context(), tc.f.signer(t, tc.keyPath), io.Discard); err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %v\nwant %s", name, err, tc.want)
		}
	}
}

// The tool leaves no session behind, however its work ended.
func TestTheSessionEndsWithTheWork(t *testing.T) {
	failed := errors.New("the work failed")
	for name, tc := range map[string]struct {
		work func(stop context.CancelFunc) error
		want error
	}{
		"it is done":         {func(context.CancelFunc) error { return nil }, nil},
		"it failed":          {func(context.CancelFunc) error { return failed }, failed},
		"it was interrupted": {func(stop context.CancelFunc) error { stop(); return context.Canceled }, context.Canceled},
	} {
		f := newFakeIdentity(t)
		ctx, stop := context.WithCancel(t.Context())
		err := f.signer(t, savedPasskey(t, f)).signedIn(ctx, func(mine *session) error {
			if opened, standing := f.standing(); opened != 1 || standing != 1 || mine.access != tok {
				t.Errorf("%s: the work ran with %d of %d sessions, as %q", name, standing, opened, mine.access)
			}
			return tc.work(stop)
		})
		stop()
		if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
		if opened, standing := f.standing(); opened != 1 || standing != 0 {
			t.Errorf("%s: %d of %d sessions stand", name, standing, opened)
		}
	}
}

// Once the service has the code it opens the session, whether or not anybody
// waits for the answer. So the tool takes the answer, and ends the session.
func TestASessionThatWasOpenedWhileTheToolStoppedIsEnded(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	var f *fakeIdentity
	f = newFakeIdentity(t, func(f *fakeIdentity) {
		f.instead["POST /oauth/token"] = func(w http.ResponseWriter, r *http.Request) {
			stop()
			time.Sleep(50 * time.Millisecond) // for the tool to see it
			f.routes().ServeHTTP(w, r)
		}
	})
	ran := false
	err := f.signer(t, savedPasskey(t, f)).signedIn(ctx, func(*session) error { ran = true; return nil })
	if !errors.Is(err, context.Canceled) || ran {
		t.Errorf("got %v, and the work ran: %v; want it stopped", err, ran)
	}
	if opened, standing := f.standing(); opened != 1 || standing != 0 {
		t.Errorf("%d of %d sessions stand", standing, opened)
	}
}

// Work that is done stays done when the session's end cannot be reached. The
// person hears that a session stands, and what ends it.
func TestASessionThatCannotBeEndedIsSaid(t *testing.T) {
	for why, answer := range map[string]http.HandlerFunc{
		"HTTP 503 (logout_failed)": func(w http.ResponseWriter, _ *http.Request) {
			codeError(w, http.StatusServiceUnavailable, "logout_failed")
		},
		"HTTP 200": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<p>not the service's answer</p>") },
	} {
		f := newFakeIdentity(t, func(f *fakeIdentity) { f.instead["POST /auth/logout"] = answer })
		var notes strings.Builder
		who := f.signer(t, savedPasskey(t, f))
		who.notes = &notes
		if err := check(t.Context(), who, io.Discard); err != nil {
			t.Errorf("%s: the finished work became %v", why, err)
		}
		want := "This tool's session could not be ended (/auth/logout: " + why + "). It ends by itself. memql-owner signout ends it now, with all your others.\n"
		if notes.String() != want {
			t.Errorf("said %q, want %q", notes.String(), want)
		}
	}
}

// Whoever touches a passkey picks whose it is, and the commands are the
// owner's. Nobody else's session gets as far as the work. A token without a
// role is no verdict: the service leaves the role out also when it could not
// read whose account it is.
func TestOnlyAnOwnersSessionWorks(t *testing.T) {
	notActive, tryAgain := pages.Refusal("account_not_active"), pages.Refusal("account_check_unavailable")
	fails := func(w http.ResponseWriter, _ *http.Request) {
		codedError(w, http.StatusServiceUnavailable, "session_check_unavailable")
	}
	for name, tc := range map[string]struct {
		change func(*fakeIdentity)
		want   string
	}{
		"an administrator": {func(f *fakeIdentity) { f.role = "admin" },
			"the account that signed in is not an owner of this instance, so nothing was done"},
		"somebody no longer active":                {func(f *fakeIdentity) { f.role, f.signedOut = "", true }, notActive},
		"somebody the service could not read":      {func(f *fakeIdentity) { f.role = "" }, tryAgain},
		"somebody it can say nothing of right now": {func(f *fakeIdentity) { f.role, f.instead["GET /auth/standing"] = "", fails }, tryAgain},
	} {
		f := newFakeIdentity(t, tc.change)
		ran := false
		err := f.signer(t, savedPasskey(t, f)).signedIn(t.Context(), func(*session) error { ran = true; return nil })
		if err == nil || err.Error() != tc.want || ran {
			t.Errorf("%s: got %v, and the work ran: %v; want %s", name, err, ran, tc.want)
		}
		if opened, standing := f.standing(); opened != 1 || standing != 0 {
			t.Errorf("%s: %d of %d sessions stand", name, standing, opened)
		}
	}
	// Claims that cannot all be read say nothing.
	unread := "a." + b64url.EncodeToString([]byte(`{"role":"owner","name":1}`)) + ".c"
	for _, token := range []string{"", "tok", "a.b.c", unread, accessToken("owners"), strings.Replace(tok, ".", "", 1), tok + ".x"} {
		if got := roleIn(token); got == "owner" {
			t.Errorf("%q is an owner's token", token)
		}
	}
	// As the engine reads a role.
	for _, token := range []string{tok, accessToken("Owner"), accessToken(" owner ")} {
		if got := roleIn(token); got != "owner" {
			t.Errorf("an owner's token has the role %q", got)
		}
	}
}

// What the tool sends holds secrets, so it goes to the service's address and
// is not sent on to any other.
func TestWhatIsSentGoesToTheServiceAlone(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	sendsOn := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}
	for route, want := range map[string]string{
		"POST /auth/webauthn/login/begin": "/auth/webauthn/login/begin: HTTP 307",
		"POST /oauth/token":               "/oauth/token: HTTP 307",
		"POST /auth/logout":               "",
	} {
		f := newFakeIdentity(t, func(f *fakeIdentity) { f.instead[route] = sendsOn })
		who := f.signer(t, savedPasskey(t, f))
		who.id.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if "http://"+r.URL.Host == other.URL {
				return http.DefaultTransport.RoundTrip(r)
			}
			return f.RoundTrip(r)
		})
		var notes strings.Builder
		who.notes = &notes
		err := check(t.Context(), who, io.Discard)
		if got := fmt.Sprint(err); want != "" && got != want || want == "" && (err != nil || !strings.Contains(notes.String(), "HTTP 307")) {
			t.Errorf("%s: got %v, and it said %q; want %s", route, err, notes.String(), want)
		}
	}
	if elsewhere.Load() != 0 {
		t.Error("something was sent on to another address")
	}
}

// An address can hold more than a host, so the error of a request that did not
// arrive says why and repeats none.
func TestAnErrorRepeatsNoAddress(t *testing.T) {
	id := Identity{Origin: engineOrigin, HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("no route to host")
	})}}
	_, err := id.SignIn(t.Context(), newPasskey(t, engineOrigin), func(*Passkey) error { return nil })
	if err == nil || err.Error() != "/auth/webauthn/login/begin: no route to host" {
		t.Errorf("got %v, want the path and the cause", err)
	}
}

// Every command ends the session it opened, whether it did its work or not.
// ticket is the exception: a ticket is good for as long as the session of who
// asked for it stands, so one that was given needs that session.
func TestEveryCommandEndsItsSession(t *testing.T) {
	failed := errors.New("the API said no")
	binary, _ := fakeOSDeploy(t, `if [ "$1" = fail ]; then exit 1; fi`)
	d := deployer{binary: binary, endpoint: testEndpoint, readSecret: noSecret(t), stdout: io.Discard, stderr: io.Discard}
	for command, tc := range map[string]struct {
		run   func(ctx context.Context, who signer, err error) error
		stays bool
	}{
		"check": {run: func(ctx context.Context, who signer, _ error) error { return check(ctx, who, io.Discard) }},
		"deploy": {run: func(ctx context.Context, who signer, err error) error {
			return ownerDeploy(ctx, who, d, []string{map[bool]string{true: "list", false: "fail"}[err == nil]})
		}},
		"signout": {run: func(ctx context.Context, who signer, err error) error {
			_, got := ownerSignOut(ctx, who, func(context.Context, string) (int, error) { return 1, err })
			return got
		}},
		"recovery-key": {run: func(ctx context.Context, who signer, err error) error {
			return ownerRecoveryKey(ctx, who, func(context.Context, string) (string, error) { return testRecoveryKey, err }, io.Discard)
		}},
		"passkey-link": {run: func(ctx context.Context, who signer, err error) error {
			_, got := ownerPasskeyLink(ctx, who, func(context.Context, string) (string, error) {
				return engineOrigin + "/enroll?code=abc", err
			})
			return got
		}},
		"ticket": {stays: true, run: func(ctx context.Context, who signer, err error) error {
			_, got := ownerTicket(ctx, who, func(context.Context, string) (namedCaller, func(), error) {
				return func(context.Context, string, string) ([]map[string]any, error) {
					return []map[string]any{{"ticket": testTicket}}, err
				}, func() {}, nil
			}, testSite, testHost, testChallenge)
			return got
		}},
	} {
		for _, err := range []error{nil, failed} {
			f := newFakeIdentity(t, atARealName(t))
			var notes strings.Builder
			who := f.signer(t, savedPasskey(t, f))
			who.notes = &notes
			if got := tc.run(t.Context(), who, err); (got == nil) != (err == nil) && !(command == "check" && got == nil) {
				t.Errorf("%s with %v: got %v", command, err, got)
			}
			stays := tc.stays && err == nil
			if opened, standing := f.standing(); opened != 1 || (standing == 1) != stays {
				t.Errorf("%s with %v: %d of %d sessions stand", command, err, standing, opened)
			}
			if said := strings.Contains(notes.String(), "memql-owner signout"); said != stays {
				t.Errorf("%s with %v: said %q", command, err, notes.String())
			}
		}
	}
}
