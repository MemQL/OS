package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	identityhttp "github.com/MemQL/Engine/component/identity/http"
	"github.com/MemQL/Engine/component/identity/webauthn"

	pages "github.com/MemQL/OS/interface/identity"
)

// fakeIdentity answers the identity service's sign-in and token routes.
// Requests are decoded strictly into the engine's own request types, answers
// use its response types, and every passkey is verified by an engine
// ceremony. Only storage is in memory.
type fakeIdentity struct {
	URL     string
	address string // where it listens

	// Switches, set through newFakeIdentity's configure functions.
	failToken   bool // /oauth/token answers 400 invalid_grant
	tamperState bool // login/finish redirects with another state

	begun, tokens      atomic.Int32
	saves              atomic.Int32 // the test's save function counts here
	savesAtLoginFinish atomic.Int32

	ceremony *webauthn.Ceremony
	mu       sync.Mutex
	rows     map[string]*webauthn.Row
	grants   map[string]webauthn.OAuthContext
}

func newFakeIdentity(t *testing.T, configure ...func(*fakeIdentity)) *fakeIdentity {
	t.Helper()
	f := &fakeIdentity{rows: map[string]*webauthn.Row{}, grants: map[string]webauthn.OAuthContext{}}
	srv := httptest.NewUnstartedServer(f.routes())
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
	srv.Start()
	t.Cleanup(srv.Close)
	return f
}

// client dials the address f listens on, so that no test needs this machine
// to know the name in f.URL.
func (f *fakeIdentity) client() Identity {
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, f.address)
	}
	return Identity{Origin: f.URL, HTTP: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: dial}}}
}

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
			codedError(w, http.StatusUnauthorized, "passkey_login_failed")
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
		writeJSON(w, http.StatusOK, identityhttp.WebAuthnLoginFinishResponse{Success: true, RedirectTo: got.OAuth.RedirectURI + "?" + url.Values{"code": {code}, "state": {state}}.Encode()})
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
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "tok", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "refresh", "scope": "openid"})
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
	access, err := f.client().SignIn(context.Background(), p, f.countSaves)
	if err != nil || access != "tok" {
		t.Fatalf("SignIn = %q, %v", access, err)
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
		"a passkey the service does not know": {known, newPasskey(t, known.URL), []string{"401", "passkey_login_failed"}},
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
		if err := check(context.Background(), f.client(), keyPath, &out); err != nil || out.String() != "Signed in as the owner.\n" {
			t.Fatalf("check printed %q, %v", out.String(), err)
		}
	}
}

func TestSignInFailureKeepsTheKey(t *testing.T) {
	f := newFakeIdentity(t, func(f *fakeIdentity) { f.failToken = true })
	keyPath := savedPasskey(t, f)
	if err := check(context.Background(), f.client(), keyPath, io.Discard); err == nil {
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

func TestCheckNeedsASavedKey(t *testing.T) {
	f := newFakeIdentity(t)
	keyPath := keyIn(t)
	err := check(context.Background(), f.client(), keyPath, io.Discard)
	if want := "no passkey is saved at " + keyPath + ", and this tool does not make one"; err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestAPasskeySignsInOnlyAtItsOwnAddress(t *testing.T) {
	f, keyPath := newFakeIdentity(t), keyIn(t)
	if err := newPasskey(t, engineOrigin).Save(keyPath); err != nil {
		t.Fatal(err)
	}
	err := check(context.Background(), f.client(), keyPath, io.Discard)
	if err == nil || !strings.Contains(err.Error(), engineOrigin) || !strings.Contains(err.Error(), f.URL) {
		t.Errorf("got %v, want an error naming both addresses", err)
	}
	if f.begun.Load() != 0 {
		t.Error("began a sign-in with another address's passkey")
	}
}
