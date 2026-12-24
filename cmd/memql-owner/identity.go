package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	pages "github.com/MemQL/OS/interface/identity"
)

// Identity talks to the instance's identity service.
type Identity struct {
	Origin string // requests go to Origin+path
	HTTP   *http.Client
}

// The operator's sign-in client, which the instance registers.
const operatorClient, operatorRedirect = "memql-operator", "http://127.0.0.1:7421/callback"

var errorCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// post sends one request and decodes a 200 answer into out. The error for any
// other answer holds the HTTP status and the service's error code, with the
// words of the pages when the code is about the person's account. It never
// holds what was sent or the rest of the answer.
func (id Identity) post(ctx context.Context, path, contentType string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, id.Origin+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := id.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		// Two shapes: {"error": code, ...} and {"error": message, "errorCode": code, ...}.
		var e struct {
			Error     string `json:"error"`
			ErrorCode string `json:"errorCode"`
		}
		_ = json.Unmarshal(answer, &e)
		code := e.ErrorCode
		if code == "" {
			code = e.Error
		}
		if !errorCode.MatchString(code) {
			return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
		}
		if words := pages.Refusal(code); words != "" {
			return fmt.Errorf("%s: HTTP %d (%s). %s", path, resp.StatusCode, code, words)
		}
		return fmt.Errorf("%s: HTTP %d (%s)", path, resp.StatusCode, code)
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%s: the answer was not the expected JSON", path)
	}
	return nil
}

func (id Identity) postJSON(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return id.post(ctx, path, "application/json", body, out)
}

func randomText(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return b64url.EncodeToString(b)
}

// SignIn signs in as the operator client with p (authorization code with
// PKCE) and returns the access token. save runs after the assertion raised
// the counter and before the service records it.
func (id Identity) SignIn(ctx context.Context, p *Passkey, save func(*Passkey) error) (accessToken string, err error) {
	state, verifier := randomText(16), randomText(32)
	sum := sha256.Sum256([]byte(verifier))
	var begin struct {
		ChallengeId    string `json:"challengeId"`
		RequestOptions struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
			} `json:"publicKey"`
		} `json:"requestOptions"`
	}
	err = id.postJSON(ctx, "/auth/webauthn/login/begin", map[string]string{
		"clientId": operatorClient, "redirectUri": operatorRedirect, "state": state,
		"codeChallenge": b64url.EncodeToString(sum[:]), "codeChallengeMethod": "S256",
	}, &begin)
	if err != nil {
		return "", err
	}
	if begin.ChallengeId == "" || begin.RequestOptions.PublicKey.Challenge == "" {
		return "", errors.New("/auth/webauthn/login/begin: the answer is missing its challenge")
	}
	assertion, err := p.Assert(begin.RequestOptions.PublicKey.Challenge)
	if err != nil {
		return "", err
	}
	if err := save(p); err != nil {
		return "", err
	}
	var finish struct {
		Success    bool   `json:"success"`
		RedirectTo string `json:"redirectTo"`
	}
	if err := id.postJSON(ctx, "/auth/webauthn/login/finish", map[string]any{"challengeId": begin.ChallengeId, "credential": assertion}, &finish); err != nil {
		return "", err
	}
	target, err := url.Parse(finish.RedirectTo)
	if err != nil || !finish.Success || !strings.HasPrefix(finish.RedirectTo, operatorRedirect+"?") {
		return "", errors.New("/auth/webauthn/login/finish: the answer did not return to the operator client")
	}
	if target.Query().Get("state") != state {
		return "", errors.New("/auth/webauthn/login/finish: the answer carried another sign-in's state")
	}
	code := target.Query().Get("code")
	if code == "" {
		return "", errors.New("/auth/webauthn/login/finish: the answer carried no code")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {operatorClient}, "redirect_uri": {operatorRedirect}, "code_verifier": {verifier}}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := id.post(ctx, "/oauth/token", "application/x-www-form-urlencoded", []byte(form.Encode()), &token); err != nil {
		return "", err
	}
	if token.AccessToken == "" {
		return "", errors.New("/oauth/token: the answer carried no access token")
	}
	return token.AccessToken, nil
}

// check signs in with the saved passkey.
func check(ctx context.Context, id Identity, keyPath string, out io.Writer) error {
	if _, err := signIn(ctx, id, keyPath); err != nil {
		return err
	}
	fmt.Fprintln(out, "Signed in as the owner.")
	return nil
}

// signIn signs in with the saved passkey and returns the access token.
func signIn(ctx context.Context, id Identity, keyPath string) (string, error) {
	p, err := LoadPasskey(keyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no passkey is saved at %s, and this tool does not make one", keyPath)
	}
	if err != nil {
		return "", err
	}
	if p.Origin != id.Origin {
		return "", fmt.Errorf("the passkey at %s is for %s, not %s", keyPath, p.Origin, id.Origin)
	}
	return id.SignIn(ctx, p, func(p *Passkey) error { return p.Save(keyPath) })
}
